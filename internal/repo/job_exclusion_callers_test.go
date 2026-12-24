package repo

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestJobExclusionCallersReadTheStoredResult (PGVIGIL_REPO_DSN, migrated here; skipped without it): F8's road at the
// readers - every caller of a command exclusion reads the result the collector's match stored (0741), never a pattern
// matched against stored text that the instance's text policy may have cut: job_failures, job_report_checks,
// pg_jobs_running, job_status_view and the exclusions' list (job_exclusion_rows). A job's stored ids decide ('{}' takes
// none, even where the stored text holds the pattern); a run with no job row is taken by its own ids (M5); a NULL
// result, 'not matched', falls back to 0102's match on the stored command, so an upgrade puts no excluded job back into
// the checks; an ended exclusion takes nothing. 0102's three-argument job_exclusion stays for a caller not yet moved.
func TestJobExclusionCallersReadTheStoredResult(t *testing.T) {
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
	id, err := r.EnsureInstance(ctx, fmt.Sprintf("pgv-t-jxc-%d", time.Now().UnixNano()%1000000000), "onprem", "17.0", 170000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var made []int64
	defer func() {
		bg := context.Background()
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.job_runs WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.jobs WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.job_exclusions WHERE exclusion_id = ANY($1)`, made)
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	}()
	exclusion := func(payload string) int64 {
		t.Helper()
		var out, detail string
		var x *int64
		if err := r.pool.QueryRow(ctx, `SELECT a->>'outcome', coalesce(a->>'detail', ''), (a->>'exclusion_id')::bigint FROM pgvigil.import_job_exclusion(now(), $1::jsonb) a`, payload).Scan(&out, &detail, &x); err != nil || out != "done" || x == nil {
			t.Fatalf("the exclusion %s: %v %s %s", payload, err, out, detail)
		}
		return *x
	}
	add := func(pattern string) int64 {
		x := exclusion(fmt.Sprintf(`{"op": "add", "level": "instance", "instance_id": %d, "match_on": "command", "pattern": %q, "ui_user": "pgv-t", "client": "test"}`, id, pattern))
		made = append(made, x)
		return x
	}
	live := add("*nightly_cleanup*")
	ended := add("*never_read_here*")
	exclusion(fmt.Sprintf(`{"op": "end", "exclusion_id": %d, "ui_user": "pgv-t", "client": "test"}`, ended))

	// the stored command 'SELECT ?' is what a cut text holds; 'CALL nightly_cleanup()' holds the live pattern
	cut, holds := "SELECT ?", "CALL nightly_cleanup()"
	at := time.Now().UTC().Truncate(time.Second)
	var rows []map[string]any
	stamp := func(row map[string]any, ids []int64) map[string]any {
		if ids != nil {
			row["command_exclusions"] = ids
		}
		return row
	}
	for _, j := range []struct {
		id      int
		name    string
		command string
		ids     []int64
	}{
		{11, "x-stored", cut, []int64{live}}, // the stored set takes it
		{12, "x-none", holds, []int64{}},     // matched none: the stored text is never matched again
		{13, "x-null", holds, nil},           // not matched: 0102's match on the stored command
		{14, "x-ended", cut, []int64{ended}}, // an ended exclusion takes nothing
	} {
		rows = append(rows, stamp(map[string]any{"kind": "job", "scheduler": "pg_cron", "job_id": j.id, "job_name": j.name,
			"command": j.command, "active": true}, j.ids))
		for run := 1; run <= 3; run++ {
			rows = append(rows, stamp(map[string]any{"kind": "run", "scheduler": "pg_cron", "job_id": j.id, "run_id": run,
				"status": "failed", "command": j.command, "return_message": "ERROR: canceled",
				"start_time": at.Add(-time.Duration(40-10*run) * time.Minute).Format(time.RFC3339),
				"end_time":   at.Add(-time.Duration(39-10*run) * time.Minute).Format(time.RFC3339), "duration_secs": 60}, j.ids))
		}
		rows = append(rows, stamp(map[string]any{"kind": "run", "scheduler": "pg_cron", "job_id": j.id, "run_id": 4,
			"status": "running", "command": j.command, "start_time": at.Add(-5 * time.Minute).Format(time.RFC3339)}, j.ids))
	}
	// runs whose job the read never returned (M5): taken by their own ids
	for _, o := range []struct {
		id      int
		command string
		ids     []int64
	}{{15, cut, []int64{live}}, {16, holds, []int64{}}} {
		rows = append(rows, stamp(map[string]any{"kind": "run", "scheduler": "pg_cron", "job_id": o.id, "run_id": 1, "status": "failed",
			"command": o.command, "start_time": at.Add(-15 * time.Minute).Format(time.RFC3339),
			"end_time": at.Add(-14 * time.Minute).Format(time.RFC3339), "duration_secs": 60}, o.ids))
	}
	if err := r.Import(ctx, id, "jobs", at, rows); err != nil {
		t.Fatal(err)
	}

	read := func(sql string, args ...any) map[string]bool {
		t.Helper()
		q, err := r.pool.Query(ctx, sql, args...)
		if err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
		defer q.Close()
		got := map[string]bool{}
		for q.Next() {
			var k string
			var v bool
			if err := q.Scan(&k, &v); err != nil {
				t.Fatal(err)
			}
			got[k] = v
		}
		if err := q.Err(); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
		return got
	}
	// each caller: which job it keeps in its checks (true) and which it leaves out (false)
	want := map[string]bool{"x-stored": false, "x-none": true, "x-null": false, "x-ended": true}
	for _, c := range []struct{ caller, sql string }{
		{"job_failures", `SELECT coalesce(j.job_name, f.job_id::text), true FROM pgvigil.job_failures f
		   LEFT JOIN pgvigil.jobs j ON j.instance_id = f.instance_id AND j.scheduler = f.scheduler AND j.job_id = f.job_id
		  WHERE f.instance_id = $1 GROUP BY 1`},
		{"job_report_checks", `SELECT substr(object, length('pg_cron ') + 1), true FROM pgvigil.job_report_checks
		  WHERE instance_id = $1 AND check_name = 'job failing repeatedly'`},
		{"pg_jobs_running", `SELECT job_name, excluded_by IS NULL FROM pgvigil.pg_jobs_running($1)`},
		{"job_status_view", `SELECT job_name, status <> 'excluded' FROM pgvigil.job_status_view(ARRAY[$1::int])`},
	} {
		got := read(c.sql, id)
		for _, name := range []string{"x-stored", "x-none", "x-null", "x-ended"} {
			kept, seen := got[name]
			if c.caller == "job_failures" || c.caller == "job_report_checks" {
				kept = seen // a job left out has no row there
			} else if !seen {
				t.Errorf("JOBXCALL: red - %s has no row of %s", c.caller, name)
				continue
			}
			if kept != want[name] {
				t.Errorf("JOBXCALL: red - %s %s %s, want it %s", c.caller, map[bool]string{true: "keeps", false: "leaves out"}[kept], name,
					map[bool]string{true: "kept", false: "left out"}[want[name]])
			}
		}
		if c.caller == "job_failures" {
			for job, w := range map[string]bool{"15": false, "16": true} {
				if got[job] != w {
					t.Errorf("JOBXCALL: red - job_failures %s the failed run of job %s, whose job row was never read, want it %s",
						map[bool]string{true: "keeps", false: "leaves out"}[got[job]], job, map[bool]string{true: "kept", false: "left out"}[w])
				}
			}
		}
	}
	var taken int64
	var jobs *string
	if err := r.pool.QueryRow(ctx, `SELECT jobs_taken, jobs FROM pgvigil.job_exclusion_rows($1) WHERE exclusion_id = $2`, id, live).Scan(&taken, &jobs); err != nil {
		t.Fatal(err)
	}
	if listed := strings.Split(jxcText(jobs), ", "); taken != 2 || !jxcSameSet(listed, []string{"x-null", "x-stored"}) {
		t.Errorf("JOBXCALL: red - the exclusions' list says %s takes %d job(s), %q, want 2, x-null and x-stored", "*nightly_cleanup*", taken, jxcText(jobs))
	}
	var old *string
	if err := r.pool.QueryRow(ctx, `SELECT pgvigil.job_exclusion($1, 'x', $2)`, id, holds).Scan(&old); err != nil || old == nil {
		t.Errorf("JOBXCALL: red - 0102's three-argument job_exclusion no longer takes a stored command that holds the pattern (%v)", err)
	}
}

func jxcText(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func jxcSameSet(a, b []string) bool {
	a, b = append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(a)
	sort.Strings(b)
	return strings.Join(a, "|") == strings.Join(b, "|")
}
