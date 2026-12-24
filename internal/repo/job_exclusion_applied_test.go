package repo

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestJobExclusionAppliedState (PGVIGIL_REPO_DSN, migrated here; skipped without it): the state an exclusion's row
// shows on an instance (the design's M6, form (a) of the lead's 06:53 line of 12-15), from pgvigil.job_exclusions_read -
// the exclusions the instance's last matching read matched against, written by import_jobs only from a read that
// carries its 'exclusions_read' row:
//   - a collector not yet upgraded (no such row ever): 'no result on this instance', also after a read of its own;
//   - an exclusion the last matching read saw: 'applied by the read of <its time> UTC';
//   - one added after it: 'waiting for the next read', and so after a read that fetched the list before the add and
//     imported after it;
//   - a read whose exclusions read failed (no row in its payload) leaves the last one as it was;
//   - a successor (an edit's replace) is read by its OWN id: waiting while the read saw only its predecessor;
//   - a name pattern keeps no stored result: 'matched as the page reads';
//   - an older read imported after a newer one changes nothing.
func TestJobExclusionAppliedState(t *testing.T) {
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
	id, err := r.EnsureInstance(ctx, fmt.Sprintf("pgv-t-jxa-%d", time.Now().UnixNano()%1000000000), "onprem", "17.0", 170000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		bg := context.Background()
		for _, q := range []string{`DELETE FROM pgvigil.job_exclusions_read WHERE instance_id = $1`, `DELETE FROM pgvigil.job_runs WHERE instance_id = $1`,
			`DELETE FROM pgvigil.jobs WHERE instance_id = $1`, `DELETE FROM pgvigil.job_exclusions WHERE instance_id = $1`,
			`DELETE FROM pgvigil.instances WHERE instance_id = $1`} {
			_, _ = r.pool.Exec(bg, q, id)
		}
	}()
	call := func(payload string) int64 {
		t.Helper()
		var out string
		var x *int64
		if err := r.pool.QueryRow(ctx, `SELECT a->>'outcome', (a->>'exclusion_id')::bigint FROM pgvigil.import_job_exclusion(now(), $1::jsonb) a`, payload).Scan(&out, &x); err != nil || out != "done" || x == nil {
			t.Fatalf("JOBAPPLIED: premise - the exclusion %s: %s %v", payload, out, err)
		}
		return *x
	}
	add := func(on, pattern string) int64 {
		return call(fmt.Sprintf(`{"op": "add", "level": "instance", "instance_id": %d, "match_on": %q, "pattern": %q, "ui_user": "pgv-t", "client": "test"}`, id, on, pattern))
	}
	read := func(at string, seen ...int64) { // one jobs read at 'at': its job row, and the exclusions it matched against when seen is given
		t.Helper()
		payload := `[{"kind": "job", "scheduler": "pg_cron", "job_id": 1, "job_name": "j", "schedule": "0 3 * * *", "command": "SELECT 1", "command_exclusions": []}`
		if seen != nil {
			ids := make([]string, len(seen))
			for i, s := range seen {
				ids[i] = fmt.Sprint(s)
			}
			payload += `, {"kind": "exclusions_read", "seen": [` + strings.Join(ids, ", ") + `]}`
		}
		if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_jobs($1, $2::timestamptz, $3::jsonb)`, id, at, payload+`]`); err != nil {
			t.Fatalf("JOBAPPLIED: premise - the read at %s: %v", at, err)
		}
	}
	state := func(x int64, on string) string {
		t.Helper()
		var s *string
		if err := r.pool.QueryRow(ctx, `SELECT pgvigil.job_exclusion_applied($1, $2, $3)`, id, x, on).Scan(&s); err != nil {
			t.Fatalf("JOBAPPLIED: premise - the state of %d: %v", x, err)
		}
		if s == nil {
			return "<NULL>"
		}
		return *s
	}
	want := func(what string, x int64, on, prefix string) {
		t.Helper()
		if got := state(x, on); !strings.HasPrefix(got, prefix) {
			t.Errorf("JOBAPPLIED: red - %s: exclusion %d reads %q, want %q", what, x, got, prefix)
		}
	}
	const (
		none    = "no result on this instance"
		waiting = "waiting for the next read"
		named   = "matched as the page reads"
	)
	a := add("command", "*vacuum_nightly*")
	n := add("name", "tmp_*")
	read("2026-12-15 01:00:00+00") // a collector not yet upgraded: no exclusions_read row
	want("a collector not yet upgraded", a, "command", none)
	read("2026-12-15 02:00:00+00", a)
	want("seen by the last matching read", a, "command", "applied by the read of 2026-12-15 02:00:00 UTC")
	want("a name pattern", n, "name", named)
	b := add("command", "*analyze_nightly*")
	want("added after the last matching read", b, "command", waiting)
	read("2026-12-15 03:00:00+00", a) // it fetched the list before b's add and imports after it
	want("a read that fetched before the add", b, "command", waiting)
	want("the same read's own", a, "command", "applied by the read of 2026-12-15 03:00:00 UTC")
	read("2026-12-15 04:00:00+00") // its exclusions read failed: no row in the payload
	want("a failed exclusions read keeps the last", a, "command", "applied by the read of 2026-12-15 03:00:00 UTC")
	a2 := call(fmt.Sprintf(`{"op": "replace", "exclusion_id": %d, "match_on": "command", "pattern": "*vacuum_weekly*", "ui_user": "pgv-t", "client": "test"}`, a))
	want("a successor, by its own id", a2, "command", waiting)
	read("2026-12-15 05:00:00+00", a2, b)
	want("the successor once a read saw it", a2, "command", "applied by the read of 2026-12-15 05:00:00 UTC")
	want("b once a read saw it", b, "command", "applied by the read of 2026-12-15 05:00:00 UTC")
	read("2026-12-15 04:30:00+00", a) // an older read imported after the newer one
	want("an older read changes nothing", b, "command", "applied by the read of 2026-12-15 05:00:00 UTC")
}
