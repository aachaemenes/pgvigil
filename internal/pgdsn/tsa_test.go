package pgdsn

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

// validatingServer lets every startup in and answers the driver's target_session_attrs query ('show
// transaction_read_only'): with 'off' on the first connection, with the given error on every later one - a server
// whose answer to that query changed after a pool's first connect. Any other query gets an empty response.
func validatingServer(t *testing.T, later pgproto3.ErrorResponse) string {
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
			go func(first bool) {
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
						switch {
						case m.String == "show transaction_read_only" && first:
							be.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: []byte("transaction_read_only"), DataTypeOID: 25, DataTypeSize: -1, TypeModifier: -1}}})
							be.Send(&pgproto3.DataRow{Values: [][]byte{[]byte("off")}})
							be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SHOW")})
						case m.String == "show transaction_read_only":
							e := later
							be.Send(&e)
						default:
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
			}(n == 0)
		}
	}()
	return ln.Addr().String()
}

// The limit this row shows, by design: the driver's own target_session_attrs query runs after the connection's first
// ReadyForQuery, so its error is a query's and keeps its words - at a pool's later connect it reaches the caller as the
// server wrote it, a piece of the string included (here the password, which no real server's answer to 'show
// transaction_read_only' holds: a server, or anything in its place, that writes it can). At a first connect through
// Connect or NewPool the connect's failure still goes through connectErr, which clears it.
func TestTargetSessionAttrsQueryKeepsItsWords(t *testing.T) {
	const mark = "Ts6mark"
	addr := validatingServer(t, pgproto3.ErrorResponse{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "XX000", Message: `could not read "` + mark + `"`})
	host, port, _ := net.SplitHostPort(addr)
	cfg, err := ParsePool("host="+host+" port="+port+" user=u dbname=d sslmode=disable password="+mark+" target_session_attrs=read-write", "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	cfg.MaxConnLifetime = 300 * time.Millisecond
	cfg.MaxConnLifetimeJitter = 0
	cfg.HealthCheckPeriod = 100 * time.Millisecond
	ctx := context.Background()
	pool, err := NewPool(ctx, cfg)
	if err != nil {
		t.Fatalf("the pool's first connect (the query answered 'off'): %v", err)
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
		t.Fatal("no error on the later connect whose target_session_attrs query is refused")
	}
	if got := err.Error(); !strings.Contains(got, `could not read "`+mark+`" (SQLSTATE XX000)`) {
		t.Errorf("a pool's later connect, its target_session_attrs query refused: %q - want the query's words kept, the limit as the docs state it", got)
	}
	// at a first connect the same answer is cleared (connectErr)
	cfg2, err := Parse("host="+host+" port="+port+" user=u dbname=d sslmode=disable password="+mark+" target_session_attrs=read-write", "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	conn, err := Connect(ctx, cfg2)
	if conn != nil {
		_ = conn.Close(ctx)
	}
	if err == nil || strings.Contains(err.Error(), mark) {
		t.Errorf("a first connect, its target_session_attrs query refused: %v - want the words, no mark", err)
	}
}
