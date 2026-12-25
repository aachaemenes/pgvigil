package repo

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestOlderWritersOnAStore (PGVIGIL_REPO_DSN, migrated here; skipped without it): 0763 over 0062_rewrite_stored_text.sql.
// A writer that names no migration (every release before v0.3.2) or one older than the repository's newest (v0.3.2 after
// this release's migrate) stores nothing through ensure_instance, import_plans or a statement row of
// import_actions_log, each refusal one OlderWriterRefused tells; its cancel row is still written, since the cancel was
// made. This binary's own writes go through, for both engines and as the collector's role, and a plan it imports is
// stored: the row the upgrade from v0.3.2 would lose.
func TestOlderWritersOnAStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	latest, err := LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	const v032 = "0062_subscription_state.sql" // v0.3.2's newest file, the name its writes carry
	sfx := time.Now().UnixNano() % 1000000000
	pg, ms := fmt.Sprintf("pgv-t-writers-pg-%d", sfx), fmt.Sprintf("pgv-t-writers-ms-%d", sfx)
	refusedName := fmt.Sprintf("pgv-t-writers-no-%d", sfx)
	defer func() {
		_, _ = r.pool.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE name = ANY ($1)`, []string{pg, ms, refusedName})
	}()
	count := func(q string, args ...any) (n int) {
		t.Helper()
		if err := r.pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// W1 this binary's own calls, both engines; a name keeps its engine
	pgID, err := r.EnsureInstance(ctx, pg, "onprem", "18.0", 180000, false, nil)
	if err != nil {
		t.Fatalf("W1: red - this binary's PostgreSQL instance: %v", err)
	}
	if _, err := r.EnsureInstanceEngine(ctx, "sqlserver", ms, "sqlserver", "16.0", 160000, false, nil); err != nil {
		t.Errorf("W1: red - this binary's SQL Server instance: %v", err)
	}
	if _, err := r.EnsureInstance(ctx, ms, "onprem", "18.0", 180000, false, nil); err == nil || !strings.Contains(err.Error(), "already stored as engine sqlserver") {
		t.Errorf("W1: red - a SQL Server's name as PostgreSQL: %v; want 0063's refusal", err)
	}

	// W2 ensure_instance of an older writer: refused, no row
	for _, c := range []struct {
		label, call string
		args        []any
	}{
		{"no name, six arguments (v0.3.0, v0.3.1)", `SELECT pgvigil.ensure_instance($1, 'onprem', '18.0', 180000, false, '{}'::text[])`, []any{refusedName}},
		{"v0.3.2's name", `SELECT pgvigil.ensure_instance($1, 'onprem', '18.0', 180000, false, '{}'::text[], 'postgres', $2::text)`, []any{refusedName, v032}},
		{"a null name", `SELECT pgvigil.ensure_instance($1, 'onprem', '18.0', 180000, false, '{}'::text[], 'postgres', NULL::text)`, []any{refusedName}},
	} {
		if _, err := r.pool.Exec(ctx, c.call, c.args...); !OlderWriterRefused(err) {
			t.Errorf("W2 %s: red - %v; want the older writer's refusal", c.label, err)
		}
	}
	if n := count(`SELECT count(*) FROM pgvigil.instances WHERE name = $1`, refusedName); n != 0 {
		t.Errorf("W2: red - %d instance row(s) of a refused writer; want 0", n)
	}

	// W3 a plan: an older writer's refused, this binary's stored through Import, as the collector stores one
	at := time.Now().UTC().Truncate(time.Second)
	plan := func(key string) []map[string]any {
		return []map[string]any{{"plan_key": key, "source": "auto_explain", "captured_at": at, "query": "SELECT 1", "format": "text",
			"plan_text": "Result  (cost=0.00..0.01 rows=1 width=4)"}}
	}
	const oldPlan = `[{"plan_key": "w3-old", "source": "auto_explain", "format": "text", "plan_text": "Result"}]`
	if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_plans($1, now(), $2::jsonb)`, pgID, oldPlan); !OlderWriterRefused(err) {
		t.Errorf("W3 three arguments: red - %v; want the older writer's refusal", err)
	}
	if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_plans($1, now(), $2::jsonb, $3::text)`, pgID, oldPlan, v032); !OlderWriterRefused(err) {
		t.Errorf("W3 v0.3.2's name: red - %v; want the older writer's refusal", err)
	}
	if err := r.Import(ctx, pgID, "plans", at, plan("w3-own")); err != nil {
		t.Errorf("W3: red - this binary's plan: %v", err)
	}
	if n := count(`SELECT count(*) FROM pgvigil.plans WHERE instance_id = $1`, pgID); n != 1 {
		t.Errorf("W3: red - %d plan(s) stored; want this binary's one", n)
	}

	// W4 the actions log: an older serve's cancel row is written, its statement rows are not; this binary's
	// hypothetical-index row is stored with no pid (0078)
	row := func(action, more string) string {
		return fmt.Sprintf(`[{"instance_name": %q, "ui_user": "w4", "action": %q, "pid": 0, "reason": "the older writers' test", "outcome": "refused"%s}]`, pg, action, more)
	}
	if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_actions_log($1, now(), $2::jsonb)`, pgID, row("cancel", "")); err != nil {
		t.Errorf("W4: red - an older serve's cancel row: %v; want it written", err)
	}
	for _, a := range []string{"explain_analyze", "hypo_index", "cancel"} {
		if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_actions_log($1, now(), $2::jsonb)`, pgID, row(a, `, "statement": "SELECT 1"`)); !OlderWriterRefused(err) {
			t.Errorf("W4 %s with a statement: red - %v; want the older writer's refusal", a, err)
		}
	}
	// v0.3.2's serve names its migration: its ask (an empty payload) is refused, so it makes no action; a statement row
	// is refused; the row of a cancel it had already made is written
	for label, payload := range map[string]string{
		"the ask": `[]`, "a cancel with a statement": row("cancel", `, "statement": "SELECT 1"`),
		"explain_analyze": row("explain_analyze", ""), "hypo_index": row("hypo_index", ""), "no object": `["x"]`,
	} {
		if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_actions_log($1, now(), $2::jsonb, $3::text)`, pgID, payload, v032); !OlderWriterRefused(err) {
			t.Errorf("W4 v0.3.2's name, %s: red - %v; want the older writer's refusal", label, err)
		}
	}
	if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_actions_log($1, now(), $2::jsonb, $3::text)`, pgID, row("terminate", ""), v032); err != nil {
		t.Errorf("W4: red - the row of a terminate v0.3.2's serve had made: %v; want it written", err)
	}
	if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_actions_log($1, now(), $2::jsonb, $3::text)`, pgID, row("hypo_index", `, "statement": "CREATE INDEX ON t (a)"`), latest); err != nil {
		t.Errorf("W4: red - this binary's hypothetical-index row: %v", err)
	}
	if n := count(`SELECT count(*) FROM pgvigil.actions_log WHERE instance_id = $1`, pgID); n != 3 {
		t.Errorf("W4: red - %d actions-log row(s); want 3, the older serves' cancel and terminate and this binary's row", n)
	}
	if n := count(`SELECT count(*) FROM pgvigil.actions_log WHERE instance_id = $1 AND action = 'hypo_index' AND pid IS NULL AND statement IS NOT NULL`, pgID); n != 1 {
		t.Errorf("W4: red - %d hypothetical-index row(s) with a statement and no pid; want 1", n)
	}

	// W5 the collector's role: the doors stand open to it (apply_roles ran after them) and refuse in the same words
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE pgvigil_collector`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', '18.0', 180000, false, '{}'::text[], 'postgres', $2::text)`, pg, latest); err != nil {
		t.Fatalf("W5: red - ensure_instance as the collector's role: %v", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pgvigil.import_plans($1, now(), '[]'::jsonb, $2::text)`, pgID, latest); err != nil {
		t.Fatalf("W5: red - import_plans as the collector's role: %v", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pgvigil.import_actions_log($1, now(), '[]'::jsonb, $2::text)`, pgID, latest); err != nil {
		t.Fatalf("W5: red - import_actions_log as the collector's role: %v", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', '18.0', 180000, false, '{}'::text[])`, refusedName); !OlderWriterRefused(err) {
		t.Errorf("W5: red - the six-argument ensure_instance as the collector's role: %v; want the older writer's refusal", err)
	}

	// W6 no layer of v0.3.2's subscription wrapper is left behind
	if n := count(`SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'pgvigil' AND p.proname = 'import_replication_pre0062'`); n != 0 {
		t.Errorf("W6: red - import_replication_pre0062 still stands")
	}
}
