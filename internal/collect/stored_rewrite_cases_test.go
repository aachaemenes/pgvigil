package collect

import (
	"context"
	"encoding/base64"
	"math/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// storeForRows opens the repository of PGVIGIL_REPO_DSN, migrated, with one fresh instance named after label; the test
// is skipped without the DSN. The instance and its rows go when the test ends.
func storeForRows(t *testing.T, label string) (context.Context, *repo.Repo, *pgx.Conn, int) {
	t.Helper()
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
	r, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	id, err := r.EnsureInstance(ctx, label+"-"+time.Now().UTC().Format("150405.000"), "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dropStored(ctx, conn, id) })
	return ctx, r, conn, id
}

// TestStoredRewriteRoleHistoryFailsClosed (PGVIGIL_REPO_DSN): a role setting history value is the role's entries
// joined by '; ' with no escaping (0020_roles.sql), so a value that holds '; ' cannot be split back with certainty. Under
// mask_settings on the rewrite keeps the entries before the first covered one and replaces everything from that entry's
// '=' to the stored text's end: the entry reads <name>=******** and, when anything followed it, one fixed phrase says the
// rest of the stored line is not kept. A piece with no '=' is never an entry of its own; the password= and URL tests read
// every piece, and a hit there masks from that piece to the end. The pieces with no '=' right before an entry are joined
// to its name before the name test (PostgreSQL 13 takes a custom name that holds '; '), and a hit then masks from the
// first of them. A piece that is exactly '<name>=********' is the collector's own mark of a whole entry and is not a
// hit, so a text with no covered entry, the collector's own form with entries after the mark, and a 'changed' pair that
// differs only after the mark are not touched - except on a row older than the instance's on mark under a name
// v0.3.0's list did not cover, where no collector wrote the mark: there it is the site's own text, cut from the value's
// first byte. A second call changes nothing.
func TestStoredRewriteRoleHistoryFailsClosed(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "stored-rewrite-rolehist")
	const mark, rest = "pgvmarkR", " (the rest of this stored line is not kept)"
	rows := []struct{ text, want string }{
		// a shell command v0.3.0 did not cover, its value holding '; '
		{"app.backup_command=cd /x; curl -u u:" + mark + "1 https://h", "app.backup_command=********" + rest},
		// the piece after the '; ' holds 'pass' and no '=': never an entry's name
		{"search_path=app; app.x_command=cd /x; sshpass -p " + mark + "2 scp f h:", "search_path=app; app.x_command=********" + rest},
		// a covered value that holds '; name=value'
		{"app.jwt_secret=" + mark + "3; app.y=" + mark + "3b", "app.jwt_secret=********" + rest},
		// a URL with a user and a password in a piece with no '=': masked from that piece
		{"app.note=see; postgresql://u:" + mark + "4@h/d", "app.note=see; ********"},
		// a password= keyword in a value whose name is not covered
		{"app.dsn=host=h password=" + mark + "5 dbname=d; work_mem=4MB", "app.dsn=********" + rest},
		// no covered entry: byte-equal after
		{"search_path=app; statement_timeout=5s", "search_path=app; statement_timeout=5s"},
		// the collector's own masked form: byte-equal after
		{"search_path=app; app.db_pwd=********", "search_path=app; app.db_pwd=********"},
		// the collector's own masked form with a plain entry after the mark: byte-equal after
		{"search_path=app; app.jwt_secret=********; statement_timeout=5s", "search_path=app; app.jwt_secret=********; statement_timeout=5s"},
		// a PostgreSQL 13 custom name holding '; ' and a covered word, its value not masked by v0.3.0, the entry last
		{"search_path=app; app.db_pwd; x=" + mark + "9", "search_path=app; ********"},
		// the same name first, an entry after it
		{"app.db_pwd; x=" + mark + "10; work_mem=4MB", "********" + rest},
		// not covered, as README says: a URL whose password holds '; ' is cut into two
		// pieces there, neither of which holds a URL with its '@', so it is not read and the line is kept as it stands
		// (its own marker: the marker check below counts mark alone)
		{"app.note=see; postgresql://u:pgvkeptRa; pgvkeptRb@h/d", "app.note=see; postgresql://u:pgvkeptRa; pgvkeptRb@h/d"},
		// the collector's own mark under a name v0.3.0's list covered ('pass'): the whole-text password= test, gone,
		// would have masked this text whole; it is kept byte-equal
		{"search_path=app; app.db_password=********; statement_timeout=5s", "search_path=app; app.db_password=********; statement_timeout=5s"},
		// a row older than the instance's on mark, under a name v0.3.0's list did not cover: no collector wrote the
		// mark there, so '********' is the site's own text - the entry is cut from its value's first byte
		{"app.db_pwd=********; x=1", "app.db_pwd=********" + rest},
		// the same text on the last row, written after the mark: the collector's own form, kept
		{"app.db_pwd=********; x=1", "app.db_pwd=********; x=1"},
	}
	newer := map[int]bool{len(rows) - 1: true} // rows written after the instance's on mark
	// a 'changed' pair in the collector's own form that differs only after the mark: both sides kept, the change seen
	const chOld, chNew = "search_path=app; app.jwt_secret=********; statement_timeout=5s", "search_path=app; app.jwt_secret=********; statement_timeout=10s"
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	changes := 0
	for i, r := range rows {
		when := at
		if newer[i] {
			when = time.Now().UTC().Add(time.Minute)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.role_history (instance_id, changed_at, object_kind, object, change, old_value, new_value)
		       VALUES ($1, $2, 'role setting', $3, 'added', NULL, $4)`, id, when, "role"+string(rune('a'+i)), r.text); err != nil {
			t.Fatal(err)
		}
		if r.want != r.text {
			changes++
		}
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.role_history (instance_id, changed_at, object_kind, object, change, old_value, new_value)
	       VALUES ($1, $2, 'role setting', 'rolechg', 'changed', $3, $4)`, id, at, chOld, chNew); err != nil {
		t.Fatal(err)
	}
	// the instance's mark: on since half an hour ago - the rows at 'at' are older than it, the last row newer
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, since, set_by)
	       VALUES ($1, 'full', 'on', $2, 'migrate')`, id, time.Now().UTC().Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	in := config.Instance{QueryText: "full", MaskSettings: "on"}
	w, err := RewriteStored(ctx, conn, id, in)
	if err != nil {
		t.Fatalf("ROLEHIST: red - the rewrite failed: %v", err)
	}
	for i, r := range rows {
		var got string
		if err := conn.QueryRow(ctx, `SELECT new_value FROM pgvigil.role_history WHERE instance_id = $1 AND object = $2`,
			id, "role"+string(rune('a'+i))).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != r.want {
			t.Errorf("ROLEHIST: red - row %d %q stored %q, want %q", i+1, r.text, got, r.want)
		}
	}
	var kept int64
	_ = conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.role_history WHERE instance_id = $1 AND strpos(new_value, $2) > 0`, id, mark).Scan(&kept)
	if kept != 0 {
		t.Errorf("ROLEHIST: red - the marker stands in %d role history rows, want 0", kept)
	}
	var gotOld, gotNew string
	if err := conn.QueryRow(ctx, `SELECT old_value, new_value FROM pgvigil.role_history WHERE instance_id = $1 AND object = 'rolechg'`, id).Scan(&gotOld, &gotNew); err != nil {
		t.Fatal(err)
	}
	if gotOld != chOld || gotNew != chNew {
		t.Errorf("ROLEHIST: red - the 'changed' pair in the collector's form became old %q, new %q (the change lost: %v)", gotOld, gotNew, gotOld == gotNew)
	}
	again, err := RewriteStored(ctx, conn, id, in)
	t.Logf("ROLEHIST: the rewrite %+v, %d rows with the marker after it, the second call %+v", w, kept, again)
	if w.RoleHistory != int64(changes) {
		t.Errorf("ROLEHIST: red - rewrote %d role history rows, want %d (the rows whose want differs from their text; the rows in form and the pair untouched)",
			w.RoleHistory, changes)
	}
	if err != nil || again.Total() != 0 {
		t.Errorf("ROLEHIST: red - the second call changed %+v (err %v), want 0 rows", again, err)
	}
}

// TestStoredRewriteLongCommand (PGVIGIL_REPO_DSN): a pg_cron command of 3 kB that compresses badly (a bearer token of
// random base64) under query_text normalized. The rewrite's pairs must hold a text of any length, so the rewrite ends,
// the job and the run hold the normalized form, the token stands in no row and a second call changes nothing.
func TestStoredRewriteLongCommand(t *testing.T) {
	ctx, r, conn, id := storeForRows(t, "stored-rewrite-long")
	b := make([]byte, 2250)
	rand.New(rand.NewSource(7)).Read(b)
	token := base64.StdEncoding.EncodeToString(b) // 3,000 characters
	cmd := "SELECT net.http_post('https://h/hook', headers => '{\"Authorization\": \"Bearer " + token + "\"}'::jsonb)"
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := r.Import(ctx, id, "jobs", at, []map[string]any{
		{"kind": "job", "scheduler": "pg_cron", "job_id": 1, "command": cmd},
		{"kind": "run", "scheduler": "pg_cron", "job_id": 1, "run_id": 1, "status": "succeeded", "command": cmd,
			"start_time": at, "end_time": at.Add(time.Second)},
	}); err != nil {
		t.Fatal(err)
	}
	in := config.Instance{QueryText: "normalized", MaskSettings: "on"}
	w, err := RewriteStored(ctx, conn, id, in)
	if err != nil {
		t.Fatalf("LONGCMD: red - the rewrite of a %d-character command failed: %v", len(cmd), err)
	}
	var kept, formed int64
	probe := token[:40]
	_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND strpos(command, $2) > 0)
	     + (SELECT count(*) FROM pgvigil.job_runs WHERE instance_id = $1 AND strpos(command, $2) > 0)`, id, probe).Scan(&kept)
	_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND command = $2)
	     + (SELECT count(*) FROM pgvigil.job_runs WHERE instance_id = $1 AND command = $2)`, id, normalizeSQL(cmd)).Scan(&formed)
	again, err2 := RewriteStored(ctx, conn, id, in)
	t.Logf("LONGCMD: %d characters; the rewrite %+v; rows with the token %d, in the normalized form %d; the second call %+v",
		len(cmd), w, kept, formed, again)
	if kept != 0 || formed != 2 {
		t.Errorf("LONGCMD: red - the token stands in %d rows (want 0), %d rows hold the normalized form (want 2)", kept, formed)
	}
	if strings.Contains(normalizeSQL(cmd), probe) {
		t.Errorf("LONGCMD: the normalizer keeps the token: the row cannot judge the rewrite")
	}
	if err2 != nil || again.Total() != 0 {
		t.Errorf("LONGCMD: red - the second call changed %+v (err %v), want 0 rows", again, err2)
	}
}

// TestStoredCronPasswordUpgrade (PGVIGIL_REPO_DSN): pg_cron text stored as v0.3.0 and v0.3.1 stored it - raw, in
// every query_text mode - holding a password: a job's command with a role's PASSWORD literal, one with a connection
// string's password=, one with a covered setting and a PASSWORD literal, and a failed run's command and return_message.
// migrate's rewrite gives each the form the collector stores now: under full the password mask statements get (maskSQL),
// then under mask_settings on the settings mask, every other byte kept, and a run's message beside a command that
// names a password '<masked>' whole; under normalized the masked text normalized, then masked for settings, and no
// return_message. No stored pg_cron row holds a password afterwards; a command and a
// message that hold no password or pwd keyword are kept byte for byte (a keyword with a value that is no secret is
// masked as in statements: must_change_password=false reads masked); each changed row is counted once (under Jobs or Runs, nothing under the
// statement-text places), and a second call changes nothing. The normalized leg is a guard: the normalizer already
// drops these literals.
func TestStoredCronPasswordUpgrade(t *testing.T) {
	const pw1, pw2, pw3, pw4 = "pgvcronpw1", "pgvcronpw2", "pgvcronpw3", "pgvcronpw4"
	cmd1 := "ALTER ROLE app_owner PASSWORD '" + pw1 + "'"
	cmd2 := "SELECT dblink_exec('host=db1 user=app password=" + pw2 + " dbname=app', 'VACUUM')"
	cmd3 := "SELECT 1"
	cmd4 := "SET app.api_token = 'pgvcronset4'; ALTER ROLE r PASSWORD '" + pw4 + "'"
	msg1 := "ERROR: could not connect: host=db1 user=app password=" + pw3 + " dbname=app"
	msg3 := "1 row"
	// maskSQL's output for each, written by hand: the literal becomes '<masked>', the keyword's value <masked>
	m1 := "ALTER ROLE app_owner PASSWORD '<masked>'"
	m2 := "SELECT dblink_exec('host=db1 user=app password=<masked> dbname=app', 'VACUUM')"
	m4 := "SET app.api_token = 'pgvcronset4'; ALTER ROLE r PASSWORD '<masked>'"
	for _, leg := range []struct{ mode, mask string }{{"full", "on"}, {"full", "off"}, {"normalized", "on"}} {
		ctx, r, conn, id := storeForRows(t, "stored-cron-pw-"+leg.mode+"-"+leg.mask)
		at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
		if err := r.Import(ctx, id, "jobs", at, []map[string]any{
			{"kind": "job", "scheduler": "pg_cron", "job_id": 1, "command": cmd1},
			{"kind": "job", "scheduler": "pg_cron", "job_id": 2, "command": cmd2},
			{"kind": "job", "scheduler": "pg_cron", "job_id": 3, "command": cmd3},
			{"kind": "job", "scheduler": "pg_cron", "job_id": 4, "command": cmd4},
			{"kind": "run", "scheduler": "pg_cron", "job_id": 1, "run_id": 1, "status": "failed", "command": cmd1,
				"return_message": msg1, "start_time": at, "end_time": at.Add(time.Second)},
			{"kind": "run", "scheduler": "pg_cron", "job_id": 3, "run_id": 3, "status": "succeeded", "command": cmd3,
				"return_message": msg3, "start_time": at, "end_time": at.Add(time.Second)},
		}); err != nil {
			t.Fatal(err)
		}
		in := config.Instance{QueryText: leg.mode, MaskSettings: leg.mask}
		w, err := RewriteStored(ctx, conn, id, in)
		if err != nil {
			t.Fatalf("CRONPWUP %s/%s: red - the rewrite failed: %v", leg.mode, leg.mask, err)
		}
		form := func(m string) string {
			if leg.mode == "normalized" {
				m = normalizeSQL(m)
			}
			if leg.mask == "on" {
				m, _ = maskCoveredSettings(m)
			}
			return m
		}
		wantJob := map[int]string{1: form(m1), 2: form(m2), 3: form(cmd3), 4: form(m4)}
		// job 1's run holds a command that names a password, so its message (the server's own, which can quote any word
		// of the command) is '<masked>' whole; mm1, the password mask on the message alone, is what a run beside a
		// command that names none gets (TestPgCronTextTakesThePasswordMask's run 900002)
		wantRun := map[int][2]string{1: {form(m1), "<masked>"}, 3: {form(cmd3), msg3}}
		if leg.mode == "normalized" {
			wantRun = map[int][2]string{1: {form(m1), "<NULL>"}, 3: {form(cmd3), "<NULL>"}}
		}
		var held int64
		_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1
		       AND (strpos(command, $2) > 0 OR strpos(command, $3) > 0 OR strpos(command, $5) > 0))
		     + (SELECT count(*) FROM pgvigil.job_runs WHERE instance_id = $1
		       AND (strpos(coalesce(command, ''), $2) > 0 OR strpos(coalesce(return_message, ''), $4) > 0))`,
			id, pw1, pw2, pw3, pw4).Scan(&held)
		if held != 0 {
			t.Errorf("CRONPWUP %s/%s: red - %d stored pg_cron rows hold a password", leg.mode, leg.mask, held)
		}
		for j, want := range wantJob {
			var got string
			_ = conn.QueryRow(ctx, `SELECT coalesce(command, '<NULL>') FROM pgvigil.jobs WHERE instance_id = $1 AND job_id = $2`, id, j).Scan(&got)
			if got != want {
				t.Errorf("CRONPWUP %s/%s: red - job %d's command reads %q, want %q", leg.mode, leg.mask, j, got, want)
			}
		}
		for run, want := range wantRun {
			var c, m string
			_ = conn.QueryRow(ctx, `SELECT coalesce(command, '<NULL>'), coalesce(return_message, '<NULL>') FROM pgvigil.job_runs
			   WHERE instance_id = $1 AND run_id = $2`, id, run).Scan(&c, &m)
			if c != want[0] || m != want[1] {
				t.Errorf("CRONPWUP %s/%s: red - run %d reads %q / %q, want %q / %q", leg.mode, leg.mask, run, c, m, want[0], want[1])
			}
		}
		if leg.mode == "full" && (w.Jobs != 3 || w.Runs != 1 || w.Total() != 4) {
			t.Errorf("CRONPWUP %s/%s: red - the rewrite counted %+v, want Jobs 3 and Runs 1 and nothing else (each row once)", leg.mode, leg.mask, w)
		}
		again, err2 := RewriteStored(ctx, conn, id, in)
		t.Logf("CRONPWUP %s/%s: the rewrite %+v; rows with a password %d; the second call %+v", leg.mode, leg.mask, w, held, again)
		if err2 != nil || again.Total() != 0 {
			t.Errorf("CRONPWUP %s/%s: red - the second call changed %+v (err %v), want 0 rows", leg.mode, leg.mask, again, err2)
		}
	}
}

// TestStoredCronCountedOnce (PGVIGIL_REPO_DSN): a pg_cron job whose command sets a covered setting, and a run of it,
// stored as v0.3.0 stored them, under mask_settings on with query_text normalized and with full. migrate's rewrite
// changes each row once and counts it once, the job under Jobs and the run under Runs: each command is the form the
// collector stores now (normalized, then masked; or masked), and the statement-text places count nothing more.
func TestStoredCronCountedOnce(t *testing.T) {
	for _, mode := range []string{"normalized", "full"} {
		ctx, r, conn, id := storeForRows(t, "stored-cron-once-"+mode)
		cmd := "SET app.api_token = 'pgvcron1'; SELECT 1"
		at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
		if err := r.Import(ctx, id, "jobs", time.Now().UTC(), []map[string]any{
			{"kind": "job", "scheduler": "pg_cron", "job_id": 1, "job_name": "j", "schedule": "* * * * *", "command": cmd, "active": true},
			{"kind": "run", "scheduler": "pg_cron", "job_id": 1, "run_id": 1, "status": "succeeded", "command": cmd,
				"return_message": "1 row", "start_time": at, "end_time": at.Add(time.Second)}}); err != nil {
			t.Fatal(err)
		}
		w, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: mode, MaskSettings: "on"})
		if err != nil {
			t.Fatal(err)
		}
		want := cmd
		if mode == "normalized" {
			want = normalizeSQL(want)
		}
		want, _ = maskCoveredSettings(want)
		var got string
		_ = conn.QueryRow(ctx, `SELECT command FROM pgvigil.jobs WHERE instance_id = $1 AND job_id = 1`, id).Scan(&got)
		t.Logf("CRONONCE %s: the rewrite %+v, the command %q", mode, w, got)
		if got != want {
			t.Errorf("CRONONCE %s: red - the command reads %q, want %q", mode, got, want)
		}
		if w.Jobs != 1 || w.OtherText != 0 {
			t.Errorf("CRONONCE %s: red - the job is counted %d times under Jobs and %d under OtherText, want once under Jobs", mode, w.Jobs, w.OtherText)
		}
		var run string
		_ = conn.QueryRow(ctx, `SELECT command FROM pgvigil.job_runs WHERE instance_id = $1 AND job_id = 1 AND run_id = 1`, id).Scan(&run)
		if run != want {
			t.Errorf("CRONONCE %s: red - the run's command reads %q, want %q", mode, run, want)
		}
		if w.Runs != 1 {
			t.Errorf("CRONONCE %s: red - the run is counted %d times under Runs, want once", mode, w.Runs)
		}
	}
}
