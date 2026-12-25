package pgdsn

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// acceptingServer lets every startup in with no password asked and answers each query: an empty response, or, for a
// query that opens with SET, the server's own refusal of the setting the query names (an ERROR after the connect).
// stop closes its listener and every connection it holds, so a pool's next connect to it fails at the dial.
func acceptingServer(t *testing.T) (addr string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	stop = sync.OnceFunc(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	t.Cleanup(stop)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			go serveAccepting(c)
		}
	}()
	return ln.Addr().String(), stop
}

func serveAccepting(c net.Conn) {
	defer func() { _ = c.Close() }()
	be := pgproto3.NewBackend(c, c)
	if _, err := be.ReceiveStartupMessage(); err != nil {
		return
	}
	be.Send(&pgproto3.AuthenticationOk{})
	be.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 1}})
	be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if be.Flush() != nil {
		return
	}
	for {
		msg, err := be.Receive()
		if err != nil {
			return
		}
		switch m := msg.(type) {
		case *pgproto3.Query:
			if name, ok := strings.CutPrefix(m.String, "SET "); ok {
				name, _, _ = strings.Cut(name, " ")
				be.Send(&pgproto3.ErrorResponse{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42704", Message: `unrecognized configuration parameter "` + name + `"`})
			} else {
				be.Send(&pgproto3.EmptyQueryResponse{})
			}
			be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			if be.Flush() != nil {
				return
			}
		case *pgproto3.Terminate:
			return
		}
	}
}

// refusingEvery answers every startup with the given server error and closes that connection.
func refusingEvery(t *testing.T, code, msg string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				be := pgproto3.NewBackend(c, c)
				if _, err := be.ReceiveStartupMessage(); err != nil {
					return
				}
				be.Send(&pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: msg})
				_ = be.Flush()
			}()
		}
	}()
	return ln.Addr().String()
}

// A pool's later connect - after its first host has gone and its connections were closed, the case of a failover -
// gives no server's words that are not kept, through every call that meets it (Acquire, Exec, Query): the second host
// refuses the tail of a password written with an unquoted space ('password=Ab3 auto_explain.log_format=Kq7mark'),
// which the first host took as a placeholder. The text holds the words and the SQLSTATE and no piece of the string.
func TestPoolLaterConnectWords(t *testing.T) {
	first, stop := acceptingServer(t)
	second := refusingEvery(t, "22023", `invalid value for parameter "auto_explain.log_format": "Kq7mark"`)
	fh, fp, _ := net.SplitHostPort(first)
	sh, sp, _ := net.SplitHostPort(second)
	cfg, err := ParsePool("host="+fh+","+sh+" port="+fp+","+sp+" user=u dbname=d sslmode=disable password=Ab3 auto_explain.log_format=Kq7mark", "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ctx := context.Background()
	pool, err := NewPool(ctx, cfg)
	if err != nil {
		t.Fatalf("the pool's first connect, to the first host: %v", err)
	}
	defer pool.Close()
	stop()
	pool.Reset()
	for _, call := range []struct {
		name string
		run  func() error
	}{
		{"Acquire", func() error {
			c, err := pool.Acquire(ctx)
			if c != nil {
				c.Release()
			}
			return err
		}},
		{"Exec", func() error { _, err := pool.Exec(ctx, "SELECT 1"); return err }},
		{"Query", func() error {
			rows, err := pool.Query(ctx, "SELECT 1")
			if err == nil {
				rows.Close()
				err = rows.Err()
			}
			return err
		}},
	} {
		err := call.run()
		if err == nil {
			t.Errorf("%s: no error on a later connect the second host refuses", call.name)
			continue
		}
		got := err.Error()
		if !strings.Contains(got, config.DSNSettingWords()) || !strings.Contains(got, "(SQLSTATE 22023)") {
			t.Errorf("%s: %q, want the words and the SQLSTATE 22023", call.name, got)
		}
		for _, part := range []string{"Kq7mark", "kq7mark", "auto_explain", "Ab3"} {
			if strings.Contains(got, part) {
				t.Errorf("%s: a later connect's error holds %q: %q", call.name, part, got)
			}
		}
	}
}

// acceptThenRefuse lets the first startup in and serves it (as acceptingServer), and answers every later startup with
// the given server error: a server whose settings changed after a pool's first connect.
func acceptThenRefuse(t *testing.T, code, msg string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for n := 0; ; n++ {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if n == 0 {
				go serveAccepting(c)
				continue
			}
			go func() {
				defer func() { _ = c.Close() }()
				be := pgproto3.NewBackend(c, c)
				if _, err := be.ReceiveStartupMessage(); err != nil {
					return
				}
				be.Send(&pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: msg, Detail: "set by Kq7mark"})
				_ = be.Flush()
			}()
		}
	}()
	return ln.Addr().String()
}

// A pool's later connect after its connection's lifetime ended - the pool's own health check closes it, the next
// Acquire connects again and the server refuses the tail it took at the first connect - gives the caller an error
// whose server error is pgvigil's words: its message DSNSettingWords, its SQLSTATE kept, its detail empty, and no
// piece of the string anywhere in its text.
func TestPoolLaterConnectAfterLifetime(t *testing.T) {
	addr := acceptThenRefuse(t, "22023", `invalid value for parameter "auto_explain.log_format": "Kq7mark"`)
	host, port, _ := net.SplitHostPort(addr)
	cfg, err := ParsePool("host="+host+" port="+port+" user=u dbname=d sslmode=disable password=Ab3 auto_explain.log_format=Kq7mark", "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	cfg.MaxConnLifetime = 300 * time.Millisecond
	cfg.MaxConnLifetimeJitter = 0
	cfg.HealthCheckPeriod = 100 * time.Millisecond
	ctx := context.Background()
	pool, err := NewPool(ctx, cfg)
	if err != nil {
		t.Fatalf("the pool's first connect: %v", err)
	}
	defer pool.Close()
	deadline := time.Now().Add(10 * time.Second)
	for pool.Stat().TotalConns() > 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if n := pool.Stat().TotalConns(); n > 0 {
		t.Fatalf("the pool still holds %d connection(s) 10 s after their lifetime", n)
	}
	c, err := pool.Acquire(ctx)
	if c != nil {
		c.Release()
	}
	if err == nil {
		t.Fatal("no error on the connect after the lifetime")
	}
	got := err.Error()
	for _, part := range []string{"Kq7mark", "kq7mark", "auto_explain", "Ab3"} {
		if strings.Contains(got, part) {
			t.Errorf("the caller's error holds %q: %q", part, got)
		}
	}
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		t.Fatalf("no server error under the caller's error: %q", got)
	}
	if pe.Message != config.DSNSettingWords() || pe.Code != "22023" || pe.Detail != "" {
		t.Errorf("the caller's server error: message %q, code %q, detail %q - want the words, 22023 and no detail", pe.Message, pe.Code, pe.Detail)
	}
}

// A server's error after the connect (a query's own SET) keeps its words whole, though its text holds a piece of the
// string (Qx5mark, a setting the string named): only a server's error before its first ReadyForQuery is judged.
func TestHookLeavesAQueryErrorAlone(t *testing.T) {
	addr, _ := acceptingServer(t)
	host, port, _ := net.SplitHostPort(addr)
	cfg, err := Parse("host="+host+" port="+port+" user=u dbname=d sslmode=disable password=Wx1 Qx5mark=1", "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ctx := context.Background()
	conn, err := Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.PgConn().Exec(ctx, "SET Qx5mark = 2").ReadAll()
	if err == nil {
		t.Fatal("the query's SET: no error")
	}
	if got, want := err.Error(), `ERROR: unrecognized configuration parameter "Qx5mark" (SQLSTATE 42704)`; got != want {
		t.Errorf("a query's refusal after the connect: %q, want the server's words %q", got, want)
	}
}
