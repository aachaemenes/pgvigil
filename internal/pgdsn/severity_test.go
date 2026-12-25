package pgdsn

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// refusingWith answers every startup with the given server error, whole, and closes that connection.
func refusingWith(t *testing.T, e pgproto3.ErrorResponse) string {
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
				msg := e
				be.Send(&msg)
				_ = be.Flush()
			}()
		}
	}()
	return ln.Addr().String()
}

// acceptThenRefuseWith lets the first startup in and serves it (as acceptingServer), and answers every later startup
// with the given server error, whole.
func acceptThenRefuseWith(t *testing.T, e pgproto3.ErrorResponse) string {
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
				msg := e
				be.Send(&msg)
				_ = be.Flush()
			}()
		}
	}()
	return ln.Addr().String()
}

// sevMark is the string's password, which a server (or anything in its place) writes into an error's severity.
const sevMark = "Sv4mark"

// noPieceInSeverity checks the caller's error: its text, and its server error's Severity and SeverityUnlocalized,
// hold no part of the mark in any case; the server error's message is pgvigil's words and its code is code.
func noPieceInSeverity(t *testing.T, name string, err error, code string) *pgconn.PgError {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error", name)
		return nil
	}
	low := strings.ToLower(sevMark)
	if got := err.Error(); strings.Contains(strings.ToLower(got), low) {
		t.Errorf("%s: the caller's error holds the password: %q", name, got)
	}
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		t.Errorf("%s: no server error under the caller's error: %q", name, err.Error())
		return nil
	}
	for _, f := range []struct{ field, v string }{{"Severity", pe.Severity}, {"SeverityUnlocalized", pe.SeverityUnlocalized}} {
		if strings.Contains(strings.ToLower(f.v), low) {
			t.Errorf("%s: the server error's %s holds the password: %q", name, f.field, f.v)
		}
	}
	if pe.Message != config.DSNSettingWords() || pe.Code != code {
		t.Errorf("%s: the server error's message %q, code %q - want the words and %s", name, pe.Message, pe.Code, code)
	}
	return pe
}

// A server's error at the connect whose severity holds a piece of the string is no kept answer, under a kept code as
// under any other: its words are cleared, and a cleared error carries a severity only from the server's own list
// (DEBUG, LOG, INFO, NOTICE, WARNING, ERROR, FATAL, PANIC: elog.c's error_severity, PostgreSQL 13 and 18) - its
// non-localized one when the localized one is not on the list - and notASeverity otherwise.
func TestSeverityHoldsNoPieceAtTheConnect(t *testing.T) {
	refused := `password authentication failed for user "u"`
	for _, c := range []struct {
		name               string
		e                  pgproto3.ErrorResponse
		code, sev, sevUnlo string
	}{
		{"a kept code, the piece in the severity", pgproto3.ErrorResponse{Severity: "FATAL " + sevMark, SeverityUnlocalized: "FATAL", Code: "28P01", Message: refused}, "28P01", "FATAL", "FATAL"},
		{"a kept code, the piece in the non-localized severity", pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL " + sevMark, Code: "28P01", Message: refused}, "28P01", "FATAL", notASeverity},
		{"a code that is not kept, the piece in both", pgproto3.ErrorResponse{Severity: "FATAL " + sevMark, SeverityUnlocalized: sevMark, Code: "22023", Message: `invalid value for parameter "x"`}, "22023", notASeverity, notASeverity},
		{"a code that is not kept, a localized severity", pgproto3.ErrorResponse{Severity: "致命的エラー", SeverityUnlocalized: "FATAL", Code: "22023", Message: `invalid value for parameter "x"`}, "22023", "FATAL", "FATAL"},
		{"a code that is not kept, the server's own words", pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "22023", Message: `invalid value for parameter "x"`}, "22023", "FATAL", "FATAL"},
	} {
		addr := refusingWith(t, c.e)
		host, port, _ := net.SplitHostPort(addr)
		cfg, err := Parse("host="+host+" port="+port+" user=u dbname=d sslmode=disable password="+sevMark, "the row's dsn")
		if err != nil {
			t.Fatalf("%s: parse: %v", c.name, err)
		}
		_, err = Connect(context.Background(), cfg)
		pe := noPieceInSeverity(t, c.name, err, c.code)
		if pe != nil && (pe.Severity != c.sev || pe.SeverityUnlocalized != c.sevUnlo) {
			t.Errorf("%s: the cleared severity %q, non-localized %q - want %q and %q", c.name, pe.Severity, pe.SeverityUnlocalized, c.sev, c.sevUnlo)
		}
	}
}

// A pool's later connect after its connection's lifetime ended, refused with a severity that holds a piece of the
// string: the caller's error - the driver's text, which prints the severity - holds no part of it.
func TestSeverityHoldsNoPieceAtAPoolsLaterConnect(t *testing.T) {
	addr := acceptThenRefuseWith(t, pgproto3.ErrorResponse{Severity: "FATAL " + sevMark, SeverityUnlocalized: "FATAL " + sevMark, Code: "22023", Message: `invalid value for parameter "x"`})
	host, port, _ := net.SplitHostPort(addr)
	cfg, err := ParsePool("host="+host+" port="+port+" user=u dbname=d sslmode=disable password="+sevMark, "the row's dsn")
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
	if pe := noPieceInSeverity(t, "a pool's later connect", err, "22023"); pe != nil && pe.Severity != notASeverity {
		t.Errorf("a pool's later connect: the cleared severity %q, want %q", pe.Severity, notASeverity)
	}
}
