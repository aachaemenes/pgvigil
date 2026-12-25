package collect

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// TestStoredPassesCost (PGVIGIL_PWCOST_ROWS rows, skipped when unset;
// PGVIGIL_REPO_DSN): the two stored text passes migrate runs, timed at a stated size - PGVIGIL_PWCOST_ROWS log events
// and as many statement texts for one instance, one row in a hundred with a password, one in a hundred setting a
// covered setting, the rest plain statements that hold 'set' so the settings prefilter passes them too (its costly
// case). It prints each pass's ranges, its longest range, and the most locks and changed rows one range held, with the
// store's size; a second run of each changes nothing.
func TestStoredPassesCost(t *testing.T) {
	n, err := strconv.Atoi(os.Getenv("PGVIGIL_PWCOST_ROWS"))
	if err != nil || n <= 0 {
		t.Skip("PGVIGIL_PWCOST_ROWS not set")
	}
	ctx, _, conn, id := storeForRows(t, "stored-passes-cost")
	now := time.Now().UTC()
	for _, at := range []time.Time{now, now.Add(-time.Duration(n) * time.Second)} { // each event is g seconds back
		if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.statement_text WHERE instance_id = $1`, id)
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id)
	})
	text := `CASE WHEN g % 100 = 0 THEN format('ALTER ROLE app PASSWORD %L', 'cs' || g)
	              WHEN g % 100 = 1 THEN format('SET app.api_token = %L', 'tok' || g)
	              ELSE format('SELECT a FROM t%s WHERE b = $1 OFFSET 10 -- reset %s', g % 50, g) END`
	start := time.Now()
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.statement_text (instance_id, queryid, first_seen, last_seen, query)
	  SELECT $1, g, now(), now(), `+text+` FROM generate_series(1, $2::int) g`, id, n); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key, statement)
	  SELECT $1, now() - make_interval(secs => g), 'slow', g, 'serverlog:f', md5(g::text), `+text+` FROM generate_series(1, $2::int) g`, id, n); err != nil {
		t.Fatal(err)
	}
	var size string
	if err := conn.QueryRow(ctx, `SELECT pg_size_pretty(sum(pg_total_relation_size(r))) FROM (
	    SELECT 'pgvigil.statement_text'::regclass AS r UNION ALL SELECT relid FROM pg_partition_tree('pgvigil.log_events') WHERE isleaf) x`).Scan(&size); err != nil {
		t.Fatal(err)
	}
	t.Logf("PWCOST seeded %d statement texts and %d log events (%s with their indexes) in %s", n, n, size, time.Since(start).Round(time.Millisecond))
	var ps RangeStats
	start = time.Now()
	pw, err := PasswordPass(ctx, conn, id, &ps)
	if err != nil {
		t.Fatal(err)
	}
	pwTime := time.Since(start)
	var ss RangeStats
	start = time.Now()
	sw, err := RewriteStoredRanges(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"}, &ss)
	if err != nil {
		t.Fatal(err)
	}
	setTime := time.Since(start)
	pw2, err := PasswordPass(ctx, conn, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	sw2, err := RewriteStoredRanges(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(2 * (n / 100)); pw.Total() != want {
		t.Errorf("PWCOST: red - the password pass changed %d rows, want %d (the planted ones)", pw.Total(), want)
	}
	if pw2.Total() != 0 || sw2.Total() != 0 {
		t.Errorf("PWCOST: red - a second run changed rows: the password pass %d, the settings pass %d (want 0 and 0)", pw2.Total(), sw2.Total())
	}
	t.Logf("PWCOST rows=%d size=%s password: %d rows in %s, %s; settings: %d rows in %s, %s",
		n, size, pw.Total(), pwTime.Round(time.Millisecond), ps, sw.Total(), setTime.Round(time.Millisecond), ss)
}
