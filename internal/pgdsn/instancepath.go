package pgdsn

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// InstancePath is the search_path of every session pgvigil opens to a monitored server for its own reads: the system
// catalog first, the session's temporary schema last, so no name pgvigil's SQL writes without a schema resolves to an
// object another role made in a schema of its own.
const InstancePath = "pg_catalog, pg_temp"

// readPathSQL names its one function with its schema and passes a literal, so it resolves nothing by the path it reads.
const readPathSQL = `SELECT pg_catalog.current_setting('search_path')`

// pinLocalSQL sets the path for the rest of the transaction alone.
const pinLocalSQL = `SELECT pg_catalog.set_config('search_path', $1, true)`

// StandardStrings sends standard_conforming_strings on in the startup packet, so a statement's plain literals are read as
// written - a backslash one character of a pattern - whatever a role, a database or the server sets. PgBouncer keeps this
// parameter per client, where it would keep no SET in transaction pooling. From PostgreSQL 19 it is always on.
func StandardStrings(cfg *pgx.ConnConfig) {
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	cfg.RuntimeParams["standard_conforming_strings"] = "on"
}

// ConnectInstance opens a connection to a monitored server for pgvigil's own reads. It sends InstancePath in the
// startup packet, over any search_path the string names: the server sets a startup parameter at the client's level,
// above the database's and the role's settings, and the packet's own key after an options switch, so it wins over
// each of them. PgBouncer applies a startup value to each server connection it links for the client (a SET after the
// connect would not be kept by it on a server before PostgreSQL 18, and would reach other clients). The session's
// path is then read once: a value other than InstancePath (a pooler that dropped the parameter, its
// ignore_startup_parameters naming search_path) closes the connection, refused in pgvigil's words - the reads never
// run under a path pgvigil did not set. A pooler that does not pass the parameter at all refuses the connect itself
// with SQLSTATE 08P01 and its own words; that refusal is given in words of its own (startupRefusal), and every other
// 08P01 at the connect is a failed connect (protocolViolation). loggedIn, when given, is called once
// the login has answered and before the read-back: a caller that times its connect stops its timer there, so the
// connect's time is the login's and the read-back, a query, is not in it.
//
// It sends standard_conforming_strings on too (StandardStrings).
func ConnectInstance(ctx context.Context, cfg *pgx.ConnConfig, loggedIn ...func()) (*pgx.Conn, error) {
	StandardStrings(cfg)
	cfg.RuntimeParams["search_path"] = InstancePath
	conn, err := Connect(ctx, cfg)
	if err != nil {
		return nil, instanceConnectErr(err)
	}
	for _, f := range loggedIn {
		f()
	}
	var got string
	if err := conn.QueryRow(ctx, readPathSQL).Scan(&got); err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("read the session's search_path: %w", err)
	}
	if got != InstancePath {
		_ = conn.Close(context.WithoutCancel(ctx))
		return nil, pathRefused(got)
	}
	return conn, nil
}

// Refusal is pgvigil's own refusal of a session: the server answered, and pgvigil would not read under what it got.
// Opened says the connection had opened (and pgvigil closed it) before it was refused.
type Refusal struct {
	msg    string
	Opened bool
}

func (r *Refusal) Error() string { return r.msg }

// Refused reports whether err holds pgvigil's own refusal (a *Refusal): a connect the server answered, never a server
// lost - and whether the connection had opened.
func Refused(err error) (refused, opened bool) {
	var r *Refusal
	if errors.As(err, &r) {
		return true, r.Opened
	}
	return false, false
}

// pathRefused is the refusal when the session's path is not the one pgvigil sent. The value is the server's own
// setting, clipped; no part of the connection string is in it.
func pathRefused(got string) error {
	if len(got) > 200 {
		got = got[:200] + "..."
	}
	return &Refusal{msg: fmt.Sprintf("the session's search_path reads %q, not %q as pgvigil sent it at the connect: "+
		"pgvigil reads nothing under a path it did not set (a pooler in front of the server dropped the search_path "+
		"startup parameter - in PgBouncer, an ignore_startup_parameters that names it); connect pgvigil to the server "+
		"itself or let the pooler pass the parameter", got, InstancePath), Opened: true}
}

// instanceConnectErr is ConnectInstance's failure: pgvigil's refusal (startupRefusal) where every host the connect
// tried answered with a pooler's refusal of a startup parameter the connect sent (the guard's mark); a
// protocolViolation where the server's error the words are given for is any other 08P01; else err as Connect gave it.
func instanceConnectErr(err error) error {
	var ce *pgconn.ConnectError
	if errors.As(err, &ce) {
		if m, ok := everyHostRefused(ce); ok {
			return startupRefusal(m)
		}
	}
	var cr *connectRefused
	if errors.As(err, &cr) && cr.code == "08P01" {
		return &protocolViolation{err: err}
	}
	return err
}

// everyHostRefused reports whether every host the connect tried is a pooler's refusal of a setting the connect sent,
// with the first host's mark. The connect joins one error per attempt - a host tried past an 08P01 to the next, two
// attempts for a host under sslmode prefer (TLS, then plain: pgx's default) or allow (plain, then TLS), and one error
// for a host whose name did not resolve (pgx v5.12.0 pgconn.go L157-171 and connectPreferred L255-322: only 28P01,
// 3D000, 42501 or an sslcertmode error stop it). The attempts are read per host (attemptHost): a host is refused when
// at least one of its attempts holds the mark and each other one ended at the TLS step (tlsStepEnd). A host with no
// marked attempt, or with one that did not answer or answered otherwise, makes the whole connect a failed one.
func everyHostRefused(ce *pgconn.ConnectError) (startupMark, bool) {
	inner := ce.Unwrap()
	if inner == nil {
		return startupMark{}, false
	}
	attempts := []error{inner}
	if j, ok := inner.(interface{ Unwrap() []error }); ok {
		attempts = j.Unwrap()
	}
	type host struct {
		mark           startupMark
		marked, failed bool
	}
	var order []string
	hosts := map[string]*host{}
	for _, a := range attempts {
		if a == nil {
			return startupMark{}, false
		}
		k := attemptHost(a)
		h, seen := hosts[k]
		if !seen {
			h = &host{}
			hosts[k] = h
			order = append(order, k)
		}
		if m, ok := hostMark(a, ce.Config); ok {
			if !h.marked {
				h.mark, h.marked = m, true
			}
			continue
		}
		if !tlsStepEnd(a) {
			h.failed = true
		}
	}
	for _, k := range order {
		if h := hosts[k]; !h.marked || h.failed {
			return startupMark{}, false
		}
	}
	if len(order) == 0 {
		return startupMark{}, false
	}
	return hosts[order[0]].mark, true
}

// attemptHost is the host one attempt's error belongs to: pgx v5.12.0 names each attempt's error with its address
// and the host's name as written ('<address> (<host>): ...', its perDialConnectError, errors.go L87-89), so the text
// before the first ' (' is the attempt's address; an error with no such opening is a host of its own.
func attemptHost(a error) string {
	s := a.Error()
	if i := strings.Index(s, " ("); i > 0 {
		return s[:i]
	}
	return s
}

// pgxTLSRefused is pgx v5.12.0's words for a TLS request the server answered with anything but 'S' (pgconn.go
// L608-609), under its 'tls error' (L373-374); a pgx whose words differ makes TestStartupRefusalIsMarked red.
const pgxTLSRefused = "tls error: server refused TLS connection"

// tlsStepEnd reports whether an attempt ended at the TLS step: its TLS request refused (PgBouncer's client TLS is off
// by default and answers it 'N': client.c L1289-1294), or its plain startup answered 08P01 'SSL required' by a pooler
// that requires TLS (client.c L1310-1311). Such an attempt holds no mark and is no answer about the setting.
func tlsStepEnd(a error) bool {
	if strings.Contains(a.Error(), pgxTLSRefused) {
		return true
	}
	for _, pe := range serverErrors(a, nil) {
		if m, ok := startupMarkOf(pe); ok && m.tlsRequired {
			return true
		}
	}
	return false
}

// hostMark is the mark a host's error holds, where the mark names a setting the connect sent.
func hostMark(h error, cfg *pgconn.Config) (startupMark, bool) {
	if h == nil {
		return startupMark{}, false
	}
	for _, pe := range serverErrors(h, nil) {
		if m, ok := startupMarkOf(pe); ok && !m.tlsRequired && sentMark(m, cfg) {
			return m, true
		}
	}
	return startupMark{}, false
}

// startupRefusal is pgvigil's refusal of a connect a pooler ended with its refusal of a startup parameter the connect
// sent (SQLSTATE 08P01 and PgBouncer's words, read before the guard cleared them). It names the setting only from
// pgvigilSettings; a setting of the connection string's own is not named. The pooler answered, so it is no server
// lost - and nothing in it says whether the server behind the pooler is up.
func startupRefusal(m startupMark) *Refusal {
	where := "in its startup packet"
	if m.inOptions {
		where = "in its options parameter"
	}
	what := "the setting " + m.setting + ", which this connect sent " + where
	fix := "let the pooler pass the parameter or connect pgvigil to the server itself"
	if m.alsoOwn {
		// a setting of pgvigil's list the connection string sends as well: it is named, and the string is a cure
		fix = "take the setting out of the connection string, let the pooler pass it, or connect pgvigil to the server itself"
	}
	if m.own {
		what = "a setting the connection string itself sends " + where + " (its name is not shown: a part of the " +
			"connection string can be sent as a setting's name; the pooler's own log names it)"
		fix = "take the setting out of the connection string, let the pooler pass it, or connect pgvigil to the server itself"
	}
	return &Refusal{msg: "the connect was refused with SQLSTATE 08P01 and a pooler's words for a startup parameter it " +
		"does not pass ('unsupported startup parameter'), for " + what + ": a pooler in front of the server answered, " +
		"so whether the server behind it is up is not known from this answer; " + fix}
}

// protocolViolation is a connect's failure with SQLSTATE 08P01 that is no refusal of a startup parameter the connect
// sent: a failed connect like any other. 08P01 is a protocol violation; PgBouncer sends it with every error it gives a
// client without a code of its own (a server behind it it cannot reach, a full pool; pgbouncer_1_26_1 proto.c
// L256-270), PostgreSQL with its own protocol faults. The server's words are cleared at the connect (the guard), so
// these give the code alone and where its message is written.
type protocolViolation struct{ err error }

func (e *protocolViolation) Error() string {
	return "the connect ended with SQLSTATE 08P01, a protocol violation; its words are not shown, because a server's " +
		"words at the connect can repeat a part of the connection string: the pooler's or the server's log holds its message"
}

func (e *protocolViolation) Unwrap() error { return e.err }

// ReadPinned runs read in a read-only transaction of conn whose search_path is InstancePath for that transaction
// alone (set_config's is_local), checked before read runs, and rolled back at its end: on a connection whose own
// path an application's statement is resolved by (EXPLAIN), pgvigil's own reads are pinned and the connection's path
// is left as it was.
func ReadPinned(ctx context.Context, conn *pgx.Conn, read func(pgx.Tx) error) error {
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, pinLocalSQL, InstancePath); err != nil {
		return fmt.Errorf("set the search_path for pgvigil's own read: %w", err)
	}
	var got string
	if err := tx.QueryRow(ctx, readPathSQL).Scan(&got); err != nil {
		return fmt.Errorf("read the search_path: %w", err)
	}
	if got != InstancePath {
		return pathRefused(got)
	}
	return read(tx)
}

// PinLocal reads the login's own path, which it returns for the application's statements (LoginPathLocal), then sets
// InstancePath for the rest of tx alone and reads it back. Nothing of it outlives tx: through a transaction pooler the
// server connection goes back with its own path once tx ends, so no other client meets pgvigil's.
func PinLocal(ctx context.Context, tx pgx.Tx) (login string, err error) {
	if err := tx.QueryRow(ctx, readPathSQL).Scan(&login); err != nil {
		return "", fmt.Errorf("read the login's search_path: %w", err)
	}
	if err := RepinLocal(ctx, tx); err != nil {
		return "", err
	}
	return login, nil
}

// RepinLocal sets InstancePath for the rest of tx alone and reads it back: after a savepoint that set the login's
// path (LoginPathLocal) was released, pgvigil's own reads are pinned again.
func RepinLocal(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, pinLocalSQL, InstancePath); err != nil {
		return fmt.Errorf("set the search_path for pgvigil's own reads: %w", err)
	}
	var got string
	if err := tx.QueryRow(ctx, readPathSQL).Scan(&got); err != nil {
		return fmt.Errorf("read the search_path: %w", err)
	}
	if got != InstancePath {
		return pathRefused(got)
	}
	return nil
}

// LoginPathLocal sets path (the login's own, from PinLocal) for the rest of tx alone: an application's statement
// planned in tx is resolved under the path the monitoring login's own session has (its "$user" is that login).
func LoginPathLocal(ctx context.Context, tx pgx.Tx, path string) error {
	if _, err := tx.Exec(ctx, pinLocalSQL, path); err != nil {
		return fmt.Errorf("set the login's search_path for the statement: %w", err)
	}
	return nil
}
