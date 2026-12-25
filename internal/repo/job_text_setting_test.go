package repo

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// TestJobTextSettingTrackAndDiff (PGVIGIL_REPO_DSN, migrated here; skipped without it): a job version carries the
// query_text setting its read stored the command under (job_versions.text_setting; NULL = not known: a version kept
// before this release or by a collector not yet upgraded), and the version track and the diff grid compare a command
// only where both sides stored it under one setting that keeps it (full, or normalized: shapes):
//   - the track: a move from full to none records no version of its own; a schedule changed in a read under none, and
//     an active flag changed in the read that moves to normalized, each record their version with the command 'not
//     compared'; under normalized a command whose shape did not change records none, one whose shape changed does; an
//     older collector's read (no setting) records no command version; SQL Server's the same through import_mssql_jobs;
//   - the diff grid: two instances under none read 'not compared', never 'same'; full against normalized 'not compared'
//     with no command entry; two under full 'same'; two under normalized 'same' with the shape named; unnamed pg_cron jobs
//     under none are never paired; one instance at two times across a move shows its schedule and no command entry; a
//     NULL setting against full is 'not compared'; two SQL Server steps whose command is NULL at the source, both under
//     full, are 'same'.
func TestJobTextSettingTrackAndDiff(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	r, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	sfx := time.Now().UnixNano() % 1000000000
	var ids []int
	inst := func(engine, tag string) int {
		t.Helper()
		id, err := r.EnsureInstanceEngine(ctx, engine, fmt.Sprintf("pgv-t-jts-%s-%d", tag, sfx), "onprem", "17.0", 170000, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		return id
	}
	defer func() {
		bg := context.Background()
		for _, q := range []string{`DELETE FROM pgvigil.job_versions WHERE instance_id = ANY($1)`, `DELETE FROM pgvigil.job_runs WHERE instance_id = ANY($1)`,
			`DELETE FROM pgvigil.jobs WHERE instance_id = ANY($1)`, `DELETE FROM pgvigil.mssql_jobs WHERE instance_id = ANY($1)`,
			`DELETE FROM pgvigil.mssql_hadr_reads WHERE instance_id = ANY($1)`, `DELETE FROM pgvigil.instances WHERE instance_id = ANY($1)`} {
			if _, err := r.pool.Exec(bg, q, ids); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
	}()
	// cron is one pg_cron job row: name "" = an unnamed job, command "" = not stored, setting "" = an older collector's
	cron := func(job int, name, schedule, command string, active bool, setting string) string {
		s := fmt.Sprintf(`{"kind": "job", "scheduler": "pg_cron", "job_id": %d, "schedule": %q, "datname": "app", "run_as": "postgres", "active": %v`, job, schedule, active)
		if name != "" {
			s += fmt.Sprintf(`, "job_name": %q`, name)
		}
		if command != "" {
			s += fmt.Sprintf(`, "command": %q`, command)
		}
		if setting != "" {
			s += fmt.Sprintf(`, "text_setting": %q`, setting)
		}
		return s + "}"
	}
	read := func(id int, at string, rows ...string) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_jobs($1, $2::timestamptz, $3::jsonb)`, id, at, "["+strings.Join(rows, ", ")+"]"); err != nil {
			t.Fatalf("JOBSETTING: premise - the read of %d at %s: %v", id, at, err)
		}
	}
	type version struct {
		n       int
		setting string
		changes string
	}
	versions := func(id int, scheduler, job string) []version {
		t.Helper()
		rows, err := r.pool.Query(ctx, `SELECT version_no, coalesce(text_setting, '<NULL>'), coalesce(changes::text, '')
			FROM pgvigil.job_versions WHERE instance_id = $1 AND scheduler = $2 AND job_id = $3 ORDER BY valid_from`, id, scheduler, job)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []version
		for rows.Next() {
			var v version
			if err := rows.Scan(&v.n, &v.setting, &v.changes); err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		return out
	}
	notCompared := func(changes string) bool {
		return strings.Contains(changes, `"field": "command"`) && strings.Contains(changes, "not compared")
	}

	// THE TRACK, pg_cron
	p1 := inst(config.EnginePostgres, "p1")
	read(p1, "2026-12-15 01:00:00+00", cron(1, "nightly", "0 3 * * *", "SELECT purge(1)", true, "full"))
	read(p1, "2026-12-15 02:00:00+00", cron(1, "nightly", "0 3 * * *", "", true, "none"))
	if v := versions(p1, "pg_cron", "1"); len(v) != 1 {
		t.Errorf("JOBSETTING: red - a move from full to none records a version of its own: %d versions %v", len(v), v)
	}
	read(p1, "2026-12-15 03:00:00+00", cron(1, "nightly", "0 4 * * *", "", true, "none"))
	if v := versions(p1, "pg_cron", "1"); len(v) == 0 || !strings.Contains(v[len(v)-1].changes, `"schedule"`) || !notCompared(v[len(v)-1].changes) {
		t.Errorf("JOBSETTING: red - a schedule changed under none, want its version with the command 'not compared': %v", v)
	}
	read(p1, "2026-12-15 04:00:00+00", cron(1, "nightly", "0 4 * * *", "SELECT purge($1)", false, "normalized"))
	if v := versions(p1, "pg_cron", "1"); len(v) == 0 || !strings.Contains(v[len(v)-1].changes, `"active"`) || !notCompared(v[len(v)-1].changes) {
		t.Errorf("JOBSETTING: red - the move to normalized with an active change, want its version with the command 'not compared': %v", v)
	}
	before := len(versions(p1, "pg_cron", "1"))
	read(p1, "2026-12-15 05:00:00+00", cron(1, "nightly", "0 4 * * *", "SELECT purge($1)", false, "normalized"))
	read(p1, "2026-12-15 06:00:00+00", cron(1, "nightly", "0 4 * * *", "SELECT purge($1)", false, ""))
	if v := versions(p1, "pg_cron", "1"); len(v) != before {
		t.Errorf("JOBSETTING: guard - the same shape, then an older collector's read, recorded versions: %v", v[before:])
	}
	read(p1, "2026-12-15 07:00:00+00", cron(1, "nightly", "0 4 * * *", "SELECT purge($1, $2)", false, "normalized"))
	if v := versions(p1, "pg_cron", "1"); len(v) != before+1 || !strings.Contains(v[len(v)-1].changes, "purge($1, $2)") {
		t.Errorf("JOBSETTING: guard - a shape that changed under normalized, want its version: %v", v)
	}
	var settings []string
	for _, v := range versions(p1, "pg_cron", "1") {
		settings = append(settings, v.setting)
	}
	if got := strings.Join(settings, ","); got != "full,none,normalized,normalized" {
		t.Errorf("JOBSETTING: red - each version's setting %s, want full,none,normalized,normalized", got)
	}

	// THE TRACK, SQL Server
	ms := func(id int, at, setting string, command *string) {
		t.Helper()
		step := `{"kind": "step", "job_id": "J1", "step_id": 1, "step_name": "purge", "subsystem": "TSQL", "database_name": "app"`
		if command != nil {
			step += fmt.Sprintf(`, "command": %q`, *command)
		}
		payload := fmt.Sprintf(`[{"kind": "job", "job_id": "J1", "name": "nj", "enabled": 1, "owner": "sa", "text_setting": %q}, %s}]`, setting, step)
		if _, err := r.pool.Exec(ctx, `SELECT pgvigil.import_mssql_jobs($1, $2::timestamptz, $3::jsonb)`, id, at, payload); err != nil {
			t.Fatalf("JOBSETTING: premise - the SQL Server read of %d at %s: %v", id, at, err)
		}
	}
	del := "DELETE FROM dbo.t WHERE id = 1"
	s1 := inst(config.EngineSQLServer, "s1")
	ms(s1, "2026-12-15 01:00:00+00", "full", &del)
	if v := versions(s1, "sqlagent", "J1"); len(v) != 1 || v[0].setting != "full" {
		t.Errorf("JOBSETTING: red - a SQL Server version under full, want its setting full: %v", v)
	}
	ms(s1, "2026-12-15 02:00:00+00", "none", nil)
	if v := versions(s1, "sqlagent", "J1"); len(v) != 1 {
		t.Errorf("JOBSETTING: red - a SQL Server move from full to none records a version of its own: %v", v)
	}

	// THE DIFF GRID
	type row struct {
		name, a, b, status string
		fields             []map[string]any
	}
	diff := func(a int, atA *string, b int, atB *string) []row {
		t.Helper()
		rows, err := r.pool.Query(ctx, `SELECT coalesce(job_name, ''), coalesce(a_job_id, ''), coalesce(b_job_id, ''), status, coalesce(fields, '[]'::jsonb)
			FROM pgvigil.diff_jobs($1, $2::timestamptz, $3, $4::timestamptz)`, a, atA, b, atB)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []row
		for rows.Next() {
			var x row
			if err := rows.Scan(&x.name, &x.a, &x.b, &x.status, &x.fields); err != nil {
				t.Fatal(err)
			}
			out = append(out, x)
		}
		return out
	}
	named := func(rs []row, name string) row {
		for _, x := range rs {
			if x.name == name {
				return x
			}
		}
		return row{status: "<no row>"}
	}
	// commandDiff: a command field compared as a change (an entry with old or new); an 'info' entry is no compare
	commandDiff := func(x row) bool {
		for _, f := range x.fields {
			path, _ := f["field"].(string)
			_, isOld := f["old"]
			_, isNew := f["new"]
			_, isA := f["a"]
			_, isB := f["b"]
			if (path == "command" || strings.HasSuffix(path, " / command")) && (isOld || isNew || isA || isB) {
				return true
			}
		}
		return false
	}
	has := func(x row, path, word string) bool {
		for _, f := range x.fields {
			if p, _ := f["field"].(string); p == path && strings.Contains(fmt.Sprint(f), word) {
				return true
			}
		}
		return false
	}
	p2, p3 := inst(config.EnginePostgres, "p2"), inst(config.EnginePostgres, "p3")
	read(p2, "2026-12-15 01:00:00+00", cron(1, "nightly", "0 3 * * *", "", true, "none"), cron(11, "", "0 5 * * *", "", true, "none"), cron(12, "", "0 6 * * *", "", true, "none"))
	read(p3, "2026-12-15 01:00:00+00", cron(1, "nightly", "0 3 * * *", "", true, "none"), cron(21, "", "0 5 * * *", "", true, "none"), cron(22, "", "0 6 * * *", "", true, "none"))
	d := diff(p2, nil, p3, nil)
	if x := named(d, "nightly"); x.status != "not compared" {
		t.Errorf("JOBSETTING: red - two instances under none read %q, want 'not compared'", x.status)
	}
	unpaired := 0
	for _, x := range d {
		if x.name == "" && (x.a == "") != (x.b == "") && x.status == "not compared" {
			unpaired++
		}
	}
	if unpaired != 4 {
		t.Errorf("JOBSETTING: red - unnamed pg_cron jobs under none, want four rows of one side each 'not compared': %v", d)
	}
	p4, p5, p6, p7, p8 := inst(config.EnginePostgres, "p4"), inst(config.EnginePostgres, "p5"), inst(config.EnginePostgres, "p6"), inst(config.EnginePostgres, "p7"), inst(config.EnginePostgres, "p8")
	read(p4, "2026-12-15 01:00:00+00", cron(1, "weekly", "0 3 * * 0", "SELECT purge(7)", true, "full"))
	read(p5, "2026-12-15 01:00:00+00", cron(1, "weekly", "0 3 * * 0", "SELECT purge($1)", true, "normalized"))
	read(p6, "2026-12-15 01:00:00+00", cron(1, "weekly", "0 3 * * 0", "SELECT purge(7)", true, "full"))
	read(p7, "2026-12-15 01:00:00+00", cron(1, "weekly", "0 3 * * 0", "SELECT purge($1)", true, "normalized"))
	read(p8, "2026-12-15 01:00:00+00", cron(1, "weekly", "0 3 * * 0", "SELECT purge(7)", true, ""))
	if x := named(diff(p4, nil, p5, nil), "weekly"); x.status != "not compared" || commandDiff(x) {
		t.Errorf("JOBSETTING: red - full against normalized reads %q %v, want 'not compared' with no command compared", x.status, x.fields)
	}
	if x := named(diff(p4, nil, p6, nil), "weekly"); x.status != "same" {
		t.Errorf("JOBSETTING: guard - two instances under full read %q %v, want same", x.status, x.fields)
	}
	if x := named(diff(p5, nil, p7, nil), "weekly"); x.status != "same" || !has(x, "command", "shape") {
		t.Errorf("JOBSETTING: red - two instances under normalized read %q %v, want same with the shape named", x.status, x.fields)
	}
	if x := named(diff(p8, nil, p4, nil), "weekly"); x.status != "not compared" {
		t.Errorf("JOBSETTING: red - a NULL setting against full reads %q, want 'not compared', never as full", x.status)
	}
	at1, at3 := "2026-12-15 01:30:00+00", "2026-12-15 03:30:00+00"
	if x := named(diff(p1, &at1, p1, &at3), "nightly"); x.status != "different" || !has(x, "schedule", "0 4") || commandDiff(x) {
		t.Errorf("JOBSETTING: red - one instance across a move reads %q %v, want different by its schedule, its command not compared", x.status, x.fields)
	}
	s2, s3 := inst(config.EngineSQLServer, "s2"), inst(config.EngineSQLServer, "s3")
	ms(s2, "2026-12-15 01:00:00+00", "full", nil)
	ms(s3, "2026-12-15 01:00:00+00", "full", nil)
	if x := named(diff(s2, nil, s3, nil), "nj"); x.status != "same" {
		t.Errorf("JOBSETTING: guard - two SQL Server steps with no command at the source, both under full, read %q %v, want same", x.status, x.fields)
	}

	// THE GRID'S UNNAMED JOBS: an unnamed pg_cron job on one side only, under full and under a NULL setting, and an
	// unnamed pair under none against full - each side's job comes back as a row (none is dropped from the grid or its
	// counts)
	sideRow := func(rs []row, side, job string) bool {
		for _, x := range rs {
			if x.name == "" && (side == "a" && x.a == job || side == "b" && x.b == job) {
				return true
			}
		}
		return false
	}
	u1, u2, u3, u4, u5 := inst(config.EnginePostgres, "u1"), inst(config.EnginePostgres, "u2"), inst(config.EnginePostgres, "u3"),
		inst(config.EnginePostgres, "u4"), inst(config.EnginePostgres, "u5")
	read(u1, "2026-12-15 01:00:00+00", cron(31, "", "0 7 * * *", "SELECT u_a()", true, "full"))
	read(u2, "2026-12-15 01:00:00+00", cron(32, "", "0 7 * * *", "SELECT u_a()", true, ""))
	read(u3, "2026-12-15 01:00:00+00", cron(1, "named", "0 9 * * *", "SELECT u_n()", true, "full"))
	read(u4, "2026-12-15 01:00:00+00", cron(41, "", "0 8 * * *", "", true, "none"))
	read(u5, "2026-12-15 01:00:00+00", cron(51, "", "0 8 * * *", "SELECT u_b()", true, "full"))
	if d := diff(u1, nil, u3, nil); !sideRow(d, "a", "31") {
		t.Errorf("JOBSETTING: red - an unnamed job on one side only under full is no row of the grid: %v", d)
	}
	if d := diff(u2, nil, u3, nil); !sideRow(d, "a", "32") {
		t.Errorf("JOBSETTING: red - an unnamed job on one side only under a NULL setting is no row of the grid: %v", d)
	}
	if d := diff(u4, nil, u5, nil); !sideRow(d, "a", "41") || !sideRow(d, "b", "51") {
		t.Errorf("JOBSETTING: red - an unnamed pair under none against full, want each side's job as a row: %v", d)
	}

	// THE TRACK COMPARES READ AGAINST READ: a version kept with a NULL setting, then two full reads whose command
	// changed, records the command's version; the same through SQL Server's path; a move from full to normalized, then
	// a read under normalized whose shape changed, records a version
	n1 := inst(config.EnginePostgres, "n1")
	read(n1, "2026-12-15 01:00:00+00", cron(1, "upg", "0 3 * * *", "SELECT n_purge(1)", true, ""))
	read(n1, "2026-12-15 02:00:00+00", cron(1, "upg", "0 3 * * *", "SELECT n_purge(1)", true, "full"))
	read(n1, "2026-12-15 03:00:00+00", cron(1, "upg", "0 3 * * *", "SELECT n_purge(2)", true, "full"))
	if v := versions(n1, "pg_cron", "1"); len(v) != 2 || !strings.Contains(v[len(v)-1].changes, "n_purge(2)") {
		t.Errorf("JOBSETTING: red - a version kept with NULL, then two full reads with a changed command, want the command's version: %v", v)
	}
	c1, c2 := "DELETE FROM dbo.t WHERE id = 1", "DELETE FROM dbo.t WHERE id = 2"
	s4 := inst(config.EngineSQLServer, "s4")
	ms(s4, "2026-12-15 01:00:00+00", "", &c1)
	ms(s4, "2026-12-15 02:00:00+00", "full", &c1)
	ms(s4, "2026-12-15 03:00:00+00", "full", &c2)
	if v := versions(s4, "sqlagent", "J1"); len(v) != 2 || !strings.Contains(v[len(v)-1].changes, "id = 2") {
		t.Errorf("JOBSETTING: red - SQL Server: a version kept with NULL, then two full reads with a changed command, want the command's version: %v", v)
	}
	n2 := inst(config.EnginePostgres, "n2")
	read(n2, "2026-12-15 01:00:00+00", cron(1, "mv", "0 3 * * *", "SELECT m_purge(1)", true, "full"))
	read(n2, "2026-12-15 02:00:00+00", cron(1, "mv", "0 3 * * *", "SELECT m_purge($1)", true, "normalized"))
	read(n2, "2026-12-15 03:00:00+00", cron(1, "mv", "0 3 * * *", "SELECT m_purge($1, $2)", true, "normalized"))
	if v := versions(n2, "pg_cron", "1"); len(v) != 2 || !strings.Contains(v[len(v)-1].changes, "changed, read under query_text normalized") {
		t.Errorf("JOBSETTING: red - a move from full to normalized, then a shape that changed under normalized, want a version whose command reads 'changed, read under query_text normalized': %v", v)
	}

	// A READ BACK TO THE NEWEST VERSION'S DEFINITION: a version kept with a NULL setting (x(1)), a full read x(2), then
	// a full read x(1) again - one version, its setting written as full, never a second version equal to the first;
	// on both engines
	b1 := inst(config.EnginePostgres, "b1")
	read(b1, "2026-12-15 01:00:00+00", cron(1, "back", "0 3 * * *", "SELECT b_purge(1)", true, ""))
	read(b1, "2026-12-15 02:00:00+00", cron(1, "back", "0 3 * * *", "SELECT b_purge(2)", true, "full"))
	read(b1, "2026-12-15 03:00:00+00", cron(1, "back", "0 3 * * *", "SELECT b_purge(1)", true, "full"))
	if v := versions(b1, "pg_cron", "1"); len(v) != 1 || v[0].setting != "full" {
		t.Errorf("JOBSETTING: red - NULL x(1), full x(2), full x(1): want one version with its setting full: %v", v)
	}
	s5 := inst(config.EngineSQLServer, "s5")
	ms(s5, "2026-12-15 01:00:00+00", "", &c1)
	ms(s5, "2026-12-15 02:00:00+00", "full", &c2)
	ms(s5, "2026-12-15 03:00:00+00", "full", &c1)
	if v := versions(s5, "sqlagent", "J1"); len(v) != 1 || v[0].setting != "full" {
		t.Errorf("JOBSETTING: red - SQL Server: NULL x(1), full x(2), full x(1): want one version with its setting full: %v", v)
	}

	// A GUARD (green before and after): under normalized a version kept with NULL holds the full text, so two
	// normalized reads of an unchanged job write no setting into it (its definition is not the read's) and record no
	// version; the grid reads it 'not compared' against another instance under normalized
	g1, g2 := inst(config.EnginePostgres, "g1"), inst(config.EnginePostgres, "g2")
	read(g1, "2026-12-15 01:00:00+00", cron(1, "keep", "0 3 * * *", "SELECT k_purge(1)", true, ""))
	read(g1, "2026-12-15 02:00:00+00", cron(1, "keep", "0 3 * * *", "SELECT k_purge($1)", true, "normalized"))
	read(g1, "2026-12-15 03:00:00+00", cron(1, "keep", "0 3 * * *", "SELECT k_purge($1)", true, "normalized"))
	read(g2, "2026-12-15 01:00:00+00", cron(1, "keep", "0 3 * * *", "SELECT k_purge($1)", true, "normalized"))
	if v := versions(g1, "pg_cron", "1"); len(v) != 1 || v[0].setting != "<NULL>" {
		t.Errorf("JOBSETTING: guard - NULL p(1), two normalized reads p($1): want one version, its setting still NULL: %v", v)
	}
	if x := named(diff(g1, nil, g2, nil), "keep"); x.status != "not compared" {
		t.Errorf("JOBSETTING: guard - a NULL version against normalized reads %q %v, want 'not compared'", x.status, x.fields)
	}
}
