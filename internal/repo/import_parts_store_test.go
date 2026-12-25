package repo

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// logEventsDiffer counts the stored log lines of one instance that the other does not hold the same, both ways, every
// column but the instance's id compared.
const logEventsDiffer = `SELECT count(*) FROM (
  (SELECT to_jsonb(e) - 'instance_id' FROM pgvigil.log_events e WHERE e.instance_id = $1
   EXCEPT ALL SELECT to_jsonb(e) - 'instance_id' FROM pgvigil.log_events e WHERE e.instance_id = $2)
  UNION ALL
  (SELECT to_jsonb(e) - 'instance_id' FROM pgvigil.log_events e WHERE e.instance_id = $2
   EXCEPT ALL SELECT to_jsonb(e) - 'instance_id' FROM pgvigil.log_events e WHERE e.instance_id = $1)) d`

// TestLogReadPartsStoreAsOneCallOnAStore: an ordinary server log read stores the same lines and the same cursor when
// it is handed to import_serverlog in parts as when it is handed in one call, the call the release before parts made
// (Import's whole body then). The read holds what a split can part: a line read twice with the shorter statement
// first and the longer in a later part (one call keeps the longer by its DISTINCT ON, parts by the re-read's fill),
// a line read twice the other way round, a line with a detail, a collector's error row and the cursor. Compared at a
// bound that makes several parts and through Import at the real bound (one part). PGVIGIL_REPO_TEST_DSN names a
// throwaway repository; skipped without it.
func TestLogReadPartsStoreAsOneCallOnAStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_TEST_DSN not set")
	}
	ctx := context.Background()
	r, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	rows := logReadRows(60, 40)
	events := rows[:60]
	events[7]["detail"] = "parameters: $1 = '42'"
	events[6]["statement"] = strings.Repeat("y", 400)
	again5 := map[string]any{}
	for k, v := range events[5] {
		again5[k] = v
	}
	again5["statement"] = strings.Repeat("z", 300) // longer than its first read's 40
	again6 := map[string]any{}
	for k, v := range events[6] {
		again6[k] = v
	}
	again6["statement"] = "y" // shorter than its first read's 400
	// a line read twice whose first copy has the longer statement and whose second the longer detail: one call keeps
	// the second whole (401 characters against 301), parts must never store a mix of the two
	events[8]["statement"], events[8]["detail"] = strings.Repeat("x", 300), "d"
	again8 := map[string]any{}
	for k, v := range events[8] {
		again8[k] = v
	}
	again8["statement"], again8["detail"] = "y", strings.Repeat("e", 400)
	// a row whose JSON alone passes the bound below ('<' is <: 6,000 bytes of JSON, 1,000 characters stored)
	events[9]["statement"] = strings.Repeat("<", 1000)
	read := append(append(append([]map[string]any{}, events...), again5, again6, again8), rows[60:]...)
	at := time.Now().UTC()
	key := fmt.Sprintf("%09d", at.UnixNano()%1_000_000_000)
	ids := map[string]int{}
	for _, n := range []string{"one", "parts", "import"} {
		id, err := r.EnsureInstance(ctx, "logparts-"+n+"-"+key, "postgres", "18", 180000, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = id
	}
	payload, err := json.Marshal(read)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_serverlog($1, $2, $3::jsonb)`, ids["one"], at, string(payload)); err != nil {
		t.Fatalf("the one call: %v", err)
	}
	const bound = 3000
	want, err := logParts(oneRowPerKey(read), bound) // the parts importLogReadParts sends
	if err != nil {
		t.Fatal(err)
	}
	n, err := r.importLogReadParts(ctx, ids["parts"], "serverlog", at, read, bound)
	if err != nil {
		t.Fatalf("the read in parts: %v", err)
	}
	t.Logf("LOG READ PARTS %d rows, %d bytes of JSON: the one call, then %d parts under %d bytes (%d taken), then Import at the real bound", len(read), len(payload), len(want), bound, n)
	if n < 3 || n != len(want) {
		t.Errorf("the read went in %d part(s); want the %d parts it splits into under %d bytes (3 or more)", n, len(want), bound)
	}
	if err := r.Import(ctx, ids["import"], "serverlog", at, read); err != nil {
		t.Fatalf("the read through Import: %v", err)
	}
	for _, n := range []string{"parts", "import"} {
		var stored, differ int
		if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1`, ids[n]).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if err := r.pool.QueryRow(ctx, logEventsDiffer, ids["one"], ids[n]).Scan(&differ); err != nil {
			t.Fatal(err)
		}
		var c1, c2 time.Time
		if err := r.pool.QueryRow(ctx, `SELECT (SELECT read_to FROM pgvigil.log_cursor WHERE instance_id = $1 AND source = 'serverlog:log'),
		       (SELECT read_to FROM pgvigil.log_cursor WHERE instance_id = $2 AND source = 'serverlog:log')`, ids["one"], ids[n]).Scan(&c1, &c2); err != nil {
			t.Fatalf("the cursors: %v", err)
		}
		t.Logf("LOG READ PARTS %s: %d lines stored, %d differ from the one call's; the cursor %s (the one call's %s)", n, stored, differ, c2.Format(time.RFC3339Nano), c1.Format(time.RFC3339Nano))
		if stored != 60 || differ != 0 {
			t.Errorf("%s: %d lines stored, %d of them or the one call's not the same; want the one call's 60, none differing", n, stored, differ)
		}
		if !c1.Equal(c2) {
			t.Errorf("%s: the cursor at %s; want the one call's %s", n, c2, c1)
		}
	}
	var s5, s6 string
	if err := r.pool.QueryRow(ctx, `SELECT (SELECT statement FROM pgvigil.log_events WHERE instance_id = $1 AND event_key = $2),
	       (SELECT statement FROM pgvigil.log_events WHERE instance_id = $1 AND event_key = $3)`, ids["parts"], events[5]["event_key"], events[6]["event_key"]).Scan(&s5, &s6); err != nil {
		t.Fatal(err)
	}
	if len(s5) != 300 || len(s6) != 400 {
		t.Errorf("in parts the lines read twice keep statements of %d and %d characters; want the longer of each, 300 and 400", len(s5), len(s6))
	}
	var s8, d8, s9 string
	if err := r.pool.QueryRow(ctx, `SELECT (SELECT statement || '|' FROM pgvigil.log_events WHERE instance_id = $1 AND event_key = $2),
	       (SELECT coalesce(detail, '') FROM pgvigil.log_events WHERE instance_id = $1 AND event_key = $2),
	       (SELECT statement FROM pgvigil.log_events WHERE instance_id = $1 AND event_key = $3)`, ids["parts"], events[8]["event_key"], events[9]["event_key"]).Scan(&s8, &d8, &s9); err != nil {
		t.Fatal(err)
	}
	t.Logf("LOG READ PARTS parts: the line read twice with the longer statement first and the longer detail second stores statement %d characters, detail %d; the row over the bound stores a statement of %d characters",
		len(s8)-1, len(d8), len(s9))
	if s8 != "y|" || d8 != strings.Repeat("e", 400) {
		t.Errorf("in parts the line read twice stores statement %.12q and a detail of %d characters; want the one call's second copy whole ('y', 400 characters), never a mix", s8, len(d8))
	}
	if s9 != strings.Repeat("<", 1000) {
		t.Errorf("in parts the row over the bound stores a statement of %d characters; want its 1,000 '<' (a part of its own, taken by the store)", len(s9))
	}
}
