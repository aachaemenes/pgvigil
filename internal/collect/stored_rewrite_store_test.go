package collect

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// The marker words of the stored-text rows: a settings plant and a pg_cron plant, both starting with storedMark.
const (
	storedMark  = "pgvmark"
	storedMarkS = "pgvmarkS7"
	storedMarkC = "pgvmarkC7"
)

// storedCount is the rows of one instance whose text holds word, over every column RewriteStored touches: the stored
// settings list, a history row's old or new value, a role's settings, a role history row's old or new value, a pg_cron
// job's command, a run's command or message.
const storedCount = `
SELECT (SELECT count(*) FROM pgvigil.instance_state WHERE instance_id = $1 AND strpos(non_default_settings::text, $2) > 0)
     + (SELECT count(*) FROM pgvigil.instance_setting_history
         WHERE instance_id = $1 AND (strpos(old_value, $2) > 0 OR strpos(new_value, $2) > 0))
     + (SELECT count(*) FROM pgvigil.role_attributes WHERE instance_id = $1 AND strpos(config::text, $2) > 0)
     + (SELECT count(*) FROM pgvigil.role_history
         WHERE instance_id = $1 AND (strpos(old_value, $2) > 0 OR strpos(new_value, $2) > 0))
     + (SELECT count(*) FROM pgvigil.session_sets WHERE instance_id = $1 AND (strpos(value, $2) > 0 OR strpos(query, $2) > 0))
     + (SELECT count(*) FROM pgvigil.pooler_state WHERE instance_id = $1 AND strpos(config::text, $2) > 0)
     + (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND strpos(command, $2) > 0)
     + (SELECT count(*) FROM pgvigil.job_runs
         WHERE instance_id = $1 AND (strpos(command, $2) > 0 OR strpos(return_message, $2) > 0))`

// storedSettings is the three settings lists the rows seed, in the order they are read: a password= keyword inside a
// value, a secret by its name that changes once (one history row, the marker on its old and its new side), then a
// shell command added (one history row, the marker on its new side, old NULL) beside a plain setting that changes.
func storedSettings() [3][]any {
	conn := map[string]any{"name": "app.conn", "value": "host=h password=" + storedMarkS + "-4"}
	s := func(name, value string) map[string]any { return map[string]any{"name": name, "value": value} }
	return [3][]any{
		{conn, s("app.jwt_secret", storedMarkS+"-1"), s("work_mem", "4MB")},
		{conn, s("app.jwt_secret", storedMarkS+"-2"), s("work_mem", "4MB")},
		{conn, s("app.jwt_secret", storedMarkS+"-2"), s("basebackup_to_shell.command", "ssh -i /k u@h "+storedMarkS+"-3"), s("work_mem", "8MB")},
	}
}

// seedStored plants one instance through the tag's own import functions, as v0.3.0 stored them: three instance reads
// (the settings lists above) and one jobs read - a pg_cron job, a pg_cron run with its command and its message as
// v0.3.0 kept them (raw), a pg_cron run already in the normalized form (a row written after the patch), and a pgAgent run.
// A role's settings and one role history row are written directly (the roles import wants a whole cluster read): the
// role's list as v0.3.0's rule left it - 'pwd' and a name ending in 'command' were not masked - beside a plain entry.
func seedStored(ctx context.Context, t *testing.T, r *repo.Repo, conn *pgx.Conn, id int, at time.Time) {
	t.Helper()
	pwd, cmd := "app.db_pwd="+storedMarkS+"-5", "app.upload_command=curl -u u:"+storedMarkS+"-6 h"
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.role_attributes (instance_id, rolname, snapshot_at, super, inherit, createrole,
	       createdb, canlogin, replication, bypassrls, config) VALUES ($1, 'app_user', $2, false, true, false, false, true, false, false, $3)`,
		id, at, []string{"search_path=app", pwd, cmd}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.role_history (instance_id, changed_at, object_kind, object, change, old_value, new_value)
	       VALUES ($1, $2, 'role setting', 'app_user', 'changed', $3, $4)`,
		id, at, "search_path=app; "+pwd, "search_path=app; "+pwd+"; "+cmd); err != nil {
		t.Fatal(err)
	}
	// a session's SET of a covered name as v0.3.0 kept it under full (its value and its statement), beside a plain one,
	// and PgBouncer's SHOW CONFIG with a key-file path and a plain setting
	for i, s := range [][3]string{{"app.api_token", storedMarkS + "-8", "SET app.api_token = '" + storedMarkS + "-8'"}, {"work_mem", "64MB", "SET work_mem = '64MB'"}} {
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.session_sets (instance_id, dbid, userid, queryid, toplevel, datname, rolname, command,
		       setting, value, calls, first_seen, last_seen, query) VALUES ($1, 1, 10, $2, true, 'app', 'app_user', 'SET', $3, $4, 3, $5, $5, $6)`,
			id, 900+i, s[0], s[1], at, s[2]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.pooler_state (instance_id, snapshot_at, status, config)
	       VALUES ($1, $2, 'ok', $3::jsonb)`, id, at,
		`[{"key": "client_tls_key_file", "value": "/etc/`+storedMarkS+`-9.key", "changeable": true}, {"key": "pool_mode", "value": "session", "changeable": true}]`); err != nil {
		t.Fatal(err)
	}
	for i, l := range storedSettings() {
		if err := r.Import(ctx, id, "instance", at.Add(time.Duration(i)*time.Hour), []map[string]any{{"platform": "onprem", "non_default_settings": l}}); err != nil {
			t.Fatal(err)
		}
	}
	cmd, msg := storedCron()
	end := at.Add(2 * time.Hour)
	rows := []map[string]any{
		{"kind": "job", "scheduler": "pg_cron", "job_id": 1, "job_name": "notify", "schedule": "0 3 * * *", "command": cmd, "active": true},
		{"kind": "run", "scheduler": "pg_cron", "job_id": 1, "run_id": 11, "status": "failed", "command": cmd, "return_message": msg,
			"start_time": end.Add(-time.Minute), "end_time": end},
		{"kind": "run", "scheduler": "pg_cron", "job_id": 1, "run_id": 13, "status": "succeeded", "command": normalizeSQL(cmd), "return_message": nil,
			"start_time": end.Add(-time.Minute), "end_time": end},
		{"kind": "run", "scheduler": "pgagent", "job_id": 2, "run_id": 12, "status": "failed", "return_message": "step output pgaword",
			"start_time": end.Add(-time.Minute), "end_time": end},
	}
	if err := r.Import(ctx, id, "jobs", end, rows); err != nil {
		t.Fatal(err)
	}
}

// dropStored removes the rows' instances: their job rows (no foreign key) first, then the instance with its state and
// setting history.
func dropStored(ctx context.Context, conn *pgx.Conn, ids ...int) {
	for _, id := range ids {
		for _, q := range []string{`DELETE FROM pgvigil.job_runs WHERE instance_id = $1`, `DELETE FROM pgvigil.jobs WHERE instance_id = $1`,
			`DELETE FROM pgvigil.instances WHERE instance_id = $1`} {
			_, _ = conn.Exec(ctx, q, id)
		}
	}
}

// storedCron is the planted pg_cron command and the message of its failed run (the DETAIL quotes the row's value).
func storedCron() (cmd, msg string) {
	return "SELECT app.notify('" + storedMarkC + "@example.com')",
		"ERROR:  duplicate key value violates unique constraint \"subs_email\"\nDETAIL:  Key (email)=(" + storedMarkC + "@example.com) already exists."
}

// TestStoredRewriteOnAV030Store: a repository as v0.3.0 left it (PGVIGIL_REPO_DSN; skipped without it), seeded through
// the tag's import functions with a marker in every column the patch rewrites - the stored settings list, two history
// rows (the marker on the old and the new side), a pg_cron job's command, a run's command and message - for three
// instances: mask_settings on with query_text normalized, off with none, on with full. RewriteStored, called as the
// upgrade calls it, then:
//   - changes exactly the rows not yet in the instance's form (a run already normalized, a pgAgent run under full and a plain
//     setting's history are not touched);
//   - leaves the marker in no row of an instance whose settings are masked and whose pg_cron text is not kept as
//     given (one count over every touched column), and every planted row of a mode that keeps it (off; full);
//   - keeps every history row, an added setting's old side NULL: the Configuration page's history (internal/web
//     queries.go sqlConfigHistory, unfiltered) still shows that each setting changed, never its value;
//   - changes 0 rows when called a second time;
//   - and the first instance read after it, sending the list as the v0.3.2 read masks it, adds 0 history rows.
func TestStoredRewriteOnAV030Store(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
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
	count := func(id int, word string) int64 {
		var n int64
		if err := conn.QueryRow(ctx, storedCount, id, word).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", word, err)
		}
		return n
	}
	// the list the v0.3.2 read sends under on: the collector's own value expression over the third list
	seed, _ := json.Marshal(storedSettings()[2])
	var maskedJSON string
	if err := conn.QueryRow(ctx, `SELECT coalesce(json_agg(json_build_object('name', name, 'value', `+settingValueOn+`) ORDER BY name), '[]'::json)::text
	   FROM (SELECT e->>'name' AS name, e->>'value' AS setting FROM jsonb_array_elements($1::jsonb) e) s`, string(seed)).Scan(&maskedJSON); err != nil {
		t.Fatal(err)
	}
	var masked []any
	if err := json.Unmarshal([]byte(maskedJSON), &masked); err != nil {
		t.Fatal(err)
	}
	cmd, _ := storedCron()
	sites := []struct {
		label, queryText, mask string
		want                   Rewritten
		keepS, keepC           bool
	}{
		{"on normalized", "normalized", "on", Rewritten{Jobs: 1, Runs: 2, State: 1, History: 2, Roles: 1, RoleHistory: 1, SessionSets: 1, Pooler: 1}, false, false},
		{"off none", "none", "off", Rewritten{Jobs: 1, Runs: 3}, true, false},
		{"on full", "full", "on", Rewritten{State: 1, History: 2, Roles: 1, RoleHistory: 1, SessionSets: 1, Pooler: 1}, false, true},
	}
	at := time.Now().UTC().Add(-6 * time.Hour).Truncate(time.Second)
	stamp := time.Now().UTC().Format("150405.000")
	var ids []int
	defer func() { dropStored(ctx, conn, ids...) }()
	for i, s := range sites {
		id, err := r.EnsureInstance(ctx, "stored-rewrite-"+strconv.Itoa(i)+"-"+stamp, "onprem", "fixture", 160000, false, []string{"fixture"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		seedStored(ctx, t, r, conn, id, at)
		seededS, seededC := count(id, storedMarkS), count(id, storedMarkC)
		var historyBefore int64
		_ = conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.instance_setting_history WHERE instance_id = $1`, id).Scan(&historyBefore)
		t.Logf("STOREDREWRITE %s: seeded %d settings rows and %d pg_cron rows with the marker, %d history rows", s.label, seededS, seededC, historyBefore)

		in := config.Instance{Name: "stored-rewrite-" + strconv.Itoa(i), QueryText: s.queryText, MaskSettings: s.mask}
		got, err := RewriteStored(ctx, conn, id, in)
		if err != nil {
			t.Errorf("STOREDREWRITE %s: red - the rewrite failed: %v", s.label, err)
			continue
		}
		if got != s.want {
			t.Errorf("STOREDREWRITE %s: red - rewrote %+v, want %+v", s.label, got, s.want)
		}
		wantS, wantC := int64(0), int64(0)
		if s.keepS {
			wantS = seededS
		}
		if s.keepC {
			wantC = seededC
		}
		if n := count(id, storedMarkS); n != wantS {
			t.Errorf("STOREDREWRITE %s: red - the settings marker stands in %d rows, want %d", s.label, n, wantS)
		}
		if n := count(id, storedMarkC); n != wantC {
			t.Errorf("STOREDREWRITE %s: red - the pg_cron marker stands in %d rows, want %d", s.label, n, wantC)
		}
		if !s.keepS && !s.keepC {
			if n := count(id, storedMark); n != 0 {
				t.Errorf("STOREDREWRITE %s: red - the marker stands in %d rows of the store, want 0", s.label, n)
			}
		}

		// what stays: every history row (an added setting's old side NULL), the plain setting's values, the run already
		// in form, the pgAgent run's message
		var history, addedNull, plain int64
		_ = conn.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE name = 'basebackup_to_shell.command' AND old_value IS NULL),
		       count(*) FILTER (WHERE name = 'work_mem' AND old_value = '4MB' AND new_value = '8MB')
		  FROM pgvigil.instance_setting_history WHERE instance_id = $1`, id).Scan(&history, &addedNull, &plain)
		if history != historyBefore || addedNull != 1 || plain != 1 {
			t.Errorf("STOREDREWRITE %s: red - the history lost a change: %d rows (want %d), the added setting's old side NULL %d (want 1), the plain setting's row %d (want 1)",
				s.label, history, historyBefore, addedNull, plain)
		}
		if s.mask == "on" { // the role's copies: the covered entries masked with the collector's own mark, the plain one
			// kept; the history value, whose entries are joined with no escaping, from its first covered entry to its end
			var cfgOK, histOK int64
			_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.role_attributes WHERE instance_id = $1 AND rolname = 'app_user'
			         AND config = ARRAY['search_path=app', 'app.db_pwd=********', 'app.upload_command=********']),
			       (SELECT count(*) FROM pgvigil.role_history WHERE instance_id = $1 AND object_kind = 'role setting'
			         AND old_value = 'search_path=app; app.db_pwd=********'
			         AND new_value = 'search_path=app; app.db_pwd=******** (the rest of this stored line is not kept)')`, id).Scan(&cfgOK, &histOK)
			if cfgOK != 1 || histOK != 1 {
				t.Errorf("STOREDREWRITE %s: red - the role's copies are not in the mask's form: its settings %d, its history row %d (want 1 and 1)", s.label, cfgOK, histOK)
			}
			var setOK, plainOK, poolOK int64
			_ = conn.QueryRow(ctx, `SELECT count(*) FILTER (WHERE setting = 'app.api_token' AND value IS NULL AND query = 'SET app.api_token = <masked>'),
			       count(*) FILTER (WHERE setting = 'work_mem' AND value = '64MB' AND query = 'SET work_mem = ''64MB''')
			  FROM pgvigil.session_sets WHERE instance_id = $1`, id).Scan(&setOK, &plainOK)
			_ = conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.pooler_state WHERE instance_id = $1
			     AND config = '[{"key": "client_tls_key_file", "value": "<masked>", "changeable": true}, {"key": "pool_mode", "value": "session", "changeable": true}]'::jsonb`, id).Scan(&poolOK)
			if setOK != 1 || plainOK != 1 || poolOK != 1 {
				t.Errorf("STOREDREWRITE %s: red - a session's SET or the pooler's settings are not in the mask's form: the covered SET %d, the plain SET %d, the pooler %d (want 1, 1, 1)",
					s.label, setOK, plainOK, poolOK)
			}
		}
		var formed, agent int64
		var inForm any = normalizeSQL(cmd) // the run already in form keeps its command, which none does not keep
		if s.queryText == "none" {
			inForm = nil
		}
		var output any = "step output pgaword" // a pgAgent step's output is kept under full alone, as the read keeps it
		if s.queryText != "full" {
			output = nil
		}
		_ = conn.QueryRow(ctx, `SELECT count(*) FILTER (WHERE scheduler = 'pg_cron' AND run_id = 13 AND command IS NOT DISTINCT FROM $2::text),
		       count(*) FILTER (WHERE scheduler = 'pgagent' AND return_message IS NOT DISTINCT FROM $3::text)
		  FROM pgvigil.job_runs WHERE instance_id = $1`, id, inForm, output).Scan(&formed, &agent)
		if formed != 1 || agent != 1 {
			t.Errorf("STOREDREWRITE %s: red - the run already normalized is in the mode's form %d (want 1: kept, NULL under none), the pgAgent run in the mode's form %d (want 1: its output under full, NULL else)",
				s.label, formed, agent)
		}
		if s.queryText == "normalized" {
			var jobOK, runOK int64
			_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND command = $2),
			       (SELECT count(*) FROM pgvigil.job_runs WHERE instance_id = $1 AND run_id = 11 AND command = $2 AND return_message IS NULL)`,
				id, normalizeSQL(cmd)).Scan(&jobOK, &runOK)
			if jobOK != 1 || runOK != 1 {
				t.Errorf("STOREDREWRITE %s: red - not the normalized form: the job %d, the run %d (want 1 and 1)", s.label, jobOK, runOK)
			}
		}

		again, err := RewriteStored(ctx, conn, id, in)
		if err != nil || again.Total() != 0 {
			t.Errorf("STOREDREWRITE %s: red - the second call changed %+v (err %v), want 0 rows", s.label, again, err)
		}

		if s.mask == "on" {
			if err := r.Import(ctx, id, "instance", at.Add(4*time.Hour), []map[string]any{{"platform": "onprem", "non_default_settings": masked}}); err != nil {
				t.Fatal(err)
			}
			var after int64
			_ = conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.instance_setting_history WHERE instance_id = $1`, id).Scan(&after)
			if after != historyBefore {
				t.Errorf("STOREDREWRITE %s: red - the first read after the rewrite wrote %d history rows, want 0", s.label, after-historyBefore)
			}
		}
		t.Logf("STOREDREWRITE %s: rewrote %+v; marker rows after: settings %d, pg_cron %d", s.label, got, count(id, storedMarkS), count(id, storedMarkC))
	}
}

// TestStoredRewriteDollarQuoteShape (PGVIGIL_REPO_DSN): pg_cron commands v0.3.0 stored under full with a number and a
// second dollar-quoted text right after a dollar quote's end; the migrate's rewrite under normalized stores neither,
// and a second rewrite changes 0 rows on them.
func TestStoredRewriteDollarQuoteShape(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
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
	id, err := r.EnsureInstance(ctx, "stored-rewrite-shape-"+time.Now().UTC().Format("150405.000"), "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer dropStored(ctx, conn, id)
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := r.Import(ctx, id, "jobs", at, []map[string]any{
		{"kind": "job", "scheduler": "pg_cron", "job_id": 1, "command": "SELECT app.log($$a$$123456)"},
		{"kind": "job", "scheduler": "pg_cron", "job_id": 2, "command": "SELECT $$a$$$b$secret body$b$"},
		{"kind": "run", "scheduler": "pg_cron", "job_id": 1, "run_id": 1, "status": "succeeded", "command": "SELECT app.log($$a$$123456)",
			"start_time": at, "end_time": at.Add(time.Second)},
	}); err != nil {
		t.Fatal(err)
	}
	in := config.Instance{QueryText: "normalized", MaskSettings: "on"}
	w, err := RewriteStored(ctx, conn, id, in)
	if err != nil {
		t.Fatal(err)
	}
	var kept int64
	_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND (command ~ '123456' OR command ~ 'secret body'))
	     + (SELECT count(*) FROM pgvigil.job_runs WHERE instance_id = $1 AND command ~ '123456')`, id).Scan(&kept)
	again, err := RewriteStored(ctx, conn, id, in)
	t.Logf("PGCRONSHAPE: the rewrite %+v, %d rows still hold the number or the body, the second rewrite %+v", w, kept, again)
	if kept != 0 {
		t.Errorf("PGCRONSHAPE: red - %d stored pg_cron rows still hold the number or the second dollar quote's body under normalized", kept)
	}
	if err != nil || again.Total() != 0 {
		t.Errorf("PGCRONSHAPE: red - the second rewrite changed %+v (err %v), want 0 rows", again, err)
	}
}

// TestStoredRewriteAfterMaskTurnedOn (PGVIGIL_REPO_DSN): a store as mask_settings off left it, then mask_settings turned
// on, with no gate in front of the read: the first read under on writes one history row with the old raw value of each
// newly masked name, and the next migrate's rewrite leaves the marker in 0 history rows. In a real run the gate stops
// that read first (cmd/pgvigil storeReady: the recorded settings differ from the file's until migrate rewrites them).
func TestStoredRewriteAfterMaskTurnedOn(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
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
	id, err := r.EnsureInstance(ctx, "stored-rewrite-later-"+time.Now().UTC().Format("150405.000"), "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer dropStored(ctx, conn, id)
	at := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	raw := []any{map[string]any{"name": "app.jwt_secret", "value": storedMarkS + "-7"}, map[string]any{"name": "work_mem", "value": "4MB"}}
	maskedList := []any{map[string]any{"name": "app.jwt_secret", "value": "<masked>"}, map[string]any{"name": "work_mem", "value": "4MB"}}
	if err := r.Import(ctx, id, "instance", at, []map[string]any{{"platform": "onprem", "non_default_settings": raw}}); err != nil {
		t.Fatal(err)
	}
	// mask_settings turned on, no migrate yet: the first read under on
	if err := r.Import(ctx, id, "instance", at.Add(time.Hour), []map[string]any{{"platform": "onprem", "non_default_settings": maskedList}}); err != nil {
		t.Fatal(err)
	}
	hist := func() int64 {
		var n int64
		_ = conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.instance_setting_history
		  WHERE instance_id = $1 AND (strpos(old_value, $2) > 0 OR strpos(new_value, $2) > 0)`, id, storedMarkS).Scan(&n)
		return n
	}
	before := hist()
	w, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"})
	if err != nil {
		t.Fatal(err)
	}
	after := hist()
	t.Logf("STOREDLATER: the first read under on left the marker in %d history rows; the migrate rewrote %+v; after it %d", before, w, after)
	if before != 1 {
		t.Errorf("STOREDLATER: red - before the migrate the marker stands in %d history rows (want 1: the row the docs name)", before)
	}
	if after != 0 {
		t.Errorf("STOREDLATER: red - after the migrate the marker stands in %d history rows, want 0", after)
	}
}

// TestSchemaGateBothWays (PGVIGIL_REPO_DSN): the files after v0.3.0's gate both ways on the repository's own collation.
// After Migrate this binary counts the store current; with the rows of the files after v0.3.0's newest taken out (a
// v0.3.0 store) it does not, and names the first of them - the words 'run pgvigil migrate' follow from that in storeReady;
// the v0.3.0 binary, whose newest file is 0062_phase3f_join.sql, counts this store current by its own comparison
// (schema_latest() >= its newest name). The order of v0.3.0's newest name and v0.3.2's under the database's collation and
// under "C" is printed with the collation.
func TestSchemaGateBothWays(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	const patchFile, tagNewest = "0062_subscription_state.sql", "0062_phase3f_join.sql"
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
	var coll, maxDB, maxC, maxDBa string
	_ = conn.QueryRow(ctx, `SELECT (SELECT datcollate FROM pg_database WHERE datname = current_database()),
	       max(v), max(v COLLATE "C"), (SELECT max(w) FROM (VALUES ($1::text), ('0062a_v032_text_rewrite.sql')) u(w))
	  FROM (VALUES ($1::text), ($2::text)) t(v)`, tagNewest, patchFile).Scan(&coll, &maxDB, &maxC, &maxDBa)
	t.Logf("SCHEMAGATE collation %s: max over v0.3.0's newest file and %s = %s (C: %s); with the letter-suffixed name instead = %s", coll, patchFile, maxDB, maxC, maxDBa)
	newest, err := repo.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	ok, latest, err := r.SchemaCurrent(ctx)
	if err != nil || !ok || latest != newest {
		t.Errorf("SCHEMAGATE: red - after Migrate this binary counts the store current %v (newest file %s, err %v)", ok, latest, err)
	}
	var have string
	_ = conn.QueryRow(ctx, `SELECT pgvigil.schema_latest()`).Scan(&have)
	if have < tagNewest {
		t.Errorf("SCHEMAGATE: red - the v0.3.0 binary would not count this store current: schema_latest() %s below %s", have, tagNewest)
	}
	// the rows of the later files, put back at the end with their times
	rows, err := conn.Query(ctx, `DELETE FROM pgvigil.schema_version WHERE version COLLATE "C" > $1 RETURNING version, applied_at`, tagNewest)
	if err != nil {
		t.Fatalf("SCHEMAGATE: the files' rows: %v", err)
	}
	type applied struct {
		Version string
		At      time.Time
	}
	gone, err := pgx.CollectRows(rows, pgx.RowToStructByPos[applied])
	defer func() {
		for _, g := range gone {
			_, _ = conn.Exec(ctx, `INSERT INTO pgvigil.schema_version (version, applied_at) VALUES ($1, $2) ON CONFLICT DO NOTHING`, g.Version, g.At)
		}
	}()
	const first = "0062_rewrite_stored_text.sql"
	if err != nil || len(gone) < 3 {
		t.Fatalf("SCHEMAGATE: %d files' rows taken out (%v), want v0.3.2's and the later ones", len(gone), err)
	}
	if ok, latest, err := r.SchemaCurrent(ctx); err != nil || ok || latest != first {
		t.Errorf("SCHEMAGATE: red - on a v0.3.0 store this binary counts it current %v (names %s, err %v), want false naming %s", ok, latest, err, first)
	}
}

// TestStoredRewriteCost prints the time of one rewrite over a store of a named size (PGVIGIL_REWRITE_ROWS pg_cron runs
// of one instance, 100,000 when unset, over 50 jobs; PGVIGIL_REPO_DSN, skipped without it): the first call (every run
// as v0.3.0 stored it, the upgrade) and the second (every run in form, each later call). Under normalized SQL cannot
// tell a normalized command from a raw one, so the second call reads every command again: its time is the steady cost.
func TestStoredRewriteCost(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	n := 100000
	if v, err := strconv.Atoi(os.Getenv("PGVIGIL_REWRITE_ROWS")); err == nil && v > 0 {
		n = v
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
	id, err := r.EnsureInstance(ctx, "stored-rewrite-cost-"+time.Now().UTC().Format("150405.000"), "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer dropStored(ctx, conn, id)
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.jobs (instance_id, scheduler, job_id, snapshot_at, command, first_seen)
	  SELECT $1, 'pg_cron', j, now(), format('SELECT app.notify(%L)', 'job' || j || '@example.com'), now() FROM generate_series(1, 50) j`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, command, status, return_message,
	                             start_time, end_time, snapshot_at)
	  SELECT $1, 'pg_cron', 1 + g % 50, g, format('SELECT app.notify(%L)', 'run' || g || '@example.com'), 'failed',
	         format(E'ERROR:  duplicate key value violates unique constraint "subs_email"\nDETAIL:  Key (email)=(run%s@example.com) already exists.', g),
	         now() - make_interval(mins => g), now() - make_interval(mins => g) + interval '1 second', now()
	    FROM generate_series(1, $2::int) g`, id, n); err != nil {
		t.Fatal(err)
	}
	// under full every call reads each distinct stored text through the password mask; these hold none and set nothing,
	// so the call changes no row and its time is the read alone, at the upgrade and at each later call
	t0 := time.Now()
	fw, err := RewriteStored(ctx, conn, id, config.Instance{Name: "stored-rewrite-cost", QueryText: "full", MaskSettings: "on"})
	df := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("REWRITECOST %d pg_cron runs over 50 jobs under full: one call %s (%+v)", n, df.Round(time.Millisecond), fw)
	if fw.Total() != 0 {
		t.Errorf("REWRITECOST: red - under full the call rewrote %+v, want 0 rows (no stored text holds a password or a SET)", fw)
	}
	in := config.Instance{Name: "stored-rewrite-cost", QueryText: "normalized", MaskSettings: "on"}
	t0 = time.Now()
	first, err := RewriteStored(ctx, conn, id, in)
	d1 := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	t0 = time.Now()
	second, err := RewriteStored(ctx, conn, id, in)
	d2 := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	load, _ := os.ReadFile("/proc/loadavg")
	t.Logf("REWRITECOST %d pg_cron runs over 50 jobs: the first call %s (%+v), the second %s (%+v); load %.14s", n, d1.Round(time.Millisecond), first,
		d2.Round(time.Millisecond), second, load)
	if first.Runs != int64(n) || first.Jobs != 50 || second.Total() != 0 {
		t.Errorf("REWRITECOST: red - the first call rewrote %+v (want %d runs and 50 jobs), the second %+v (want 0)", first, n, second)
	}
}
