package pgdsn

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// refusingServer answers one startup with the given server error and closes: the form a server gives a setting's
// name it refuses at the connect (FATAL, before any query). It returns the address it listens on.
func refusingServer(t *testing.T, code, msg string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		be := pgproto3.NewBackend(c, c)
		if _, err := be.ReceiveStartupMessage(); err != nil {
			return
		}
		be.Send(&pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: msg})
		_ = be.Flush()
	}()
	return ln.Addr().String()
}

// A server's refusal of a setting's name at the connect is given in pgvigil's words, the name not in them, and the
// driver's error is still under it; a refused sign-in, and a setting refused outside a connect, keep their words.
func TestConnectErrSettingName(t *testing.T) {
	for _, c := range []struct {
		name, code, msg string
		words           bool
	}{
		{"an unrecognized name", "42704", `unrecognized configuration parameter "Tn8mark"`, true},
		{"an invalid name", "42602", `invalid configuration parameter name "Tn9mark"`, true},
		// the tail's VALUE repeated, a real setting's name the tail gave, and the same code's other use at a connect
		{"a refused value", "22023", `invalid value for parameter "client_min_messages": "Tv7mark"`, true},
		{"a setting the login may not set", "42501", `permission denied to set parameter "log_statement"`, true},
		{"a setting set only at the server's start", "55P02", `parameter "shared_buffers" cannot be changed without restarting the server`, true},
		{"a database the login may not connect to", "42501", `permission denied for database "Kx9db"`, true},
		{"a refused sign-in (kept)", "28P01", `password authentication failed for user "u"`, false},
	} {
		addr := refusingServer(t, c.code, c.msg)
		host, port, _ := net.SplitHostPort(addr)
		cfg, err := Parse("host="+host+" port="+port+" user=u dbname=d sslmode=disable password=Wx1 Tn8mark=1", "the row's dsn")
		if err != nil {
			t.Fatalf("%s: parse: %v", c.name, err)
		}
		conn, err := Connect(context.Background(), cfg)
		if conn != nil {
			_ = conn.Close(context.Background())
		}
		if err == nil {
			t.Fatalf("%s: no error", c.name)
		}
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != c.code {
			t.Errorf("%s: the driver's error is not under it: %v", c.name, err)
		}
		got := err.Error()
		if !c.words {
			if !strings.Contains(got, c.code) || got == config.DSNSettingWords() {
				t.Errorf("%s: %q, want the driver's own words", c.name, got)
			}
			continue
		}
		if want := config.DSNConnectWords(c.code); got != want {
			t.Errorf("%s: %q, want the words %q", c.name, got, want)
		}
		for _, m := range []string{"Tn8mark", "Tn9mark", "configuration parameter", "Tv7mark", "client_min_messages", "log_statement", "shared_buffers", "Kx9db"} {
			if strings.Contains(got, m) {
				t.Errorf("%s: %q holds %q", c.name, got, m)
			}
		}
	}
	// two hosts: the first answers another server error (too many clients), so the driver goes on to the second,
	// which refuses the tail's name; the driver joins both errors, and the refusal is not the first server error in
	// them
	busy := refusingServer(t, "53300", "sorry, too many clients already")
	naming := refusingServer(t, "42704", `unrecognized configuration parameter "Tn10mark"`)
	bh, bp, _ := net.SplitHostPort(busy)
	nh, np, _ := net.SplitHostPort(naming)
	cfg, err := Parse("host="+bh+","+nh+" port="+bp+","+np+" user=u dbname=d sslmode=disable password=Wx1 Tn10mark=1", "the row's dsn")
	if err != nil {
		t.Fatalf("two hosts: parse: %v", err)
	}
	conn, err := Connect(context.Background(), cfg)
	if conn != nil {
		_ = conn.Close(context.Background())
	}
	if err == nil {
		t.Fatal("two hosts: no error")
	}
	if got, want := err.Error(), config.DSNConnectWords("42704"); got != want {
		t.Errorf("two hosts, the second refusing the name: %q, want the words %q", got, want)
	}
	// outside a connect: a query's refusal is a bare server error, kept with its name
	q := &pgconn.PgError{Severity: "ERROR", Code: "42704", Message: `unrecognized configuration parameter "pg_stat_statements.track"`}
	if got := ConnectErr(q); got != error(q) {
		t.Errorf("a setting refused outside a connect: %v, want it kept", got)
	}
	if ConnectErr(nil) != nil {
		t.Error("ConnectErr(nil) is not nil")
	}
}

// A pool's first connect (NewPool's ping) on a string whose tail a server refuses gives the words, the name not in
// them, and no pool.
func TestNewPoolSettingName(t *testing.T) {
	addr := refusingServer(t, "42704", `unrecognized configuration parameter "Tn11mark"`)
	host, port, _ := net.SplitHostPort(addr)
	cfg, err := ParsePool("host="+host+" port="+port+" user=u dbname=d sslmode=disable password=Wx1 Tn11mark=1", "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	pool, err := NewPool(context.Background(), cfg)
	if pool != nil {
		pool.Close()
		t.Error("NewPool gave a pool on a refused first connect")
	}
	if err == nil {
		t.Fatal("no error")
	}
	if got, want := err.Error(), config.DSNConnectWords("42704"); got != want {
		t.Errorf("a pool's first connect refused on the tail's name: %q, want the words %q", got, want)
	}
	if !errors.As(err, new(*pgconn.ConnectError)) {
		t.Errorf("the driver's error is not under the words: %v", err)
	}
}
