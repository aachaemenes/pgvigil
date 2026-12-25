package collect

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestPgCronTextTakesThePasswordMask (PGVIGIL_LAB_PGCRON_DSN: a superuser on a server whose shared_preload_libraries
// holds pg_cron; PGVIGIL_REPO_DSN the repository; skipped without either): the password mask statements and activity
// already get (maskSQL) runs on the collector's pg_cron reads in every query_text mode. A job whose command sets a
// password, a failed run whose return_message holds a connection string with one, and a job whose command holds none,
// collected through RunOnce under full, normalized and none: no stored pg_cron row holds a password; under full the
// masked command keeps every other byte, and the command that holds no password or pwd keyword is stored byte for
// byte (a keyword whose value is no secret is masked as in statements: must_change_password=false reads masked). It
// uses nothing the
// v0.3.0 tag lacks, so it runs there (red) and at the tip (green).
func TestPgCronTextTakesThePasswordMask(t *testing.T) {
	lab, dsn := os.Getenv("PGVIGIL_LAB_PGCRON_DSN"), os.Getenv("PGVIGIL_REPO_DSN")
	if lab == "" || dsn == "" {
		t.Skip("PGVIGIL_LAB_PGCRON_DSN or PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
	mon, err := pgx.Connect(ctx, lab)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mon.Close(ctx) }()
	if _, err := mon.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_cron`); err != nil {
		t.Fatalf("PGCRONPW: pg_cron on the lab server: %v", err)
	}
	const pw, pw2 = "pgvcronpw1", "pgvcronpw2"
	withPW := "ALTER ROLE app_owner PASSWORD '" + pw + "'"
	plain := "SELECT app_refresh('daily')"
	var a, b int64
	if err := mon.QueryRow(ctx, `SELECT cron.schedule('pgv-cronpw-a', '0 3 * * *', $1)`, withPW).Scan(&a); err != nil {
		t.Fatal(err)
	}
	if err := mon.QueryRow(ctx, `SELECT cron.schedule('pgv-cronpw-b', '0 4 * * *', $1)`, plain).Scan(&b); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = mon.Exec(ctx, `DELETE FROM cron.job_run_details WHERE jobid = $1`, a)
		_, _ = mon.Exec(ctx, `SELECT cron.unschedule($1)`, a)
		_, _ = mon.Exec(ctx, `SELECT cron.unschedule($1)`, b)
	}()
	if _, err := mon.Exec(ctx, `INSERT INTO cron.job_run_details (jobid, runid, job_pid, database, username, command, status, return_message, start_time, end_time)
	    VALUES ($1, 900001, 1, 'postgres', 'postgres', $2, 'failed', $3, now() - interval '2 minutes', now() - interval '1 minute')`,
		a, withPW, "ERROR: could not connect: host=db1 user=app password="+pw2+" dbname=app"); err != nil {
		t.Fatalf("PGCRONPW: the failed run: %v", err)
	}
	// a failed run of the job whose command names no password: its message takes the password mask, and is kept
	if _, err := mon.Exec(ctx, `INSERT INTO cron.job_run_details (jobid, runid, job_pid, database, username, command, status, return_message, start_time, end_time)
	    VALUES ($1, 900002, 1, 'postgres', 'postgres', $2, 'failed', $3, now() - interval '2 minutes', now() - interval '1 minute')`,
		b, plain, "ERROR: could not connect: host=db1 user=app password="+pw2+" dbname=app"); err != nil {
		t.Fatalf("PGCRONPW: the plain job's failed run: %v", err)
	}
	defer func() { _, _ = mon.Exec(ctx, `DELETE FROM cron.job_run_details WHERE jobid = $1`, b) }()
	// the refused command (a password the server takes for a word, not a literal), its run's message the server's own,
	// and a URL's password: what the collector's read stores of them holds no planted value in any mode
	const bare, urlPW = "Pw4cronBare", "Pw1cronUrl"
	refused := "CREATE ROLE pgv_cronpw_r LOGIN PASSWORD " + bare
	urlCmd := "SELECT dblink_exec('postgresql://app" + ":" + urlPW + "@" + "db1/app', 'VACUUM')"
	var c, d int64
	if err := mon.QueryRow(ctx, `SELECT cron.schedule('pgv-cronpw-c', '0 5 * * *', $1)`, refused).Scan(&c); err != nil {
		t.Fatal(err)
	}
	if err := mon.QueryRow(ctx, `SELECT cron.schedule('pgv-cronpw-d', '0 6 * * *', $1)`, urlCmd).Scan(&d); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = mon.Exec(ctx, `DELETE FROM cron.job_run_details WHERE jobid IN ($1, $2)`, c, d)
		_, _ = mon.Exec(ctx, `SELECT cron.unschedule($1)`, c)
		_, _ = mon.Exec(ctx, `SELECT cron.unschedule($1)`, d)
	}()
	if _, err := mon.Exec(ctx, `INSERT INTO cron.job_run_details (jobid, runid, job_pid, database, username, command, status, return_message, start_time, end_time)
	    VALUES ($1, 900003, 1, 'postgres', 'postgres', $2, 'failed', $3, now() - interval '2 minutes', now() - interval '1 minute')`,
		c, refused, `ERROR:  syntax error at or near "`+bare+`"`); err != nil {
		t.Fatalf("PGCRONPW: the refused command's run: %v", err)
	}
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
	for _, mode := range []string{"full", "normalized", "none"} {
		name := "pgcronpw-" + mode + "-" + time.Now().UTC().Format("150405.000")
		in := config.Instance{Name: name, DSNRaw: lab, QueryText: mode}
		res := RunOnce(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), r, in, "jobs")
		if res.Err != nil {
			t.Fatalf("PGCRONPW %s: the jobs collection failed: %v", mode, res.Err)
		}
		var id int
		_ = conn.QueryRow(ctx, `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, name).Scan(&id)
		var held int64
		_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND (strpos(command, $2) > 0 OR strpos(command, $3) > 0))
		     + (SELECT count(*) FROM pgvigil.job_runs WHERE instance_id = $1 AND (strpos(coalesce(command, ''), $2) > 0
		        OR strpos(coalesce(return_message, ''), $2) > 0 OR strpos(coalesce(return_message, ''), $3) > 0))`, id, pw, pw2).Scan(&held)
		if held != 0 {
			t.Errorf("PGCRONPW %s: red - %d stored pg_cron rows hold a password", mode, held)
		}
		var heldForms int64
		_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND (strpos(coalesce(command, ''), $2) > 0 OR strpos(coalesce(command, ''), $3) > 0))
		     + (SELECT count(*) FROM pgvigil.job_runs WHERE instance_id = $1 AND (strpos(coalesce(command, ''), $2) > 0 OR strpos(coalesce(return_message, ''), $2) > 0))`,
			id, bare, urlPW).Scan(&heldForms)
		if heldForms != 0 {
			t.Errorf("PGCRONPW %s: red - %d stored pg_cron rows hold the refused command's word or the URL's password", mode, heldForms)
		}
		cmds := map[string]string{}
		rows, err := conn.Query(ctx, `SELECT coalesce(job_name, ''), coalesce(command, '<NULL>') FROM pgvigil.jobs WHERE instance_id = $1 AND scheduler = 'pg_cron'`, id)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var n, c string
			_ = rows.Scan(&n, &c)
			cmds[n] = c
		}
		rows.Close()
		var msg, msg2 string
		_ = conn.QueryRow(ctx, `SELECT coalesce(return_message, '<NULL>') FROM pgvigil.job_runs WHERE instance_id = $1 AND run_id = 900001`, id).Scan(&msg)
		_ = conn.QueryRow(ctx, `SELECT coalesce(return_message, '<NULL>') FROM pgvigil.job_runs WHERE instance_id = $1 AND run_id = 900002`, id).Scan(&msg2)
		t.Logf("PGCRONPW %s: the commands %q; the failed runs' messages %q and %q", mode, cmds, msg, msg2)
		if mode == "full" {
			if want := "ALTER ROLE app_owner PASSWORD '<masked>'"; cmds["pgv-cronpw-a"] != want {
				t.Errorf("PGCRONPW full: red - the command reads %q, want %q (the rest of the text unchanged)", cmds["pgv-cronpw-a"], want)
			}
			if cmds["pgv-cronpw-b"] != plain {
				t.Errorf("PGCRONPW full: red - the command with no password reads %q, want it byte for byte", cmds["pgv-cronpw-b"])
			}
			if want := "CREATE ROLE pgv_cronpw_r LOGIN PASSWORD '<masked>'"; cmds["pgv-cronpw-c"] != want {
				t.Errorf("PGCRONPW full: red - the refused command reads %q, want %q", cmds["pgv-cronpw-c"], want)
			}
			if want := "SELECT dblink_exec('postgresql://app" + ":" + "<masked>" + "@" + "db1/app', 'VACUUM')"; cmds["pgv-cronpw-d"] != want {
				t.Errorf("PGCRONPW full: red - the URL's command reads %q, want %q", cmds["pgv-cronpw-d"], want)
			}
			// beside a command that names a password the server's message is withheld whole (it can quote any word of
			// the command); beside one that names none it takes the password mask
			if msg != "<masked>" {
				t.Errorf("PGCRONPW full: red - the message beside the command that names a password reads %q, want '<masked>'", msg)
			}
			if want := "ERROR: could not connect: host=db1 user=app password=<masked> dbname=app"; msg2 != want {
				t.Errorf("PGCRONPW full: red - the plain job's run's message reads %q, want %q", msg2, want)
			}
		}
		if id != 0 {
			for _, q := range []string{`DELETE FROM pgvigil.job_runs WHERE instance_id = $1`, `DELETE FROM pgvigil.jobs WHERE instance_id = $1`,
				`DELETE FROM pgvigil.instances WHERE instance_id = $1`} {
				_, _ = conn.Exec(ctx, q, id)
			}
		}
	}
}
