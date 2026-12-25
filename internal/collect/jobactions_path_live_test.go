//go:build !windows

package collect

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

	"github.com/aachaemenes/pgvigil/internal/actions"
)

// TestJobActionsPathLive: the job actions' two connections (jobConn: the monitoring login's check and the actions
// login's) read pg_catalog's objects by bare names - pg_is_in_recovery, pg_postmaster_start_time, pg_roles,
// pg_has_role, pg_extension - so each must run under pgdsn.InstancePath whatever path the database sets. On the server
// PGVIGIL_CPATH_DSN names (a superuser's keyword string), a throwaway database whose own search_path is
// 'app, pg_catalog' holds, in the schema app of a role that is no superuser, a plant of each of those names that raises
// 'PLANT' for the row's two logins. A pg_cron disable through ExecuteJobAction then passes both connections' checks
// and stops at the first pg_cron read with pgvigil's own words - pg_cron is not in the database - and no plant is
// reached. The roles and the database carry the run's key and are dropped at the end, the plants with the database.
func TestJobActionsPathLive(t *testing.T) {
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
	db, mon, act, app, pw := "pja_"+key, "pja_mon_"+key, "pja_act_"+key, "pja_app_"+key, "pja"+key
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
			fmt.Sprintf(`DROP ROLE IF EXISTS %s`, mon), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, act), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, app)} {
			if _, err := conn.Exec(tctx, s); err != nil {
				t.Errorf("the teardown: %s: %v", s, err)
			}
		}
	})
	exec("", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor`, mon, pw),
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, act, pw),
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, app, pw),
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, db, app))
	raise := func(name string) string {
		return fmt.Sprintf(`IF session_user IN ('%s', '%s') THEN RAISE EXCEPTION 'PLANT app.%s ran as %%', session_user; END IF;`, mon, act, name)
	}
	exec(db, fmt.Sprintf(`SET ROLE %s`, app),
		`CREATE SCHEMA app`,
		`CREATE FUNCTION app.pg_is_in_recovery() RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN `+raise("pg_is_in_recovery")+` RETURN pg_catalog.pg_is_in_recovery(); END $$`,
		`CREATE FUNCTION app.pg_postmaster_start_time() RETURNS timestamptz LANGUAGE plpgsql AS $$
BEGIN `+raise("pg_postmaster_start_time")+` RETURN pg_catalog.pg_postmaster_start_time(); END $$`,
		`CREATE FUNCTION app.pg_has_role(name, name, text) RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN `+raise("pg_has_role")+` RETURN false; END $$`,
		`CREATE FUNCTION app.pja_plant() RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT app.pg_roles or app.pg_extension (a view) ran as %', session_user; END $$`,
		`CREATE VIEW app.pg_roles AS SELECT r.rolname, (CASE WHEN app.pja_plant() THEN r.rolsuper END) AS rolsuper, r.oid FROM pg_catalog.pg_roles r`,
		`CREATE VIEW app.pg_extension AS SELECT e.oid, (CASE WHEN app.pja_plant() THEN e.extname END)::name AS extname,
       e.extversion, e.extnamespace FROM pg_catalog.pg_extension e`,
		`GRANT USAGE ON SCHEMA app TO PUBLIC`,
		`GRANT SELECT ON app.pg_roles, app.pg_extension TO PUBLIC`,
		`RESET ROLE`,
		fmt.Sprintf(`ALTER DATABASE %s SET search_path = app, pg_catalog`, db))
	login := func(user string) string {
		return fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, user, pw, db)
	}
	res := ExecuteJobAction(ctx, actions.Door{Monitor: login(mon), Actions: login(act)}, JobActionRequest{
		Instance: "pja", Kind: JobDisable, Scheduler: "pg_cron", JobID: 1, JobName: "pja", Reason: "the path row", User: "row"})
	t.Logf("ExecuteJobAction: outcome %s, detail %q", res.Outcome, res.Detail)
	const want = "pg_cron is not installed in the database the instance's dsn connects to"
	if strings.Contains(res.Detail, "PLANT") || res.Outcome != actions.Refused || res.Detail != want {
		t.Errorf("ExecuteJobAction: outcome %s, detail %q; want refused %q (both connections' checks passed, no plant reached)", res.Outcome, res.Detail, want)
	}
}
