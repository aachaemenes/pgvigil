//go:build !windows

package advisor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/pgdsn"
)

// TestAdvisorPathLive: on the server PGVIGIL_CPATH_DSN names (a superuser's keyword string on a server of the run's
// own), a throwaway database whose own search_path is 'public, app, pg_catalog' holds a planted view
// public.pg_extension whose rows raise 'PLANT', and the application's table app.orders. The advisor's own reads must
// not reach the plant (Run answers, with no error), and an application's statement naming orders without its schema
// is still planned under the login's own path (costUnder). The roles and the database carry the run's key and are
// dropped at the end.
func TestAdvisorPathLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_CPATH_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_CPATH_DSN not set: nothing of this test ran")
	}
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("PGVIGIL_CPATH_DSN: %v", err)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	db, mon, app, pw := "pca_"+key, "pca_mon_"+key, "pca_app_"+key, "pca"+key
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	// Registered before the teardown below, so it runs after it (cleanups run last-added first): a deferred cancel
	// would run when this function returns, before the teardown, which would then connect on a canceled context.
	t.Cleanup(cancel)
	exec := func(on string, stmts ...string) {
		t.Helper()
		cfg := admin.Copy()
		if on != "" {
			cfg.Database = on
		}
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatalf("the lab's admin connect: %v", err)
		}
		defer func() { _ = conn.Close(ctx) }()
		for _, s := range stmts {
			if _, err := conn.Exec(ctx, s); err != nil {
				t.Fatalf("the lab: %s: %v", s, err)
			}
		}
	}
	exec("", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor`, mon, pw),
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, app, pw),
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, db, app))
	t.Cleanup(func() {
		exec("", fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, db),
			fmt.Sprintf(`DROP ROLE IF EXISTS %s`, mon), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, app))
	})
	// The advisor's extension read filters pg_extension by name first, so the plant's function runs only on a row
	// whose name passes: one of the three extensions it looks for is made here, so a read that reaches the view runs it.
	exec(db, `CREATE EXTENSION IF NOT EXISTS pg_stat_statements`)
	exec(db, fmt.Sprintf(`SET ROLE %s`, app),
		`CREATE FUNCTION public.pca_plant() RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT public.pg_extension (a view) ran as %', current_user; END $$`,
		`CREATE VIEW public.pg_extension AS SELECT * FROM pg_catalog.pg_extension WHERE public.pca_plant()`,
		`GRANT SELECT ON public.pg_extension TO PUBLIC`,
		`CREATE SCHEMA app`,
		`CREATE TABLE app.orders (id int PRIMARY KEY, total numeric)`,
		fmt.Sprintf(`GRANT USAGE ON SCHEMA app TO %s`, mon),
		fmt.Sprintf(`GRANT SELECT ON app.orders TO %s`, mon),
		`RESET ROLE`,
		fmt.Sprintf(`ALTER DATABASE %s SET search_path = public, app, pg_catalog`, db))
	monDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, mon, pw, db)

	t.Run("its own reads do not reach the plant", func(t *testing.T) {
		rep, err := Run(ctx, monDSN, nil, "", Options{})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if strings.Contains(rep.Skipped, "PLANT") {
			t.Errorf("Run's answer holds the plant: %q", rep.Skipped)
		}
		t.Logf("Run answered; skipped: %q", rep.Skipped)
	})

	t.Run("the application's statement is planned under the login's path", func(t *testing.T) {
		cfg, err := pgdsn.Parse(monDSN, "the row's dsn")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		conn, err := pgdsn.Connect(ctx, cfg)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer func() { _ = conn.Close(ctx) }()
		// the run's form: one read-only transaction, pinned for itself alone
		tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		login, err := pgdsn.PinLocal(ctx, tx)
		if err != nil {
			t.Fatalf("pin: %v", err)
		}
		c, _, err := costUnder(ctx, tx, login, "SELECT count(*) FROM orders", 180000)
		if err != nil {
			t.Errorf("EXPLAIN of an unqualified app.orders under the login's path %q: %v", login, err)
		}
		var after string
		if err := tx.QueryRow(ctx, `SELECT pg_catalog.current_setting('search_path')`).Scan(&after); err != nil {
			t.Fatalf("the path after: %v", err)
		}
		if after != pgdsn.InstancePath {
			t.Errorf("after costUnder the transaction's path reads %q, want it pinned %q", after, pgdsn.InstancePath)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatalf("rollback: %v", err)
		}
		// nothing of the run outlives its transaction: the session's own path is the login's again
		var session string
		if err := conn.QueryRow(ctx, `SELECT pg_catalog.current_setting('search_path')`).Scan(&session); err != nil {
			t.Fatalf("the session's path: %v", err)
		}
		if session != login {
			t.Errorf("after the transaction the session's path reads %q, want the login's own %q", session, login)
		}
		t.Logf("login path %q, cost %.2f, inside after costUnder %q, the session after the transaction %q", login, c, after, session)
	})
}

// TestAdvisorThroughPoolerLive: Run through the transaction pooler PGVIGIL_CPATH_POOLER_DSN names (the path proof's
// PgBouncer, transaction pooling, one server connection), then a plain session of the same login through the same pool
// reads its own search_path: it must be the one it read before Run - no setting of the advisor outlives the run.
func TestAdvisorThroughPoolerLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_CPATH_POOLER_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_CPATH_POOLER_DSN not set: nothing of this test ran")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	plainPath := func(step string) string {
		t.Helper()
		cfg, err := pgdsn.Parse(dsn, "the row's dsn")
		if err != nil {
			t.Fatalf("%s: parse: %v", step, err)
		}
		conn, err := pgdsn.Connect(ctx, cfg)
		if err != nil {
			t.Fatalf("%s: connect: %v", step, err)
		}
		defer func() { _ = conn.Close(ctx) }()
		var p string
		if err := conn.QueryRow(ctx, `SELECT pg_catalog.current_setting('search_path')`).Scan(&p); err != nil {
			t.Fatalf("%s: read the path: %v", step, err)
		}
		return p
	}
	before := plainPath("before Run")
	rep, err := Run(ctx, dsn, nil, "", Options{})
	if err != nil {
		t.Fatalf("Run through the pooler: %v", err)
	}
	after := plainPath("after Run")
	if after != before {
		t.Errorf("after Run a second client of the pool reads search_path %q, before it %q: the advisor's setting outlived its run", after, before)
	}
	t.Logf("Run answered; skipped: %q; a second client's path before %q, after %q", rep.Skipped, before, after)
}
