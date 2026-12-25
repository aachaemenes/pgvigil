package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/actions"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// Rows of the writer guard. A collector older than the repository's schema writes nothing to it: every collection
// begins with ensure_instance, whose six-argument form (every release before v0.3.2) is refused and whose
// eight-argument form names the engine and the collector's newest migration (the seven-argument signature stays free:
// 0063 makes it, with the engine, on the later line). migrate refuses to change anything while a session of an
// older release's repository connection stands in the repository's database, and when one has connected while it ran it
// ends naming it and leaves every instance's password pass owed, so run stays refused until the next migrate.

const olderWords = "a pgvigil collector older than this repository may not write to it"

// instanceCount is how many stored instances have the name (0 or 1).
func instanceCount(ctx context.Context, t *testing.T, conn *pgx.Conn, name string) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.instances WHERE name = $1`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// dropNamed removes the named instance when the test ends.
func dropNamed(ctx context.Context, t *testing.T, conn *pgx.Conn, name string) {
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.instances WHERE name = $1`, name) })
}

// oldSession opens a session named as the repository connection of a release before v0.3.2 and returns its pid. When
// the test ends it is closed and waited for (up to 10 s) until the server no longer lists it, so a later test's migrate
// never meets it.
func oldSession(ctx context.Context, t *testing.T, dsn string) int {
	t.Helper()
	return oldSessionNamed(ctx, t, dsn, "pgvigil-repo")
}

// oldSessionNamed is oldSession under the application name app: 'pgvigil-repo' (an older collector's repository
// connection), 'pgvigil-serve' or 'pgvigil-serve-audit' (an older web process's two pools).
func oldSessionNamed(ctx context.Context, t *testing.T, dsn, app string) int {
	t.Helper()
	_, pid := oldConnNamed(ctx, t, dsn, app)
	return pid
}

// oldConnNamed opens that session and gives it back with its pid; at the test's end it is closed and waited out, so a
// later test's migrate never meets it.
func oldConnNamed(ctx context.Context, t *testing.T, dsn, app string) (*pgx.Conn, int) {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["application_name"] = app
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := c.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		_ = c.Close(ctx)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.WithoutCancel(ctx)
		_ = c.Close(bg)
		w, err := pgx.Connect(bg, dsn)
		if err != nil {
			t.Errorf("the wait for pid %d to end: %v", pid, err)
			return
		}
		defer func() { _ = w.Close(bg) }()
		for i := 0; i < 100; i++ {
			var n int
			if err := w.QueryRow(bg, `SELECT count(*) FROM pg_stat_activity WHERE pid = $1`, pid).Scan(&n); err != nil || n == 0 {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Errorf("pid %d still listed 10 s after its close", pid)
	})
	return c, pid
}

// migrateFile is a configuration naming the instances under query_text normalized, on the store's dsn.
func migrateFile(t *testing.T, dsn string, names ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "pgvigil.yaml")
	yaml := "repository:\n  dsn: \"" + dsn + "\"\ninstances:\n"
	for _, n := range names {
		yaml += "  - name: " + n + "\n    dsn: \"host=127.0.0.1 port=1\"\n    query_text: normalized\n"
	}
	if err := os.WriteFile(p, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestEnsureInstanceSixArgumentsRefused: the call of every collector before v0.3.2 is refused with words that name the
// repository's newest migration, and no instance row is written.
func TestEnsureInstanceSixArgumentsRefused(t *testing.T) {
	ctx, _, conn, _, _ := gateStore(t)
	name := gateName("ow6")
	dropNamed(ctx, t, conn, name)
	var id int
	err := conn.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', 'fixture', 160000, false, '{}')`, name).Scan(&id)
	if err == nil || !strings.Contains(err.Error(), olderWords) || !strings.Contains(err.Error(), "the collector names none") {
		t.Errorf("OW6: red - the six-argument call returned id %d, err %v; want it refused with %q", id, err, olderWords)
	}
	if n := instanceCount(ctx, t, conn, name); n != 0 {
		t.Errorf("OW6: red - %d instance row(s) written by the refused call, want 0", n)
	}
}

// TestEnsureInstanceEightArguments: a collector that names a migration older than the store's newest, or none, is
// refused and writes nothing; its own newest is taken, and so is a newer one (a store older than its collector is the
// collector's own check, SchemaCurrent); a SQL Server instance is taken the same way.
func TestEnsureInstanceEightArguments(t *testing.T) {
	ctx, _, conn, _, _ := gateStore(t)
	latest, err := repo.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		label  string
		engine string
		writer any
		taken  bool
		words  []string
	}{
		{"older", "postgres", "0001_core.sql", false, []string{olderWords, "the collector's is 0001_core.sql"}},
		{"none", "postgres", nil, false, []string{olderWords, "the collector's is none"}},
		{"own", "postgres", latest, true, nil},
		{"newer", "postgres", "9999_later.sql", true, nil},
		{"engine", "sqlserver", latest, true, nil},
	} {
		name := gateName("ow8" + c.label)
		dropNamed(ctx, t, conn, name)
		var id int
		err := conn.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', 'fixture', 160000, false, '{}', $2, $3::text)`, name, c.engine, c.writer).Scan(&id)
		n := instanceCount(ctx, t, conn, name)
		if c.taken && (err != nil || n != 1) {
			t.Errorf("OW8 %s: red - err %v, %d row(s); want taken", c.label, err, n)
		}
		if !c.taken {
			ok := err != nil && n == 0
			for _, w := range c.words {
				ok = ok && strings.Contains(err.Error(), w)
			}
			if !ok {
				t.Errorf("OW8 %s: red - err %v, %d row(s); want refused with %q, no row", c.label, err, n, c.words)
			}
		}
	}
}

// TestEnsureInstanceCollectorRole: the collector role calls the eight-argument form (apply_roles' grant by name), and
// its six-argument call meets the refusal's words, not a missing grant.
func TestEnsureInstanceCollectorRole(t *testing.T) {
	ctx, _, conn, _, _ := gateStore(t)
	latest, err := repo.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	asCollector := func(q string, args ...any) error {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE pgvigil_collector`); err != nil {
			t.Fatal(err)
		}
		var id int
		return tx.QueryRow(ctx, q, args...).Scan(&id)
	}
	name := gateName("owrole")
	if err := asCollector(`SELECT pgvigil.ensure_instance($1, 'onprem', 'fixture', 160000, false, '{}', 'postgres', $2::text)`, name, latest); err != nil {
		t.Errorf("OWROLE: red - the collector role's eight-argument call: %v", err)
	}
	if err := asCollector(`SELECT pgvigil.ensure_instance($1, 'onprem', 'fixture', 160000, false, '{}')`, name); err == nil || !strings.Contains(err.Error(), olderWords) {
		t.Errorf("OWROLE: red - the collector role's six-argument call: %v; want the refusal's words", err)
	}
}

// TestMigrateRefusesAnOlderWriterAtItsStart: a session of an older release's repository connection stands in the
// repository's database. migrate changes nothing - the instance's raw pg_cron command stays as stored and no record is
// written - and ends naming the session's pid.
func TestMigrateRefusesAnOlderWriterAtItsStart(t *testing.T) {
	e := gateName("ows")
	ctx, _, conn, dsn, ids := gateStore(t, e)
	pid := oldSession(ctx, t, dsn)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := runMigrate(ctx, log, []string{"-config", migrateFile(t, dsn, e)})
	if err == nil || !strings.Contains(err.Error(), "migrate refused, nothing changed") || !strings.Contains(err.Error(), fmt.Sprintf("pid %d,", pid)) {
		t.Errorf("OWSTART: red - migrate returned %v; want it refused, naming pid %d", err, pid)
	}
	if n := rawCommands(ctx, t, conn, ids[e]); n != 1 {
		t.Errorf("OWSTART: red - %d raw pg_cron command(s) left, want 1 (nothing rewritten)", n)
	}
	if n, _ := pwRecord(ctx, t, conn, ids[e]); n != 0 {
		t.Errorf("OWSTART: red - %d record(s) written, want 0", n)
	}
}

// TestMigrateEndReopensThePasswordPasses: a session of an older release's repository connection opens while migrate
// runs. migrate ends naming it, every instance's password pass is owed again, and run is refused for the instance until
// the next migrate.
func TestMigrateEndReopensThePasswordPasses(t *testing.T) {
	e := gateName("owe")
	ctx, r, conn, dsn, ids := gateStore(t, e)
	pid := 0
	saved := migrateEnd
	t.Cleanup(func() { migrateEnd = saved })
	migrateEnd = func(ctx context.Context) { pid = oldSession(ctx, t, dsn) }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := runMigrate(ctx, log, []string{"-config", migrateFile(t, dsn, e)})
	if err == nil || !strings.Contains(err.Error(), "connected to this repository while migrate ran") || !strings.Contains(err.Error(), fmt.Sprintf("pid %d,", pid)) {
		t.Errorf("OWEND: red - migrate returned %v; want it to end naming pid %d", err, pid)
	}
	if n, masked := pwRecord(ctx, t, conn, ids[e]); n != 1 || masked {
		t.Errorf("OWEND: red - record %d, passwords_masked %v; want the record with its password pass owed again", n, masked)
	}
	if err := storeReady(ctx, r, named("normalized", "on", e)); err == nil || !strings.Contains(err.Error(), "password pass") {
		t.Errorf("OWEND: red - run %v; want it refused for its password pass", err)
	}
}

// TestMigrateRefusesAnOlderServeAtItsStart: a session of either pool of an older release's web process (serve) stands
// in the repository's database - its read pool 'pgvigil-serve' or the action door's audit pool 'pgvigil-serve-audit',
// which writes plans and the actions log by instance id. migrate changes nothing and ends naming the session's pid.
func TestMigrateRefusesAnOlderServeAtItsStart(t *testing.T) {
	for _, app := range []string{"pgvigil-serve-audit", "pgvigil-serve", "pgvigil-serve-audit 0062", "pgvigil-repo 0062"} {
		t.Run(app, func(t *testing.T) {
			e := gateName("owsv")
			ctx, _, conn, dsn, ids := gateStore(t, e)
			pid := oldSessionNamed(ctx, t, dsn, app)
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			err := runMigrate(ctx, log, []string{"-config", migrateFile(t, dsn, e)})
			if err == nil || !strings.Contains(err.Error(), "migrate refused, nothing changed") || !strings.Contains(err.Error(), fmt.Sprintf("pid %d,", pid)) {
				t.Errorf("OWSTARTSERVE %s: red - migrate returned %v; want it refused, naming pid %d", app, err, pid)
			}
			if n, _ := pwRecord(ctx, t, conn, ids[e]); n != 0 {
				t.Errorf("OWSTARTSERVE %s: red - %d record(s) written, want 0", app, n)
			}
		})
	}
}

// the two door writes of an older web process, as v0.3.1 sends them (read at the v0.3.1 tag: internal/web/q_plans.go
// L251 and internal/actions/actions.go L295), and one row of each as the door builds it
const (
	oldPlanSQL    = `SELECT pgvigil.import_plans($1, $2, $3::jsonb)`
	oldAuditSQL   = `SELECT pgvigil.import_actions_log($1, $2, $3::jsonb)`
	doorPlanRow   = `[{"plan_key": "owdoor", "source": "explain_analyze", "query": "SELECT dblink_connect('host=h password=s3cret')", "format": "text", "plan_text": "Result  (cost=0.00..0.01 rows=1 width=32)", "analyzed": true}]`
	doorAuditRow  = `[{"instance_name": "%s", "ui_user": "admin", "client": "10.0.0.9", "action": "explain_analyze", "outcome": "done", "reason": "a slow statement", "datname": "app", "statement": "SELECT dblink_connect('host=h password=s3cret')"}]`
	olderWebWords = "a pgvigil web process (serve) older than this repository may not write"
)

// doorRows is how many plans and actions-log rows the instance holds.
func doorRows(ctx context.Context, t *testing.T, conn *pgx.Conn, id int) (int, int) {
	t.Helper()
	var p, a int
	if err := conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.plans WHERE instance_id = $1), (SELECT count(*) FROM pgvigil.actions_log WHERE instance_id = $1)`, id).Scan(&p, &a); err != nil {
		t.Fatal(err)
	}
	return p, a
}

// TestOlderServeDoorStoresNothing: an older web process's EXPLAIN ANALYZE through the upgraded repository - its plan and
// its audit row, the two calls v0.3.1 sends, on a session named as its audit pool - is refused with the fixed words that
// name what to do, and stores NOTHING: both tables read back by count, not only the error.
func TestOlderServeDoorStoresNothing(t *testing.T) {
	e := gateName("owdoor")
	ctx, _, _, dsn, ids := gateStore(t, e)
	old, _ := oldConnNamed(ctx, t, dsn, "pgvigil-serve-audit") // closed and waited out at the end
	at := time.Now()
	_, perr := old.Exec(ctx, oldPlanSQL, ids[e], at, doorPlanRow)
	_, aerr := old.Exec(ctx, oldAuditSQL, ids[e], at, fmt.Sprintf(doorAuditRow, e))
	for _, c := range []struct {
		name string
		err  error
	}{{"import_plans", perr}, {"import_actions_log", aerr}} {
		if c.err == nil || !strings.Contains(c.err.Error(), "older than this repository may not write") || !strings.Contains(c.err.Error(), "stop") ||
			!strings.Contains(c.err.Error(), "upgrade") {
			t.Errorf("OWDOOR %s: red - the older serve's call returned %v; want it refused with words that say to stop or upgrade it", c.name, c.err)
		}
	}
	if aerr == nil || !strings.Contains(aerr.Error(), olderWebWords) {
		t.Errorf("OWDOOR: red - the audit row's refusal %v; want %q", aerr, olderWebWords)
	}
	if p, a := doorRows(ctx, t, old, ids[e]); p != 0 || a != 0 {
		t.Errorf("OWDOOR: red - %d plan row(s) and %d actions-log row(s) stored by the older serve; want none", p, a)
	}
}

// oldTerminateRow is a v0.3.1 cancel or terminate audit row with every key its actions.LogRow sends (read at the v0.3.1
// tag: internal/actions/actions.go L258-270): no statement key - nothing the password pass covers.
const oldTerminateRow = `[{"at": "%s", "instance_name": "%s", "ui_user": "admin", "client": "10.0.0.9", "action": "terminate", "pid": 4242,
  "backend_start": "%s", "target_user": "app", "target_app": "psql", "reason": "a runaway report", "outcome": "done",
  "detail": "pg_terminate_backend(4242) sent"}]`

// TestOlderServeCancelRowIsWritten (OWT31): an older web process's cancel or terminate is done on the monitored
// instance before its audit write, so the three-argument import_actions_log still WRITES a row with no statement -
// every attempt keeps its row (0028) - and refuses whole, in the fixed words with nothing written, any payload with a
// row that carries a statement key or is an EXPLAIN ANALYZE's: no text reaches the store by this road.
func TestOlderServeCancelRowIsWritten(t *testing.T) {
	e := gateName("owt31")
	ctx, _, _, dsn, ids := gateStore(t, e)
	old, _ := oldConnNamed(ctx, t, dsn, "pgvigil-serve-audit")
	at := time.Now().UTC().Truncate(time.Millisecond)
	bs := at.Add(-time.Hour)
	row := fmt.Sprintf(oldTerminateRow, at.Format(time.RFC3339Nano), e, bs.Format(time.RFC3339Nano))
	if _, err := old.Exec(ctx, oldAuditSQL, ids[e], at, row); err != nil {
		t.Errorf("OWT31: red - the older serve's terminate row was refused: %v; want it written", err)
	}
	var n int
	var action, target, app, detail, reason string
	var pid int
	var stmt *string
	var gotAt, gotBS time.Time
	if err := old.QueryRow(ctx, `SELECT count(*) OVER (), action, pid, target_user, target_app, detail, reason, statement, at, backend_start
	                               FROM pgvigil.actions_log WHERE instance_id = $1`, ids[e]).Scan(&n, &action, &pid, &target, &app, &detail, &reason, &stmt, &gotAt, &gotBS); err != nil {
		t.Errorf("OWT31: red - the terminate row read back: %v; want one row", err)
	} else if n != 1 || action != "terminate" || pid != 4242 || target != "app" || app != "psql" || detail != "pg_terminate_backend(4242) sent" ||
		reason != "a runaway report" || stmt != nil || !gotAt.Equal(at) || !gotBS.Equal(bs) {
		t.Errorf("OWT31: red - read back %d row(s): %s, pid %d, %s, %s, %q, %q, statement %v, at %s, backend_start %s; want the row as sent, no statement",
			n, action, pid, target, app, detail, reason, stmt, gotAt, gotBS)
	}
	// guards: an EXPLAIN ANALYZE row - its statement as the policy left it, text or empty - refused, alone or beside a
	// terminate row; the refusal names what to do; nothing more is written
	for _, c := range []struct{ label, payload string }{
		{"a statement", fmt.Sprintf(doorAuditRow, e)},
		{"an empty statement", strings.Replace(fmt.Sprintf(doorAuditRow, e), `"SELECT dblink_connect('host=h password=s3cret')"`, `""`, 1)},
		{"no statement key, action explain_analyze", `[{"instance_name": "` + e + `", "ui_user": "admin", "action": "explain_analyze", "outcome": "refused", "reason": "x"}]`},
		{"beside a terminate row", "[" + strings.TrimSuffix(strings.TrimPrefix(row, "["), "]") + ", " + strings.TrimPrefix(fmt.Sprintf(doorAuditRow, e), "[")},
	} {
		_, err := old.Exec(ctx, oldAuditSQL, ids[e], at, c.payload)
		if err == nil || !strings.Contains(err.Error(), olderWebWords) || !strings.Contains(err.Error(), "stop") || !strings.Contains(err.Error(), "upgrade") {
			t.Errorf("OWT31 %s: red - %v; want refused with %q and what to do", c.label, err, olderWebWords)
		}
	}
	if _, a := doorRows(ctx, t, old, ids[e]); a != 1 {
		t.Errorf("OWT31: red - %d actions-log row(s) after the refused payloads; want the one terminate row", a)
	}
}

// TestDoorImportsNameTheWriter: the four-argument forms name the writer's newest migration - refused when it names none
// or one older than the repository's newest, nothing stored; taken with its own, and with a newer one. The collector's
// plans (repo.Import) and this release's door audit row (actions.ImportSQL) are still stored.
func TestDoorImportsNameTheWriter(t *testing.T) {
	e := gateName("owdw")
	ctx, r, conn, _, ids := gateStore(t, e)
	latest, err := repo.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	for _, c := range []struct {
		label  string
		writer any
		taken  bool
	}{{"none", nil, false}, {"older", "0001_core.sql", false}, {"own", latest, true}, {"newer", "9999_later.sql", true}} {
		p0, a0 := doorRows(ctx, t, conn, ids[e])
		_, perr := conn.Exec(ctx, `SELECT pgvigil.import_plans($1, $2, $3::jsonb, $4::text)`, ids[e], at, strings.Replace(doorPlanRow, "owdoor", "owdw-"+c.label, 1), c.writer)
		_, aerr := conn.Exec(ctx, `SELECT pgvigil.import_actions_log($1, $2, $3::jsonb, $4::text)`, ids[e], at, fmt.Sprintf(doorAuditRow, e), c.writer)
		p1, a1 := doorRows(ctx, t, conn, ids[e])
		if c.taken && (perr != nil || aerr != nil || p1 != p0+1 || a1 != a0+1) {
			t.Errorf("OWDW %s: red - %v / %v, plans %d -> %d, actions log %d -> %d; want both taken", c.label, perr, aerr, p0, p1, a0, a1)
		}
		if !c.taken && (perr == nil || aerr == nil || !strings.Contains(perr.Error(), "older than this repository may not write") ||
			!strings.Contains(aerr.Error(), olderWebWords) || p1 != p0 || a1 != a0) {
			t.Errorf("OWDW %s: red - %v / %v, plans %d -> %d, actions log %d -> %d; want both refused, nothing stored", c.label, perr, aerr, p0, p1, a0, a1)
		}
	}
	p0, a0 := doorRows(ctx, t, conn, ids[e])
	if err := r.Import(ctx, ids[e], "plans", at, []map[string]any{{"plan_key": "owdw-collector", "source": "auto_explain", "format": "text",
		"plan_text": "Seq Scan on t  (cost=0.00..1.00 rows=1 width=4)", "query": "SELECT 1"}}); err != nil {
		t.Errorf("OWDW collector: red - repo.Import of plans: %v", err)
	}
	writer, err := repo.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, actions.ImportSQL, ids[e], at, fmt.Sprintf(doorAuditRow, e), writer); err != nil {
		t.Errorf("OWDW door: red - actions.ImportSQL with the writer: %v", err)
	}
	if p, a := doorRows(ctx, t, conn, ids[e]); p != p0+1 || a != a0+1 {
		t.Errorf("OWDW: red - plans %d -> %d, actions log %d -> %d; want the collector's plan and the door's audit row stored", p0, p, a0, a)
	}
}

// TestMigrateEndReadsAfterACancel: migrate's own context is cancelled (a SIGINT or SIGTERM) after a session of an older
// release's repository connection opened while it ran. The last read and the reopen do not ride the cancelled context:
// migrate ends naming the session, and the instance's password pass is owed again.
func TestMigrateEndReadsAfterACancel(t *testing.T) {
	e := gateName("owx")
	ctx, _, conn, dsn, ids := gateStore(t, e)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	pid := 0
	saved := migrateEnd
	t.Cleanup(func() { migrateEnd = saved })
	migrateEnd = func(context.Context) {
		pid = oldSession(ctx, t, dsn)
		cancel()
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := runMigrate(run, log, []string{"-config", migrateFile(t, dsn, e)})
	if err == nil || !strings.Contains(err.Error(), "connected to this repository while migrate ran") || !strings.Contains(err.Error(), fmt.Sprintf("pid %d,", pid)) {
		t.Errorf("OWENDCTX: red - migrate returned %v; want it to end naming pid %d after its context was cancelled", err, pid)
	}
	if n, masked := pwRecord(ctx, t, conn, ids[e]); n != 1 || masked {
		t.Errorf("OWENDCTX: red - record %d, passwords_masked %v; want the record with its password pass owed again", n, masked)
	}
}

// TestMigrateEndReopensAnInstanceWrittenWhileItRan: an older collector called ensure_instance while migrate ran, before
// the guard's file committed, and left before migrate's last read (a one-shot collect): no session stands at the end, but
// the call moved the instance's last_seen. migrate ends naming that instance, its password pass is owed again and run is
// refused for it; an instance not written while migrate ran keeps its finished pass.
func TestMigrateEndReopensAnInstanceWrittenWhileItRan(t *testing.T) {
	e, f := gateName("owlw"), gateName("owlk")
	ctx, r, conn, dsn, ids := gateStore(t, e, f)
	// the newest file is pending, as at an upgrade: its statements stand as they are when it runs again
	if _, err := conn.Exec(ctx, `DELETE FROM pgvigil.schema_version WHERE version = (SELECT max(version) FROM pgvigil.schema_version)`); err != nil {
		t.Fatal(err)
	}
	saved := migrateEnd
	t.Cleanup(func() { migrateEnd = saved })
	migrateEnd = func(context.Context) {
		if _, err := conn.Exec(ctx, `UPDATE pgvigil.instances SET last_seen = now() WHERE instance_id = $1`, ids[e]); err != nil {
			t.Error(err)
		}
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := runMigrate(ctx, log, []string{"-config", migrateFile(t, dsn, e, f)})
	if err == nil || !strings.Contains(err.Error(), "written to while migrate ran") || !strings.Contains(err.Error(), e) || strings.Contains(err.Error(), f) {
		t.Errorf("OWLAST: red - migrate returned %v; want it to end naming %s alone", err, e)
	}
	if n, masked := pwRecord(ctx, t, conn, ids[e]); n != 1 || masked {
		t.Errorf("OWLAST: red - %s: record %d, passwords_masked %v; want its password pass owed again", e, n, masked)
	}
	if n, masked := pwRecord(ctx, t, conn, ids[f]); n != 1 || !masked {
		t.Errorf("OWLAST: red - %s: record %d, passwords_masked %v; want its finished pass kept", f, n, masked)
	}
	if err := storeReady(ctx, r, named("normalized", "on", e)); err == nil || !strings.Contains(err.Error(), "password pass") {
		t.Errorf("OWLAST: red - run %v; want it refused for its password pass", err)
	}
}

// TestMigrateOnASecondHostKeepsTheFirst: every file is in place - another host's migrate applied them - and that host's
// collector, of this release, writes its instance while this migrate runs. migrate ends well and the instance's finished
// pass stands, so its collector starts again. Red before migrate told an upgrade from a second host's run: the pass was
// reopened and the first host's run refused.
func TestMigrateOnASecondHostKeepsTheFirst(t *testing.T) {
	e, f := gateName("ow2a"), gateName("ow2b")
	ctx, r, conn, dsn, ids := gateStore(t, e, f)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := runMigrate(ctx, log, []string{"-config", migrateFile(t, dsn, e)}); err != nil {
		t.Fatalf("OW2HOST: the first host's migrate: %v", err)
	}
	saved := migrateEnd
	t.Cleanup(func() { migrateEnd = saved })
	migrateEnd = func(context.Context) {
		if _, err := conn.Exec(ctx, `UPDATE pgvigil.instances SET last_seen = now() WHERE instance_id = $1`, ids[e]); err != nil {
			t.Error(err)
		}
	}
	if err := runMigrate(ctx, log, []string{"-config", migrateFile(t, dsn, f)}); err != nil {
		t.Errorf("OW2HOST: red - the second host's migrate returned %v, want none", err)
	}
	if n, masked := pwRecord(ctx, t, conn, ids[e]); n != 1 || !masked {
		t.Errorf("OW2HOST: red - the first host's instance: record %d, passwords_masked %v; want its finished pass kept", n, masked)
	}
	if err := storeReady(ctx, r, named("normalized", "on", e)); err != nil {
		t.Errorf("OW2HOST: red - the first host's run is refused: %v", err)
	}
}
