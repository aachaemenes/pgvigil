package repo

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestJobCommandExclusionsReader (PGVIGIL_REPO_DSN, migrated here; skipped without it): F8's road - the collector reads
// the live command exclusions that reach an instance (its own and the fleet's; never a name exclusion, an ended one
// or another instance's) through a reader its login may execute, and a job and a run each have the column the result
// is stored in (pgvigil.jobs.command_exclusions, and pgvigil.job_runs.command_exclusions for a run whose job was never
// read: M5).
func TestJobCommandExclusionsReader(t *testing.T) {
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
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	sfx := time.Now().UnixNano() % 1000000000
	var a, b int
	for i, p := range []*int{&a, &b} {
		if err := conn.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', '17.0', 170000, false, '{}'::text[], 'postgres')`,
			fmt.Sprintf("pgv-t-jcx%d-%d", i, sfx)).Scan(p); err != nil {
			t.Fatal(err)
		}
	}
	var made []int64
	defer func() {
		_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.job_exclusions WHERE exclusion_id = ANY($1)`, made)
		_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE instance_id = ANY($1)`, []int{a, b})
		_, _ = conn.Exec(context.Background(), `DROP ROLE IF EXISTS pgv_t_jcx`)
	}()
	add := func(level string, inst int, on, pattern string) int64 {
		t.Helper()
		payload := fmt.Sprintf(`{"op": "add", "level": %q, "match_on": %q, "pattern": %q, "ui_user": "pgv-t", "client": "test"%s}`,
			level, on, pattern, map[bool]string{true: fmt.Sprintf(`, "instance_id": %d`, inst), false: ""}[level == "instance"])
		var out, detail string
		var id *int64
		if err := conn.QueryRow(ctx, `SELECT a->>'outcome', coalesce(a->>'detail', ''), (a->>'exclusion_id')::bigint FROM pgvigil.import_job_exclusion(now(), $1::jsonb) a`, payload).Scan(&out, &detail, &id); err != nil || out != "done" || id == nil {
			t.Fatalf("the exclusion %s %s %q: %v %s %s", level, on, pattern, err, out, detail)
		}
		made = append(made, *id)
		return *id
	}
	own := add("instance", a, "command", "pg_dump*")
	fleet := add("root", 0, "command", "*vacuum*")
	add("instance", a, "name", "nightly*")
	add("instance", b, "command", "other*")
	ended := add("instance", a, "command", "old*")
	var out string
	if err := conn.QueryRow(ctx, `SELECT a->>'outcome' FROM pgvigil.import_job_exclusion(now(), $1::jsonb) a`,
		fmt.Sprintf(`{"op": "end", "exclusion_id": %d, "ui_user": "pgv-t", "client": "test"}`, ended)).Scan(&out); err != nil || out != "done" {
		t.Fatalf("ending the exclusion: %v %s", err, out)
	}
	for _, q := range []string{`DROP ROLE IF EXISTS pgv_t_jcx`, `CREATE ROLE pgv_t_jcx IN ROLE pgvigil_collector`} {
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE pgv_t_jcx`); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, `SELECT exclusion_id, pattern FROM pgvigil.import_job_command_exclusions($1)`, a)
	var got []string
	if err == nil {
		for rows.Next() {
			var id int64
			var p string
			if err = rows.Scan(&id, &p); err != nil {
				break
			}
			got = append(got, fmt.Sprintf("%d %s", id, p))
		}
		rows.Close()
		if err == nil {
			err = rows.Err()
		}
	}
	if err != nil {
		t.Errorf("JOBCMDX: red - the collector's read of the instance's command exclusions: %v", err)
	} else {
		sort.Strings(got)
		want := []string{fmt.Sprintf("%d pg_dump*", own), fmt.Sprintf("%d *vacuum*", fleet)}
		sort.Strings(want)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("JOBCMDX: red - the collector reads %v, want the instance's and the fleet's live command exclusions %v", got, want)
		}
	}
	_ = tx.Rollback(ctx)
	for _, tbl := range []string{"jobs", "job_runs"} {
		var n int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_attribute WHERE attrelid = ('pgvigil.' || $1)::regclass AND attname = 'command_exclusions' AND NOT attisdropped`, tbl).Scan(&n); err != nil || n != 1 {
			t.Errorf("JOBCMDX: red - pgvigil.%s has no command_exclusions column (%v)", tbl, err)
		}
	}
}

// TestImportJobsStoresCommandExclusions (PGVIGIL_REPO_DSN, migrated here; skipped without it): F8's road at the store -
// import_jobs keeps the ids the collector's match sent with a job and with a run (0741); an empty result is stored as
// '{}', 'matched none', and a row sent without a result as NULL, 'not matched' (the callers then fall back to the
// stored command), so the two never read alike; a later read replaces the job's result with its own.
func TestImportJobsStoresCommandExclusions(t *testing.T) {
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
	id, err := r.EnsureInstance(ctx, fmt.Sprintf("pgv-t-jcxi-%d", time.Now().UnixNano()%1000000000), "onprem", "17.0", 170000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = r.pool.Exec(context.Background(), `DELETE FROM pgvigil.job_runs WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(context.Background(), `DELETE FROM pgvigil.jobs WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	}()
	at := time.Now().UTC().Truncate(time.Second)
	read := func(rows []map[string]any) {
		t.Helper()
		if err := r.Import(ctx, id, "jobs", at, rows); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Minute)
	}
	read([]map[string]any{
		{"kind": "job", "scheduler": "pg_cron", "job_id": 7, "job_name": "nightly", "command": "VACUUM", "command_exclusions": []int64{3, 5}},
		{"kind": "job", "scheduler": "pg_cron", "job_id": 8, "job_name": "plain", "command": "SELECT 1"},
		{"kind": "job", "scheduler": "pg_cron", "job_id": 10, "job_name": "untaken", "command": "REINDEX x", "command_exclusions": []int64{}},
		{"kind": "run", "scheduler": "pg_cron", "job_id": 9, "run_id": 1, "status": "failed", "command": "pg_dump x",
			"start_time": at.Add(-time.Minute).Format(time.RFC3339), "command_exclusions": []int64{4}},
		{"kind": "run", "scheduler": "pg_cron", "job_id": 9, "run_id": 2, "status": "failed", "command": "pg_dump y",
			"start_time": at.Add(-time.Minute).Format(time.RFC3339), "command_exclusions": []int64{}},
	})
	// the stored array as its text, NULL said as NULL: a scan into []int64 reads NULL and '{}' alike
	got := func(sql string, args ...any) string {
		t.Helper()
		var v string
		if err := r.pool.QueryRow(ctx, sql, args...).Scan(&v); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
		return v
	}
	job := `SELECT coalesce(command_exclusions::text, 'NULL') FROM pgvigil.jobs WHERE instance_id = $1 AND job_id = $2`
	run := `SELECT coalesce(command_exclusions::text, 'NULL') FROM pgvigil.job_runs WHERE instance_id = $1 AND job_id = 9 AND run_id = $2`
	for _, c := range []struct{ name, got, want string }{
		{"the job the match took", got(job, id, 7), "{3,5}"},
		{"a job sent without a result", got(job, id, 8), "NULL"},
		{"a job the match took none of", got(job, id, 10), "{}"},
		{"a run whose job was never read", got(run, id, 1), "{4}"},
		{"a run of that job the match took none of", got(run, id, 2), "{}"},
	} {
		if c.got != c.want {
			t.Errorf("JOBCMDX: red - %s stores %s, want %s", c.name, c.got, c.want)
		}
	}
	read([]map[string]any{
		{"kind": "job", "scheduler": "pg_cron", "job_id": 7, "job_name": "nightly", "command": "VACUUM", "command_exclusions": nil},
		{"kind": "job", "scheduler": "pg_cron", "job_id": 10, "job_name": "untaken", "command": "REINDEX x", "command_exclusions": []int64{2}},
	})
	if g := got(job, id, 7); g != "NULL" {
		t.Errorf("JOBCMDX: red - the next read's 'not matched' (null) leaves the job's %s, want NULL", g)
	}
	if g := got(job, id, 10); g != "{2}" {
		t.Errorf("JOBCMDX: red - the next read's result leaves the job's %s, want {2}", g)
	}
}

// TestImportJobsKeepsTheLastCommandResult (PGVIGIL_REPO_DSN, migrated here; skipped without it): the design's M6 at the
// store - a read whose exclusions read failed sends its rows with no command_exclusions key, and each job and run keeps
// the result of its last matched read (never NULL, which would put it on the fallback); a read that matched refreshes
// the result of every run it returns, an ended run too (outside the import's end_time guard), and its null ('not
// matched') is stored as NULL; a vanished job keeps its last result.
func TestImportJobsKeepsTheLastCommandResult(t *testing.T) {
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
	id, err := r.EnsureInstance(ctx, fmt.Sprintf("pgv-t-jcxk-%d", time.Now().UnixNano()%1000000000), "onprem", "17.0", 170000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = r.pool.Exec(context.Background(), `DELETE FROM pgvigil.job_runs WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(context.Background(), `DELETE FROM pgvigil.jobs WHERE instance_id = $1`, id)
		_, _ = r.pool.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	}()
	at := time.Now().UTC().Truncate(time.Second)
	start, end := at.Add(-10*time.Minute).Format(time.RFC3339), at.Add(-9*time.Minute).Format(time.RFC3339)
	job := func(n int, name string, ids ...any) map[string]any {
		m := map[string]any{"kind": "job", "scheduler": "pg_cron", "job_id": n, "job_name": name, "command": "VACUUM", "active": true}
		if len(ids) > 0 {
			m["command_exclusions"] = ids[0]
		}
		return m
	}
	ended := func(ids ...any) map[string]any {
		m := map[string]any{"kind": "run", "scheduler": "pg_cron", "job_id": 21, "run_id": 1, "status": "failed", "command": "VACUUM",
			"start_time": start, "end_time": end, "duration_secs": 60}
		if len(ids) > 0 {
			m["command_exclusions"] = ids[0]
		}
		return m
	}
	read := func(rows ...map[string]any) {
		t.Helper()
		if err := r.Import(ctx, id, "jobs", at, rows); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Minute)
	}
	got := func(sql string, args ...any) string {
		t.Helper()
		var v string
		if err := r.pool.QueryRow(ctx, sql, args...).Scan(&v); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
		return v
	}
	jobQ := `SELECT coalesce(command_exclusions::text, 'NULL') FROM pgvigil.jobs WHERE instance_id = $1 AND job_id = $2`
	runQ := `SELECT coalesce(command_exclusions::text, 'NULL') FROM pgvigil.job_runs WHERE instance_id = $1 AND job_id = 21 AND run_id = 1`
	check := func(when string, cases ...[3]string) {
		t.Helper()
		for _, c := range cases {
			if c[1] != c[2] {
				t.Errorf("JOBCMDK: red - %s, %s stores %s, want %s", when, c[0], c[1], c[2])
			}
		}
	}
	read(job(21, "kept", []int64{3}), job(22, "vanishes", []int64{3}), ended([]int64{}))
	read(job(21, "kept"), job(22, "vanishes"), ended()) // the exclusions read failed: no key on any row
	check("after a read whose exclusions read failed",
		[3]string{"job 21", got(jobQ, id, 21), "{3}"}, [3]string{"job 22", got(jobQ, id, 22), "{3}"},
		[3]string{"its ended run", got(runQ, id), "{}"})
	read(job(21, "kept", nil), job(22, "vanishes", []int64{6}), ended([]int64{5}))
	check("after a read that matched",
		[3]string{"job 21, not matched", got(jobQ, id, 21), "NULL"}, [3]string{"job 22", got(jobQ, id, 22), "{6}"},
		[3]string{"job 21's ended run, returned again", got(runQ, id), "{5}"})
	read(job(21, "kept", []int64{}))
	var present bool
	if err := r.pool.QueryRow(ctx, `SELECT is_present FROM pgvigil.jobs WHERE instance_id = $1 AND job_id = 22`, id).Scan(&present); err != nil || present {
		t.Fatalf("job 22 should have vanished: present %v, %v", present, err)
	}
	check("after a read without job 22", [3]string{"the vanished job 22", got(jobQ, id, 22), "{6}"})
}
