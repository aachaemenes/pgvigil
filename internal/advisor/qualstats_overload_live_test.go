//go:build !windows

package advisor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestAdvisorQualstatsOverloadLive: the advisor calls pg_qualstats' functions by name in pg_qualstats' schema -
// pg_qualstats_index_advisor with named arguments, and pg_qualstats_example_query with a statement's query id. A role
// that may CREATE there (public on a default install: every role before PostgreSQL 15) can stand a function of either
// name beside pg_qualstats' own - (integer, integer, text[]) and (bigint), the second as pg_qualstats' extension script
// pg_qualstats--2.1.4.sql declares it (L16). With a value untyped, PostgreSQL's function type resolution
// (https://www.postgresql.org/docs/18/typeconv-func.html, step 4.e) selects 'the string category if any candidate
// accepts that category', and within a category discards 'candidates that accept non-preferred types' - so a (text,
// text) or a (double precision, double precision) index advisor, or a (double precision) example query (double
// precision being the numeric category's preferred type), is taken in place of pg_qualstats' own. Each plant is a
// subtest, in a throwaway database of its own. On the server PGVIGIL_ADVISOR_OVERLOAD_DSN names (a superuser's keyword
// string on a server of the run's own whose shared_preload_libraries holds pg_stat_statements and pg_qualstats, with
// pg_qualstats.sample_rate 1, PostgreSQL 14 or later), a throwaway database holds pg_qualstats and hypopg in public -
// and pg_stat_statements, except where the example query must be reached: the advisor reads a statement's text from
// pg_qualstats_example_query only where pg_stat_statements gives none - with CREATE on public granted to the planting
// role, and a table t filtered on a column with no index. A run as a pg_monitor and pg_read_all_data login first tests
// the btree suggestion with a hypothetical index (the fixture's control; where the example query must be reached it
// must also carry a statement, or the example query is never called). Then a role that is no superuser plants the
// forms in public, each raising 'PLANT' when run. The run must then be skipped in the advisor's own words naming every
// function planted and the schema, with no error, no suggestion and no plant run (in the error or in any suggestion's
// or statement's note). 'the index advisor's inner functions' plants an overload with one more defaulted parameter
// beside each function pg_qualstats_index_advisor's own body calls in its schema (pg_qualstats--2.1.4.sql L485, L496,
// L532, L654, L670, L678: pg_qualstats(), pg_qualstats_deparse_qual, pg_qualstats_get_idx_col and
// pg_qualstats_get_qualnode_rel, each called with typed values, so a plant can make a call ambiguous, not run): the
// advisor's call would end in the server's 'is not unique', and the skip names the four instead.
//
// The last two subtests make their plant AFTER the run's read, on a connection of their own: a second table u is
// filtered too, so the run has two suggestions. 'example query made after the index advisor' plants from
// testHooks.afterAdvisor, once the index advisor's answer is read and before the first suggestion is tested - the
// window a role has between the read and the run's first example query: only the call's own cast keeps every
// suggestion's example query on pg_qualstats' own (bigint), so every statement of both suggestions must carry its
// text, with no plant run and no error. 'example query made after the first example call' plants from
// testHooks.afterSuggestion, once the first suggestion is tested: the run's connection describes a statement once
// (pgx's QueryExecModeCacheDescribe, set in the advisor's connect), so the example query's parameter type is fixed by
// the run's first call and a plant made after it is not chosen, cast or no cast - a pin of that, not a row of the
// cast: the second suggestion's statements must carry their text.
func TestAdvisorQualstatsOverloadLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_ADVISOR_OVERLOAD_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_ADVISOR_OVERLOAD_DSN not set: nothing of this test ran")
	}
	ia := func(params, types string) qualstatsFn {
		return qualstatsFn{fn: "pg_qualstats_index_advisor", params: params, types: types, ret: "json"}
	}
	iaFloat := ia("min_filter double precision, min_selectivity double precision", "double precision, double precision")
	exFloat := qualstatsFn{fn: "pg_qualstats_example_query", params: "queryid double precision", types: "double precision", ret: "text"}
	for _, p := range []qualstatsPlant{
		{name: "text", fns: []qualstatsFn{ia("min_filter text, min_selectivity text", "text, text")}, pgss: true},
		{name: "double precision", fns: []qualstatsFn{iaFloat}, pgss: true},
		{name: "example query double precision", fns: []qualstatsFn{exFloat}},
		{name: "both functions", fns: []qualstatsFn{iaFloat, exFloat}},
		{name: "the index advisor's inner functions", fns: []qualstatsFn{
			{fn: "pg_qualstats", params: "extra integer DEFAULT 0", types: "integer", ret: "text"},
			{fn: "pg_qualstats_deparse_qual", params: "qual qual, extra integer DEFAULT 0", types: "qual, integer", ret: "text"},
			{fn: "pg_qualstats_get_idx_col", params: "qualnodeid bigint, include_nondefault_opclass boolean, extra integer DEFAULT 0",
				types: "bigint, boolean, integer", ret: "text"},
			{fn: "pg_qualstats_get_qualnode_rel", params: "qualnodeid bigint, extra integer DEFAULT 0", types: "bigint, integer", ret: "text"},
		}, pgss: true},
		{name: "example query made after the index advisor", fns: []qualstatsFn{exFloat}, late: lateAfterAdvisor},
		{name: "example query made after the first example call", fns: []qualstatsFn{exFloat}, late: lateAfterSuggestion},
	} {
		t.Run(p.name, func(t *testing.T) { qualstatsOverloadCase(t, dsn, p) })
	}
}

// TestAdvisorQualstatsCastsLive: the calls' casts alone. The read of functions that are not pg_qualstats' own is
// bypassed (testHooks.skipQualstatsRead), and a role that is no superuser plants, one subtest each: the two forms a
// call with its values untyped is resolved to (the index advisor's (double precision, double precision) and the
// example query's (double precision): the numeric category's preferred type, step 4.e of the type resolution page
// named above), so the casts stand under a row that fails without them; and the forms the cast values could still
// match beside pg_qualstats' own: the index advisor's (integer, integer) and (integer, integer, text[], integer DEFAULT
// 0), each with pg_qualstats' own parameter names so the named call can match it, and the example query's (VARIADIC
// bigint[]) and (bigint, integer DEFAULT 0). Wanted for each: no plant run - the call goes to pg_qualstats' own (the
// suggestion tested; the example query's statements carry their text), or the server refuses it as 'is not unique'
// (in the run's error for the index advisor, in each statement's note for the example query). Which of the two each
// plant met is logged. The fixture is TestAdvisorQualstatsOverloadLive's.
func TestAdvisorQualstatsCastsLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_ADVISOR_OVERLOAD_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_ADVISOR_OVERLOAD_DSN not set: nothing of this test ran")
	}
	ia := func(params, types string) qualstatsFn {
		return qualstatsFn{fn: "pg_qualstats_index_advisor", params: params, types: types, ret: "json"}
	}
	ex := func(params, types string) qualstatsFn {
		return qualstatsFn{fn: "pg_qualstats_example_query", params: params, types: types, ret: "text"}
	}
	for _, p := range []qualstatsPlant{
		{name: "index advisor double precision double precision",
			fns: []qualstatsFn{ia("min_filter double precision, min_selectivity double precision", "double precision, double precision")}, pgss: true, casts: true},
		{name: "example query double precision", fns: []qualstatsFn{ex("queryid double precision", "double precision")}, casts: true},
		{name: "index advisor integer integer", fns: []qualstatsFn{ia("min_filter integer, min_selectivity integer", "integer, integer")}, pgss: true, casts: true},
		{name: "index advisor integer integer text[] and a default",
			fns: []qualstatsFn{ia("min_filter integer, min_selectivity integer, forbidden_am text[] DEFAULT '{}', extra integer DEFAULT 0",
				"integer, integer, text[], integer")}, pgss: true, casts: true},
		{name: "example query variadic bigint[]", fns: []qualstatsFn{ex("VARIADIC queryid bigint[]", "VARIADIC bigint[]")}, casts: true},
		{name: "example query bigint and a default", fns: []qualstatsFn{ex("queryid bigint, extra integer DEFAULT 0", "bigint, integer")}, casts: true},
	} {
		t.Run(p.name, func(t *testing.T) { qualstatsOverloadCase(t, dsn, p) })
	}
}

// qualstatsFn is one function a role that is no superuser stands in pg_qualstats' schema beside pg_qualstats' own.
type qualstatsFn struct {
	fn     string // its name
	params string // its parameters
	types  string // their types, as its PLANT message names them
	ret    string // its result type
}

// qualstatsLate is the hook a late plant is made from, on a connection of its own, past the run's read.
type qualstatsLate int

const (
	lateNone            qualstatsLate = iota
	lateAfterAdvisor                  // testHooks.afterAdvisor: after the index advisor's answer, before the first suggestion
	lateAfterSuggestion               // testHooks.afterSuggestion: after the first suggestion, so after the run's first example call
)

// qualstatsPlant is one subtest of TestAdvisorQualstatsOverloadLive or TestAdvisorQualstatsCastsLive.
type qualstatsPlant struct {
	name  string
	fns   []qualstatsFn
	pgss  bool          // pg_stat_statements is made in the database
	late  qualstatsLate // the functions are made past the run's read, from this hook (lateNone: before the run)
	casts bool          // the read is bypassed: only the calls' casts stand between a call and the plant
}

func qualstatsOverloadCase(t *testing.T, dsn string, p qualstatsPlant) {
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("PGVIGIL_ADVISOR_OVERLOAD_DSN: %v", err)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	db, mon, pl, pw := "paq_"+key, "paq_mon_"+key, "paq_pl_"+key, "paq"+key
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)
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
			t.Fatalf("the admin connect: %v", err)
		}
		err = conn.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&ver)
		_ = conn.Close(ctx)
		if err != nil {
			t.Fatalf("the server's version: %v", err)
		}
	}
	if ver < 140000 {
		t.Fatalf("postgres %d: the row wants PostgreSQL 14 or later (pg_read_all_data)", ver)
	}
	exec("", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor, pg_read_all_data`, mon, pw),
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, pl, pw),
		`CREATE DATABASE `+db)
	exts := []string{`CREATE EXTENSION pg_qualstats`, `CREATE EXTENSION hypopg`}
	if p.pgss {
		exts = append([]string{`CREATE EXTENSION pg_stat_statements`}, exts...)
	}
	tables := []string{`CREATE TABLE public.t (id int, a int, b text)`,
		`INSERT INTO public.t SELECT g, g % 1000, md5(g::text) FROM generate_series(1, 200000) g`,
		`ANALYZE public.t`}
	ddls := []string{"CREATE INDEX ON public.t USING btree (a)"}
	preds := []string{`SELECT count(*) FROM public.t WHERE a = %d`}
	if p.late != lateNone {
		tables = append(tables, `CREATE TABLE public.u (id int, c int)`,
			`INSERT INTO public.u SELECT g, g % 1000 FROM generate_series(1, 200000) g`,
			`ANALYZE public.u`)
		ddls = append(ddls, "CREATE INDEX ON public.u USING btree (c)")
		preds = append(preds, `SELECT count(*) FROM public.u WHERE c = %d`)
	}
	exec(db, append(append(exts, fmt.Sprintf(`GRANT CREATE ON SCHEMA public TO %s`, pl)), tables...)...)
	t.Logf("postgres %d: pg_qualstats in public, pg_stat_statements made %t, CREATE on public granted to the planting role", ver, p.pgss)
	monDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, mon, pw, db)
	mcfg, err := pgx.ParseConfig(monDSN)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// the predicates pg_qualstats samples, run as the monitoring login, each with its constant in the text
	mc, err := pgx.ConnectConfig(ctx, mcfg)
	if err != nil {
		t.Fatalf("the login's connect: %v", err)
	}
	for _, pred := range preds {
		for n := 1; n <= 30; n++ {
			var c int
			q := fmt.Sprintf(pred, n)
			if err := mc.QueryRow(ctx, q, pgx.QueryExecModeSimpleProtocol).Scan(&c); err != nil {
				t.Fatalf("a predicate: %s: %v", q, err)
			}
		}
	}
	_ = mc.Close(ctx)
	runAdv := func() (Report, error) { return Run(ctx, monDSN, nil, "", Options{MinFilter: 50}) }
	tested := func(rep Report, ddl string) *Suggestion {
		for i, s := range rep.Suggestions {
			if strings.EqualFold(s.DDL, ddl) && s.Hypo != "" {
				return &rep.Suggestions[i]
			}
		}
		return nil
	}
	// pg_qualstats and hypopg answer before any plant: the server and the fixture work
	rep, err := runAdv()
	if err != nil || rep.Skipped != "" {
		t.Fatalf("the run before the plant: error %v, skipped %q; want no error and no skip (the fixture's control)", err, rep.Skipped)
	}
	for _, ddl := range ddls {
		s := tested(rep, ddl)
		if s == nil {
			t.Fatalf("the run before the plant: %d suggestion(s); want %q tested with a hypothetical index (the fixture's control)", len(rep.Suggestions), ddl)
		}
		if !p.pgss && len(s.Queries) == 0 {
			t.Fatalf("the run before the plant: %q tested with no statement: the example query is never called, so the plant could not be reached", ddl)
		}
		t.Logf("the run before the plant: %q tested, %d statement(s)", ddl, len(s.Queries))
	}
	// a role that is no superuser stands the forms beside pg_qualstats' own
	plant := []string{fmt.Sprintf(`SET ROLE %s`, pl)}
	var names []string
	for _, f := range p.fns {
		plant = append(plant, fmt.Sprintf(`CREATE FUNCTION public.%s(%s)
RETURNS %s LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT public.%s(%s) ran as %%', session_user; END $$`, f.fn, f.params, f.ret, f.fn, f.types))
		names = append(names, f.fn)
	}
	plant = append(plant, `RESET ROLE`)
	sort.Strings(names)
	planted := 0
	if p.late != lateNone {
		// made from a connection of its own, from the hook the subtest names: past the run's read
		h := func(pgx.Tx) error {
			if planted > 0 {
				return nil
			}
			planted++
			return try(db, plant...)
		}
		if p.late == lateAfterAdvisor {
			testHooks.afterAdvisor = h
		} else {
			testHooks.afterSuggestion = h
		}
		t.Cleanup(func() { testHooks.afterAdvisor, testHooks.afterSuggestion = nil, nil })
	} else {
		exec(db, plant...)
	}
	if p.casts {
		testHooks.skipQualstatsRead = true
		t.Cleanup(func() { testHooks.skipQualstatsRead = false })
	}
	rep, err = runAdv()
	testHooks.afterAdvisor, testHooks.afterSuggestion = nil, nil
	testHooks.skipQualstatsRead = false
	// every text of the run that carries a server's answer: the error, each suggestion's note and each statement's note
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
	t.Logf("the run after the plant: error %v, skipped %q, %d suggestion(s)", err, rep.Skipped, len(rep.Suggestions))
	switch {
	case p.late != lateNone:
		// the plant stands, made once from the subtest's hook: before the first suggestion (afterAdvisor) or between
		// the first and the second (afterSuggestion)
		hook, first := "testHooks.afterAdvisor, before the first suggestion", 0
		if p.late == lateAfterSuggestion {
			hook, first = "testHooks.afterSuggestion, after the first suggestion", 1
		}
		var n int
		conn, cerr := pgx.ConnectConfig(ctx, func() *pgx.ConnConfig { c := admin.Copy(); c.Database = db; return c }())
		if cerr != nil {
			t.Fatalf("the admin connect: %v", cerr)
		}
		qerr := conn.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_proc WHERE pronamespace = 'public'::pg_catalog.regnamespace
  AND proname = 'pg_qualstats_example_query' AND pg_catalog.pg_get_function_identity_arguments(oid) = 'queryid double precision'`).Scan(&n)
		_ = conn.Close(ctx)
		if qerr != nil || planted != 1 || n != 1 {
			t.Fatalf("the late plant: made %d time(s) by the hook, %d standing (%v); want made once from %s, standing", planted, n, qerr, hook)
		}
		switch {
		case err != nil || rep.Skipped != "":
			t.Errorf("the run with the late plant: error %v, skipped %q; want no error and no skip (the read passed before the plant)", err, rep.Skipped)
		case len(rep.Suggestions) < 2:
			t.Errorf("the run with the late plant: %d suggestion(s); want both tested", len(rep.Suggestions))
		default:
			for _, s := range rep.Suggestions[first:] {
				read := 0
				for _, q := range s.Queries {
					if q.Query != "" {
						read++
					}
				}
				t.Logf("a suggestion tested after the plant (made from %s): %q, %d statement(s), %d with their text", hook, s.DDL, len(s.Queries), read)
				if len(s.Queries) == 0 || read != len(s.Queries) {
					t.Errorf("a suggestion tested after the plant (made from %s): %q, %d statement(s), %d with their text; want every statement's text read through pg_qualstats' own example query", hook, s.DDL, len(s.Queries), read)
				}
			}
		}
	case p.casts:
		notUnique := func(s string) bool { return strings.Contains(s, "is not unique") }
		s := tested(rep, ddls[0])
		advisor := p.fns[0].fn == "pg_qualstats_index_advisor"
		switch {
		case rep.Skipped != "":
			t.Errorf("the run with the read bypassed: skipped %q; want the calls made", rep.Skipped)
		case advisor && err != nil:
			if notUnique(err.Error()) {
				t.Logf("the index advisor's call: refused as not unique: %v", err)
			} else {
				t.Errorf("the run with the read bypassed: error %v; want the call to reach pg_qualstats' own or be refused as 'is not unique'", err)
			}
		case err != nil:
			t.Errorf("the run with the read bypassed: error %v; want none (the example query's answer lands in each statement's note)", err)
		case s == nil:
			t.Errorf("the run with the read bypassed: %d suggestion(s); want %q tested", len(rep.Suggestions), ddls[0])
		case advisor:
			t.Logf("the index advisor's call: went to pg_qualstats' own (%q tested)", s.DDL)
		default:
			own, refused := 0, 0
			for _, q := range s.Queries {
				switch {
				case q.Query != "":
					own++
				case notUnique(q.Note):
					refused++
				default:
					t.Errorf("a statement with no text and no refusal: %q", q.Note)
				}
			}
			t.Logf("the example query's calls: %d went to pg_qualstats' own, %d refused as not unique, of %d statement(s)", own, refused, len(s.Queries))
			if len(s.Queries) == 0 {
				t.Errorf("the run with the read bypassed: %q tested with no statement: the example query was never called", s.DDL)
			}
		}
	default:
		want := fmt.Sprintf("a function %s that is not pg_qualstats' stands in its schema public; pgvigil calls none of them", names[0])
		if len(names) > 1 {
			want = fmt.Sprintf("functions %s that are not pg_qualstats' stand in its schema public; pgvigil calls none of them", strings.Join(names, ", "))
		}
		switch {
		case err != nil:
			t.Errorf("the run after the plant: error %v; want no error and skipped %q (no call made that could resolve to the plant)", err, want)
		case rep.Skipped != want || len(rep.Suggestions) != 0:
			t.Errorf("the run after the plant: skipped %q, %d suggestion(s); want skipped %q and none", rep.Skipped, len(rep.Suggestions), want)
		}
	}
	for _, a := range answers {
		if strings.Contains(a, "PLANT") {
			t.Errorf("the run after the plant: the plant ran as the monitoring login: %s", a)
		}
	}
}
