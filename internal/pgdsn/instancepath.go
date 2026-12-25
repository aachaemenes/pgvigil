package pgdsn

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// InstancePath is the search_path of every session pgvigil opens to a monitored server for its own reads: the system
// catalog first, the session's temporary schema last, so no name pgvigil's SQL writes without a schema resolves to an
// object another role made in a schema of its own.
const InstancePath = "pg_catalog, pg_temp"

// readPathSQL names its one function with its schema and passes a literal, so it resolves nothing by the path it reads.
const readPathSQL = `SELECT pg_catalog.current_setting('search_path')`

// pinLocalSQL sets the path for the rest of the transaction alone.
const pinLocalSQL = `SELECT pg_catalog.set_config('search_path', $1, true)`

// ConnectInstance opens a connection to a monitored server for pgvigil's own reads. It sends InstancePath in the
// startup packet, over any search_path the string names: the server sets a startup parameter at the client's level,
// above the database's and the role's settings, and the packet's own key after an options switch, so it wins over
// each of them. PgBouncer applies a startup value to each server connection it links for the client (a SET after the
// connect would not be kept by it on a server before PostgreSQL 18, and would reach other clients). The session's
// path is then read once: a value other than InstancePath (a pooler that dropped the parameter, its
// ignore_startup_parameters naming search_path) closes the connection, refused in pgvigil's words - the reads never
// run under a path pgvigil did not set. A pooler that does not pass the parameter at all refuses the connect itself
// with SQLSTATE 08P01; that refusal is given in words of its own (errStartupRefused).
func ConnectInstance(ctx context.Context, cfg *pgx.ConnConfig) (*pgx.Conn, error) {
	cfg.RuntimeParams["search_path"] = InstancePath
	conn, err := Connect(ctx, cfg)
	if err != nil {
		return nil, instanceConnectErr(err)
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

// pathRefused is the refusal when the session's path is not the one pgvigil sent. The value is the server's own
// setting, clipped; no part of the connection string is in it.
func pathRefused(got string) error {
	if len(got) > 200 {
		got = got[:200] + "..."
	}
	return fmt.Errorf("the session's search_path reads %q, not %q as pgvigil sent it at the connect: "+
		"pgvigil reads nothing under a path it did not set (a pooler in front of the server dropped the search_path "+
		"startup parameter - in PgBouncer, an ignore_startup_parameters that names it); connect pgvigil to the server "+
		"itself or let the pooler pass the parameter", got, InstancePath)
}

// instanceConnectErr is ConnectInstance's failure: errStartupRefused where a server error in err carries SQLSTATE
// 08P01, else err as Connect gave it.
func instanceConnectErr(err error) error {
	for _, pe := range serverErrors(err, nil) {
		if pe.Code == "08P01" {
			return errStartupRefused
		}
	}
	return err
}

// errStartupRefused is the refusal of a connect a pooler ended with SQLSTATE 08P01 (a protocol violation): the code a
// pooler that does not pass a startup parameter answers with. The server's own words are not shown (pgdsn's guard
// clears them at a connect); these say what pgvigil sent and where the cause is written.
var errStartupRefused = errors.New("the connect was refused with SQLSTATE 08P01: pgvigil sends search_path = '" + InstancePath +
	"' in the startup packet, and a pooler in front of the server refuses with this code a startup parameter it does " +
	"not pass - that one, or one the connection string sends itself (its options); the pooler's own log names which " +
	"(PgBouncer's: 'unsupported startup parameter: <name>'); connect pgvigil to the server itself or let the pooler " +
	"pass the parameter")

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
