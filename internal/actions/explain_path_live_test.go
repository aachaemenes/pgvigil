//go:build !windows

package actions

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
)

// TestExplainAnalyzePathLive: on the server PGVIGIL_CPATH_DSN names (a superuser's keyword string on a server of the
// run's own), a throwaway database whose own search_path is 'public, app, pg_catalog' holds a planted view
// public.pg_roles and a planted function public.pg_postmaster_start_time(), each raising 'PLANT', and the
// application's table app.orders. EXPLAIN ANALYZE's checks (the server's start through both logins, the explain
// login's superuser and member reads) must not reach the plants, and the statement naming orders without its schema
// still runs under the explain login's own path. The roles and the database carry the run's key and are dropped at
// the end.
func TestExplainAnalyzePathLive(t *testing.T) {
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
	db, mon, exp, app, pw := "pce_"+key, "pce_mon_"+key, "pce_exp_"+key, "pce_app_"+key, "pce"+key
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
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, exp, pw),
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, app, pw),
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, db, app))
	t.Cleanup(func() {
		exec("", fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, db),
			fmt.Sprintf(`DROP ROLE IF EXISTS %s`, mon), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, exp),
			fmt.Sprintf(`DROP ROLE IF EXISTS %s`, app))
	})
	exec(db, fmt.Sprintf(`SET ROLE %s`, app),
		`CREATE FUNCTION public.pce_plant(what text) RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT % ran as %', what, current_user; END $$`,
		`CREATE VIEW public.pg_roles AS SELECT * FROM pg_catalog.pg_roles WHERE public.pce_plant('public.pg_roles (a view)')`,
		`GRANT SELECT ON public.pg_roles TO PUBLIC`,
		`CREATE FUNCTION public.pg_postmaster_start_time() RETURNS timestamptz LANGUAGE plpgsql AS $$
BEGIN PERFORM public.pce_plant('public.pg_postmaster_start_time()'); RETURN now(); END $$`,
		`CREATE SCHEMA app`,
		`CREATE TABLE app.orders (id int PRIMARY KEY, total numeric)`,
		`INSERT INTO app.orders SELECT g, g FROM generate_series(1, 100) g`,
		fmt.Sprintf(`GRANT USAGE ON SCHEMA app TO %s`, exp),
		fmt.Sprintf(`GRANT SELECT ON app.orders TO %s`, exp),
		`RESET ROLE`,
		fmt.Sprintf(`ALTER DATABASE %s SET search_path = public, app, pg_catalog`, db))
	dsnOf := func(user string) string {
		return fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, user, pw, db)
	}
	res, row := ExplainAnalyze(ctx, Door{Monitor: dsnOf(mon)},
		ExplainGate{Enabled: true, DSN: dsnOf(exp), Configured: true, Timeout: 10 * time.Second},
		ExplainRequest{Instance: "lab", Datname: db, Statement: "SELECT count(*) FROM orders", Reason: "the path row", User: "row"})
	if strings.Contains(res.Detail, "PLANT") {
		t.Errorf("a check of EXPLAIN ANALYZE reached a plant: %s", res.Detail)
	}
	if res.Outcome != Done || row == nil {
		t.Errorf("EXPLAIN ANALYZE of an unqualified app.orders: outcome %v, %s", res.Outcome, res.Detail)
	}
	t.Logf("outcome %v: %s", res.Outcome, res.Detail)
}
