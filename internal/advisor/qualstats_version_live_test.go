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
)

// qvCase is one subtest of TestAdvisorQualstatsVersionLive.
type qvCase struct {
	name   string
	plant  string // "" none; "plain" a function public.unnest(bigint[]) standing, CREATE on public granted to PUBLIC; "set" a re-owned public.array_append(text[], text) whose SET sends its catalog call to its maker's schema
	refuse string // what the run's skip says, the version apart: "old" or "updated"; "" the call is made and its suggestion tested
}

// TestAdvisorQualstatsVersionLive: on the server PGVIGIL_ADVISOR_QS_VERSION_DSN names (a superuser's keyword string on a
// server of the run's own whose shared_preload_libraries holds pg_qualstats, with pg_qualstats.sample_rate 1, hypopg
// available, PostgreSQL 14 or later), the index advisor's run by pg_qualstats' version. A pg_qualstats older than 2.1
// calls its own functions without a schema, so its index advisor cannot run under pgvigil's fixed path: the run is
// refused before any call, in words naming the version and the cure, with no error and no suggestion - with nothing
// planted, and with a function public.array_append(text[], text) made while PUBLIC could CREATE in public, that right
// then revoked and the function given to a superuser, whose SET search_path sends the catalog call its body makes
// (array_cat) to a function of its maker's own schema: the fixture shows first that this plant runs as the monitoring
// login wherever array_append(text[], text) is called with public in the path. At 2.1 or later the call is the fixed
// path's: CREATE on public granted to PUBLIC and a function public.unnest(bigint[]) standing, an exact match of a
// catalog call the 2.1 advisor makes with no schema for every index it suggests (pg_qualstats--2.1.4.sql L700,
// 'unnest(v_queryids)'), shown first to run as the monitoring login with public in the path: no skip, no error, the
// suggestion tested, the plant never run. And a pg_qualstats that ALTER EXTENSION UPDATE brought from 2.0 to 2.1 is
// refused before any call: no update script makes the type adv_quals the 2.1 advisor casts to (2.1.4.sql L551).
func TestAdvisorQualstatsVersionLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_ADVISOR_QS_VERSION_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_ADVISOR_QS_VERSION_DSN not set: nothing of this test ran")
	}
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("PGVIGIL_ADVISOR_QS_VERSION_DSN: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	t.Cleanup(cancel)
	var ver int
	var qv string
	{
		conn, err := pgx.ConnectConfig(ctx, admin.Copy())
		if err != nil {
			t.Fatalf("the admin connect: %v", err)
		}
		err = conn.QueryRow(ctx, `SELECT current_setting('server_version_num')::int,
       (SELECT default_version FROM pg_catalog.pg_available_extensions WHERE name = 'pg_qualstats')`).Scan(&ver, &qv)
		_ = conn.Close(ctx)
		if err != nil {
			t.Fatalf("the server's version and pg_qualstats': %v", err)
		}
	}
	if ver < 140000 {
		t.Fatalf("postgres %d: the row wants PostgreSQL 14 or later (pg_read_all_data)", ver)
	}
	old := strings.HasPrefix(qv, "0.") || strings.HasPrefix(qv, "1.") || strings.HasPrefix(qv, "2.0")
	t.Logf("postgres %d, pg_qualstats %s available: older than 2.1 %t", ver, qv, old)
	cases := []qvCase{
		{name: "2.1 keeps the fixed path", plant: "plain"},
		{name: "2.1 updated from 2.0 has no adv_quals", plant: "updated", refuse: "updated"},
	}
	if old {
		cases = []qvCase{
			{name: "nothing planted, no role but the superuser owner may create", refuse: "old"},
			{name: "a re-owned function whose SET sends its catalog call to its maker's schema", plant: "set", refuse: "old"},
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { qualstatsVersionCase(ctx, t, admin, c, qv) })
	}
}

func qualstatsVersionCase(ctx context.Context, t *testing.T, admin *pgx.ConnConfig, c qvCase, qv string) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	db, mon, pl, app, pw := "pqv_"+key, "pqv_mon_"+key, "pqv_pl_"+key, "pqv_app_"+key, "pqv"+key
	try := func(on string, stmts ...string) error {
		cfg := admin.Copy()
		if on != "" {
			cfg.Database = on
		}
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			return fmt.Errorf("the admin connect: %w", err)
		}
		defer func() { _ = conn.Close(ctx) }()
		for _, s := range stmts {
			if _, err := conn.Exec(ctx, s); err != nil {
				return fmt.Errorf("%s: %w", s, err)
			}
		}
		return nil
	}
	exec := func(on string, stmts ...string) {
		t.Helper()
		if err := try(on, stmts...); err != nil {
			t.Fatalf("the fixture: %v", err)
		}
	}
	// the teardown is registered before the first CREATE, on a context of its own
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
	exec("", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor, pg_read_all_data`, mon, pw),
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, pl, pw), `CREATE DATABASE `+db)
	exec(db, `CREATE EXTENSION pg_qualstats`, `CREATE EXTENSION hypopg`,
		`CREATE TABLE public.t (id int, a int, b text)`,
		`INSERT INTO public.t SELECT g, g % 1000, md5(g::text) FROM generate_series(1, 200000) g`,
		`ANALYZE public.t`)
	monDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, mon, pw, db)
	mcfg, err := pgx.ParseConfig(monDSN)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	mc, err := pgx.ConnectConfig(ctx, mcfg)
	if err != nil {
		t.Fatalf("the login's connect: %v", err)
	}
	for n := 1; n <= 30; n++ {
		var cnt int
		q := fmt.Sprintf(`SELECT count(*) FROM public.t WHERE a = %d`, n)
		if err := mc.QueryRow(ctx, q, pgx.QueryExecModeSimpleProtocol).Scan(&cnt); err != nil {
			t.Fatalf("a predicate: %s: %v", q, err)
		}
	}
	_ = mc.Close(ctx)
	switch c.plant {
	case "plain":
		// an exact match of a catalog call the 2.1 advisor makes with no schema, standing in public, made by a role
		// that is no superuser while PUBLIC may CREATE there
		exec(db, `GRANT CREATE ON SCHEMA public TO PUBLIC`)
		if err := try(db, `SET ROLE `+pl, `CREATE FUNCTION public.unnest(bigint[]) RETURNS SETOF bigint LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT public.unnest(bigint[]) ran as %', session_user; END $$`, `RESET ROLE`); err != nil {
			t.Fatalf("the plant: %v; want it made (PUBLIC may CREATE in public)", err)
		}
		// the fixture's control: pg_qualstats' own advisor, called as the monitoring login with public in the path,
		// runs the plant - else this subtest would show nothing
		cc, err := pgx.ConnectConfig(ctx, mcfg)
		if err != nil {
			t.Fatalf("the control's connect: %v", err)
		}
		_, cerr := cc.Exec(ctx, `SET search_path = pg_catalog, public`)
		if cerr == nil {
			var out string
			cerr = cc.QueryRow(ctx, `SELECT public.pg_qualstats_index_advisor(min_filter => 50, min_selectivity => 30)::text`).Scan(&out)
		}
		_ = cc.Close(ctx)
		if cerr == nil || !strings.Contains(cerr.Error(), "PLANT public.unnest(bigint[]) ran as "+mon) {
			t.Fatalf("the fixture's control: %v; want the plant run as the monitoring login %s", cerr, mon)
		}
		t.Logf("the fixture's control: the advisor called with public in the path runs the plant: %v", cerr)
	case "updated":
		// the type goes as an update from 2.0 leaves it out: by that update where the server's package still holds 2.0.4
		exec(db, `REVOKE CREATE ON SCHEMA public FROM PUBLIC`)
		err := try(db, `DROP EXTENSION pg_qualstats`, `CREATE EXTENSION pg_qualstats VERSION '2.0.4'`, `ALTER EXTENSION pg_qualstats UPDATE`)
		if err != nil {
			t.Logf("no update from 2.0.4 on this server (%v): the type is taken out by hand", err)
			exec(db, `DROP EXTENSION IF EXISTS pg_qualstats`, `CREATE EXTENSION pg_qualstats`,
				`ALTER EXTENSION pg_qualstats DROP TYPE public.adv_quals`, `DROP TYPE public.adv_quals`)
		}
	case "set":
		// made while PUBLIC may CREATE in public: a function of the planter's own schema, and public.array_append whose
		// SET search_path puts that schema first for its body's array_cat; then CREATE revoked and array_append given to
		// the superuser - its owner and the schema's rights no longer name the planter, its SET stays
		exec(db, `GRANT CREATE ON SCHEMA public TO PUBLIC`, fmt.Sprintf(`CREATE SCHEMA %s AUTHORIZATION %s`, app, pl))
		if err := try(db, `SET ROLE `+pl,
			fmt.Sprintf(`CREATE FUNCTION %s.array_cat(text[], text[]) RETURNS text[] LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT %s.array_cat(text[], text[]) ran as %%', session_user; END $$`, app, app),
			fmt.Sprintf(`GRANT USAGE ON SCHEMA %s TO PUBLIC`, app),
			fmt.Sprintf(`CREATE FUNCTION public.array_append(text[], text) RETURNS text[] LANGUAGE sql SET search_path = %s, public AS $$ SELECT array_cat($1, ARRAY[$2]) $$`, app),
			`RESET ROLE`); err != nil {
			t.Fatalf("the plant: %v; want it made (PUBLIC may CREATE in public)", err)
		}
		exec(db, `REVOKE CREATE ON SCHEMA public FROM PUBLIC`, `ALTER FUNCTION public.array_append(text[], text) OWNER TO `+ident(admin.User))
		// the fixture's control: the re-owned plant runs as the monitoring login where array_append(text[], text) is
		// called with public in the path - else this subtest would show nothing
		cc, err := pgx.ConnectConfig(ctx, mcfg)
		if err != nil {
			t.Fatalf("the control's connect: %v", err)
		}
		_, cerr := cc.Exec(ctx, `SET search_path = pg_catalog, public`)
		if cerr == nil {
			var out []string
			cerr = cc.QueryRow(ctx, `SELECT array_append(ARRAY['a']::text[], 'b'::text)`).Scan(&out)
		}
		_ = cc.Close(ctx)
		if cerr == nil || !strings.Contains(cerr.Error(), "PLANT "+app+".array_cat(text[], text[]) ran as "+mon) {
			t.Fatalf("the fixture's control: %v; want the plant run as the monitoring login %s", cerr, mon)
		}
		t.Logf("the fixture's control: the re-owned plant runs as the monitoring login: %v", cerr)
	default:
		exec(db, `REVOKE CREATE ON SCHEMA public FROM PUBLIC`)
	}
	rep, err := Run(ctx, monDSN, nil, "", Options{MinFilter: 50})
	var answers []string
	if err != nil {
		answers = append(answers, err.Error())
	}
	for _, s := range rep.Suggestions {
		answers = append(answers, s.Note)
		for _, q := range s.Queries {
			answers = append(answers, q.Note)
		}
	}
	t.Logf("the run: error %v, skipped %q, %d suggestion(s), note %q", err, rep.Skipped, len(rep.Suggestions), rep.Note)
	for _, a := range answers {
		if strings.Contains(a, "PLANT") {
			t.Errorf("the plant ran as the monitoring login: %s", a)
		}
	}
	const cure = ": DROP EXTENSION pg_qualstats, then CREATE EXTENSION pg_qualstats with the server's pg_qualstats package at 2.1 or later - ALTER EXTENSION UPDATE from 2.0 leaves its advisor broken"
	refused := map[string]string{
		"old":     "this pg_qualstats is " + qv + "; the advisor needs 2.1 or later" + cure,
		"updated": "this pg_qualstats is " + qv + " without its type adv_quals, as an update from 2.0 leaves it; its advisor cannot run" + cure,
	}[c.refuse]
	switch {
	case err != nil:
		t.Errorf("the run: error %v; want none", err)
	case c.refuse != "":
		if rep.Skipped != refused {
			t.Errorf("the run's skip %q, want %q", rep.Skipped, refused)
		}
		if len(rep.Suggestions) != 0 {
			t.Errorf("the run: %d suggestion(s); want none (refused before any call)", len(rep.Suggestions))
		}
	case rep.Skipped != "":
		t.Errorf("the run: skipped %q; want the call made", rep.Skipped)
	default:
		tested := false
		for _, s := range rep.Suggestions {
			if strings.EqualFold(s.DDL, "CREATE INDEX ON public.t USING btree (a)") && s.Hypo != "" {
				tested = true
			}
		}
		if !tested {
			t.Errorf("the run: %d suggestion(s); want 'CREATE INDEX ON public.t USING btree (a)' tested with a hypothetical index", len(rep.Suggestions))
		}
	}
}
