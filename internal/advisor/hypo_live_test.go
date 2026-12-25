//go:build !windows

package advisor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/jackc/pgx/v5"
)

// TestAdvisorHypoLive: on the server PGVIGIL_CPATH_HYPO_DSN names (a superuser's keyword string on a server of the
// run's own whose shared_preload_libraries holds pg_qualstats with pg_qualstats.sample_rate 1, and where hypopg,
// pg_qualstats, pg_trgm and citext can be made), a throwaway database holds pg_trgm, citext, hypopg, pg_qualstats and
// pg_stat_statements in public and a table filtered four ways, each statement sent with its constants in its text (so
// pg_qualstats' example of it can be planned below PostgreSQL 16): an equality on an integer column with no index (a
// btree, which hypopg makes), an equality on a citext column (citext_ops, citext's default btree class), a '~<~' on
// the same column (an operator of citext_pattern_ops alone, a btree class of citext in public that is not the type's
// default, so pg_qualstats names it without its schema in its suggestion) and a LIKE '%...%' on a text column
// (pg_trgm's; hypopg makes no GIN or GiST index). Every case is required, never 'not proven': a btree suggestion made
// into a hypothetical index, a statement planned after it with the index read, the citext_pattern_ops suggestion made
// under the login's path, no statement of a suggestion made into a hypothetical index with a cost before it and none
// after, and no suggestion with statements left unmade for any reason but hypopg's own refusal of its access method
// (hypopg makes btree indexes alone).
//
// Beside it, on the same server: the premises of the advisor's savepoint form read in one session (an index made in a
// savepoint that is rolled back to stays in hypopg's list, and the lock the create took on the table goes with the
// rollback); a second session's ALTER TABLE on the suggestions' table between two suggestions of one run, under a
// short lock_timeout; and a run that fails right after a create, on a connection the test keeps (standing in for the
// next client a transaction pooler hands that backend to): no hypothetical index and no named prepared statement of
// the run are left on it. Where PGVIGIL_CPATH_HYPO_POOLER names a PgBouncer in front of the same server (transaction
// mode, one server connection, both timeouts tracked, every client sent on as the superuser), the same aborted run
// goes through it and a second client of the pooler, shown by pg_backend_pid to be given the run's own server
// session, finds neither.
func TestAdvisorHypoLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_CPATH_HYPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_CPATH_HYPO_DSN not set: nothing of this test ran")
	}
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("PGVIGIL_CPATH_HYPO_DSN: %v", err)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	db, mon, pw := "pch_"+key, "pch_mon_"+key, "pch"+key
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel) // registered first, so it runs after the teardown below
	adminOn := func(on string) *pgx.Conn {
		t.Helper()
		cfg := admin.Copy()
		if on != "" {
			cfg.Database = on
		}
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatalf("the lab's admin connect: %v", err)
		}
		return conn
	}
	exec := func(on string, stmts ...string) {
		t.Helper()
		conn := adminOn(on)
		defer func() { _ = conn.Close(ctx) }()
		for _, s := range stmts {
			if _, err := conn.Exec(ctx, s); err != nil {
				t.Fatalf("the lab: %s: %v", s, err)
			}
		}
	}
	exec("", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor`, mon, pw), fmt.Sprintf(`CREATE DATABASE %s`, db))
	t.Cleanup(func() {
		exec("", fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, db), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, mon))
	})
	exec(db, `CREATE EXTENSION pg_trgm`, `CREATE EXTENSION citext`, `CREATE EXTENSION hypopg`, `CREATE EXTENSION pg_qualstats`,
		`CREATE EXTENSION pg_stat_statements`,
		`CREATE TABLE public.people (id int PRIMARY KEY, name text NOT NULL, grp int NOT NULL, tag public.citext NOT NULL)`,
		`INSERT INTO public.people SELECT g, md5(g::text), g % 5000, 'Tag' || (g % 5000) FROM generate_series(1, 200000) g`,
		`ANALYZE public.people`,
		fmt.Sprintf(`GRANT SELECT ON public.people TO %s`, mon))
	monDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, mon, pw, db)
	mcfg, err := pgx.ParseConfig(monDSN)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	simple := pgx.QueryExecModeSimpleProtocol

	// the predicates pg_qualstats samples, run as the monitoring login so the statements are its own, each with its
	// constant in the text the server receives
	mc, err := pgx.ConnectConfig(ctx, mcfg)
	if err != nil {
		t.Fatalf("the login's connect: %v", err)
	}
	for i := 0; i < 20; i++ {
		for _, q := range []string{
			fmt.Sprintf(`SELECT count(*) FROM public.people WHERE name LIKE '%%%02x%%'`, i),
			fmt.Sprintf(`SELECT count(*) FROM public.people WHERE grp = %d`, i*97),
			fmt.Sprintf(`SELECT count(*) FROM public.people WHERE tag = 'tag%d'::public.citext`, i*89),
			`SELECT count(*) FROM public.people WHERE tag ~<~ 'Tag1'::public.citext`,
		} {
			var n int
			if err := mc.QueryRow(ctx, q, simple).Scan(&n); err != nil {
				t.Fatalf("a predicate: %s: %v", q, err)
			}
		}
	}

	// the premises of the savepoint form, read in one session of the login: an index made inside a savepoint that is
	// then rolled back to is still in hypopg's list, and the lock its create took on the table is gone with the rollback
	locksSQL := `SELECT count(*) FROM pg_catalog.pg_locks WHERE pid = pg_catalog.pg_backend_pid() AND relation = 'public.people'::pg_catalog.regclass`
	ptx, err := mc.Begin(ctx)
	if err != nil {
		t.Fatalf("the probe's begin: %v", err)
	}
	var held, kept, left int
	for _, s := range []string{`SAVEPOINT probe`, `SELECT * FROM public.hypopg_create_index('CREATE INDEX ON public.people (grp)')`} {
		if _, err := ptx.Exec(ctx, s, simple); err != nil {
			t.Fatalf("the probe: %s: %v", s, err)
		}
	}
	if err := ptx.QueryRow(ctx, locksSQL, simple).Scan(&held); err != nil {
		t.Fatalf("the probe's lock read: %v", err)
	}
	if _, err := ptx.Exec(ctx, `ROLLBACK TO SAVEPOINT probe`, simple); err != nil {
		t.Fatalf("the probe's rollback to the savepoint: %v", err)
	}
	if err := ptx.QueryRow(ctx, `SELECT count(*) FROM public.hypopg()`, simple).Scan(&kept); err != nil {
		t.Fatalf("the probe's list read: %v", err)
	}
	if err := ptx.QueryRow(ctx, locksSQL, simple).Scan(&left); err != nil {
		t.Fatalf("the probe's lock read: %v", err)
	}
	_ = ptx.Rollback(ctx)
	if _, err := mc.Exec(ctx, `SELECT public.hypopg_reset()`, simple); err != nil {
		t.Fatalf("the probe's reset: %v", err)
	}
	_ = mc.Close(ctx)
	t.Logf("PROBE the savepoint form: after the create %d lock(s) of the session on the table; after ROLLBACK TO the savepoint %d hypothetical index(es) listed, %d lock(s)", held, kept, left)
	if kept != 1 {
		t.Errorf("a hypothetical index made in a savepoint did not outlive ROLLBACK TO it (hypopg() lists %d): the rollback form does not hold here", kept)
	}
	if left != 0 {
		t.Errorf("ROLLBACK TO the savepoint left %d lock(s) of the session on the table its create named", left)
	}

	// between two suggestions of one run, a second session's ALTER TABLE on the suggestions' table (ACCESS EXCLUSIVE)
	// under a short lock_timeout: it must not wait behind the run
	alters := []string{}
	testHooks.afterSuggestion = func(pgx.Tx) error {
		conn := adminOn(db)
		defer func() { _ = conn.Close(ctx) }()
		res := "taken"
		tx, err := conn.Begin(ctx)
		if err == nil {
			for _, s := range []string{`SET LOCAL lock_timeout = '500ms'`, `ALTER TABLE public.people ADD COLUMN pch_probe int`} {
				if _, err = tx.Exec(ctx, s); err != nil {
					break
				}
			}
			_ = tx.Rollback(ctx)
		}
		if err != nil {
			res = err.Error()
		}
		alters = append(alters, res)
		return nil
	}
	t.Cleanup(func() { testHooks.afterSuggestion = nil })
	rep, err := Run(ctx, monDSN, nil, "", Options{MinFilter: 1, MinSelectivity: 1})
	testHooks.afterSuggestion = nil
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.Skipped != "" {
		t.Fatalf("Run skipped: %q", rep.Skipped)
	}
	for i, a := range alters {
		t.Logf("after suggestion %d of %d, a second session's ALTER TABLE under lock_timeout 500ms: %s", i+1, len(rep.Suggestions), a)
		if a != "taken" {
			t.Errorf("after suggestion %d a second session's ALTER TABLE on the suggestions' table waited behind the run: %s", i+1, a)
		}
	}

	// the operator classes of the extensions in public that a suggestion can name without their schema
	publicOps := []string{"citext_pattern_ops", "citext_ops", "gin_trgm_ops", "gist_trgm_ops"}
	made, used, patSeen, patMade := 0, 0, 0, 0
	for _, s := range rep.Suggestions {
		t.Logf("suggestion %q: hypothetical %q, note %q, %d statement(s)", s.DDL, s.Hypo, s.Note, len(s.Queries))
		low := strings.ToLower(s.DDL)
		for _, op := range publicOps {
			if strings.Contains(s.DDL, " "+op) && strings.Contains(s.Note, "operator class") && strings.Contains(s.Note, "does not exist") {
				t.Errorf("the %s suggestion was refused for its operator class: %q", op, s.Note)
			}
		}
		if strings.Contains(s.DDL, " citext_pattern_ops") {
			patSeen++
			if s.Hypo != "" {
				patMade++
			} else {
				t.Errorf("the citext_pattern_ops suggestion was not made into a hypothetical index under the login's path: %q, note %q", s.DDL, s.Note)
			}
		}
		if (!strings.Contains(low, " using ") || strings.Contains(low, " using btree")) && s.Hypo == "" {
			t.Errorf("a btree suggestion was not made into a hypothetical index (hypopg makes btree indexes): %q, note %q", s.DDL, s.Note)
		}
		// the 'planned before and not after' check below holds only where the index was made; a suggestion with
		// statements that was not made for any other reason than hypopg's refusal of its access method (a path that
		// could not be set, a create that failed otherwise, a scan error) is a failure of its own
		if s.Hypo == "" && len(s.Queries) > 0 && (!strings.Contains(s.Note, "hypopg: access method") || !strings.Contains(s.Note, "is not supported")) {
			t.Errorf("suggestion %q was not made into a hypothetical index, and its note is not hypopg's refusal of its access method: %q", s.DDL, s.Note)
		}
		if s.Hypo != "" {
			made++
		}
		for _, q := range s.Queries {
			t.Logf("  statement %d: cost before %v, after %v, uses the index %v, note %q", q.QueryID, hypoCost(q.CostBefore), hypoCost(q.CostAfter), q.Used, q.Note)
			if q.CostAfter != nil && q.Used {
				used++
			}
			// only where the index was made: a suggestion hypopg refused (a GIN index) has no plan after by design
			if s.Hypo != "" && q.CostBefore != nil && q.CostAfter == nil {
				t.Errorf("statement %d of %q was planned before the hypothetical index and not after it: note %q", q.QueryID, s.DDL, q.Note)
			}
		}
	}
	switch {
	case len(rep.Suggestions) == 0:
		t.Errorf("pg_qualstats suggested no index here: the cases this row is for did not arise")
	case made == 0:
		t.Errorf("%d suggestion(s), none made into a hypothetical index (their notes above)", len(rep.Suggestions))
	case used == 0:
		t.Errorf("%d made, no statement planned after one with the index read: the index's life through costUnder's savepoints is not shown", made)
	default:
		t.Logf("a hypothetical index lived through costUnder's savepoints: %d made, %d statement(s) planned with one read", made, used)
	}
	if patSeen == 0 {
		t.Errorf("no suggestion names citext_pattern_ops (the '~<~' predicate's class, not citext's default): the case this row is for did not arise")
	} else if patMade > 0 {
		t.Logf("an operator class in public that is not the type's default, named without its schema: %d of %d suggestion(s) made under the login's path", patMade, patSeen)
	}

	// a run that fails right after a create, on a connection the test keeps: the same backend afterwards holds no
	// hypothetical index and no named prepared statement of the run
	o := Options{MinFilter: 1, MinSelectivity: 1}.withDefaults()
	cfg, err := connConfig(monDSN, "", o)
	if err != nil {
		t.Fatalf("connConfig: %v", err)
	}
	conn, err := pgdsn.Connect(ctx, cfg)
	if err != nil {
		t.Fatalf("the kept connection: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var prep0, prep1, hypoLeft int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_prepared_statements`, simple).Scan(&prep0); err != nil {
		t.Fatalf("the prepared statements before: %v", err)
	}
	testHooks.afterCreate = func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1/0`); err != nil {
			return fmt.Errorf("the test's abort right after a create: %w", err)
		}
		return errors.New("the test's abort right after a create did not fail")
	}
	t.Cleanup(func() { testHooks.afterCreate = nil })
	_, rerr := runOn(ctx, conn, Report{Suggestions: []Suggestion{}}, o)
	testHooks.afterCreate = nil
	if rerr == nil || !strings.Contains(rerr.Error(), "the test's abort") {
		t.Errorf("the run did not stop at the abort after a create: %v", rerr)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM public.hypopg()`, simple).Scan(&hypoLeft); err != nil {
		t.Fatalf("the hypothetical indexes after: %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_prepared_statements`, simple).Scan(&prep1); err != nil {
		t.Fatalf("the prepared statements after: %v", err)
	}
	t.Logf("a run aborted right after a create (%v): the backend then holds %d hypothetical index(es), %d named prepared statement(s) (%d before the run)", rerr, hypoLeft, prep1, prep0)
	if hypoLeft != 0 {
		t.Errorf("%d hypothetical index(es) of the aborted run are left on the backend: the next client of that server connection plans with them", hypoLeft)
	}
	if prep1 > prep0 {
		t.Errorf("the run left %d named prepared statement(s) on the backend", prep1-prep0)
	}

	// the same through a pooler (PGVIGIL_CPATH_HYPO_POOLER, 'host=... port=...': PgBouncer in transaction mode in front
	// of this server, ONE server connection in the pool, statement_timeout and lock_timeout tracked, every client sent
	// on as this server's superuser): the aborted run on a client of the pooler, then ANOTHER client of the pooler, given
	// the run's own server session (pg_backend_pid read on both sides), finds no hypothetical index and no named
	// prepared statement of the run - what an application's session handed that server connection next would meet
	if pa := os.Getenv("PGVIGIL_CPATH_HYPO_POOLER"); pa != "" {
		pdsn := fmt.Sprintf("%s user=postgres dbname=%s sslmode=disable", pa, db)
		pcfg, err := connConfig(pdsn, "", o)
		if err != nil {
			t.Fatalf("connConfig through the pooler: %v", err)
		}
		pconn, err := pgdsn.Connect(ctx, pcfg)
		if err != nil {
			t.Fatalf("the advisor's connect through the pooler: %v", err)
		}
		defer func() { _ = pconn.Close(ctx) }()
		next, err := pgx.Connect(ctx, pdsn)
		if err != nil {
			t.Fatalf("the next client's connect through the pooler: %v", err)
		}
		defer func() { _ = next.Close(ctx) }()
		var pidRun, pidNext, pprep0, pprep1, phypo int
		if err := pconn.QueryRow(ctx, `SELECT pg_catalog.pg_backend_pid()`, simple).Scan(&pidRun); err != nil {
			t.Fatalf("the run's server session through the pooler: %v", err)
		}
		if err := next.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_prepared_statements`, simple).Scan(&pprep0); err != nil {
			t.Fatalf("the prepared statements through the pooler before: %v", err)
		}
		testHooks.afterCreate = func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT 1/0`); err != nil {
				return fmt.Errorf("the test's abort right after a create: %w", err)
			}
			return errors.New("the test's abort right after a create did not fail")
		}
		_, prerr := runOn(ctx, pconn, Report{Suggestions: []Suggestion{}}, o)
		testHooks.afterCreate = nil
		if prerr == nil || !strings.Contains(prerr.Error(), "the test's abort") {
			t.Errorf("through the pooler, the run did not stop at the abort after a create: %v", prerr)
		}
		if err := next.QueryRow(ctx, `SELECT pg_catalog.pg_backend_pid(), (SELECT count(*) FROM public.hypopg()),
		       (SELECT count(*) FROM pg_catalog.pg_prepared_statements)`, simple).Scan(&pidNext, &phypo, &pprep1); err != nil {
			t.Fatalf("the next client through the pooler: %v", err)
		}
		t.Logf("through PgBouncer: the run's server session %d, the next client's %d; it holds %d hypothetical index(es), %d named prepared statement(s) (%d before the run) after a run aborted right after a create (%v)",
			pidRun, pidNext, phypo, pprep1, pprep0, prerr)
		if pidNext != pidRun {
			t.Fatalf("the pooler gave the next client server session %d, not the run's %d: this row shows nothing (the pool is not one server connection)", pidNext, pidRun)
		}
		if phypo != 0 {
			t.Errorf("through the pooler, %d hypothetical index(es) of the aborted run are left on the server session its next client gets", phypo)
		}
		if pprep1 > pprep0 {
			t.Errorf("through the pooler, the run left %d named prepared statement(s) on the server session its next client gets", pprep1-pprep0)
		}
	}
}

func hypoCost(f *float64) any {
	if f == nil {
		return nil
	}
	return *f
}
