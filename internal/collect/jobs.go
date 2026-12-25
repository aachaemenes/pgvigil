package collect

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/platform"
)

// jobsCollector is the Agent Jobs page of Postgres: pg_cron's job table and its
// run history, and pgAgent's jobs and log where that is installed instead. It
// applies only where one of them exists in the connected database; OS cron is
// invisible to SQL and stays out of scope. Every minute, so a failed run shows
// within the minute; run rows are stored once by (jobid, runid) and the import
// skips the ones already there.
type jobsCollector struct{}

func init() { Register(jobsCollector{}) }

func (jobsCollector) Name() string                   { return "jobs" }
func (jobsCollector) DefaultInterval() time.Duration { return time.Minute }
func (jobsCollector) Applies(info platform.Info) (bool, string) {
	if !info.HasPgCron && !info.HasPgAgent {
		return false, "neither pg_cron nor pgAgent is installed in the connected database (pg_cron lives in cron.database_name, usually postgres)"
	}
	return true, ""
}

// pg_cron: cron.job (jobname from 1.3) and cron.job_run_details (1.4+); the
// last day of runs, so a run that started over an hour ago and then ends is
// still read once more and closed; the import de-duplicates.
// pg_cron's row-level security shows a non-superuser only its own jobs: the
// monitoring login needs bypassrls or superuser-equivalent rights to see all.
// A job's command, a run's command and its return_message take the password
// mask statements and activity already get (maskSQL) in every query_text mode,
// before the job text policy (applyJobTextPolicy) cuts them under normalized
// or none; like the statements' mask it has no switch.
var cronJobsSQL, cronRunsSQL = cronJobsSQLFor(maskSQL), cronRunsSQLFor(maskSQL)

// cronJobsSQLFor and cronRunsSQLFor are the two reads with their text columns made by textCol: maskSQL, or notReadSQL
// for the password mask's fallback (maskfallback.go) - there a run's message is the constant too (it can quote the
// command's words), and no text is fetched.
func cronJobsSQLFor(textCol func(string) string) string {
	return `
SELECT 'job' AS kind, 'pg_cron' AS scheduler, j.jobid::bigint AS job_id, %s AS job_name, j.schedule, ` + textCol("j.command") + ` AS command,
       j.database::text AS datname, j.username::text AS run_as, j.active, j.nodename, j.nodeport
  FROM cron.job j`
}

func cronRunsSQLFor(textCol func(string) string) string {
	msg := cronMessageSQL("r.command", "r.return_message")
	if textCol("") == notReadSQL("") {
		msg = notReadSQL("r.return_message")
	}
	return `
SELECT 'run' AS kind, 'pg_cron' AS scheduler, r.jobid::bigint AS job_id, r.runid::bigint AS run_id, r.job_pid,
       r.database::text AS datname, r.username::text AS run_as, ` + textCol("r.command") + ` AS command, r.status,
       ` + msg + ` AS return_message,
       r.start_time, r.end_time, extract(epoch FROM r.end_time - r.start_time) AS duration_secs
  FROM cron.job_run_details r
 WHERE r.start_time > now() - interval '1 day' OR r.end_time IS NULL`
}

// cronMessageWordRE is a pg_cron command the password pass picks: the pass's own words, read from the one list
// (pwPickWords in stored_pwpass.go, with the look-alike letters the mask's case folding matches) and never copied
// here, so a command whose password the mask can change is always one of them, and a word added to the pick reaches
// the run's message with it. The same words still read a command whose value the mask has replaced. Its run's
// return_message is the server's own message, which can quote any word of the command - a refused command's 'syntax
// error at or near "<word>"', a cast's 'invalid input syntax for type integer: "<value>"' - so beside such a command
// the message is '<masked>' whole (a command with a URL and no password too: the pick reads '://'); a message beside
// any other command takes the password mask. The pick's two letters outside ASCII are written as the server's
// regular expression escapes for them (pwPickWordsSQL), so the statement the collector sends holds ASCII bytes alone
// whatever the monitored database's encoding (a LATIN1 database took the raw letters with no error, by one box row's
// read - most likely because the collector's driver names no client_encoding, so the server read their UTF-8 bytes as
// other LATIN1 letters [inferred: the row prints SHOW client_encoding]; the escapes keep the statement to ASCII bytes
// alone, not a fault shown); like every pattern of this package it is sent as sqlLit writes it, so it reads the same
// with standard_conforming_strings on or off.
var cronMessageWordRE = pwPickWordsSQL

// regexEscape is r as the server's regular expression escape for one character by its code: a backslash (0x5c), 'u'
// and four hexadecimal digits.
func regexEscape(r rune) string { return fmt.Sprintf("%cu%04x", 0x5c, r) }

// cronMessageSQL is a run's return_message in SQL, given its command's and its message's expressions.
func cronMessageSQL(cmd, msg string) string {
	return `(CASE WHEN ` + msg + ` IS NOT NULL AND ` + cmd + ` ~* ` + sqlLit(cronMessageWordRE) + ` THEN '<masked>' ELSE ` + maskSQL(msg) + ` END)`
}

const pgagentJobsSQL = `
SELECT 'job' AS kind, 'pgagent' AS scheduler, j.jobid::bigint AS job_id, j.jobname AS job_name,
       NULL::text AS schedule, NULL::text AS command, NULL::text AS datname, NULL::text AS run_as,
       j.jobenabled AS active, j.jobhostagent AS nodename, NULL::int AS nodeport,
       j.jobnextrun AS next_run, j.joblastrun AS last_run
  FROM pgagent.pga_job j`

const pgagentRunsSQL = `
SELECT 'run' AS kind, 'pgagent' AS scheduler, l.jlgjobid::bigint AS job_id, l.jlgid::bigint AS run_id, NULL::int AS job_pid,
       NULL::text AS datname, NULL::text AS run_as, NULL::text AS command,
       CASE l.jlgstatus WHEN 's' THEN 'succeeded' WHEN 'f' THEN 'failed' WHEN 'i' THEN 'internal error'
                        WHEN 'd' THEN 'aborted' WHEN 'r' THEN 'running' ELSE l.jlgstatus END AS status,
       NULL::text AS return_message, l.jlgstart AS start_time,
       CASE WHEN l.jlgstatus = 'r' THEN NULL ELSE l.jlgstart + l.jlgduration END AS end_time,
       extract(epoch FROM l.jlgduration) AS duration_secs
  FROM pgagent.pga_joblog l
 WHERE l.jlgstart > now() - interval '1 day' OR l.jlgstatus = 'r'`

func (jobsCollector) Run(ctx context.Context, conn *pgx.Conn, info platform.Info) ([]Row, error) {
	out := []Row{}
	run := func(label, sql string) error {
		rows, err := conn.Query(ctx, sql)
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		r, err := rowsToMaps(rows)
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		out = append(out, r...)
		return nil
	}
	if info.HasPgCron {
		cols, err := viewColumns(ctx, conn, "cron.job")
		if err != nil {
			return nil, err
		}
		// the commands through the password mask; on its time-out or regular-expression error each read is made once
		// more with the text '<masked: not read>' (maskfallback.go)
		jobName := col(cols, "j", "jobname", "text")
		for _, p := range []struct{ label, q, notRead string }{
			{"cron.job", fmt.Sprintf(cronJobsSQLFor(maskSQL), jobName), fmt.Sprintf(cronJobsSQLFor(notReadSQL), jobName)},
			{"cron.job_run_details", cronRunsSQLFor(maskSQL), cronRunsSQLFor(notReadSQL)},
		} {
			r, err := readMasked(ctx, conn, p.label, p.q, p.notRead)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p.label, err)
			}
			out = append(out, r...)
		}
		cs := ReadCronSettings(ctx, conn) // the server's clock rides in cs.Now: the runs' start_time is on it
		AddCronTimes(out, cs.Now, cs)
	}
	if info.HasPgAgent {
		if err := run("pgagent.pga_job", pgagentJobsSQL); err != nil {
			return nil, err
		}
		if err := run("pgagent.pga_joblog", pgagentRunsSQL); err != nil {
			return nil, err
		}
	}
	return out, nil
}
