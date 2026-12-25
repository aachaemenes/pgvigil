package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestServerlogDenseReadImportOnAStore: one run of the server log reader that reads its whole budget
// (serverlogMaxBytes) of dense lines is taken by the repository through the collector's own call (Repo.Import under
// the collection's name). Two line forms, each under the server's default log_line_prefix:
//
//	statement - 'LOG:  duration: 0.010 ms  statement: x', 75 bytes a line, 894,784 rows to a read. The read in ONE call
//	  of import_serverlog (the release before parts sent it so) is refused - its jsonb passes the array limit - and
//	  leaves the store as it was: no line stored, the cursor where it stood, so that release's every next run reads
//	  the same lines and is refused again. The collector's call on the SAME store must then take the read with no
//	  hand step: every line once, the cursor at the read's read_to, the next run reading on from there; a second run
//	  of the same read stores nothing twice.
//	fetch - 'LOG:  duration: 0.010 ms  execute fetch from C_1: x', 88 bytes a line, 762,600 rows: the one call takes it;
//	  the collector's call on another instance must store the same lines and the same cursor.
//
// PGVIGIL_REPO_TEST_DSN names a throwaway repository; skipped without it.
func TestServerlogDenseReadImportOnAStore(t *testing.T) {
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
	var version string
	if err := conn.QueryRow(ctx, `SELECT current_setting('server_version')`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("SERVERLOG DENSE repository PostgreSQL %s; the reader's budget %d bytes", version, serverlogMaxBytes)
	lp, err := compilePrefix("%m [%p] ") // the server's default log_line_prefix
	if err != nil {
		t.Fatal(err)
	}
	t.Run("statement", func(t *testing.T) { serverlogDenseStandstill(ctx, t, r, conn, lp) })
	t.Run("fetch", func(t *testing.T) { serverlogDenseSameAsOneCall(ctx, t, r, conn, lp) })
}

// serverlogDenseRead writes one log file of msg lines, one millisecond apart from a second after t0, until it passes
// the reader's budget by a MiB, and reads it as the collector does from the cursor c0 (the text policy 'full').
func serverlogDenseRead(ctx context.Context, t *testing.T, lp *linePrefix, msg, source string, t0, c0 time.Time) (*memDir, []Row, int, time.Time) {
	t.Helper()
	const file = "postgresql-2026-12-08_000000.log"
	var b strings.Builder
	at, lines := t0.Add(time.Second), 0
	for int64(b.Len()) < serverlogMaxBytes+1<<20 {
		fmt.Fprintf(&b, "%s UTC [12345] %s\n", at.Format("2006-01-02 15:04:05.000"), msg)
		at = at.Add(time.Millisecond)
		lines++
	}
	d := &memDir{files: map[string]string{file: b.String()}, mod: map[string]time.Time{file: at}}
	b.Reset()
	rows, err := serverlogRows(ctx, d, lp, fixedZone(time.UTC), source, c0.Add(-logsOverlap), serverlogMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	applyTextPolicy(rows, "full")
	events, readTo := 0, time.Time{}
	for _, row := range rows {
		switch row["kind"] {
		case "event":
			events++
		case "cursor":
			readTo, _ = row["read_to"].(time.Time)
		}
	}
	t.Logf("SERVERLOG DENSE a line %d bytes; %d lines written, %d event rows read, the read's read_to %s",
		len(msg)+len("2026-12-08 01:00:01.000 UTC [12345] ")+1, lines, events, readTo.Format(time.RFC3339Nano))
	return d, rows, events, readTo
}

func serverlogDenseInstance(ctx context.Context, t *testing.T, r *repo.Repo, name, source string, t0 time.Time) int {
	t.Helper()
	id, err := r.EnsureInstance(ctx, fmt.Sprintf("sldense-%s-%s", name, time.Now().UTC().Format("150405.000")), "onprem", "fixture", 180000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Import(ctx, id, "serverlog", t0, []map[string]any{{"kind": "cursor", "source": source, "read_to": t0}}); err != nil {
		t.Fatalf("the cursor's first row did not import: %v", err)
	}
	return id
}

func serverlogDenseState(ctx context.Context, t *testing.T, r *repo.Repo, conn *pgx.Conn, id int, source string) (int64, int64, time.Time) {
	t.Helper()
	var n, keys int64
	if err := conn.QueryRow(ctx, `SELECT count(*), count(DISTINCT (snapshot_at, event_key)) FROM pgvigil.log_events WHERE instance_id = $1`, id).Scan(&n, &keys); err != nil {
		t.Fatal(err)
	}
	c, ok, err := r.LogCursor(ctx, id, source)
	if err != nil || !ok {
		t.Fatalf("the cursor reads %v %v %v", c, ok, err)
	}
	return n, keys, c
}

// oneCall hands the read to import_serverlog in ONE call: Repo.Import's whole body in the release before parts.
func oneCall(ctx context.Context, conn *pgx.Conn, id int, at time.Time, rows []Row) error {
	payload, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	_, err = conn.Exec(ctx, `SELECT pgvigil.import_serverlog($1, $2, $3::jsonb)`, id, at, string(payload))
	return err
}

func serverlogDenseStandstill(ctx context.Context, t *testing.T, r *repo.Repo, conn *pgx.Conn, lp *linePrefix) {
	const source = "serverlog:log"
	t0 := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	id := serverlogDenseInstance(ctx, t, r, "statement", source, t0)
	_, _, c0 := serverlogDenseState(ctx, t, r, conn, id, source)
	d, rows, events, readTo := serverlogDenseRead(ctx, t, lp, "LOG:  duration: 0.010 ms  statement: x", source, t0, c0)
	firstKey := ""
	for _, row := range rows {
		if row["kind"] == "event" {
			firstKey, _ = row["event_key"].(string)
			break
		}
	}
	start := time.Now()
	err := oneCall(ctx, conn, id, start, rows)
	var pe *pgconn.PgError
	if err == nil {
		t.Fatalf("the read in one call was TAKEN: the dense case is not made on this repository (want it refused, SQLSTATE 54000)")
	}
	if !errors.As(err, &pe) || pe.Code != "54000" {
		t.Fatalf("the read in one call: %v; want the jsonb array limit's refusal (SQLSTATE 54000)", err)
	}
	n, _, c := serverlogDenseState(ctx, t, r, conn, id, source)
	t.Logf("SERVERLOG DENSE statement: the one call refused after %s (%s: %s); after it %d lines stored, the cursor %s (before %s)",
		time.Since(start).Round(time.Millisecond), pe.Code, pe.Message, n, c.Format(time.RFC3339Nano), c0.Format(time.RFC3339Nano))
	if n != 0 || !c.Equal(c0) {
		t.Fatalf("the refused one call left %d lines and the cursor at %s; want none and %s", n, c, c0)
	}
	start = time.Now()
	if err := r.Import(ctx, id, "serverlog", start, rows); err != nil {
		t.Fatalf("THE COLLECTOR'S CALL on the store the refusal left: %v - want the read taken (the import stands still: every run reads these lines again from %s)", err, c0.Format(time.RFC3339Nano))
	}
	took := time.Since(start).Round(time.Millisecond)
	n, keys, c1 := serverlogDenseState(ctx, t, r, conn, id, source)
	t.Logf("SERVERLOG DENSE statement: the collector's call took the read in %s: %d lines stored (%d distinct keys) of %d event rows, the cursor %s (the read's read_to %s)",
		took, n, keys, events, c1.Format(time.RFC3339Nano), readTo.Format(time.RFC3339Nano))
	if n != int64(events) || keys != int64(events) {
		t.Errorf("%d lines stored, %d distinct; want each of the read's %d once", n, keys, events)
	}
	if !c1.Equal(readTo) {
		t.Errorf("the cursor at %s; want the read's read_to %s", c1, readTo)
	}
	again, err := serverlogRows(ctx, d, lp, fixedZone(time.UTC), source, c1.Add(-logsOverlap), serverlogMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	n2, key2 := 0, ""
	for _, row := range again {
		if row["kind"] == "event" {
			if n2 == 0 {
				key2, _ = row["event_key"].(string)
			}
			n2++
		}
	}
	t.Logf("SERVERLOG DENSE statement: the next run from that cursor reads %d event rows; its first line is the first run's first line: %t", n2, key2 == firstKey)
	if n2 > 0 && key2 == firstKey {
		t.Errorf("the next run reads from the first run's first line again; want it to read on from the cursor")
	}
	start = time.Now()
	if err := r.Import(ctx, id, "serverlog", start, rows); err != nil {
		t.Fatalf("the same read a second time: %v", err)
	}
	n3, _, _ := serverlogDenseState(ctx, t, r, conn, id, source)
	t.Logf("SERVERLOG DENSE statement: the same read a second time in %s: %d lines stored (before it %d)", time.Since(start).Round(time.Millisecond), n3, n)
	if n3 != n {
		t.Errorf("the same read a second time left %d lines; want the %d before it, none twice", n3, n)
	}
}

func serverlogDenseSameAsOneCall(ctx context.Context, t *testing.T, r *repo.Repo, conn *pgx.Conn, lp *linePrefix) {
	const source = "serverlog:log"
	t0 := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	one := serverlogDenseInstance(ctx, t, r, "fetch-one", source, t0)
	coll := serverlogDenseInstance(ctx, t, r, "fetch-coll", source, t0)
	_, rows, events, readTo := serverlogDenseRead(ctx, t, lp, "LOG:  duration: 0.010 ms  execute fetch from C_1: x", source, t0, t0)
	start := time.Now()
	if err := oneCall(ctx, conn, one, start, rows); err != nil {
		t.Fatalf("the read in one call: %v; want it taken (the release before parts took it)", err)
	}
	tookOne := time.Since(start).Round(time.Millisecond)
	start = time.Now()
	if err := r.Import(ctx, coll, "serverlog", start, rows); err != nil {
		t.Fatalf("the collector's call: %v; want the read taken", err)
	}
	tookColl := time.Since(start).Round(time.Millisecond)
	var differ int64
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM (
	  (SELECT to_jsonb(e) - 'instance_id' FROM pgvigil.log_events e WHERE e.instance_id = $1
	   EXCEPT ALL SELECT to_jsonb(e) - 'instance_id' FROM pgvigil.log_events e WHERE e.instance_id = $2)
	  UNION ALL
	  (SELECT to_jsonb(e) - 'instance_id' FROM pgvigil.log_events e WHERE e.instance_id = $2
	   EXCEPT ALL SELECT to_jsonb(e) - 'instance_id' FROM pgvigil.log_events e WHERE e.instance_id = $1)) d`, one, coll).Scan(&differ); err != nil {
		t.Fatal(err)
	}
	n1, _, c1 := serverlogDenseState(ctx, t, r, conn, one, source)
	n2, _, c2 := serverlogDenseState(ctx, t, r, conn, coll, source)
	t.Logf("SERVERLOG DENSE fetch: the one call took %d lines in %s, the cursor %s; the collector's call %d lines in %s, the cursor %s; %d lines differ",
		n1, tookOne, c1.Format(time.RFC3339Nano), n2, tookColl, c2.Format(time.RFC3339Nano), differ)
	if n1 != int64(events) || n2 != int64(events) || differ != 0 {
		t.Errorf("the one call stored %d, the collector's call %d, %d differing; want the read's %d in each, none differing", n1, n2, differ, events)
	}
	if !c1.Equal(readTo) || !c2.Equal(readTo) {
		t.Errorf("the cursors at %s and %s; want both at the read's read_to %s", c1, c2, readTo)
	}
}
