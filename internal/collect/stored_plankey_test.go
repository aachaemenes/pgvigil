package collect

import (
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/plans"
)

// TestStoredPlanKeyRemadeWhateverItWasMadeFrom (PGVIGIL_REPO_DSN): the two stored plan shapes whose digest key is not
// the digest of their stored columns - a text-format auto_explain plan built by plans.FromLogMessage (its key is over
// the whole body, Query Text line included, and its plan_text is the nodes alone) and an Explain-door plan (its key is
// over a nanosecond time, its captured_at stored in microseconds) - each holding a covered setting's value, stored as
// v0.3.0 stored them. migrate's rewrite under mask_settings on masks each and makes its key again from what it stores:
// the key is no longer the raw one, and it is the digest of the stored columns.
func TestStoredPlanKeyRemadeWhateverItWasMadeFrom(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "stored-plankey")
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	text, ok := plans.FromLogMessage(at, "app", "u",
		"duration: 1.000 ms  plan:\n\tQuery Text: SET app.tenant_key = 'pgvplk1'; SELECT 1\n\tResult  (cost=0.00..0.01 rows=1 width=4)")
	if !ok || text.Format != "text" || text.Query == "" {
		t.Fatalf("PLANKEY: the log message did not build a text plan with its query (%v %q %q)", ok, text.Format, text.Query)
	}
	door := plans.Build(plans.ExplainAnalyze, time.Now().Add(-30*time.Minute).Add(123*time.Nanosecond), "", "app",
		"SELECT set_config('app.api_token', 'pgvplk2', false)",
		`[{"Plan": {"Node Type": "Result", "Output": ["set_config('app.api_token'::text, 'pgvplk2'::text, false)"]}}]`)
	if door.CapturedAt.Nanosecond()%1000 == 0 {
		t.Fatalf("PLANKEY: the door's time holds no nanoseconds: the row proves nothing")
	}
	raw := map[string]string{}
	for _, r := range []plans.Row{text, door} {
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.plans (instance_id, plan_key, source, first_seen, captured_at, format, plan_text, query, datname, plan)
		       VALUES ($1, $2, $3, $4, $4, $5, $6, $7, $8, nullif($9, '')::jsonb)`,
			id, r.PlanKey, string(r.Source), r.CapturedAt, r.Format, r.PlanText, r.Query, r.Datname, string(r.Plan)); err != nil {
			t.Fatal(err)
		}
		raw[string(r.Source)] = r.PlanKey
	}
	if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"}); err != nil {
		t.Fatal(err)
	}
	rows, err := conn.Query(ctx, `SELECT source, plan_key, coalesce(datname, ''), coalesce(query, ''), plan_text, captured_at FROM pgvigil.plans WHERE instance_id = $1`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var src, key, dat, q, pt string
		var cat time.Time
		if err := rows.Scan(&src, &key, &dat, &q, &pt, &cat); err != nil {
			t.Fatal(err)
		}
		seen++
		want := plans.DigestKey(plans.Source(src), dat, q, pt, cat)
		switch {
		case key == raw[src]:
			t.Errorf("PLANKEY %s: red - the stored key is the raw one (%s): it was made over the unmasked text and stays", src, key)
		case key != want:
			t.Errorf("PLANKEY %s: red - the stored key %s is not the digest of the stored columns (%s)", src, key, want)
		}
	}
	if seen != 2 {
		t.Errorf("PLANKEY: %d plans read back, want 2", seen)
	}
}
