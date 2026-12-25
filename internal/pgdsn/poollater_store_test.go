package pgdsn

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// A pool's later connect on a real server (PGVIGIL_DSNWORDS_SERVER_DSN, a superuser login), after a change of the
// login's rights between the pool's first connect and its next: a keyword string whose password is written with an
// unquoted space ('password=<pw> lc_messages=C') sends the tail as a setting; the first connect, as a superuser, takes
// it; the login is then made no superuser, the pool's connection reaches its lifetime and the next Acquire connects
// again - the server refuses the setting by name (42501, 'permission denied to set parameter "lc_messages"'), and the
// caller's error holds the words and that SQLSTATE and not the setting's name, a part of the password as written.
func TestPoolLaterConnectOnAServer(t *testing.T) {
	server := os.Getenv("PGVIGIL_DSNWORDS_SERVER_DSN")
	if server == "" {
		dsnWordsSkip(t, "PGVIGIL_DSNWORDS_SERVER_DSN not set")
	}
	ctx := context.Background()
	sc, err := Parse(server, "the server dsn")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.ConnectConfig(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	role, pw := "pgdsnlc_"+key, "Lc5"+key
	t.Cleanup(func() {
		// a guard, not shown red: no run has made the drop fail
		if _, err := admin.Exec(context.Background(), `DROP ROLE IF EXISTS `+pgx.Identifier{role}.Sanitize()); err != nil {
			t.Errorf("drop the role: %v", err)
		}
	})
	if _, err := admin.Exec(ctx, `CREATE ROLE `+pgx.Identifier{role}.Sanitize()+` LOGIN SUPERUSER PASSWORD '`+pw+`'`); err != nil {
		t.Fatalf("create the role: %v", strings.SplitN(err.Error(), "PASSWORD", 2)[0])
	}
	cfg, err := ParsePool(fmt.Sprintf("host=%s port=%d user=%s dbname=postgres sslmode=disable password=%s lc_messages=C", sc.Host, sc.Port, role, pw), "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	cfg.MaxConnLifetime = 2 * time.Second
	cfg.MaxConnLifetimeJitter = 0
	cfg.HealthCheckPeriod = 200 * time.Millisecond
	pool, err := NewPool(ctx, cfg)
	if err != nil {
		t.Fatalf("the pool's first connect, as a superuser: %v", err)
	}
	defer pool.Close()
	var lc string
	if err := pool.QueryRow(ctx, `SELECT current_setting('lc_messages')`).Scan(&lc); err != nil || lc != "C" {
		t.Fatalf("the first connection's lc_messages %q (%v), want C: the tail was not sent as a setting", lc, err)
	}
	if _, err := admin.Exec(ctx, `ALTER ROLE `+pgx.Identifier{role}.Sanitize()+` NOSUPERUSER`); err != nil {
		t.Fatalf("make the login no superuser: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for pool.Stat().TotalConns() > 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if n := pool.Stat().TotalConns(); n > 0 {
		t.Fatalf("the pool still holds %d connection(s) 15 s after its first connect", n)
	}
	c, err := pool.Acquire(ctx)
	if c != nil {
		c.Release()
	}
	if err == nil {
		t.Fatal("the later connect as no superuser: no error - the server took lc_messages from a login that may not set it")
	}
	got := err.Error()
	t.Logf("the caller's error at the later connect: %q", got)
	for _, part := range []string{"lc_messages", pw} {
		if strings.Contains(strings.ToLower(got), strings.ToLower(part)) {
			t.Errorf("the caller's error holds %q: %q", part, got)
		}
	}
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		t.Fatalf("no server error under the caller's error: %q", got)
	}
	if pe.Message != config.DSNSettingWords() || pe.Code != "42501" || pe.Detail != "" {
		t.Errorf("the caller's server error: message %q, code %q, detail %q - want the words, 42501 and no detail", pe.Message, pe.Code, pe.Detail)
	}
}
