package collect

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// TestStoredSetTextCost prints the time of the statement-text rewrite over the two big places at a named size
// (PGVIGIL_SETTEXT_ROWS rows in statement_text and as many in log_events for one instance, 100,000 each when unset; one
// row in a hundred sets a covered setting, the rest hold 'set' elsewhere so the prefilter passes them too - the costly
// case; PGVIGIL_REPO_DSN). The first call masks the covered rows; the second reads the same rows and writes nothing.
func TestStoredSetTextCost(t *testing.T) {
	n := 100000
	if v, err := strconv.Atoi(os.Getenv("PGVIGIL_SETTEXT_ROWS")); err == nil && v > 0 {
		n = v
	}
	ctx, _, conn, id := storeForRows(t, "stored-settext-cost")
	now := time.Now().UTC()
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, now); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.statement_text WHERE instance_id = $1`, id)
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id)
	})
	text := `CASE WHEN g % 100 = 0 THEN format('SET app.api_token = %L', 'tok' || g)
	              ELSE format('SELECT a FROM t%s WHERE b = $1 OFFSET 10 -- reset %s', g % 50, g) END`
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.statement_text (instance_id, queryid, first_seen, last_seen, query)
	  SELECT $1, g, now(), now(), `+text+` FROM generate_series(1, $2::int) g`, id, n); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key, statement)
	  SELECT $1, now() - make_interval(secs => g), 'slow', g, 'serverlog:f', md5(g::text), `+text+` FROM generate_series(1, $2::int) g`, id, n); err != nil {
		t.Fatal(err)
	}
	in := config.Instance{QueryText: "full", MaskSettings: "on"}
	t0 := time.Now()
	first, err := RewriteStored(ctx, conn, id, in)
	d1 := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	t0 = time.Now()
	second, err := RewriteStored(ctx, conn, id, in)
	d2 := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	load, _ := os.ReadFile("/proc/loadavg")
	t.Logf("SETTEXTCOST %d statement texts and %d log events: the first call %s (%+v), the second %s (%+v); load %.14s",
		n, n, d1.Round(time.Millisecond), first, d2.Round(time.Millisecond), second, load)
	// the first rewrite under on gives every stored event that holds a statement its new key, whatever the instance's
	// query_text (rewriteLogEventsRange): all n, the one in a hundred that held the value among them
	if first.StatementText != int64(n/100) || first.LogEvents != int64(n) || second.Total() != 0 {
		t.Errorf("SETTEXTCOST: red - the first call rewrote %+v (want %d statement texts and %d log events), the second %+v (want 0)", first, n/100, n, second)
	}
}

// TestStoredSetTextCostNormalized prints the time of the log events' rewrite under query_text normalized at a named
// size (PGVIGIL_SETTEXT_ROWS events that hold a statement for one instance, 100,000 when unset; PGVIGIL_REPO_DSN): the
// first call, the instance's first rewrite, gives every one its new key; then the record says normalized and on, and
// the second call - a later migrate under normalized - reads every one again (no prefilter there) and writes nothing.
func TestStoredSetTextCostNormalized(t *testing.T) {
	n := 100000
	if v, err := strconv.Atoi(os.Getenv("PGVIGIL_SETTEXT_ROWS")); err == nil && v > 0 {
		n = v
	}
	ctx, _, conn, id := storeForRows(t, "stored-settext-cost-norm")
	now := time.Now().UTC()
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, now); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key, statement)
	  SELECT $1, now() - make_interval(secs => g), 'slow', g, 'serverlog:f', md5(g::text), format('SELECT a FROM t%s WHERE b = $1 OFFSET ?', g % 50)
	    FROM generate_series(1, $2::int) g`, id, n); err != nil {
		t.Fatal(err)
	}
	in := config.Instance{QueryText: "normalized", MaskSettings: "on"}
	t0 := time.Now()
	first, err := RewriteStored(ctx, conn, id, in)
	d1 := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by)
	  VALUES ($1, 'normalized', 'on', 'migrate')`, id); err != nil {
		t.Fatal(err)
	}
	t0 = time.Now()
	second, err := RewriteStored(ctx, conn, id, in)
	d2 := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	load, _ := os.ReadFile("/proc/loadavg")
	t.Logf("SETTEXTCOSTNORM %d log events that hold a statement under normalized: the first call %s (%d log events), the second %s (%d); load %.14s",
		n, d1.Round(time.Millisecond), first.LogEvents, d2.Round(time.Millisecond), second.LogEvents, load)
	if first.LogEvents != int64(n) || second.Total() != 0 {
		t.Errorf("SETTEXTCOSTNORM: red - the first call gave %d log events a new key (want %d), the second changed %+v (want 0)", first.LogEvents, n, second)
	}
}

// TestStoredUnstoredKeyCost prints the time of the first rewrite's new keys for log events that hold no text (stored
// under query_text none) at a named size (PGVIGIL_SETTEXT_ROWS rows for one instance, 100,000 when unset;
// PGVIGIL_REPO_DSN): the first call gives each its key made of no line, the second writes nothing.
func TestStoredUnstoredKeyCost(t *testing.T) {
	n := 100000
	if v, err := strconv.Atoi(os.Getenv("PGVIGIL_SETTEXT_ROWS")); err == nil && v > 0 {
		n = v
	}
	ctx, _, conn, id := storeForRows(t, "stored-unstored-cost")
	now := time.Now().UTC()
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, now); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key)
	  SELECT $1, now() - make_interval(secs => g), 'slow', g, 'serverlog:f', md5(g::text) FROM generate_series(1, $2::int) g`, id, n); err != nil {
		t.Fatal(err)
	}
	in := config.Instance{QueryText: "none", MaskSettings: "on"}
	t0 := time.Now()
	first, err := RewriteStored(ctx, conn, id, in)
	d1 := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	t0 = time.Now()
	second, err := RewriteStored(ctx, conn, id, in)
	d2 := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	load, _ := os.ReadFile("/proc/loadavg")
	t.Logf("UNSTOREDCOST %d log events with no text: the first call %s (%d log events), the second %s (%d); load %.14s",
		n, d1.Round(time.Millisecond), first.LogEvents, d2.Round(time.Millisecond), second.LogEvents, load)
	if first.LogEvents != int64(n) || second.Total() != 0 {
		t.Errorf("UNSTOREDCOST: red - the first call gave %d log events a new key (want %d), the second changed %+v (want 0)", first.LogEvents, n, second)
	}
}

// TestStoredActivityTextCost prints the time of the activity text's rewrite at a named size (PGVIGIL_REPO_DSN): 1,000
// distinct texts that set a covered setting ('SET LOCAL app.tenant_key = ...', one per tenant, the case of a session
// idle in a transaction) sampled every 15 s over 30 days - 172,800 samples - beside as many samples of one plain text,
// for one instance. The first call masks the 1,000 texts into one and points every sample at it; the second writes
// nothing. The times and the load are printed; the job's EXPECTED holds the bound.
func TestStoredActivityTextCost(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "stored-activity-cost")
	now := time.Now().UTC().Truncate(time.Second)
	for _, at := range []time.Time{now, now.AddDate(0, 0, -30)} {
		if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('activity_sample', $1)`, at); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.activity_sample WHERE instance_id = $1`, id)
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.query_text q WHERE q.query LIKE 'SET LOCAL app.tenant_key = %' OR q.query = 'SELECT pgv_activity_cost_plain'`)
	})
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.query_text (query_hash, first_seen, last_seen, query)
	  SELECT hashtextextended(x, 0), $1::timestamptz, $1::timestamptz, x FROM (SELECT format('SET LOCAL app.tenant_key = %L', 'tenant' || g) x FROM generate_series(1, 1000) g) s
	  UNION ALL SELECT hashtextextended('SELECT pgv_activity_cost_plain', 0), $1::timestamptz, $1::timestamptz, 'SELECT pgv_activity_cost_plain'
	  ON CONFLICT (query_hash) DO NOTHING`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.activity_sample (instance_id, snapshot_at, pid, query_hash)
	  SELECT $1, $2::timestamptz - make_interval(secs => 15 * g), 100 + p,
	         CASE WHEN p = 0 THEN hashtextextended(format('SET LOCAL app.tenant_key = %L', 'tenant' || (g % 1000 + 1)), 0)
	              ELSE hashtextextended('SELECT pgv_activity_cost_plain', 0) END
	    FROM generate_series(1, 172800) g, generate_series(0, 1) p`, id, now); err != nil {
		t.Fatal(err)
	}
	in := config.Instance{QueryText: "full", MaskSettings: "on"}
	t0 := time.Now()
	first, err := RewriteStored(ctx, conn, id, in)
	d1 := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	t0 = time.Now()
	second, err := RewriteStored(ctx, conn, id, in)
	d2 := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	var left, masked int64
	_ = conn.QueryRow(ctx, `SELECT count(*) FILTER (WHERE strpos(q.query, '''tenant') > 0), count(*) FILTER (WHERE q.query = 'SET LOCAL app.tenant_key = <masked>')
	  FROM pgvigil.activity_sample a JOIN pgvigil.query_text q USING (query_hash) WHERE a.instance_id = $1`, id).Scan(&left, &masked)
	load, _ := os.ReadFile("/proc/loadavg")
	t.Logf("ACTIVITYCOST 1000 texts, 345600 samples over 30 days: the first call %s (ActivityText %d), the second %s (%+v); load %.14s",
		d1.Round(time.Millisecond), first.ActivityText, d2.Round(time.Millisecond), second, load)
	if first.ActivityText != 1000 || second.Total() != 0 || left != 0 || masked != 172800 {
		t.Errorf("ACTIVITYCOST: red - the first call rewrote %d texts (want 1000), the second %+v (want 0); %d samples still read a tenant, %d read the masked text (want 0 and 172800)",
			first.ActivityText, second, left, masked)
	}
}
