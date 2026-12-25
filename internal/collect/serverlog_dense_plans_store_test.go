package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestServerlogDensePlansImportOnAStore: one run of the server log reader that reads its whole budget
// (serverlogMaxBytes) of auto_explain's shortest entries - the query text and one node, no analyze, under the server's
// default log_line_prefix, as a server with auto_explain.log_min_duration = 0 writes them - makes plan rows
// (planRowsFromLog) that the collector hands to import_plans in ONE call before the read's own rows, and returns on its
// error with the cursor unmoved (collect.go). The row wants that call to take them: a refusal is the dense-lines
// standstill again, by the plans step. It prints the entries, the plan rows, their JSON and their size as jsonb (a
// sample measured by the repository's own server, so a near miss is seen), the call's result and its time.
// PGVIGIL_REPO_TEST_DSN names a throwaway repository; skipped without it.
func TestServerlogDensePlansImportOnAStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_TEST_DSN not set")
	}
	ctx := context.Background()
	r, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	lp, err := compilePrefix("%m [%p] ")
	if err != nil {
		t.Fatal(err)
	}
	const source, file = "serverlog:log", "postgresql-2026-12-08_000000.log"
	id, err := r.EnsureInstance(ctx, fmt.Sprintf("sldenseplans-%s", time.Now().UTC().Format("150405.000")), "onprem", "fixture", 180000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	entry := func(at time.Time) string {
		return fmt.Sprintf("%s UTC [12345] LOG:  duration: 0.010 ms  plan:\n\tQuery Text: x\n\tResult  (cost=0.00..0.01 rows=1 width=4)\n", at.Format("2006-01-02 15:04:05.000"))
	}
	var b strings.Builder
	at, n := t0.Add(time.Second), 0
	for int64(b.Len()) < serverlogMaxBytes+1<<20 {
		b.WriteString(entry(at))
		at = at.Add(time.Millisecond)
		n++
	}
	d := &memDir{files: map[string]string{file: b.String()}, mod: map[string]time.Time{file: at}}
	b.Reset()
	rows, err := serverlogRows(ctx, d, lp, fixedZone(time.UTC), source, t0.Add(-logsOverlap), serverlogMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	extra := planRowsFromLog("serverlog", rows, "full")
	if len(extra) == 0 {
		t.Fatalf("the collector made no plan row of %d entries: the form is not a plan to it", n)
	}
	payload, err := json.Marshal(extra)
	if err != nil {
		t.Fatal(err)
	}
	k := min(10000, len(extra))
	sample, err := json.Marshal(extra[:k])
	if err != nil {
		t.Fatal(err)
	}
	var stored int64
	if err := conn.QueryRow(ctx, `SELECT pg_column_size($1::text::jsonb)`, string(sample)).Scan(&stored); err != nil {
		t.Fatalf("the sample of %d plan rows could not be measured: %v", k, err)
	}
	per := float64(stored) / float64(k)
	t.Logf("SERVERLOG DENSE PLANS an entry %d bytes; %d entries written, %d rows read, %d plan rows made; their JSON %d bytes (%.1f a row); as jsonb %.1f a row, the whole about %.0f bytes against the limit 268435455 (from a sample of %d)",
		len(entry(t0)), n, len(rows), len(extra), len(payload), float64(len(payload))/float64(len(extra)), per, per*float64(len(extra)), k)
	start := time.Now()
	ierr := r.Import(ctx, id, "plans", start, extra)
	took := time.Since(start).Round(time.Millisecond)
	if ierr != nil {
		t.Fatalf("THE PLANS CALL refused the read's %d plan rows after %s: %v - the collector returns there with the cursor unmoved, so every run reads these entries again: the import stands still", len(extra), took, ierr)
	}
	var plans int64
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.plans WHERE instance_id = $1`, id).Scan(&plans); err != nil {
		t.Fatal(err)
	}
	t.Logf("SERVERLOG DENSE PLANS the plans call took the read's %d plan rows in %s; pgvigil.plans holds %d of the instance (a plan kept once by its key)", len(extra), took, plans)
}
