//go:build !windows

package actions

// The actions door's own connect (the Cancel and Terminate presses) with a keyword=value string whose password held
// an unquoted space ('password=Wx1 Tn7mark=1'): the driver sends the text after the space as another setting, and a
// server that lets the login in with no password check refuses it at the connect, repeating a part of the password -
// an unknown name (42704), a value the setting refuses (22023), a setting the login may not set (42501) or one set
// only at the server's start (55P02). The error the door writes to actions_log.detail and answers with holds
// pgvigil's words and not that part. A server that checks the password refuses the sign-in first: there the row is a
// guard (no part), which its log says. Needs PGVIGIL_DSNWORDS_SERVER_DSN (a superuser's keyword dsn).

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/jackc/pgx/v5"
)

// tailSkip skips the row, or fails it where the run says the connection-string rows must run (CI's test step sets
// PGVIGIL_DSNWORDS_REQUIRED beside the stores they need).
func tailSkip(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("PGVIGIL_DSNWORDS_REQUIRED") != "" {
		t.Fatal(why + ": PGVIGIL_DSNWORDS_REQUIRED is set, so this row must run here")
	}
	t.Skip(why)
}

func TestActionsConnectTailName(t *testing.T) {
	server := os.Getenv("PGVIGIL_DSNWORDS_SERVER_DSN")
	if server == "" {
		tailSkip(t, "PGVIGIL_DSNWORDS_SERVER_DSN not set")
	}
	sc, err := pgx.ParseConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	// a login of the row's own with no superuser, for the setting it may not set
	role := "dsntaila_" + key
	su, err := pgx.Connect(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// the DROP's error is a guard, not shown red: no run has made the drop fail
		if _, err := su.Exec(context.Background(), "DROP ROLE IF EXISTS "+pgx.Identifier{role}.Sanitize()); err != nil {
			t.Errorf("DROP ROLE %s: %v", role, err)
		}
		_ = su.Close(context.Background())
	})
	if _, err := su.Exec(ctx, "CREATE ROLE "+pgx.Identifier{role}.Sanitize()+" LOGIN"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ form, user, piece, part string }{
		{"an unknown name", sc.User, "Tn7mark" + key + "=1", "Tn7mark" + key},
		{"a value the setting refuses", sc.User, "client_min_messages=Tv8mark" + key, "Tv8mark" + key},
		{"a setting set only at the server's start", sc.User, "shared_buffers=Tv9mark" + key, "shared_buffers"},
		{"a setting the login may not set", role, "log_statement=Tv0mark" + key, "log_statement"},
	} {
		tail := fmt.Sprintf("host=%s port=%d user=%s dbname=%s password=Wx1 %s", sc.Host, sc.Port, c.user, sc.Database, c.piece)
		conn, err := connect(ctx, tail, nil, "pgvigil-actions-test")
		if conn != nil {
			_ = conn.Close(context.Background())
		}
		if err == nil {
			t.Errorf("%s: the actions door's connect gave no error", c.form)
			continue
		}
		got := err.Error()
		if strings.Contains(got, c.part) {
			t.Errorf("%s: the actions door's connect error holds the password's part %q: %q", c.form, c.part, got)
		}
		if strings.Contains(got, "28P01") {
			t.Logf("%s: the server checks the password, so it never read the setting (a guard here): %q", c.form, got)
			continue
		}
		if words := config.DSNSettingWords(); !strings.Contains(got, words) {
			t.Errorf("%s: the actions door's connect error %q does not hold the words %q", c.form, got, words)
		}
	}
}

// EXPLAIN ANALYZE's two connects - the monitoring login's (the server check) and the explain login's - with such a
// string each: the Result's detail, which the caller writes to actions_log.detail and answers with, holds pgvigil's
// words and not the password's part.
func TestExplainAnalyzeConnectTailName(t *testing.T) {
	server := os.Getenv("PGVIGIL_DSNWORDS_SERVER_DSN")
	if server == "" {
		tailSkip(t, "PGVIGIL_DSNWORDS_SERVER_DSN not set")
	}
	sc, err := pgx.ParseConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	tail := func(piece string) string {
		return fmt.Sprintf("host=%s port=%d user=%s dbname=%s password=Wx1 %s", sc.Host, sc.Port, sc.User, sc.Database, piece)
	}
	req := ExplainRequest{InstanceID: 1, Instance: "pa", Statement: "SELECT 1", Reason: "a row of the connection-string fix", User: "u"}
	for _, c := range []struct{ road, monitor, explain, part string }{
		{"the monitoring login's connect", tail("Te1mark" + key + "=1"), server, "Te1mark" + key},
		{"the explain login's connect", server, tail("client_min_messages=Te2mark" + key), "Te2mark" + key},
	} {
		res, _ := ExplainAnalyze(ctx, Door{Monitor: c.monitor}, ExplainGate{Enabled: true, DSN: c.explain, Configured: true, Timeout: 10 * time.Second}, req)
		got := res.Detail
		if got == "" {
			t.Errorf("%s: no detail (outcome %q)", c.road, res.Outcome)
			continue
		}
		if strings.Contains(got, c.part) {
			t.Errorf("%s: the stored detail holds the password's part %q: %q", c.road, c.part, got)
		}
		if strings.Contains(got, "28P01") {
			t.Logf("%s: the server checks the password, so it never read the setting (a guard here): %q", c.road, got)
			continue
		}
		if words := config.DSNSettingWords(); !strings.Contains(got, words) {
			t.Errorf("%s: the stored detail %q does not hold the words %q", c.road, got, words)
		}
	}
}
