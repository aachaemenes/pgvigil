package repo

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestImportLogsClaimOnAStore (PGVIGIL_REPO_DSN, migrated here; skipped without it): THE CLAIM. A stored row that the
// upgrade's rewrite re-keyed (its event_key is pgvigil.road_event_key('road-rekeyed', ...) over its own columns) is
// taken by the entry that reads it again, by its place - first inside its (source, second, pid), then inside its
// (source, second) - and rewritten whole from that entry, so an event read across the upgrade is stored once. A stored
// row is taken only when its second is not before the payload's read_from for its cursor source; a row the rewrite
// did not mark is never taken; a second read of the same window takes nothing more. The seeds stand for rows an older
// collector stored (no level) and the rewrite then re-keyed.
func TestImportLogsClaimOnAStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	red := func(f string, a ...any) { t.Errorf("LOGCLAIM: red - "+f, a...) }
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
	id, err := r.EnsureInstance(ctx, fmt.Sprintf("pgv-t-claim-%d", time.Now().UnixNano()%1000000000), "rds", "17.0", 170000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		bg := context.Background()
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.log_cursor WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	}()
	const cursorSource, source = "cloudwatch:/g", "cloudwatch:/g:s"
	sec := func(s int) time.Time { return time.Date(2026, 12, 15, 10, 0, s, 0, time.UTC) }
	importRows := func(rows []map[string]any) {
		t.Helper()
		if err := r.Import(ctx, id, "logs", sec(30), rows); err != nil {
			t.Fatalf("import_logs: %v", err)
		}
	}
	seed := func(key string, at time.Time, kind string, pid int, message string) map[string]any {
		return map[string]any{"kind": "event", "kind_of": kind, "at": at, "pid": pid, "source": source, "event_key": key, "message": message}
	}
	held := `password authentication failed for user "app"`
	// the rows an older collector stored: no level, its own keys
	importRows([]map[string]any{
		seed("seed-dl", sec(10), "deadlock", 100, "deadlock detected"),
		seed("seed-af", sec(11), "auth_fail", 101, held),
		seed("seed-h1", sec(12), "auth_fail", 102, held),
		seed("seed-h2", sec(12), "auth_fail", 103, held),
		seed("seed-h3", sec(12), "auth_fail", 104, held),
		seed("seed-n1", sec(13), "error", 200, logparse.RoadCut),
		seed("seed-n2", sec(13), "error", 201, logparse.RoadCut),
		seed("seed-wl", sec(14), "error", 300, logparse.RoadCut),
		seed("seed-rf", sec(4), "error", 400, logparse.RoadCut),
		seed("plain-1", sec(15), "error", 500, logparse.RoadCut),
	})
	// the upgrade's rewrite re-keys them, the plain row aside (a row of this release, never re-keyed)
	if _, err := r.pool.Exec(ctx, `UPDATE pgvigil.log_events SET event_key = pgvigil.road_event_key('road-rekeyed', kind, source,
	    snapshot_at, pid, level, duration_ms, message) WHERE instance_id = $1 AND event_key LIKE 'seed-%'`, id); err != nil {
		t.Fatal(err)
	}
	entry := func(at time.Time, kind string, pid int, level, form string) map[string]any {
		p := pid
		return map[string]any{"kind": "event", "kind_of": kind, "at": at, "pid": pid, "source": source, "level": level, "message": form,
			"event_key": logparse.RoadKey(logparse.RoadTag, kind, source, at, &p, level, nil, form)}
	}
	token := `password authentication failed for user "<role>"`
	entries := []map[string]any{
		entry(sec(10), "deadlock", 100, "ERROR", logparse.RoadCut),
		entry(sec(11), "auth_fail", 101, "FATAL", token),
		entry(sec(12), "auth_fail", 102, "FATAL", token),
		entry(sec(12), "auth_fail", 103, "FATAL", token),
		entry(sec(12), "auth_fail", 104, "FATAL", token),
		entry(sec(13), "error", 201, "ERROR", logparse.RoadCut),
		entry(sec(14), "error", 300, "WARNING", logparse.RoadCut),
		entry(sec(14), "error", 300, "ERROR", logparse.RoadCut),
		entry(sec(4), "error", 400, "ERROR", logparse.RoadCut),
		entry(sec(15), "error", 500, "ERROR", logparse.RoadCut),
		{"kind": "form", "form": "road"},
		{"kind": "cursor", "source": cursorSource, "read_from": sec(5), "read_to": sec(20)},
	}
	importRows(entries)

	type stored struct {
		pid   int
		level string
		key   string
	}
	at := func(s int) []stored {
		t.Helper()
		rows, err := r.pool.Query(ctx, `SELECT coalesce(pid, -1), coalesce(level, ''), event_key FROM pgvigil.log_events
		  WHERE instance_id = $1 AND snapshot_at = $2 ORDER BY pid, level, event_key`, id, sec(s))
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []stored
		for rows.Next() {
			var x stored
			if err := rows.Scan(&x.pid, &x.level, &x.key); err != nil {
				t.Fatal(err)
			}
			out = append(out, x)
		}
		return out
	}
	keyOf := func(i int) string { return entries[i]["event_key"].(string) }
	// the overlap row: each event once, the row its entry's
	for _, c := range []struct {
		s   int
		i   int
		why string
	}{{10, 0, "a deadlock"}, {11, 1, "a failed login"}} {
		if got := at(c.s); len(got) != 1 {
			red("%s read across the upgrade is %d rows, want 1", c.why, len(got))
		} else if got[0].key != keyOf(c.i) || got[0].level != entries[c.i]["level"] {
			red("%s: the claimed row keeps key %s level %q, want its entry's %s %q", c.why, got[0].key, got[0].level, keyOf(c.i), entries[c.i]["level"])
		}
	}
	// a held role's three failures in one second: three rows, not six
	if got := at(12); len(got) != 3 {
		red("a held role's three failures in one second are %d rows, want 3", len(got))
	}
	// more re-keyed rows than entries in a second: the entry takes its own pid's row, the other is kept
	if got := at(13); len(got) != 2 {
		red("two re-keyed rows and one entry of one second are %d rows, want 2", len(got))
	} else if got[0].pid != 200 || got[1].pid != 201 || got[1].key != keyOf(5) || got[0].key == keyOf(5) {
		red("the entry of pid 201 did not take its own pid's row: %+v", got)
	}
	// a WARNING and an ERROR that the older collector kept as one row: two rows
	if got := at(14); len(got) != 2 {
		red("a WARNING and an ERROR of one pid in one second, kept as one row before, are %d rows, want 2", len(got))
	} else if got[0].level != "ERROR" || got[1].level != "WARNING" {
		red("the two rows of pid 300 read levels %q and %q, want ERROR and WARNING", got[0].level, got[1].level)
	}
	// GUARD: a re-keyed row of a second before read_from is not taken; the entry of that second is stored beside it
	if got := at(4); len(got) != 2 {
		red("GUARD: a second before read_from is %d rows, want 2 (the row kept, the entry stored)", len(got))
	}
	// GUARD: a row the rewrite did not mark is never taken
	if got := at(15); len(got) != 2 {
		red("GUARD: a row of this release and a later entry of its second are %d rows, want 2", len(got))
	} else {
		plain := false
		for _, x := range got {
			plain = plain || x.key == "plain-1" && x.level == ""
		}
		if !plain {
			red("GUARD: the row of this release changed: %+v", got)
		}
	}
	var n0 int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1`, id).Scan(&n0); err != nil {
		t.Fatal(err)
	}
	// GUARD: a second read of the same window takes nothing more
	importRows(entries)
	var n1 int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1`, id).Scan(&n1); err != nil {
		t.Fatal(err)
	}
	if n1 != n0 {
		red("GUARD: a second read of the same window made %d rows of %d", n1, n0)
	}
	var readTo time.Time
	if err := r.pool.QueryRow(ctx, `SELECT read_to FROM pgvigil.log_cursor WHERE instance_id = $1 AND source = $2`, id, cursorSource).Scan(&readTo); err != nil || !readTo.Equal(sec(20)) {
		red("the cursor reads %v (%v), want %v", readTo, err, sec(20))
	}
}
