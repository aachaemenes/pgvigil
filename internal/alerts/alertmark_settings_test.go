package alerts

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestAlertMarkSettings (PGVIGIL_REPO_DSN; skipped without it): alert_mark carries its three function-level settings
// after a migrate. jit = off keeps the pass from compiling its statements; work_mem keeps pgaudit_rule_hits' sort of
// each AUTH_FAIL rule's failed-login lines in memory up to 64 MB; plan_cache_mode = force_generic_plan lets a session
// that runs the pass again (the pool hands its connections back) use the plans it already made in place of planning
// alert_findings again at each of the first six runs (and at every run when auto mode keeps custom plans). A later
// re-make of the function that drops one of them turns this row red. The function is read by its signature.
func TestAlertMarkSettings(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rp, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer rp.Close()
	if _, err := rp.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var cfg []string
	if err := pool.QueryRow(ctx, `SELECT coalesce(p.proconfig, '{}') FROM pg_proc p
		 WHERE p.oid = 'pgvigil.alert_mark(timestamptz, jsonb)'::regprocedure`).Scan(&cfg); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, c := range cfg {
		have[c] = true
	}
	for _, want := range []string{"jit=off", "work_mem=64MB", "plan_cache_mode=force_generic_plan"} {
		if !have[want] {
			t.Errorf("MARKSET: red - alert_mark lacks %s (its settings: %v)", want, cfg)
		}
	}
}

// TestAlertMarkReadsNamesFromFinding (PGVIGIL_REPO_DSN; skipped without it): alert_mark takes a failed sign-ins
// finding's sample_users and sample_dbs straight from pgvigil.alert_findings instead of reading pgvigil.pgaudit_rule_hits
// a second time per pass (0761, ALERT_MARK COST (a)). Red on a tree where alert_mark still queries pgaudit_rule_hits
// (its old CTE n) or where the finding views lack the trailing text[] columns; green once the names travel with the
// finding (including after a join with 0655, because the test checks the last two columns by attnum).
func TestAlertMarkReadsNamesFromFinding(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rp, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer rp.Close()
	if _, err := rp.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var def string
	if err := pool.QueryRow(ctx, `SELECT pg_get_functiondef('pgvigil.alert_mark(timestamptz, jsonb)'::regprocedure)`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	low := strings.ToLower(def)
	if strings.Contains(low, "pgaudit_rule_hits") {
		t.Errorf("MARKFINDING: red - pgvigil.alert_mark still references pgaudit_rule_hits in its definition")
	}
	for _, col := range []string{"sample_users", "sample_dbs"} {
		if !strings.Contains(low, col) {
			t.Errorf("MARKFINDING: red - pgvigil.alert_mark does not read %s from alert_findings", col)
		}
	}

	for _, view := range []string{"pgvigil.pgaudit_findings", "pgvigil.findings", "pgvigil.alert_findings"} {
		rows, err := pool.Query(ctx, `SELECT a.attname::text, format_type(a.atttypid, a.atttypmod)
			 FROM pg_attribute a
			WHERE a.attrelid = $1::regclass AND a.attnum > 0 AND NOT a.attisdropped
			ORDER BY a.attnum`, view)
		if err != nil {
			t.Fatalf("%s columns: %v", view, err)
		}
		var cols [][2]string
		for rows.Next() {
			var name, typ string
			if err := rows.Scan(&name, &typ); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			cols = append(cols, [2]string{name, typ})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if len(cols) < 2 ||
			cols[len(cols)-2] != [2]string{"sample_users", "text[]"} ||
			cols[len(cols)-1] != [2]string{"sample_dbs", "text[]"} {
			t.Errorf("MARKFINDING: red - %s does not end in (sample_users text[], sample_dbs text[]); got trailing %v", view, cols)
		}
	}
}
