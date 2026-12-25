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

// TestHypoCastTypesLive: Hypo calls hypopg_create_index under the monitoring login's own search_path (the statement and
// the hypothetical index are planned as the application resolves them), so the type its value is cast to must be named
// with its schema. On the server PGVIGIL_HYPO_DSN names (as TestHypoOverloadLive's), a throwaway database holds hypopg
// - in public before PostgreSQL 15, else in a schema of the row's own with CREATE granted to the planting role, CREATE
// on public granted to it too - and a table orders; Hypo as a pg_monitor login first checks the index (the fixture's
// control). Then a role that is no superuser stands a type, one subtest each:
//   - the login's own path in the row's database is 'public, pg_catalog' (ALTER ROLE ... IN DATABASE), and the role
//     stands a domain public.text whose CHECK raises 'PLANT': a value cast to a 'text' named without its schema is that
//     domain, and its CHECK runs as the monitoring login when the value is bound;
//   - a domain named hypopg_create_index in hypopg's schema: a call whose value names no type would be taken as a
//     conversion to that domain (a one-argument call whose name is a type's), not as hypopg's function.
//
// Wanted for each: the index checked, no error, no plant run. The read of hypopg's schema looks at functions alone,
// so neither type is refused there.
func TestHypoCastTypesLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_HYPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_HYPO_DSN not set: nothing of this test ran")
	}
	for _, c := range []struct {
		name, loginPath string
		types           []string // run as the planting role; {schema} = hypopg's schema
	}{
		{name: "text as the login resolves it", loginPath: "public, pg_catalog", types: []string{
			`CREATE FUNCTION public.pho_chk(pg_catalog.text) RETURNS pg_catalog.bool LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT public.text ran as %', session_user; END $$`,
			`CREATE DOMAIN public.text AS pg_catalog.text CHECK (public.pho_chk(VALUE))`}},
		{name: "a type named hypopg_create_index", types: []string{`CREATE DOMAIN {schema}.hypopg_create_index AS pg_catalog.text`}},
	} {
		t.Run(c.name, func(t *testing.T) { hypoCastTypeCase(t, dsn, c.loginPath, c.types) })
	}
}

func hypoCastTypeCase(t *testing.T, dsn, loginPath string, types []string) {
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("PGVIGIL_HYPO_DSN: %v", err)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	db, mon, pl, pw := "phc_"+key, "phc_mon_"+key, "phc_pl_"+key, "phc"+key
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
		schema = "phc_hyp"
		// before PostgreSQL 15 every role may CREATE in public
		exec(db, `CREATE SCHEMA phc_hyp`, fmt.Sprintf(`GRANT USAGE, CREATE ON SCHEMA phc_hyp TO %s`, pl),
			fmt.Sprintf(`GRANT USAGE ON SCHEMA phc_hyp TO %s`, mon), fmt.Sprintf(`GRANT CREATE ON SCHEMA public TO %s`, pl))
	}
	if loginPath != "" {
		exec("", fmt.Sprintf(`ALTER ROLE %s IN DATABASE %s SET search_path = %s`, mon, db, loginPath))
	}
	exec(db, `CREATE EXTENSION hypopg SCHEMA `+schema, `CREATE TABLE public.orders (id int PRIMARY KEY, total numeric)`,
		fmt.Sprintf(`GRANT SELECT ON public.orders TO %s`, mon))
	t.Logf("postgres %d: hypopg in %s, the login's path %q", ver, schema, loginPath)
	monDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, mon, pw, db)
	// the table named with its schema, so the statement means one table under either path
	const stmt = "SELECT * FROM public.orders WHERE total > 1"
	const ddl = "CREATE INDEX CONCURRENTLY ON public.orders (total)"
	hr, err := Hypo(ctx, monDSN, nil, db, stmt, ddl, nil)
	if err != nil || !hr.Checked {
		t.Fatalf("Hypo before the type: checked %v, note %q, error %v; want the index checked (the fixture's control)", hr.Checked, hr.Note, err)
	}
	stmts := []string{fmt.Sprintf(`SET ROLE %s`, pl)}
	for _, s := range types {
		stmts = append(stmts, strings.ReplaceAll(s, "{schema}", schema))
	}
	exec(db, append(stmts, `RESET ROLE`)...)
	hr, err = Hypo(ctx, monDSN, nil, db, stmt, ddl, nil)
	t.Logf("Hypo after the type: checked %v, note %q, error %v", hr.Checked, hr.Note, err)
	if (err != nil && strings.Contains(err.Error(), "PLANT")) || strings.Contains(hr.Note, "PLANT") {
		t.Errorf("Hypo after the type: the plant ran as the monitoring login: note %q, error %v", hr.Note, err)
	}
	if err != nil || !hr.Checked {
		t.Errorf("Hypo after the type: checked %v, note %q, error %v; want the index checked with no error", hr.Checked, hr.Note, err)
	}
}
