package collect

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aachaemenes/pgvigil/internal/platform"
)

// TestMaskReadFailedCodes: the fallback answers a time-out (57014) and a regular-expression error (2201B) alone; any
// other error is the read's own.
func TestMaskReadFailedCodes(t *testing.T) {
	for code, want := range map[string]bool{"57014": true, "2201B": true, "42601": false, "42P01": false, "53200": false, "08006": false} {
		if got := maskReadFailed(fmt.Errorf("read: %w", &pgconn.PgError{Code: code})); got != want {
			t.Errorf("FALLBACK: red - SQLSTATE %s read as %v, want %v", code, got, want)
		}
	}
	if maskReadFailed(errors.New("connection reset")) {
		t.Errorf("FALLBACK: red - an error with no SQLSTATE read as the mask's")
	}
}

// TestMaskFallbackNote: the collection's note names the count and where; no fallback leaves the status and
// note as they were.
func TestMaskFallbackNote(t *testing.T) {
	ctx, tally := withNotRead(context.Background())
	if s, n := tally.mark("ok", ""); s != "ok" || n != "" {
		t.Errorf("FALLBACK: red - no fallback gave %q %q", s, n)
	}
	notReadFrom(ctx).add("sessions", 3)
	notReadFrom(ctx).add("cron.job", 2)
	s, n := tally.mark("ok", "")
	if s != "partial" || !strings.Contains(n, "sessions, cron.job") || !strings.Contains(n, "5 rows stored with their text as '"+pwNotRead+"'") {
		t.Errorf("FALLBACK: red - the note reads %q %q", s, n)
	}
	if _, n := tally.mark("partial", "backups:aws: denied"); !strings.HasPrefix(n, "backups:aws: denied; the password mask failed") {
		t.Errorf("FALLBACK: red - the note beside another reads %q", n)
	}
	notReadFrom(context.Background()).add("x", 1) // outside a collection: no tally, no panic
}

// fallbackRows runs read twice, the mask failing (maskFailForTest: the server refuses the pattern with 2201B) and as
// usual, and gives both reads' rows and the failing read's note.
func fallbackRows(t *testing.T, read func(ctx context.Context) ([]Row, error)) (failed, usual []Row, note string) {
	t.Helper()
	ctx, tally := withNotRead(context.Background())
	maskFailForTest = true
	failed, err := read(ctx)
	maskFailForTest = false
	if err != nil {
		t.Fatalf("FALLBACK: red - the read with the mask failing failed: %v", err)
	}
	_, note = tally.mark("ok", "")
	usual, err = read(context.Background())
	if err != nil {
		t.Fatalf("FALLBACK: the usual read: %v", err)
	}
	return failed, usual, note
}

// fallbackCheck: the row picked from each read holds the fixed words in the text column and the usual read's value in
// every other column named; no row of the failing read holds the planted value.
func fallbackCheck(t *testing.T, site string, failed, usual []Row, pick func(Row) bool, textCol, value string, cols ...string) {
	t.Helper()
	if strings.Contains(fmt.Sprint(failed), value) {
		t.Errorf("FALLBACK %s: red - the planted value reached the collector", site)
	}
	var f, u Row
	for _, r := range failed {
		if pick(r) {
			f = r
		}
	}
	for _, r := range usual {
		if pick(r) {
			u = r
		}
	}
	if f == nil || u == nil {
		t.Errorf("FALLBACK %s: red - the planted row was not read (failing read %v, usual read %v)", site, f != nil, u != nil)
		return
	}
	if f[textCol] != pwNotRead {
		t.Errorf("FALLBACK %s: red - the text column reads %q, want %q", site, f[textCol], pwNotRead)
	}
	if u[textCol] == pwNotRead || strings.Contains(fmt.Sprint(u[textCol]), value) {
		t.Errorf("FALLBACK %s: red - the usual read's text column reads %q", site, u[textCol])
	}
	for _, c := range cols {
		if fmt.Sprint(f[c]) != fmt.Sprint(u[c]) {
			t.Errorf("FALLBACK %s: red - column %s reads %v, the usual read %v", site, c, f[c], u[c])
		}
	}
	t.Logf("FALLBACK %s: the text column %q; %s as the usual read", site, f[textCol], strings.Join(cols, ", "))
}

// TestMaskFallbackReads (PGVIGIL_PWDFORMS_DSNS: one DSN a lab server with pg_stat_statements preloaded, separated by
// '|'; skipped without): for the sessions read, the statements read, the DDL log and the vacuum read, a text
// is planted, the read made with the mask failing, and the rows read: the fixed words in the text column, every other
// column as the usual read gives it, the collection's note naming the count; no planted value reaches the collector.
func TestMaskFallbackReads(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	defer func() { maskFailForTest = false }()
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		cfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		c, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var vnum int
		_ = c.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&vnum)
		ver := fmt.Sprint(vnum / 10000)
		info := platform.Info{ServerVersionNum: vnum}
		if _, err := c.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_stat_statements`); err != nil {
			t.Fatalf("FALLBACK %s: the extension: %v", ver, err)
		}
		// the read keeps the statements with the most time and calls: the planted one is among them after a reset alone
		if _, err := c.Exec(ctx, `SELECT pg_stat_statements_reset()`); err != nil {
			t.Fatalf("FALLBACK %s: the reset: %v", ver, err)
		}
		// the sessions read and the statements read: a second session's last statement holds the value in a comment
		const actValue = "Pw22act"
		planted := `SELECT 'pgv-fb' AS k /* ALTER ROLE x PASSWORD '` + actValue + `' */`
		s2, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var pid int32
		_ = s2.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid)
		// the sessions read keeps a client session that is active or idle in a transaction: the planted statement is the
		// last of an open transaction
		if _, err := s2.Exec(ctx, `BEGIN`); err != nil {
			t.Fatal(err)
		}
		if _, err := s2.Exec(ctx, planted); err != nil {
			t.Fatalf("FALLBACK %s: the planted statement: %v", ver, err)
		}
		f, u, note := fallbackRows(t, func(ctx context.Context) ([]Row, error) { return activityCollector{}.Run(ctx, c, info) })
		fallbackCheck(t, ver+" sessions", f, u, func(r Row) bool { return r["kind"] == "session" && fmt.Sprint(r["pid"]) == fmt.Sprint(pid) },
			"query", actValue, "pid", "datname", "usename", "query_hash")
		if !strings.Contains(note, "sessions") {
			t.Errorf("FALLBACK %s sessions: red - the note reads %q", ver, note)
		}
		f, u, note = fallbackRows(t, func(ctx context.Context) ([]Row, error) { return statementsCollector{}.Run(ctx, c, info) })
		var qid any
		for _, r := range u {
			if r["kind"] == "stmt" && strings.Contains(fmt.Sprint(r["query"]), "AS k /* ALTER ROLE x PASSWORD") {
				qid = r["queryid"]
			}
		}
		sameStmt := func(r Row) bool {
			return r["kind"] == "stmt" && qid != nil && fmt.Sprint(r["queryid"]) == fmt.Sprint(qid)
		}
		fallbackCheck(t, ver+" pg_stat_statements", f, u, sameStmt, "query", actValue, "queryid", "usename", "datname")
		if !strings.Contains(note, "pg_stat_statements") {
			t.Errorf("FALLBACK %s pg_stat_statements: red - the note reads %q", ver, note)
		}
		_, _ = s2.Exec(ctx, `ROLLBACK`)
		_ = s2.Close(ctx)
		// the DDL log: the capture installed in a database of its own, a statement planted in its log
		db := fmt.Sprintf("pgv_fb_%d", os.Getpid())
		_, _ = c.Exec(ctx, `DROP DATABASE IF EXISTS `+db)
		if _, err := c.Exec(ctx, `CREATE DATABASE `+db); err != nil {
			t.Fatalf("FALLBACK %s: the database: %v", ver, err)
		}
		dc := cfg.Copy()
		dc.Database = db
		d, err := pgx.ConnectConfig(ctx, dc)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(ctx, strings.ReplaceAll(SchemaDDLLogSQL, "<login>", pgx.Identifier{cfg.User}.Sanitize())); err != nil {
			t.Fatalf("FALLBACK %s: the capture: %v", ver, err)
		}
		const ddlValue = "Pw22ddl"
		if _, err := d.Exec(ctx, `INSERT INTO public.pgvigil_ddl_log (event, command_tag, statement) VALUES ('ddl_command_end', 'ALTER ROLE', $1)`,
			"ALTER ROLE app PASSWORD '"+ddlValue+"'"); err != nil {
			t.Fatal(err)
		}
		f, u, note = fallbackRows(t, func(ctx context.Context) ([]Row, error) {
			rows, _, _, n := schemaDDL(ctx, d, nil)
			if n != "" {
				return nil, errors.New(n)
			}
			return rows, nil
		})
		fallbackCheck(t, ver+" the DDL log", f, u, func(r Row) bool { return r["kind"] == "ddl" && r["command_tag"] == "ALTER ROLE" },
			"statement", ddlValue, "log_id", "event", "command_tag", "datname")
		if !strings.Contains(note, "the DDL log") {
			t.Errorf("FALLBACK %s the DDL log: red - the note reads %q", ver, note)
		}
		// the vacuum read: a manual VACUUM slowed by its cost delay, its statement holding the value in a comment
		const vacValue = "Pw22vac"
		for _, s := range []string{`CREATE TABLE pgv_fb_vac AS SELECT g AS x, repeat('x', 200) AS y FROM generate_series(1, 20000) g`, `DELETE FROM pgv_fb_vac`} {
			if _, err := d.Exec(ctx, s); err != nil {
				t.Fatalf("FALLBACK %s: the vacuum's table: %v", ver, err)
			}
		}
		v, err := pgx.ConnectConfig(ctx, dc)
		if err != nil {
			t.Fatal(err)
		}
		var vpid int32
		_ = v.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&vpid)
		_, _ = v.Exec(ctx, `SET vacuum_cost_delay = 100`)
		_, _ = v.Exec(ctx, `SET vacuum_cost_limit = 1`)
		done := make(chan struct{})
		go func() {
			_, _ = v.Exec(context.Background(), `VACUUM pgv_fb_vac /* ALTER ROLE x PASSWORD '`+vacValue+`' */`)
			close(done)
		}()
		running := false
		for i := 0; i < 100 && !running; i++ {
			time.Sleep(100 * time.Millisecond)
			_ = d.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_progress_vacuum WHERE pid = $1)`, vpid).Scan(&running)
		}
		if !running {
			t.Errorf("FALLBACK %s vacuum: red - the slowed VACUUM was never seen running", ver)
		} else {
			f, u, note = fallbackRows(t, func(ctx context.Context) ([]Row, error) { return vacuumCollector{}.Run(ctx, d, info) })
			fallbackCheck(t, ver+" vacuum", f, u, func(r Row) bool { return r["kind"] == "vacuum" && fmt.Sprint(r["pid"]) == fmt.Sprint(vpid) },
				"query", vacValue, "pid", "datname", "table_name", "is_auto")
			if !strings.Contains(note, "vacuum running") {
				t.Errorf("FALLBACK %s vacuum: red - the note reads %q", ver, note)
			}
		}
		_, _ = d.Exec(ctx, `SELECT pg_cancel_backend($1)`, vpid)
		<-done
		_ = v.Close(ctx)
		_ = d.Close(ctx)
		_, _ = c.Exec(ctx, `DROP DATABASE IF EXISTS `+db+` WITH (FORCE)`)
		_ = c.Close(ctx)
		cancel()
	}
}

// TestMaskFallbackCron (PGVIGIL_LAB_PGCRON_DSN: a lab server with pg_cron in its database; skipped without): the same
// for pg_cron's reads - a job whose command holds the value, read with the mask failing: the command the fixed words,
// every other column as the usual read gives it, no planted value at the collector.
func TestMaskFallbackCron(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_LAB_PGCRON_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_LAB_PGCRON_DSN is not set")
	}
	defer func() { maskFailForTest = false }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	const value = "Pw22cron"
	var jobID int64
	if err := c.QueryRow(ctx, `SELECT cron.schedule('pgv_fb', '0 0 1 1 *', $1)`, "ALTER ROLE nobody PASSWORD '"+value+"'").Scan(&jobID); err != nil {
		t.Fatalf("FALLBACK cron: the job: %v", err)
	}
	defer func() { _, _ = c.Exec(context.Background(), `SELECT cron.unschedule($1)`, jobID) }()
	info := platform.Info{HasPgCron: true}
	f, u, note := fallbackRows(t, func(ctx context.Context) ([]Row, error) { return jobsCollector{}.Run(ctx, c, info) })
	fallbackCheck(t, "cron.job", f, u, func(r Row) bool { return r["kind"] == "job" && fmt.Sprint(r["job_id"]) == fmt.Sprint(jobID) },
		"command", value, "job_id", "job_name", "schedule", "datname", "run_as", "active")
	if !strings.Contains(note, "cron.job") {
		t.Errorf("FALLBACK cron: red - the note reads %q", note)
	}
}
