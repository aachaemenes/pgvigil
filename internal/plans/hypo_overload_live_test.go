//go:build !windows

package plans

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

// TestHypoOverloadLive: Hypo calls hypopg's functions by name in hypopg's own schema, so a role that may CREATE there
// can stand a function of the same name beside them - an overload with one more defaulted parameter. On the server
// PGVIGIL_HYPO_DSN names (a superuser's keyword string on a server that can make hypopg), a throwaway database holds
// hypopg - in public before PostgreSQL 15 (where every role may CREATE in public by default), else in a schema of the
// row's own with CREATE granted to the planting role - and a table orders. Hypo as a pg_monitor login first checks the
// index (hypopg answers: the server and the fixture work). Then a role that is no superuser plants
// hypopg_create_index(text, int DEFAULT 0) and hypopg_reset(int DEFAULT 0) there, each raising 'PLANT' when run (a
// write is refused in Hypo's read-only transaction, so the plant's mark is its raise). Hypo must then refuse in its own
// words naming both functions and the schema, with no error, no plant run and no 'not unique' from the server.
func TestHypoOverloadLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_HYPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_HYPO_DSN not set: nothing of this test ran")
	}
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("PGVIGIL_HYPO_DSN: %v", err)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	db, mon, pl, pw := "pho_"+key, "pho_mon_"+key, "pho_pl_"+key, "pho"+key
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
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
	// the teardown is registered before the first CREATE (each drop allows for what was never made), on a context of
	// its own
	t.Cleanup(func() {
		tctx, tcancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer tcancel()
		conn, err := pgx.ConnectConfig(tctx, admin.Copy())
		if err != nil {
			t.Errorf("the teardown's admin connect: %v: the row's database and roles may be left", err)
			return
		}
		defer func() { _ = conn.Close(tctx) }()
		for _, s := range []string{fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, db),
			fmt.Sprintf(`DROP ROLE IF EXISTS %s`, mon), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, pl)} {
			if _, err := conn.Exec(tctx, s); err != nil {
				t.Errorf("the teardown: %s: %v", s, err)
			}
		}
	})
	var ver int
	{
		conn, err := pgx.ConnectConfig(ctx, admin.Copy())
		if err != nil {
			t.Fatalf("the lab's admin connect: %v", err)
		}
		err = conn.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&ver)
		_ = conn.Close(ctx)
		if err != nil {
			t.Fatalf("the server's version: %v", err)
		}
	}
	exec("", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor`, mon, pw),
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, pl, pw),
		`CREATE DATABASE `+db)
	schema := "public"
	if ver >= 150000 {
		schema = "pho_hyp"
		exec(db, `CREATE SCHEMA pho_hyp`, fmt.Sprintf(`GRANT USAGE, CREATE ON SCHEMA pho_hyp TO %s`, pl),
			fmt.Sprintf(`GRANT USAGE ON SCHEMA pho_hyp TO %s`, mon))
	}
	exec(db, `CREATE EXTENSION hypopg SCHEMA `+schema, `CREATE TABLE public.orders (id int PRIMARY KEY, total numeric)`,
		fmt.Sprintf(`GRANT SELECT ON public.orders TO %s`, mon))
	t.Logf("postgres %d: hypopg in %s", ver, schema)
	monDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, mon, pw, db)
	const stmt = "SELECT * FROM orders WHERE total > 1"
	const ddl = "CREATE INDEX CONCURRENTLY ON orders (total)"
	// hypopg answers before any plant: the server and the fixture work
	hr, err := Hypo(ctx, monDSN, nil, db, stmt, ddl, nil)
	if err != nil || !hr.Checked {
		t.Fatalf("Hypo before the plant: checked %v, note %q, error %v; want the index checked (the fixture's control)", hr.Checked, hr.Note, err)
	}
	t.Logf("Hypo before the plant: %s", hr.Note)
	// a role that is no superuser stands an overload of each name beside hypopg's own
	plant := func(sig string) string {
		return fmt.Sprintf(`CREATE FUNCTION %s.%s RETURNS text LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT %s.%s ran as %%', session_user; END $$`, schema, sig, schema, sig)
	}
	exec(db, fmt.Sprintf(`SET ROLE %s`, pl), plant("hypopg_create_index(text, int DEFAULT 0)"), plant("hypopg_reset(int DEFAULT 0)"), `RESET ROLE`)
	hr, err = Hypo(ctx, monDSN, nil, db, stmt, ddl, nil)
	t.Logf("Hypo after the plant: checked %v, note %q, error %v", hr.Checked, hr.Note, err)
	// every function planted is named, so a DBA drops each one
	want := fmt.Sprintf("%s: functions hypopg_create_index, hypopg_reset that are not hypopg's stand in its schema %s; pgvigil calls none of them", NotChecked, schema)
	switch {
	case err != nil:
		t.Errorf("Hypo after the plant: error %v; want no error and %q (no call made that could resolve to the plant)", err, want)
	case hr.Checked || hr.Note != want:
		t.Errorf("Hypo after the plant: checked %v, note %q; want not checked and %q", hr.Checked, hr.Note, want)
	}
	if err != nil && (strings.Contains(err.Error(), "PLANT") || strings.Contains(err.Error(), "not unique")) {
		t.Logf("the server's answer today: %v", err)
	}
}
