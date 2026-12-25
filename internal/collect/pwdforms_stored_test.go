package collect

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// TestStoredLogEventKeysOverThePasswordMaskUnderOff (PGVIGIL_REPO_DSN): under mask_settings off, at the instance's first
// migrate (no record of its settings), a stored event whose text holds what the password mask reads - its key made by
// v0.3.0 or v0.3.1 over a raw first line that may hold the password - takes a key made of its stored columns, and an
// event that stores no text a key made of no line; an event with a plain statement keeps its key; once the record
// stands a migrate changes no key.
func TestStoredLogEventKeysOverThePasswordMaskUnderOff(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "pwdkey-off")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
	seed := []struct {
		pid       int
		stmt, det any
		rekey     bool
	}{
		{701, "ALTER ROLE app PASSWORD '<masked>'", nil, true},
		{702, "SELECT dblink_connect('host=h password=<masked> dbname=d')", nil, true},
		{703, "SELECT 1", nil, false},
		{704, nil, nil, true},
	}
	for _, s := range seed {
		seedRekeyRow(ctx, t, conn, id, s.pid, at, "slow", s.stmt, s.det, "raw-"+strconv.Itoa(s.pid))
	}
	if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "off"}); err != nil {
		t.Fatalf("PWDKEYOFF: red - the rewrite failed: %v", err)
	}
	for _, s := range seed {
		key, _ := storedRekey(ctx, t, conn, id, s.pid)
		switch {
		case s.rekey && key == "raw-"+strconv.Itoa(s.pid):
			t.Errorf("PWDKEYOFF: red - pid %d keeps the key read over its raw first line", s.pid)
		case !s.rekey && key != "raw-"+strconv.Itoa(s.pid):
			t.Errorf("PWDKEYOFF: red - pid %d's plain statement had its key changed (%s)", s.pid, key)
		}
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by)
	  VALUES ($1, 'full', 'off', 'migrate')`, id); err != nil {
		t.Fatal(err)
	}
	seedRekeyRow(ctx, t, conn, id, 705, at.Add(time.Minute), "slow", nil, nil, "reader-705")
	again, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "off"})
	if err != nil || again.LogEvents != 0 {
		t.Errorf("PWDKEYOFF: red - once the record stands the rewrite changed %d log events (err %v), want 0", again.LogEvents, err)
	}
}

// TestPasswordFormsStoredCronRewrite (PGVIGIL_REPO_DSN): pg_cron text a v0.3.0 or v0.3.1 collector stored raw - a job
// and a failed run holding each form, the run's message the server's own for the refused command - rewritten by
// migrate under full: no stored row holds a planted value, a run's message beside a command that names a password is
// '<masked>' whole (the server's message can quote any word of it), a run's message beside a command that names none
// keeps its text, and a second call changes nothing.
func TestPasswordFormsStoredCronRewrite(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "pwdforms-cron")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	var secrets []string
	n := 0
	for _, f := range pwdForms() {
		if f.secret == "" || strings.HasPrefix(f.name, "control") {
			continue
		}
		n++
		secrets = append(secrets, f.secret)
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.jobs (instance_id, scheduler, job_id, snapshot_at, command, first_seen) VALUES ($1, 'pg_cron', $2, $3, $4, $3)`,
			id, n, at, f.text); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, command, status, return_message, start_time, end_time, snapshot_at)
		  VALUES ($1, 'pg_cron', $2, $2, $3, 'failed', $4, $5, $5, $5)`, id, n, f.text, `ERROR:  syntax error at or near "`+f.secret+`"`, at); err != nil {
			t.Fatal(err)
		}
	}
	const plainMsg = `ERROR:  relation "app_queue" does not exist`
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, command, status, return_message, start_time, end_time, snapshot_at)
	  VALUES ($1, 'pg_cron', 900, 900, 'SELECT app_refresh()', 'failed', $2, $3, $3, $3)`, id, plainMsg, at); err != nil {
		t.Fatal(err)
	}
	if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"}); err != nil {
		t.Fatalf("PWDFORMS cron: red - the rewrite failed: %v", err)
	}
	for _, s := range secrets {
		var held int64
		_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND strpos(command, $2) > 0)
		     + (SELECT count(*) FROM pgvigil.job_runs WHERE instance_id = $1 AND (strpos(coalesce(command, ''), $2) > 0 OR strpos(coalesce(return_message, ''), $2) > 0))`,
			id, s).Scan(&held)
		if held != 0 {
			t.Errorf("PWDFORMS cron: red - %d stored pg_cron rows hold %q", held, s)
		}
	}
	var withheld, plainKept int64
	_ = conn.QueryRow(ctx, `SELECT count(*) FILTER (WHERE return_message = '<masked>' AND run_id < 900), count(*) FILTER (WHERE return_message = $2 AND run_id = 900)
	  FROM pgvigil.job_runs WHERE instance_id = $1`, id, plainMsg).Scan(&withheld, &plainKept)
	if withheld != int64(n) || plainKept != 1 {
		t.Errorf("PWDFORMS cron: red - %d of %d runs' messages beside a command that names a password read '<masked>', and the plain run's message kept %d (want 1)",
			withheld, n, plainKept)
	}
	again, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"})
	if err != nil || again.Jobs+again.Runs != 0 {
		t.Errorf("PWDFORMS cron: red - the second call changed %d jobs and %d runs (err %v), want 0", again.Jobs, again.Runs, err)
	}
}
