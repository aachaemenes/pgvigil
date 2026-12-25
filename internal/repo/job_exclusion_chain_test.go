package repo

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestJobExclusionReplaceChain (PGVIGIL_REPO_DSN, migrated here; skipped without it): an edit of a job exclusion is ONE
// 'replace' (import_job_exclusion): it ends the old row and names its successor in the same transaction, the new row
// keeping the old one's level and instance (the payload's are not read). A stored result decides by its chain: an id
// the collector stored is taken by the live end of its chain of successors, so a read that fetched the exclusions
// before an edit and imported after it keeps the job left out, and a chain whose end was ended takes nothing.
// pgvigil.job_exclusion_live(id) is that end (NULL when the chain ends in an ended row); the successor is always a
// later row (a CHECK), so a chain has an end. The callers' rows build their chain by hand, so they rest on the chain
// rule alone and not on the operation.
func TestJobExclusionReplaceChain(t *testing.T) {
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
	id, err := r.EnsureInstance(ctx, fmt.Sprintf("pgv-t-jxr-%d", time.Now().UnixNano()%1000000000), "onprem", "17.0", 170000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		bg := context.Background()
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.job_runs WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.jobs WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.job_exclusions WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(bg, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	}()
	call := func(payload string) (outcome, detail string, x int64) {
		t.Helper()
		var p *int64
		if err := r.pool.QueryRow(ctx, `SELECT a->>'outcome', coalesce(a->>'detail', ''), (a->>'exclusion_id')::bigint FROM pgvigil.import_job_exclusion(now(), $1::jsonb) a`, payload).Scan(&outcome, &detail, &p); err != nil {
			t.Fatalf("the exclusion %s: %v", payload, err)
		}
		if p != nil {
			x = *p
		}
		return outcome, detail, x
	}
	add := func(pattern string) int64 {
		t.Helper()
		out, det, x := call(fmt.Sprintf(`{"op": "add", "level": "instance", "instance_id": %d, "match_on": "command", "pattern": %q, "ui_user": "pgv-t", "client": "test"}`, id, pattern))
		if out != "done" || x == 0 {
			t.Fatalf("JOBCHAIN: premise - the add of %s: %s %s", pattern, out, det)
		}
		return x
	}
	replace := func(old int64, pattern, note string) (string, string, int64) {
		return call(fmt.Sprintf(`{"op": "replace", "exclusion_id": %d, "level": "root", "instance_id": 0, "match_on": "command", "pattern": %q, "note": %q, "ui_user": "pgv-e", "client": "test"}`, old, pattern, note))
	}
	set := func(sql string, args ...any) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("JOBCHAIN: premise - %v\n%s", err, sql)
		}
	}

	// P1: an edit is one replace - the old row ended and its successor named, the new row on the old one's level and
	// instance with the new pattern and note, written by the editor
	a := add("*vacuum_nightly*")
	if out, det, b := replace(a, "*analyze_nightly*", "edited"); out != "done" || b == 0 {
		t.Errorf("JOBCHAIN: red - the replace of %d: %s %q, want done with the new exclusion's id", a, out, det)
	} else {
		var ended bool
		var succ *int64
		var level, pattern, note, by string
		var inst *int
		var live bool
		if err := r.pool.QueryRow(ctx, `SELECT o.ended_at IS NOT NULL, o.successor_id, n.level, n.instance_id, n.pattern, coalesce(n.note, ''), n.created_by, n.ended_at IS NULL
		    FROM pgvigil.job_exclusions o, pgvigil.job_exclusions n WHERE o.exclusion_id = $1 AND n.exclusion_id = $2`, a, b).Scan(&ended, &succ, &level, &inst, &pattern, &note, &by, &live); err != nil {
			t.Fatal(err)
		}
		if !ended || succ == nil || *succ != b || level != "instance" || inst == nil || *inst != id || pattern != "*analyze_nightly*" || note != "edited" || by != "pgv-e" || !live {
			t.Errorf("JOBCHAIN: red - after the replace: old ended %v, successor %v (want %d); new level %s instance %v pattern %s note %q by %s live %v",
				ended, succ, b, level, inst, pattern, note, by, live)
		}
	}
	// P2: an exclusion already ended is not replaced
	e := add("*old_one*")
	if out, det, _ := call(fmt.Sprintf(`{"op": "end", "exclusion_id": %d, "ui_user": "pgv-t", "client": "test"}`, e)); out != "done" {
		t.Fatalf("JOBCHAIN: premise - the end of %d: %s %s", e, out, det)
	}
	if out, det, _ := replace(e, "*old_two*", ""); out != "refused" || !strings.Contains(det, "no live exclusion") {
		t.Errorf("JOBCHAIN: red - the replace of the ended %d: %s %q, want refused with 'no live exclusion'", e, out, det)
	}
	// P3: a replace into a pattern another live exclusion of the same place holds is refused, and the old row stays live
	add("*taken_here*")
	c := add("*to_change*")
	if out, det, _ := replace(c, "*TAKEN_HERE*", ""); out != "refused" || !strings.Contains(det, "in force already") {
		t.Errorf("JOBCHAIN: red - the replace of %d into a pattern in force: %s %q, want refused with 'in force already'", c, out, det)
	}
	// P4: a replace that keeps the pattern and changes the note is one edit, not a pattern in force already
	d := add("*keep_pattern*")
	if out, det, d2 := replace(d, "*keep_pattern*", "a new note"); out != "done" || d2 == d || d2 == 0 {
		t.Errorf("JOBCHAIN: red - the replace of %d keeping its pattern: %s %q (new %d), want done with a new row", d, out, det, d2)
	}
	// P5: a successor is always a later row
	if _, err := r.pool.Exec(ctx, `UPDATE pgvigil.job_exclusions SET successor_id = exclusion_id WHERE exclusion_id = $1`, d); err == nil {
		t.Errorf("JOBCHAIN: red - a row named its own successor: the CHECK successor_id > exclusion_id is missing")
		set(`UPDATE pgvigil.job_exclusions SET successor_id = NULL WHERE exclusion_id = $1`, d)
	}

	// C: the callers by the chain. A replaced by B, set by hand; the job's stored result holds A (its read fetched the
	// exclusions before the edit and imported after it)
	ca, cb := add("*chain_job*"), add("*chain_job_v2*")
	set(`UPDATE pgvigil.job_exclusions SET ended_at = now(), ended_by = 'pgv-t', successor_id = $2 WHERE exclusion_id = $1`, ca, cb)
	at := time.Now().UTC().Truncate(time.Second)
	var rows []map[string]any
	for _, j := range []struct {
		id      int
		name    string
		command string
		ids     []int64
	}{{21, "x-chain", "CALL chain_job()", []int64{ca}}, {22, "x-free", "CALL other_job()", []int64{}}} {
		rows = append(rows, map[string]any{"kind": "job", "scheduler": "pg_cron", "job_id": j.id, "job_name": j.name,
			"command": j.command, "active": true, "command_exclusions": j.ids})
		for run := 1; run <= 3; run++ {
			rows = append(rows, map[string]any{"kind": "run", "scheduler": "pg_cron", "job_id": j.id, "run_id": run,
				"status": "failed", "command": j.command, "return_message": "ERROR: canceled", "command_exclusions": j.ids,
				"start_time": at.Add(-time.Duration(40-10*run) * time.Minute).Format(time.RFC3339),
				"end_time":   at.Add(-time.Duration(39-10*run) * time.Minute).Format(time.RFC3339), "duration_secs": 60})
		}
		rows = append(rows, map[string]any{"kind": "run", "scheduler": "pg_cron", "job_id": j.id, "run_id": 4,
			"status": "running", "command": j.command, "command_exclusions": j.ids, "start_time": at.Add(-5 * time.Minute).Format(time.RFC3339)})
	}
	if err := r.Import(ctx, id, "jobs", at, rows); err != nil {
		t.Fatal(err)
	}
	kept := func() map[string]map[string]bool { // caller -> job -> kept in its checks
		t.Helper()
		out := map[string]map[string]bool{}
		for _, c := range []struct{ caller, sql string }{
			{"job_failures", `SELECT coalesce(j.job_name, f.job_id::text), true FROM pgvigil.job_failures f
			   LEFT JOIN pgvigil.jobs j ON j.instance_id = f.instance_id AND j.scheduler = f.scheduler AND j.job_id = f.job_id
			  WHERE f.instance_id = $1 GROUP BY 1`},
			{"job_report_checks", `SELECT substr(object, length('pg_cron ') + 1), true FROM pgvigil.job_report_checks
			  WHERE instance_id = $1 AND check_name = 'job failing repeatedly'`},
			{"pg_jobs_running", `SELECT job_name, excluded_by IS NULL FROM pgvigil.pg_jobs_running($1)`},
			{"job_status_view", `SELECT job_name, status <> 'excluded' FROM pgvigil.job_status_view(ARRAY[$1::int])`},
		} {
			q, err := r.pool.Query(ctx, c.sql, id)
			if err != nil {
				t.Fatalf("%v\n%s", err, c.sql)
			}
			got := map[string]bool{}
			for q.Next() {
				var k string
				var v bool
				if err := q.Scan(&k, &v); err != nil {
					t.Fatal(err)
				}
				got[k] = v
			}
			q.Close()
			out[c.caller] = got
		}
		return out
	}
	callers := func(wantChain bool, when string) {
		t.Helper()
		for caller, got := range kept() {
			for _, name := range []string{"x-chain", "x-free"} {
				k, seen := got[name]
				if caller == "job_failures" || caller == "job_report_checks" {
					k = seen // a job left out has no row there
				} else if !seen {
					t.Errorf("JOBCHAIN: premise - %s has no row of %s", caller, name)
					continue
				}
				want := name == "x-free" || wantChain
				if k != want {
					t.Errorf("JOBCHAIN: red - %s, %s: %s kept %v, want %v", when, caller, name, k, want)
				}
			}
		}
	}
	one := func(sql string, args ...any) (s string) {
		t.Helper()
		var p *string
		if err := r.pool.QueryRow(ctx, sql, args...).Scan(&p); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
		if p != nil {
			s = *p
		}
		return s
	}
	when := "A replaced by a live B, the stored result {A}"
	if got := one(`SELECT pgvigil.job_exclusion($1, 'x-chain', 'CALL chain_job()', ARRAY[$2::bigint])`, id, ca); !strings.Contains(got, "*chain_job_v2*") {
		t.Errorf("JOBCHAIN: red - %s: job_exclusion reads %q, want B's line (*chain_job_v2*)", when, got)
	}
	callers(false, when)
	if got := one(`SELECT jobs_taken || ' ' || coalesce(jobs, '') FROM pgvigil.job_exclusion_rows($1) WHERE exclusion_id = $2`, id, cb); got != "1 x-chain" {
		t.Errorf("JOBCHAIN: red - %s: the list counts for B %q, want '1 x-chain'", when, got)
	}
	if got := one(`SELECT pgvigil.job_exclusion_live($1)::text`, ca); got != fmt.Sprint(cb) {
		t.Errorf("JOBCHAIN: red - job_exclusion_live(A) reads %q, want B (%d)", got, cb)
	}
	// a chain of three: the live end is its last row
	x1, x2, x3 := add("*three_a*"), add("*three_b*"), add("*three_c*")
	set(`UPDATE pgvigil.job_exclusions SET ended_at = now(), ended_by = 'pgv-t', successor_id = $2 WHERE exclusion_id = $1`, x1, x2)
	set(`UPDATE pgvigil.job_exclusions SET ended_at = now(), ended_by = 'pgv-t', successor_id = $2 WHERE exclusion_id = $1`, x2, x3)
	if got := one(`SELECT pgvigil.job_exclusion_live($1)::text`, x1); got != fmt.Sprint(x3) {
		t.Errorf("JOBCHAIN: red - job_exclusion_live along three rows reads %q, want the last (%d)", got, x3)
	}
	set(`UPDATE pgvigil.job_exclusions SET ended_at = now(), ended_by = 'pgv-t' WHERE exclusion_id = $1`, x3)
	if got := one(`SELECT pgvigil.job_exclusion_live($1)::text`, x1); got != "" {
		t.Errorf("JOBCHAIN: red - a chain whose last row was ended: job_exclusion_live reads %q, want NULL", got)
	}

	// B ended with no successor: the chain takes nothing, and every caller keeps the job (the guard of a chain's end)
	set(`UPDATE pgvigil.job_exclusions SET ended_at = now(), ended_by = 'pgv-t' WHERE exclusion_id = $1`, cb)
	when = "A replaced by B, then B ended"
	if got := one(`SELECT pgvigil.job_exclusion($1, 'x-chain', 'CALL chain_job()', ARRAY[$2::bigint])`, id, ca); got != "" {
		t.Errorf("JOBCHAIN: red - %s: job_exclusion reads %q, want NULL", when, got)
	}
	callers(true, when)
	if got := one(`SELECT pgvigil.job_exclusion_live($1)::text`, ca); got != "" {
		t.Errorf("JOBCHAIN: red - %s: job_exclusion_live(A) reads %q, want NULL", when, got)
	}
}
