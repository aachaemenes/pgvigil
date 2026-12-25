//go:build !windows

package web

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

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/aachaemenes/pgvigil/internal/plans"
)

// TestPlanDoorsPathLive: the two plan doors (plans.Explain, plans.Hypo) ask serve's own rights read (pgRefusal) and
// read hypopg's schema before anything is planned. Those are pgvigil's own reads: they must resolve pg_catalog's
// objects whatever path the database or the login sets, as the custom reports' run (runPGSized) does. On the server
// PGVIGIL_CPATH_DSN names (a superuser's keyword string on a server of the run's own), a throwaway database whose own
// search_path is 'app, pg_catalog' holds, in the schema app of a role that is no superuser: a view app.pg_roles whose
// rolsuper is always false, two functions app.pg_has_role with pg_catalog's own argument types that answer false (and
// raise 'PLANT' for the row's monitoring login), a view app.pg_extension whose every row raises 'PLANT', and the
// application's table app.orders. Then: (1) the superuser login is refused by both doors, as runPGSized refuses it;
// (2) a login IN ROLE pg_monitor reaches no plant through either door, and its statement naming orders without a
// schema is still planned under its own path - by Explain, and by Hypo where the server can make hypopg: it is made in
// a schema on no path of the row, and Hypo's hypothetical index on orders and its two plans are then taken under the
// login's path (a server with no hypopg logs 'NOT PROVEN: hypopg' and Hypo stops at its not-installed note). The same
// login also reaches no plant - app.current_setting(text) among them - through the web's other doors that read as it:
// a custom report's run (runPGSized under pgRefusal, its SQL under the login's path), the rights read, Test connection
// and the community tools' check. The roles
// and the database carry the run's key and are dropped at the end, the plants and hypopg with the database.
func TestPlanDoorsPathLive(t *testing.T) {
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
	db, mon, app, pw := "pdp_"+key, "pdp_mon_"+key, "pdp_app_"+key, "pdp"+key
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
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
	// the teardown is registered before the first CREATE (each drop allows for what was never made) and runs on a
	// context of its own: a row that used its 180 s still drops what it made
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
			fmt.Sprintf(`DROP ROLE IF EXISTS %s`, mon), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, app)} {
			if _, err := conn.Exec(tctx, s); err != nil {
				t.Errorf("the teardown: %s: %v", s, err)
			}
		}
	})
	{
		conn, err := pgx.ConnectConfig(ctx, admin.Copy())
		if err != nil {
			t.Fatalf("the lab's admin connect: %v", err)
		}
		var super bool
		err = conn.QueryRow(ctx, `SELECT rolsuper FROM pg_catalog.pg_roles WHERE rolname = current_user`).Scan(&super)
		_ = conn.Close(ctx)
		if err != nil || !super {
			t.Fatalf("PGVIGIL_CPATH_DSN must name a superuser (rolsuper %v, %v): the row's first leg is a superuser monitoring login", super, err)
		}
	}
	exec("", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor`, mon, pw),
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, app, pw),
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, db, app))
	// pgChecks' row wants the database without pg_stat_statements (a server's template may hold it)
	exec(db, `DROP EXTENSION IF EXISTS pg_stat_statements`)
	// the plant answers false to the superuser (so the rights read, reaching it, refuses nothing) and raises for the
	// monitoring login (so a read of it is seen)
	hasRole := `RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN
  IF session_user = '` + mon + `' THEN RAISE EXCEPTION 'PLANT app.pg_has_role ran as %', session_user; END IF;
  RETURN false;
END $$`
	exec(db, fmt.Sprintf(`SET ROLE %s`, app),
		`CREATE SCHEMA app`,
		`CREATE VIEW app.pg_roles AS SELECT r.rolname, false AS rolsuper, r.oid FROM pg_catalog.pg_roles r`,
		`CREATE FUNCTION app.pg_has_role(name, name, text) `+hasRole,
		`CREATE FUNCTION app.pg_has_role(name, oid, text) `+hasRole,
		// pg_catalog's current_setting(text) by its own argument type: the monitoring login reaching it raises
		`CREATE FUNCTION app.current_setting(text) RETURNS text LANGUAGE plpgsql AS $$
BEGIN
  IF session_user = '`+mon+`' THEN RAISE EXCEPTION 'PLANT app.current_setting ran as %', session_user; END IF;
  RETURN pg_catalog.current_setting($1);
END $$`,
		`CREATE FUNCTION app.pdp_plant() RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT app.pg_extension (a view) ran as %', session_user; END $$`,
		`CREATE VIEW app.pg_extension AS SELECT e.oid, (CASE WHEN app.pdp_plant() THEN e.extname END)::name AS extname,
       e.extversion, e.extnamespace FROM pg_catalog.pg_extension e`,
		`GRANT USAGE ON SCHEMA app TO PUBLIC`,
		`GRANT SELECT ON app.pg_roles, app.pg_extension TO PUBLIC`,
		`CREATE TABLE app.orders (id int PRIMARY KEY, total numeric)`,
		fmt.Sprintf(`GRANT SELECT ON app.orders TO %s`, mon),
		`RESET ROLE`,
		fmt.Sprintf(`ALTER DATABASE %s SET search_path = app, pg_catalog`, db))
	// hypopg, where the server can make it, in a schema that is on no path of the row: Hypo's hypothetical index and its
	// two plans are then taken, so the login's own path that LoginPathLocal brings back is what the statement and the
	// index's text are read under
	var hypopg bool
	{
		cfg := admin.Copy()
		cfg.Database = db
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatalf("the lab's admin connect: %v", err)
		}
		err = conn.QueryRow(ctx, `SELECT count(*) > 0 FROM pg_catalog.pg_available_extensions WHERE name = 'hypopg'`).Scan(&hypopg)
		_ = conn.Close(ctx)
		if err != nil {
			t.Fatalf("pg_available_extensions: %v", err)
		}
	}
	if hypopg {
		exec(db, `CREATE SCHEMA pdp_hyp`, `CREATE EXTENSION hypopg SCHEMA pdp_hyp`, fmt.Sprintf(`GRANT USAGE ON SCHEMA pdp_hyp TO %s`, mon))
	} else {
		t.Log("NOT PROVEN: hypopg - the server has no hypopg to make, so Hypo stops at its not-installed note and its own path is not reached")
	}
	monDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, mon, pw, db)
	const stmt = "SELECT * FROM orders WHERE total > 1"
	const ddl = "CREATE INDEX CONCURRENTLY ON orders (total)"

	t.Run("a superuser monitoring login is refused by both doors, as by the custom reports' run", func(t *testing.T) {
		cfg, err := pgdsn.Parse(dsn, "the row's dsn")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		cfg.Database = db
		_, refused, err := runPGSized(ctx, cfg, "pgvigil-report", "SELECT 1", nil, 10*time.Second, 10, 0, nil)
		if err != nil || !strings.Contains(refused, "superuser") {
			t.Errorf("runPGSized: refused %q, error %v; want refused as a superuser", refused, err)
		}
		row, err := plans.Explain(ctx, dsn, nil, db, stmt, pgRefusal)
		if err == nil || !strings.Contains(err.Error(), "the login is superuser") {
			t.Errorf("plans.Explain: error %v (plan note %q); want refused as a superuser", err, row.PlanNote)
		}
		hr, err := plans.Hypo(ctx, dsn, nil, db, stmt, ddl, pgRefusal)
		if err == nil || !strings.Contains(err.Error(), "the login is superuser") {
			t.Errorf("plans.Hypo: error %v (note %q); want refused as a superuser", err, hr.Note)
		}
		t.Logf("runPGSized refused %q", refused)
	})

	t.Run("a pg_monitor login reaches no plant, and its statement is planned under its own path", func(t *testing.T) {
		row, err := plans.Explain(ctx, monDSN, nil, db, stmt, pgRefusal)
		if err != nil {
			t.Errorf("plans.Explain: %v; want the statement planned (orders read as app.orders) and no plant reached", err)
		} else if !strings.Contains(string(row.Plan), "orders") {
			t.Errorf("plans.Explain: the plan does not name orders: %.300s", row.Plan)
		}
		// the custom report's and the community run's door (runPG: runPGSized under pgRefusal): the rights read pinned,
		// the report's own SQL under the login's path
		monCfg, err := pgdsn.Parse(monDSN, "the row's monitoring dsn")
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		sets, refused, err := runPGSized(ctx, monCfg, "pgvigil-report", "SELECT * FROM orders", nil, 10*time.Second, 10, 0, nil)
		if err != nil || refused != "" || len(sets) != 1 {
			t.Errorf("runPGSized (a report): %d set(s), refused %q, error %v; want one set (orders read as app.orders), nothing refused, no plant reached", len(sets), refused, err)
		}
		// three more doors of the web's own that read as the monitoring login: the rights read, Test connection and
		// the community tools' check - each reaches no plant
		if _, err := readRights(ctx, config.EnginePostgres, "", monDSN, time.Now()); err != nil {
			t.Errorf("readRights: %v; want the rights read with no plant reached", err)
		}
		tr := testConnectionList(ctx, config.EnginePostgres, monDSN, nil, config.Instance{Name: "pdp", DSNRaw: monDSN}, &config.Config{})
		if !tr.ok || strings.Contains(tr.detail+tr.listNote, "PLANT") {
			t.Errorf("testConnectionList: ok %v, detail %q, list note %q; want connected with no plant reached", tr.ok, tr.detail, tr.listNote)
		}
		// pgChecks reaches its own read of the extensions (pg_has_role and pg_extension named without a schema, both
		// planted), past the refusal helper: the database has no pg_stat_statements, and the tool's need says so
		cc := (&Server{}).pgChecks(ctx, "pdp", monDSN, db)
		reached := false
		for _, n := range cc.Tools["pg_top_statements"] {
			reached = reached || strings.Contains(n.What, "pg_stat_statements is not created in the database")
		}
		if strings.Contains(fmt.Sprintf("%+v", *cc), "PLANT") || !reached {
			t.Errorf("pgChecks: %+v; want no plant reached and pg_top_statements' need 'pg_stat_statements is not created in the database'", *cc)
		}
		// with the check, and without it (hypopg's own schema read is then pgvigil's first read): where hypopg is made,
		// the hypothetical index on orders is made and both plans taken under the login's path; where it is not, the
		// not-installed note, no plant reached
		for _, c := range []struct {
			name  string
			check func(context.Context, pgx.Tx) (string, error)
		}{{"with the check", pgRefusal}, {"hypopg's schema read first", nil}} {
			hr, err := plans.Hypo(ctx, monDSN, nil, db, stmt, ddl, c.check)
			switch {
			case err != nil:
				t.Errorf("plans.Hypo %s: %v; want no plant reached and no error", c.name, err)
			case !hypopg && !strings.HasPrefix(hr.Note, plans.NotChecked):
				t.Errorf("plans.Hypo %s: note %q; want %q (hypopg is not in the database)", c.name, hr.Note, plans.NotChecked)
			case hypopg && (!hr.Checked || hr.IndexName == "" || !strings.Contains(hr.PlanAfter, "orders")):
				t.Errorf("plans.Hypo %s: checked %v, index %q, note %q, plan after %.300s; want checked, a hypothetical index and a plan naming orders",
					c.name, hr.Checked, hr.IndexName, hr.Note, hr.PlanAfter)
			default:
				t.Logf("plans.Hypo %s: checked %v, index %q, note %q", c.name, hr.Checked, hr.IndexName, hr.Note)
			}
		}
	})
}
