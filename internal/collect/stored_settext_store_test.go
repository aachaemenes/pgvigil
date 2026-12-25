package collect

import (
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/plans"
)

// setTextMark is the marker in every covered setting's value the stored statement-text row plants.
const setTextMark = "pgvstm7"

// setTextCount is the rows of one instance whose statement text holds the marker, over every place the collector
// stores statement text: the statements' text and the monitor's, a vacuum's query (a session holding the xmin back is
// read from the activity text by a view, not stored apart), a log event,
// a plan, a schema object's definition and its changes, the DDL log, Performance Insights' text, a pg_cron command, the
// actions log and the activity text of the instance's samples.
const setTextCount = `
SELECT (SELECT count(*) FROM pgvigil.statement_text WHERE instance_id = $1 AND strpos(query, $2) > 0)
     + (SELECT count(*) FROM pgvigil.statements_monitor_total WHERE instance_id = $1 AND strpos(query, $2) > 0)
     + (SELECT count(*) FROM pgvigil.vacuum_sample WHERE instance_id = $1 AND strpos(query, $2) > 0)
     + (SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND (strpos(statement, $2) > 0 OR strpos(detail, $2) > 0))
     + (SELECT count(*) FROM pgvigil.plans WHERE instance_id = $1 AND (strpos(query, $2) > 0 OR strpos(plan_text, $2) > 0 OR strpos(plan::text, $2) > 0))
     + (SELECT count(*) FROM pgvigil.schema_objects WHERE instance_id = $1 AND strpos(definition, $2) > 0)
     + (SELECT count(*) FROM pgvigil.schema_changes WHERE instance_id = $1 AND (strpos(before, $2) > 0 OR strpos(after, $2) > 0))
     + (SELECT count(*) FROM pgvigil.schema_ddl_log WHERE instance_id = $1 AND strpos(statement, $2) > 0)
     + (SELECT count(*) FROM pgvigil.pi_sql WHERE instance_id = $1 AND (strpos(digest, $2) > 0 OR strpos(full_text, $2) > 0))
     + (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND strpos(command, $2) > 0)
     + (SELECT count(*) FROM pgvigil.job_runs WHERE instance_id = $1 AND (strpos(command, $2) > 0 OR strpos(return_message, $2) > 0))
     + (SELECT count(*) FROM pgvigil.actions_log WHERE instance_id = $1 AND strpos(statement, $2) > 0)
     + (SELECT count(*) FROM pgvigil.activity_sample a JOIN pgvigil.query_text q USING (query_hash) WHERE a.instance_id = $1 AND strpos(q.query, $2) > 0)`

// TestStoredStatementTextRewrite (PGVIGIL_REPO_DSN): v0.3.0's rows of every place the collector stores statement text,
// each holding a statement that sets a covered setting, for an instance under mask_settings on and one under off that
// shares an activity text with it. migrate's rewrite leaves the marker in no row of the first and every row of the
// second; it makes again the keys made from a changed text (an activity text's hash, its samples pointing at it; a log
// event's key, as the collector makes it for the same line now; a plan's digest key; a schema object's hashes); a
// second call changes nothing; and the activity text the off instance shares stays for it.
func TestStoredStatementTextRewrite(t *testing.T) {
	ctx, r, conn, on := storeForRows(t, "stored-settext-on")
	off, err := r.EnsureInstance(ctx, "stored-settext-off-"+time.Now().UTC().Format("150405.000"), "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dropStored(ctx, conn, off) })
	now := time.Now().UTC().Truncate(time.Second)
	for _, tb := range []string{"vacuum_sample", "log_events", "schema_changes", "schema_ddl_log", "activity_sample"} {
		if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition($1, $2)`, tb, now); err != nil {
			t.Fatal(err)
		}
	}
	set := "SET app.api_token = '" + setTextMark + "'"
	cfg := "SELECT set_config('app.secret_key', '" + setTextMark + "', false)"
	at := now.Add(-time.Hour)
	pr := plans.Row{Source: plans.AutoExplain, CapturedAt: at, Query: cfg, Format: "text", PlanText: "Result\n  Output: set_config('app.secret_key'::text, '" + setTextMark + "'::text, false)"}
	pr.PlanKey = plans.DigestKey(pr.Source, "app", pr.Query, pr.PlanText, at)
	var rawHash int64
	if err := conn.QueryRow(ctx, `SELECT hashtextextended($1, 0)`, set).Scan(&rawHash); err != nil {
		t.Fatal(err)
	}
	seed := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO pgvigil.statement_text (instance_id, queryid, first_seen, last_seen, query) VALUES ($1, 11, $2, $2, $3)`, []any{on, at, set}},
		{`INSERT INTO pgvigil.statements_monitor_total (instance_id, dbid, userid, queryid, toplevel, first_bucket, query) VALUES ($1, 1, 10, 11, true, $2, $3)`, []any{on, at, set}},
		{`INSERT INTO pgvigil.vacuum_sample (instance_id, snapshot_at, kind, pid, query) VALUES ($1, $2, 'vacuum', 4, $3)`, []any{on, now, set + "; VACUUM t"}},
		{`INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key, statement) VALUES ($1, $2, 'slow', 9, 'serverlog:f', 'rawkey', $3)`, []any{on, at, set}},
		{`INSERT INTO pgvigil.plans (instance_id, plan_key, source, first_seen, captured_at, format, plan_text, query, datname) VALUES ($1, $2, 'auto_explain', $3, $3, 'text', $4, $5, 'app')`, []any{on, pr.PlanKey, at, pr.PlanText, pr.Query}},
		{`INSERT INTO pgvigil.schema_objects (instance_id, dbid, kind, identity, hash, def_hash, first_seen, snapshot_at, definition)
		   VALUES ($1, 1, 'function', 'public.f()', 'rawhash', 'rawdefhash', $2, $2, $3)`, []any{on, at, "function f() language sql set search_path=app, app.api_token=" + setTextMark + " body sha256:0123456789abcdef"}},
		{`INSERT INTO pgvigil.schema_changes (instance_id, snapshot_at, dbid, kind, identity, change, attribute, before, after)
		   VALUES ($1, $2, 1, 'function', 'public.f()', 'changed', 'definition', 'function f() language sql', $3)`, []any{on, now, "function f() language sql set app.api_token=" + setTextMark}},
		{`INSERT INTO pgvigil.schema_ddl_log (instance_id, snapshot_at, dbid, log_id, statement) VALUES ($1, $2, 1, 1, $3)`, []any{on, now, "ALTER FUNCTION f() SET app.api_token = '" + setTextMark + "'"}},
		{`INSERT INTO pgvigil.pi_sql (instance_id, tokenized_id, digest, full_text, first_seen, last_seen) VALUES ($1, 't1', $2, $2, $3, $3)`, []any{on, set, at}},
		{`INSERT INTO pgvigil.jobs (instance_id, scheduler, job_id, snapshot_at, command, first_seen) VALUES ($1, 'pg_cron', 1, $2, $3, $2)`, []any{on, at, cfg}},
		{`INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, command, status, return_message, start_time, end_time, snapshot_at)
		   VALUES ($1, 'pg_cron', 1, 1, $2, 'failed', $3, $4, $4, $4)`, []any{on, cfg, "ERROR: x\nSTATEMENT: " + set, at}},
		{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, statement)
		   VALUES ($1, 'x', $2, 'u', 'explain_analyze', 0, 'r', 'done', $3)`, []any{on, at, cfg}},
		{`INSERT INTO pgvigil.query_text (query_hash, first_seen, last_seen, query) VALUES ($1, $2, $2, $3)`, []any{rawHash, at, set}},
		{`INSERT INTO pgvigil.activity_sample (instance_id, snapshot_at, pid, query_hash) VALUES ($1, $2, 4, $3), ($4, $2, 5, $3)`, []any{on, now, rawHash, off}},
	}
	for _, s := range seed {
		if _, err := conn.Exec(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("seed: %v (%.60s)", err, s.sql)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM pgvigil.activity_sample WHERE instance_id = ANY ($1)`, `DELETE FROM pgvigil.vacuum_sample WHERE instance_id = ANY ($1)`,
			`DELETE FROM pgvigil.log_events WHERE instance_id = ANY ($1)`, `DELETE FROM pgvigil.schema_changes WHERE instance_id = ANY ($1)`,
			`DELETE FROM pgvigil.schema_ddl_log WHERE instance_id = ANY ($1)`, `DELETE FROM pgvigil.statement_text WHERE instance_id = ANY ($1)`,
			`DELETE FROM pgvigil.actions_log WHERE instance_id = ANY ($1)`} {
			_, _ = conn.Exec(ctx, q, []int{on, off})
		}
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.query_text q WHERE strpos(q.query, $1) > 0 OR q.query = $2`, setTextMark, "SET app.api_token = <masked>")
	})
	count := func(id int) int64 {
		var n int64
		if err := conn.QueryRow(ctx, setTextCount, id, setTextMark).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	seeded := count(on)
	w, err := RewriteStored(ctx, conn, on, config.Instance{QueryText: "full", MaskSettings: "on"})
	if err != nil {
		t.Fatalf("SETSTORED: red - the rewrite failed: %v", err)
	}
	t.Logf("SETSTORED: seeded %d rows with the marker; the rewrite %+v; rows left %d; the off instance's %d", seeded, w, count(on), count(off))
	if n := count(on); n != 0 {
		t.Errorf("SETSTORED: red - the marker stands in %d rows of the instance under on (of %d seeded), want 0", n, seeded)
	}
	if n := count(off); n != 1 {
		t.Errorf("SETSTORED: red - the off instance's shared activity text holds the marker in %d rows, want 1 (kept for it)", n)
	}
	masked, _ := maskCoveredSettings(set)
	var hash int64
	_ = conn.QueryRow(ctx, `SELECT query_hash FROM pgvigil.activity_sample WHERE instance_id = $1`, on).Scan(&hash)
	if hash != textHash(masked) {
		t.Errorf("SETSTORED: red - the on instance's sample points at %d, want the masked text's hash %d", hash, textHash(masked))
	}
	var key string
	_ = conn.QueryRow(ctx, `SELECT event_key FROM pgvigil.log_events WHERE instance_id = $1`, on).Scan(&key)
	// the mask changes the slow event's statement: its key is made again over the stored time, pid and the masked
	// texts (the store keeps no first line); never the raw key
	pid := int32(9)
	if want := storedEventKey("slow", "serverlog:f", at, &pid, &masked, nil); key == "rawkey" || key != want {
		t.Errorf("SETSTORED: red - the stored event key %q is not made again over the masked text (%s)", key, want)
	}
	var pk, oh, odh string
	_ = conn.QueryRow(ctx, `SELECT plan_key FROM pgvigil.plans WHERE instance_id = $1`, on).Scan(&pk)
	_ = conn.QueryRow(ctx, `SELECT hash, def_hash FROM pgvigil.schema_objects WHERE instance_id = $1`, on).Scan(&oh, &odh)
	if pk == pr.PlanKey || oh == "rawhash" || odh == "rawdefhash" {
		t.Errorf("SETSTORED: red - a key made from the unmasked text stays: plan %q, object hash %q, definition hash %q", pk, oh, odh)
	}
	again, err := RewriteStored(ctx, conn, on, config.Instance{QueryText: "full", MaskSettings: "on"})
	if err != nil || again.Total() != 0 {
		t.Errorf("SETSTORED: red - the second call changed %+v (err %v), want 0 rows", again, err)
	}
}
