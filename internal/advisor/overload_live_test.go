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

// TestAdvisorOverloadLive: the advisor calls hypopg's functions by name in hypopg's own schema - hypopg_create_index,
// hypopg(), hypopg_relation_size and hypopg_reset - so a role that may CREATE there can stand a function of the same
// name beside them: an overload with one more defaulted parameter, which makes the call fail as not unique. On the
// server PGVIGIL_ADVISOR_OVERLOAD_DSN names (a superuser's keyword string on a server of the run's own whose
// shared_preload_libraries holds pg_stat_statements and pg_qualstats, with pg_qualstats.sample_rate 1, PostgreSQL 14
// or later), each subtest makes a throwaway database holding pg_stat_statements and pg_qualstats in public, hypopg in
// public before PostgreSQL 15 (where every role may CREATE in public by default), else in a schema of the row's own
// with CREATE granted to the planting role, and a table t filtered on a column with no index. A run as a pg_monitor
// and pg_read_all_data login first tests the btree suggestion with a hypothetical index (hypopg answers: the server
// and the fixture work). Then, in four subtests, a role that is no superuser plants overloads there, each raising
// 'PLANT' when run - hypopg_create_index(text, int DEFAULT 0) with hypopg_reset(int DEFAULT 0); hypopg(int DEFAULT 0);
// hypopg_relation_size(oid, int DEFAULT 0); hypopg_reset(int DEFAULT 0) alone - and the run must be skipped in the
// advisor's own words naming EVERY function planted and the schema, with no error, no suggestion, no plant run and no
// 'not unique' from the server. In the fifth, EXECUTE on hypopg's own hypopg_relation_size(oid) is taken from PUBLIC:
// the suggestion is still tested and its note says in words why its estimated size is missing - a size is never left
// out with nothing said.
//
// The last subtest makes hypopg_reset(int DEFAULT 0) AFTER the run's read, from testHooks.afterAdvisor on a connection
// of its own, with a second table u filtered too so the run tests two suggestions: each reset of the run then fails as
// not unique, and the run must say so - the run's note names the suggestions whose reset failed and the suggestion
// costed after it, whose own note says its costs and gain may count the index left standing, and the run's note says
// its hypothetical indexes were not removed at its end - with no error and no plant run.
//
// Two subtests want the run clean - each suggestion tested with a hypothetical index, no error, no refusal, and no
// word of a failed reset or of an index left at the run's end. In one, hypopg_reset(int DEFAULT 0) is made from
// testHooks.afterSuggestion after the run's last suggestion: every reset of the run's own has passed, so only the
// run's end meets the plant, and with no hypothetical index of the run standing there is nothing to say. In the
// other, a role that is no superuser stands a domain named hypopg_create_index in hypopg's schema: the read looks at
// functions alone, and a call whose value names no type would be taken as a conversion to that domain (PostgreSQL's
// type conversion rules for a one-argument call whose name is a type's) - the value's cast keeps hypopg's own function
// an exact match.
//
// In one more, nothing is planted: right after the run's first hypothetical index is made (testHooks.afterCreate), a
// connection of the row's own ends the run's backend (pg_terminate_backend, waiting for it to end). The run's end then
// meets a closed connection: its words must be closedWords (no reset could be sent) and never 'were not removed at its
// end' or leftStanding, which tell of a connection still open.
func TestAdvisorOverloadLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_ADVISOR_OVERLOAD_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_ADVISOR_OVERLOAD_DSN not set: nothing of this test ran")
	}
	for _, c := range []hypoCase{
		{name: "create_index and reset", plants: []string{"hypopg_create_index(text, int DEFAULT 0)", "hypopg_reset(int DEFAULT 0)"}, skips: "hypopg_create_index, hypopg_reset"},
		{name: "hypopg", plants: []string{"hypopg(int DEFAULT 0)"}, skips: "hypopg"},
		{name: "relation_size", plants: []string{"hypopg_relation_size(oid, int DEFAULT 0)"}, skips: "hypopg_relation_size"},
		{name: "reset alone", plants: []string{"hypopg_reset(int DEFAULT 0)"}, skips: "hypopg_reset"},
		{name: "size not readable", revoke: "hypopg_relation_size(oid)"},
		{name: "reset made after the read", plants: []string{"hypopg_reset(int DEFAULT 0)"}, late: true, refused: refusedReset},
		{name: "reset made after the last suggestion", plants: []string{"hypopg_reset(int DEFAULT 0)"}, afterLast: true, clean: true},
		{name: "a type named hypopg_create_index", types: []string{`CREATE DOMAIN {schema}.hypopg_create_index AS pg_catalog.text`}, clean: true},
		{name: "the run's connection ended after a create", terminate: true},
	} {
		t.Run(c.name, func(t *testing.T) { hypoOverloadCase(t, dsn, c) })
	}
}

// TestAdvisorHypopgCastsLive: hypopg's four calls alone. The read of functions that are not hypopg's own is bypassed
// (testHooks.skipHypopgRead), a second table u is filtered so the run tests two suggestions, and a role that is no
// superuser plants, one subtest each, an overload with one more defaulted parameter beside each of hypopg's functions
// the advisor calls: hypopg_create_index(text, int DEFAULT 0), hypopg(int DEFAULT 0), hypopg_relation_size(oid, int
// DEFAULT 0) and hypopg_reset(int DEFAULT 0). Wanted for each: no error, no plant run, and the server's refusal ('is
// not unique') said where the call was made - in each suggestion's note for hypopg_create_index ('hypopg_create_index:
// ...') and for hypopg() and hypopg_relation_size (the estimated size not read), and in the run's note for
// hypopg_reset, as in TestAdvisorOverloadLive's last subtest. The fixture is TestAdvisorOverloadLive's.
//
// With hypopg_create_index(text, int DEFAULT 0) and hypopg_reset(int DEFAULT 0) both planted, every create is refused
// and every reset fails: no hypothetical index of the run ever stands, so the run's note says no failed reset of a
// suggestion's own and nothing left at its end. In the last subtest the monitoring login's own search_path in the
// row's database is 'public, pg_catalog' (ALTER ROLE ... IN DATABASE), and a role that is no superuser stands a domain
// public.text whose CHECK raises 'PLANT', and in hypopg's schema a hypopg_create_index(public.text) raising 'PLANT'
// too: hypopg_create_index is called under the login's own path, so a value cast to a 'text' named without its schema
// is that domain - its CHECK runs, or the plant is the call's exact match. Wanted: the run clean and no plant run.
func TestAdvisorHypopgCastsLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_ADVISOR_OVERLOAD_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_ADVISOR_OVERLOAD_DSN not set: nothing of this test ran")
	}
	for _, c := range []hypoCase{
		{name: "create_index", plants: []string{"hypopg_create_index(text, int DEFAULT 0)"}, casts: true, refused: refusedCreate},
		{name: "hypopg", plants: []string{"hypopg(int DEFAULT 0)"}, casts: true, refused: refusedSize},
		{name: "relation_size", plants: []string{"hypopg_relation_size(oid, int DEFAULT 0)"}, casts: true, refused: refusedSize},
		{name: "reset", plants: []string{"hypopg_reset(int DEFAULT 0)"}, casts: true, refused: refusedReset},
		{name: "create_index and reset", plants: []string{"hypopg_create_index(text, int DEFAULT 0)", "hypopg_reset(int DEFAULT 0)"}, casts: true, refused: refusedCreate, noEnd: true},
		{name: "text as the login resolves it", loginPath: "public, pg_catalog", types: textDomain, casts: true, clean: true},
	} {
		t.Run(c.name, func(t *testing.T) { hypoOverloadCase(t, dsn, c) })
	}
}

// textDomain stands a domain public.text whose CHECK raises 'PLANT', and in hypopg's schema a function
// hypopg_create_index taking that domain and raising 'PLANT' too (with hypopg's own columns, so a call that resolves
// to it is planned and runs). Every type is named with its schema, so the planting role's own statements never meet
// the domain.
var textDomain = []string{
	`CREATE FUNCTION public.pao_chk(pg_catalog.text) RETURNS pg_catalog.bool LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT public.text ran as %', session_user; END $$`,
	`CREATE DOMAIN public.text AS pg_catalog.text CHECK (public.pao_chk(VALUE))`,
	`CREATE FUNCTION {schema}.hypopg_create_index(public.text) RETURNS TABLE (indexrelid pg_catalog.oid, indexname pg_catalog.text) LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT {schema}.hypopg_create_index(public.text) ran as %', session_user; END $$`,
}

// hypoRefused is where a run whose calls reach a planted overload says the server's refusal.
type hypoRefused int

// the refusals' places; the zero value is a subtest where no call meets a plant (the run is skipped, or a revoke is
// tested)
const (
	refusedCreate hypoRefused = iota + 1 // each suggestion's note: 'hypopg_create_index: ...'
	refusedSize                          // each suggestion's note: the estimated size not read
	refusedReset                         // the run's note: the failed resets and what was costed after them
)

// hypoCase is one subtest of TestAdvisorOverloadLive or TestAdvisorHypopgCastsLive.
type hypoCase struct {
	name    string
	plants  []string    // signatures a role that is no superuser stands in hypopg's schema, each raising 'PLANT' when run
	skips   string      // the functions the run's skip names, joined by ', ' in name order; "" = the run is not skipped
	revoke  string      // one of hypopg's own functions whose EXECUTE is taken from PUBLIC; "" = none
	late    bool        // the plants are made from testHooks.afterAdvisor, past the run's read
	casts   bool        // the read is bypassed (testHooks.skipHypopgRead): the calls reach the plants
	refused hypoRefused // where the run must say the server's refusal (late and casts subtests)
	// the plants are made from testHooks.afterSuggestion after the run's last suggestion, past every reset of its own
	afterLast bool
	// the run's note says no failed reset and nothing left at its end (no hypothetical index of the run ever stands)
	noEnd bool
	// the monitoring login's own search_path in the row's database; "" = the server's default
	loginPath string
	// statements a role that is no superuser runs before the run ({schema} = hypopg's schema), granted CREATE on public
	types []string
	// every suggestion tested with a hypothetical index: no error, no skip, no refusal, no failed reset, nothing left
	clean bool
	// the run's own backend is ended from a connection of the row's own right after its first hypothetical index is
	// made (testHooks.afterCreate), once
	terminate bool
}

// sizeNote opens the note of a suggestion whose estimated size could not be read.
const sizeNote = "the estimated size was not read: "

func hypoOverloadCase(t *testing.T, dsn string, c hypoCase) {
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("PGVIGIL_ADVISOR_OVERLOAD_DSN: %v", err)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	db, mon, pl, pw := "pao_"+key, "pao_mon_"+key, "pao_pl_"+key, "pao"+key
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)
	try := func(on string, stmts ...string) error {
		cfg := admin.Copy()
		if on != "" {
			cfg.Database = on
		}
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			return fmt.Errorf("the lab's admin connect: %w", err)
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
			t.Fatalf("the lab: %v", err)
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
	if ver < 140000 {
		t.Fatalf("postgres %d: the row wants PostgreSQL 14 or later (pg_read_all_data)", ver)
	}
	exec("", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor, pg_read_all_data`, mon, pw),
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, pl, pw),
		`CREATE DATABASE `+db)
	schema := "public"
	if ver >= 150000 {
		schema = "pao_hyp"
		exec(db, `CREATE SCHEMA pao_hyp`, fmt.Sprintf(`GRANT USAGE, CREATE ON SCHEMA pao_hyp TO %s`, pl),
			fmt.Sprintf(`GRANT USAGE ON SCHEMA pao_hyp TO %s`, mon))
		if len(c.types) > 0 {
			// before PostgreSQL 15 every role may CREATE in public
			exec(db, fmt.Sprintf(`GRANT CREATE ON SCHEMA public TO %s`, pl))
		}
	}
	if c.loginPath != "" {
		exec("", fmt.Sprintf(`ALTER ROLE %s IN DATABASE %s SET search_path = %s`, mon, db, c.loginPath))
	}
	ddls := []string{"CREATE INDEX ON public.t USING btree (a)"}
	preds := []string{`SELECT count(*) FROM public.t WHERE a = %d`}
	fixture := []string{`CREATE EXTENSION pg_stat_statements`, `CREATE EXTENSION pg_qualstats`, `CREATE EXTENSION hypopg SCHEMA ` + schema,
		`CREATE TABLE public.t (id int, a int, b text)`,
		`INSERT INTO public.t SELECT g, g % 1000, md5(g::text) FROM generate_series(1, 200000) g`,
		`ANALYZE public.t`}
	two := c.late || c.casts || c.afterLast
	if two {
		// a second suggestion, so a suggestion is tested after the first one's reset
		fixture = append(fixture, `CREATE TABLE public.u (id int, c int)`,
			`INSERT INTO public.u SELECT g, g % 1000 FROM generate_series(1, 200000) g`,
			`ANALYZE public.u`)
		ddls = append(ddls, "CREATE INDEX ON public.u USING btree (c)")
		preds = append(preds, `SELECT count(*) FROM public.u WHERE c = %d`)
	}
	if c.afterLast {
		// the table the run's own transaction reads after the late plant (pg_read_all_data reads it)
		fixture = append(fixture, `CREATE TABLE public.w (id int)`)
	}
	exec(db, fixture...)
	t.Logf("postgres %d: hypopg in %s, %d table(s) filtered", ver, schema, len(ddls))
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
			var cnt int
			q := fmt.Sprintf(pred, n)
			if err := mc.QueryRow(ctx, q, pgx.QueryExecModeSimpleProtocol).Scan(&cnt); err != nil {
				t.Fatalf("a predicate: %s: %v", q, err)
			}
		}
	}
	_ = mc.Close(ctx)
	// by its DDL: a suggestion whose hypothetical index was refused has none
	suggestion := func(rep Report, ddl string) *Suggestion {
		for i, s := range rep.Suggestions {
			if strings.EqualFold(s.DDL, ddl) {
				return &rep.Suggestions[i]
			}
		}
		return nil
	}
	// hypopg answers before any plant: the server and the fixture work
	rep, err := Run(ctx, monDSN, nil, "", Options{MinFilter: 50})
	if err != nil || rep.Skipped != "" {
		t.Fatalf("the run before the plant: error %v, skipped %q; want no error and no skip (the fixture's control)", err, rep.Skipped)
	}
	for _, ddl := range ddls {
		if s := suggestion(rep, ddl); s == nil || s.Hypo == "" {
			t.Fatalf("the run before the plant: %d suggestion(s); want %q tested with a hypothetical index (the fixture's control)", len(rep.Suggestions), ddl)
		}
	}
	t.Logf("the run before the plant: %q tested", ddls)
	// a role that is no superuser stands each overload beside hypopg's own
	plant := []string{fmt.Sprintf(`SET ROLE %s`, pl)}
	for _, sig := range c.plants {
		plant = append(plant, fmt.Sprintf(`CREATE FUNCTION %s.%s RETURNS text LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'PLANT %s.%s ran as %%', session_user; END $$`, schema, sig, schema, sig))
	}
	plant = append(plant, `RESET ROLE`)
	planted := 0
	switch {
	case c.late:
		// made from a connection of its own, past the run's read, once
		testHooks.afterAdvisor = func(pgx.Tx) error {
			if planted > 0 {
				return nil
			}
			planted++
			return try(db, plant...)
		}
		t.Cleanup(func() { testHooks.afterAdvisor = nil })
	case c.afterLast:
		// made from a connection of its own after the run's last suggestion (its own reset passed), once. A backend
		// takes in another session's catalog change when it next takes a lock it does not hold, and naming a function
		// takes none - so the run's own transaction then reads a table it has not touched (public.w), as a run that goes
		// on would, and its end's reset meets the plant
		calls := 0
		testHooks.afterSuggestion = func(tx pgx.Tx) error {
			calls++
			if calls != len(ddls) {
				return nil
			}
			planted++
			if err := try(db, plant...); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `SELECT count(*) FROM public.w`)
			return err
		}
		t.Cleanup(func() { testHooks.afterSuggestion = nil })
	case c.terminate:
		// the run's backend ended from a connection of its own, once, waiting up to 5 s for it to end (PostgreSQL 14's
		// pg_terminate_backend(pid, timeout); the row wants 14 or later)
		testHooks.afterCreate = func(tx pgx.Tx) error {
			if planted > 0 {
				return nil
			}
			planted++
			return try("", fmt.Sprintf(`SELECT pg_terminate_backend(%d, 5000)`, tx.Conn().PgConn().PID()))
		}
		t.Cleanup(func() { testHooks.afterCreate = nil })
	case len(c.plants) > 0:
		exec(db, plant...)
	}
	if len(c.types) > 0 {
		stmts := []string{fmt.Sprintf(`SET ROLE %s`, pl)}
		for _, s := range c.types {
			stmts = append(stmts, strings.ReplaceAll(s, "{schema}", schema))
		}
		exec(db, append(stmts, `RESET ROLE`)...)
	}
	if c.revoke != "" {
		exec(db, fmt.Sprintf(`REVOKE EXECUTE ON FUNCTION %s.%s FROM PUBLIC`, schema, c.revoke))
	}
	if c.casts {
		testHooks.skipHypopgRead = true
		t.Cleanup(func() { testHooks.skipHypopgRead = false })
	}
	rep, err = Run(ctx, monDSN, nil, "", Options{MinFilter: 50})
	testHooks.afterAdvisor = nil
	testHooks.afterCreate = nil
	testHooks.afterSuggestion = nil
	testHooks.skipHypopgRead = false
	// every text of the run that carries a server's answer: the error, the run's note, each suggestion's note and each
	// statement's note
	answers := []string{rep.Note}
	if err != nil {
		answers = append(answers, err.Error())
	}
	var notes []string
	for _, s := range rep.Suggestions {
		notes = append(notes, s.Note)
		answers = append(answers, s.Note)
		for _, q := range s.Queries {
			answers = append(answers, q.Note)
		}
	}
	t.Logf("the run after the plant: error %v, skipped %q, %d suggestion(s), notes %q, the run's note %q", err, rep.Skipped, len(rep.Suggestions), notes, rep.Note)
	// A plant with one more defaulted parameter is never chosen (the call is ambiguous), so with those plants this check
	// cannot fail: it guards the subtests whose plant can be an exact match (the text domain's) or whose type's CHECK
	// runs, and a later plant of that kind.
	for _, a := range answers {
		if strings.Contains(a, "PLANT") {
			t.Errorf("the run after the plant: the plant ran as the monitoring login: %s", a)
		}
	}
	if c.late && planted != 1 {
		t.Fatalf("the late plant: made %d time(s) by testHooks.afterAdvisor; want once", planted)
	}
	if c.afterLast && planted != 1 {
		t.Fatalf("the plant after the last suggestion: made %d time(s) by testHooks.afterSuggestion; want once", planted)
	}
	notUnique := func(s string) bool { return strings.Contains(s, "is not unique") }
	// the run's note on failed resets and on indexes left: said only while a hypothetical index of the run stands
	if c.noEnd || c.clean {
		for _, w := range []string{"hypopg_reset failed", "were not removed at its end", "stand in the server's session"} {
			if strings.Contains(rep.Note, w) {
				t.Errorf("the run's note %q; want no %q (no hypothetical index of the run stands)", rep.Note, w)
			}
		}
	}
	switch {
	case c.terminate:
		// the connection closed before the run's end: no reset could be sent, and the end says so in closedWords alone
		said := rep.Note
		if err != nil {
			said += " | " + err.Error()
		}
		switch {
		case planted != 1:
			t.Fatalf("the run's backend ended %d time(s) by testHooks.afterCreate; want once (a hypothetical index was made)", planted)
		case !strings.Contains(said, closedWords):
			t.Errorf("the run after its connection ended: %q; want closedWords (%q)", said, closedWords)
		case strings.Contains(said, "were not removed at its end") || strings.Contains(said, leftStanding):
			t.Errorf("the run after its connection ended: %q; want neither 'were not removed at its end' nor leftStanding (they tell of an open connection)", said)
		}
	case c.clean:
		if err != nil || rep.Skipped != "" {
			t.Fatalf("the run after the plant: error %v, skipped %q; want no error and no skip", err, rep.Skipped)
		}
		if len(rep.Suggestions) != len(ddls) {
			t.Fatalf("the run after the plant: %d suggestion(s); want %d (%q)", len(rep.Suggestions), len(ddls), ddls)
		}
		for _, ddl := range ddls {
			if s := suggestion(rep, ddl); s == nil || s.Hypo == "" || notUnique(s.Note) {
				var hypo, note string
				if s != nil {
					hypo, note = s.Hypo, s.Note
				}
				t.Errorf("suggestion %q: hypothetical index %q, note %q; want it tested with a hypothetical index and no refusal", ddl, hypo, note)
			}
		}
	case c.skips != "":
		want := fmt.Sprintf("a function %s that is not hypopg's stands in its schema %s; pgvigil calls none of them", c.skips, schema)
		if strings.Contains(c.skips, ", ") {
			want = fmt.Sprintf("functions %s that are not hypopg's stand in its schema %s; pgvigil calls none of them", c.skips, schema)
		}
		switch {
		case err != nil:
			t.Errorf("the run after the plant: error %v; want no error and skipped %q (no call made that could resolve to the plant)", err, want)
		case rep.Skipped != want || len(rep.Suggestions) != 0:
			t.Errorf("the run after the plant: skipped %q, %d suggestion(s); want skipped %q and none", rep.Skipped, len(rep.Suggestions), want)
		}
		if all := strings.Join(notes, " | "); notUnique(all) {
			t.Errorf("the run after the plant: a suggestion's note carries the server's answer to a call: %s", all)
		}
	case c.revoke != "":
		// EXECUTE taken from PUBLIC: the suggestion is tested and its missing size said in words
		s := suggestion(rep, ddls[0])
		switch {
		case err != nil || rep.Skipped != "" || s == nil || s.Hypo == "":
			t.Errorf("the run after the revoke: error %v, skipped %q, %d suggestion(s); want %q tested with no error", err, rep.Skipped, len(rep.Suggestions), ddls[0])
		case s.SizeBytes != nil:
			t.Errorf("the run after the revoke: estimated size %d read; want it not read (EXECUTE on %s taken from PUBLIC)", *s.SizeBytes, c.revoke)
		// the server's code, not its words: a server whose lc_messages is another language words the refusal its own way
		case !strings.HasPrefix(s.Note, sizeNote) || !strings.Contains(s.Note, "(SQLSTATE 42501)"):
			t.Errorf("the run after the revoke: note %q; want %q and the server's refusal (SQLSTATE 42501, insufficient privilege)", s.Note, sizeNote+"...")
		}
	default:
		// the calls reach the plants: each refusal said where its call was made
		if err != nil || rep.Skipped != "" {
			t.Fatalf("the run after the plant: error %v, skipped %q; want no error and no skip", err, rep.Skipped)
		}
		if len(rep.Suggestions) != len(ddls) {
			t.Fatalf("the run after the plant: %d suggestion(s); want %d (%q)", len(rep.Suggestions), len(ddls), ddls)
		}
		for _, ddl := range ddls {
			s := suggestion(rep, ddl)
			switch {
			case s == nil:
				t.Errorf("the run after the plant: no suggestion %q", ddl)
			case c.refused == refusedCreate && (s.Hypo != "" || !strings.HasPrefix(s.Note, "hypopg_create_index: ") || !notUnique(s.Note)):
				t.Errorf("suggestion %q: hypothetical index %q, note %q; want none made and the note 'hypopg_create_index: ...' with the server's 'is not unique'", ddl, s.Hypo, s.Note)
			case c.refused == refusedSize && (s.Hypo == "" || s.SizeBytes != nil || !strings.HasPrefix(s.Note, sizeNote) || !notUnique(s.Note)):
				t.Errorf("suggestion %q: hypothetical index %q, size read %t, note %q; want the index made, its size not read and the note %q with the server's 'is not unique'", ddl, s.Hypo, s.SizeBytes != nil, s.Note, sizeNote+"...")
			case c.refused == refusedReset && s.Hypo == "":
				t.Errorf("suggestion %q: no hypothetical index (note %q); want it made (only hypopg_reset meets the plant)", ddl, s.Note)
			}
		}
		if c.refused == refusedReset {
			// the run tests its suggestions in the index advisor's order: the second was costed after the first's
			// reset failed, so its own note and the run's note say so, and the run's end could not remove the indexes
			first, second := rep.Suggestions[0], rep.Suggestions[1]
			const after = "costed while a hypothetical index an earlier suggestion's test left stood (hypopg_reset failed): its costs and gain may count it"
			// both suggestions' resets failed: both named, in the run's order, and the first failure's answer between the
			// parentheses
			pre := "hypopg_reset failed after testing " + first.DDL + " | " + second.DDL + " (the first time: "
			if i := strings.Index(rep.Note, pre); i < 0 {
				t.Errorf("the run's note %q; want it to hold %q", rep.Note, pre)
			} else if first, _, closed := strings.Cut(rep.Note[i+len(pre):], "): "); !closed || !notUnique(first) {
				t.Errorf("the run's note %q; want the first failure's 'is not unique' between %q and its '): '", rep.Note, pre)
			}
			for _, w := range []string{
				second.DDL + " was then costed while a hypothetical index it left stood, so its costs and gain may count that index",
				"the run's hypothetical indexes were not removed at its end (hypopg_reset: ",
			} {
				if !strings.Contains(rep.Note, w) {
					t.Errorf("the run's note %q; want it to hold %q", rep.Note, w)
				}
			}
			if !notUnique(rep.Note) {
				t.Errorf("the run's note %q; want the server's 'is not unique' in it", rep.Note)
			}
			if !strings.Contains(second.Note, after) || strings.Contains(first.Note, after) {
				t.Errorf("the suggestions' notes: first %q, second %q; want %q on the second alone", first.Note, second.Note, after)
			}
		}
	}
}
