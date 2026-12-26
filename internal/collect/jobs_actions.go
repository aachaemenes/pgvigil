package collect

// Two things the Jobs page of a PostgreSQL instance needs beyond the jobs collection (task 161):
//
//   - the collection job_steps: pgAgent's step log (pgagent.pga_jobsteplog), one row per step run, so a step has its
//     own outcomes and durations (DBA Dash's per-step job stats) and the Running now grid its current step;
//   - the job actions of the actions door: Stop a running pg_cron or pgAgent run (pg_cancel_backend on the backend that
//     runs it) and Run now for a pgAgent job (jobnextrun = now(), what pgAdmin's Run now does). pg_cron has no run-now
//     call. Both are checked through the instance's monitoring login and sent through the actions login
//     (pgvigil_actions), as cancel and terminate are (internal/actions); the HTTP side and the audit row are
//     internal/web/q_jobs_actions.go;
//   - (B9c) Enable and Disable: a pgAgent job's jobenabled (UPDATE pgagent.pga_job; pgAgent's own BEFORE UPDATE
//     trigger then sets or clears jobnextrun, reading the job's schedules as the caller on an enable), and a pg_cron
//     job's active through cron.alter_job (pg_cron 1.4.0 and later) for a job the actions login owns: pg_cron lets
//     only a job's owner or a superuser change it, and the actions login is never a superuser.
//
// Finding the backend of a run: pg_cron records it (cron.job_run_details.job_pid; the backend is a client backend with
// application_name 'pg_cron', the job's user and database). pgAgent records no pid: a step runs on a connection of the
// pgAgent daemon with no application_name, so the backend is the one active session of the step's database whose
// statement is the step's code and started no earlier than the step; none or several = refused, nothing is sent.
// pgAgent hands a connection to the next step when one ends, so the actions login is connected and checked BEFORE the
// target is read: one round trip separates the last check from the signal.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/actions"
	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/aachaemenes/pgvigil/internal/platform"
	"github.com/aachaemenes/pgvigil/internal/secrets"
)

type jobStepsCollector struct{}

func init() { Register(jobStepsCollector{}) }

func (jobStepsCollector) Name() string                   { return "job_steps" }
func (jobStepsCollector) DefaultInterval() time.Duration { return time.Minute }
func (jobStepsCollector) Applies(info platform.Info) (bool, string) {
	if !info.HasPgAgent {
		return false, "pgAgent is not installed in the connected database (pg_cron jobs have no steps)"
	}
	return true, ""
}

// pgAgent's step runs of the runs of the last day and of the runs still going (read from pga_joblog, which is smaller
// than the step log and never purged by pgAgent either); a step's output masked as a run's message is, then cut.
// jslstatus: r running, s succeeded, f failed, i a failure the step's 'on error = ignore' passed over, d aborted.
const jobStepsSQL = `
SELECT l.jlgjobid::bigint AS job_id, sl.jsljlgid::bigint AS run_id, sl.jslid::bigint AS step_log_id, sl.jsljstid::bigint AS step_id,
       st.jstname AS step_name,
       CASE sl.jslstatus WHEN 's' THEN 'succeeded' WHEN 'f' THEN 'failed' WHEN 'i' THEN 'ignored' WHEN 'd' THEN 'aborted'
                         WHEN 'r' THEN 'running' ELSE sl.jslstatus::text END AS status,
       sl.jslresult AS result, sl.jslstart AS start_time,
       CASE WHEN sl.jslstatus = 'r' THEN NULL ELSE sl.jslstart + sl.jslduration END AS end_time,
       extract(epoch FROM sl.jslduration) AS duration_secs, left(%s, 8000) AS output, ` + pgagentStepCodeSQL + `
  FROM pgagent.pga_joblog l
  JOIN pgagent.pga_jobsteplog sl ON sl.jsljlgid = l.jlgid
  LEFT JOIN pgagent.pga_jobstep st ON st.jstid = sl.jsljstid
 WHERE l.jlgstart > now() - interval '1 day' OR l.jlgstatus = 'r'`

func (jobStepsCollector) Run(ctx context.Context, conn *pgx.Conn, _ platform.Info) ([]Row, error) {
	out, err := readMasked(ctx, conn, "pgagent.pga_jobsteplog", fmt.Sprintf(jobStepsSQL, pgagentOutputSQL("st.jstkind", "st.jstcode", "sl.jsloutput")), fmt.Sprintf(jobStepsSQL, notReadSQL("sl.jsloutput")))
	if err != nil {
		return nil, fmt.Errorf("pgagent.pga_jobsteplog: %w", err)
	}
	for _, r := range out {
		// masked first, cut after: a cut through a password would leave its start unmasked
		if t, ok := r["output"].(string); ok {
			if t = MaskJobText(t); len([]rune(t)) > 4000 {
				t = string([]rune(t)[:4000])
			}
			r["output"] = t
		}
	}
	return out, nil
}

// The job actions.
const (
	JobStop    = "job_stop"    // cancel the backend of a running run
	JobStart   = "job_start"   // pgAgent: run now
	JobEnable  = "job_enable"  // pgAgent: jobenabled = true; pg_cron: cron.alter_job(active := true)
	JobDisable = "job_disable" // pgAgent: jobenabled = false; pg_cron: cron.alter_job(active := false)
)

// JobStatement is the statement a job action sends, or would have sent (a refusal's audit row carries it); "" where
// it is not known before the checks (a pgAgent stop's backend) or there is none (pg_cron has no run-now call).
func JobStatement(kind, scheduler string, jobID int64, pid int) string {
	switch {
	case kind == JobStart && scheduler == "pgagent":
		return fmt.Sprintf("UPDATE pgagent.pga_job SET jobnextrun = now() WHERE jobid = %d", jobID)
	case kind == JobStop && scheduler == "pg_cron" && pid > 0:
		return fmt.Sprintf("SELECT pg_cancel_backend(%d)", pid)
	case (kind == JobEnable || kind == JobDisable) && scheduler == "pgagent":
		return fmt.Sprintf("UPDATE pgagent.pga_job SET jobenabled = %t WHERE jobid = %d", kind == JobEnable, jobID)
	case (kind == JobEnable || kind == JobDisable) && scheduler == "pg_cron":
		return fmt.Sprintf("SELECT cron.alter_job(job_id := %d, active := %t)", jobID, kind == JobEnable)
	}
	return ""
}

// ActionsLoginName is the role an actions dsn connects as (pgx's reading of it: a dsn without a user is the
// operating-system user pgx would use), "" when the dsn does not parse. The page offers a pg_cron job's Enable and
// Disable only where the job's owner is this role.
func ActionsLoginName(dsn string) string {
	cfg, err := pgdsn.Parse(dsn, "the actions dsn")
	if err != nil {
		return ""
	}
	return cfg.User
}

// JobActionRequest is one job action as the UI sent it: the job and, for a stop, the run as the Running now grid
// showed it.
type JobActionRequest struct {
	InstanceID int
	Instance   string
	Kind       string // JobStop, JobStart, JobEnable or JobDisable
	Scheduler  string // pg_cron or pgagent
	JobID      int64
	JobName    string // as shown: a job renamed since is refused
	RunID      int64  // stop: the run
	PID        int    // stop, pg_cron: the run's job_pid as shown
	Reason     string
	User       string
	Client     string
}

// JobActionResult is the outcome with what the check learnt about the target.
type JobActionResult struct {
	Outcome      actions.Outcome `json:"outcome"`
	Detail       string          `json:"detail"`
	PID          int             `json:"pid,omitempty"`
	BackendStart *time.Time      `json:"backend_start,omitempty"`
	TargetUser   string          `json:"target_user,omitempty"`
	TargetApp    string          `json:"target_app,omitempty"`
	Datname      string          `json:"datname,omitempty"`
	Statement    string          `json:"statement,omitempty"`
}

// ValidateJobAction checks the request's own shape (no connection needed).
func ValidateJobAction(r JobActionRequest) error {
	switch {
	case r.Kind != JobStop && r.Kind != JobStart && r.Kind != JobEnable && r.Kind != JobDisable:
		return fmt.Errorf("unknown job action %q", r.Kind)
	case r.Scheduler != "pg_cron" && r.Scheduler != "pgagent":
		return errors.New("scheduler must be pg_cron or pgagent")
	case r.Kind == JobStart && r.Scheduler == "pg_cron":
		return errors.New("pg_cron has no run-now call: a pg_cron job runs at its schedule only")
	case r.JobID <= 0:
		return errors.New("job_id must be a positive job id")
	case strings.TrimSpace(r.JobName) == "" || len([]rune(r.JobName)) > 300:
		return errors.New("the job's name as shown is required (300 characters at most)")
	case r.Kind == JobStop && r.RunID <= 0:
		return errors.New("a stop names the run (run_id)")
	case r.Kind == JobStop && r.Scheduler == "pg_cron" && r.PID <= 0:
		return errors.New("a pg_cron stop names the run's job_pid as shown")
	case len([]rune(strings.TrimSpace(r.Reason))) < actions.MinReason:
		return fmt.Errorf("a reason of at least %d characters is required", actions.MinReason)
	case len([]rune(r.Reason)) > actions.MaxReason:
		return fmt.Errorf("the reason is longer than %d characters", actions.MaxReason)
	case strings.ContainsRune(r.Reason, 0) || strings.ContainsRune(r.JobName, 0):
		return errors.New("the request holds a NUL character")
	case strings.TrimSpace(r.User) == "":
		return errors.New("no UI user: actions need the UI login")
	}
	return nil
}

func jobRefused(format string, a ...any) JobActionResult {
	return JobActionResult{Outcome: actions.Refused, Detail: fmt.Sprintf(format, a...)}
}

// jobConn opens a short-lived connection that cannot hang on a busy server; read-only for every connection but the one
// that writes pgAgent's jobnextrun, which sets it off explicitly (a role or database default of on would win otherwise).
// which names the string in the words of a refusal.
func jobConn(ctx context.Context, dsn, which string, sec *secrets.Ref, app string, readOnly bool) (*pgx.Conn, error) {
	cfg, err := pgdsn.Parse(dsn, which)
	if err != nil {
		return nil, err
	}
	if err := secrets.FillPG(ctx, cfg, dsn, sec); err != nil { // the monitoring login's password_secret (B24e)
		return nil, err
	}
	if cfg.ConnectTimeout == 0 || cfg.ConnectTimeout > 10*time.Second {
		cfg.ConnectTimeout = 10 * time.Second
	}
	rp := cfg.RuntimeParams
	rp["application_name"] = app
	rp["statement_timeout"] = "5000"
	rp["lock_timeout"] = "1000"
	if readOnly {
		rp["default_transaction_read_only"] = "on"
	} else {
		rp["default_transaction_read_only"] = "off"
	}
	// pgvigil's own statements on a monitored server (pg_catalog's views and cron's or pgagent's tables by their
	// schema): the session's search_path is pgdsn.InstancePath, sent at its start and read back
	return pgdsn.ConnectInstance(ctx, cfg)
}

// ExecuteJobAction runs the checks and, when they pass, sends the action. It never returns an error: every way out
// is a result the caller writes to the audit table.
func ExecuteJobAction(ctx context.Context, d actions.Door, r JobActionRequest) JobActionResult {
	if err := ValidateJobAction(r); err != nil {
		return jobRefused("%s", err.Error())
	}
	if off := d.Off(r.Instance); off != "" {
		return jobRefused("%s", strings.Replace(off, "cancel and terminate are off", "job actions are off", 1))
	}
	if d.Monitor == "" {
		return jobRefused("instance %s: the monitoring dsn resolved to an empty string", r.Instance)
	}
	mon, err := jobConn(ctx, d.Monitor, "the monitoring dsn", d.Secret, "pgvigil-actions-check", true)
	if err != nil {
		return jobRefused("the monitoring login could not connect to check the target: %v", err)
	}
	defer func() { _ = mon.Close(context.WithoutCancel(ctx)) }()
	// a standby holds a copy of the primary's job tables: its sessions are not the jobs' (pg_is_in_recovery: any login)
	var standby bool
	if err := mon.QueryRow(ctx, `SELECT pg_is_in_recovery()`).Scan(&standby); err != nil {
		return jobRefused("the server check failed: %v", err)
	}
	if standby {
		return jobRefused("this server is a standby: its job tables are the primary's copy and the jobs run on the primary; act from the primary's page")
	}
	// the actions login first (connected and checked), so the target read below is the last step before the signal
	act, fail := actionsLogin(ctx, mon, d, r.Kind != JobStop)
	if fail != nil {
		return *fail
	}
	defer func() { _ = act.Close(context.WithoutCancel(ctx)) }()
	switch {
	case r.Kind == JobStart:
		return runNow(ctx, mon, act, r)
	case (r.Kind == JobEnable || r.Kind == JobDisable) && r.Scheduler == "pgagent":
		return agentToggle(ctx, mon, act, r)
	case r.Kind == JobEnable || r.Kind == JobDisable:
		return cronToggle(ctx, mon, act, r)
	}
	var canWatch bool
	if err := mon.QueryRow(ctx, `SELECT pg_has_role(current_user, 'pg_read_all_stats', 'USAGE')`).Scan(&canWatch); err != nil {
		return jobRefused("the target check failed: %v", err)
	}
	if !canWatch {
		return jobRefused("the monitoring login cannot read every session (it needs pg_monitor or pg_read_all_stats): the target cannot be checked")
	}
	var res JobActionResult
	if r.Scheduler == "pg_cron" {
		res = cronTarget(ctx, mon, r)
	} else {
		res = agentTarget(ctx, mon, r)
	}
	if res.Outcome != "" {
		return res
	}
	var ok bool
	if err := act.QueryRow(ctx, `SELECT pg_cancel_backend($1)`, res.PID).Scan(&ok); err != nil {
		res.Outcome, res.Detail = actions.Failed, fmt.Sprintf("pg_cancel_backend(%d) failed: %v", res.PID, err)
		return res
	}
	if !ok {
		res.Outcome, res.Detail = actions.Failed, fmt.Sprintf("pg_cancel_backend(%d) returned false: the backend had already exited", res.PID)
		return res
	}
	res.Outcome = actions.Done
	res.Detail = fmt.Sprintf("pg_cancel_backend(%d) sent: the run's statement is cancelled and the run ends failed", res.PID)
	if r.Scheduler == "pgagent" {
		res.Detail = fmt.Sprintf("pg_cancel_backend(%d) sent: the step fails, and the job goes on or fails by the step's 'on error'", res.PID)
	}
	return res
}

// backendSQL is a session as the monitoring login reads it.
const backendSQL = `
SELECT a.backend_start, a.usename, a.application_name, a.backend_type, a.datname, coalesce(r.rolsuper, false), a.state
  FROM pg_stat_activity a LEFT JOIN pg_roles r ON r.oid = a.usesysid
 WHERE a.pid = $1`

// cronTarget checks a pg_cron run: still running, the job_pid shown, and that pid's backend the one the run started
// (no later backend that reused the pid, the run's user and database, application_name pg_cron, active, no superuser).
func cronTarget(ctx context.Context, mon *pgx.Conn, r JobActionRequest) JobActionResult {
	var (
		status, user, db, name *string
		pid                    *int
		start, end             *time.Time
	)
	err := mon.QueryRow(ctx, `
SELECT d.status, d.job_pid, d.start_time, d.end_time, d.username::text, d.database::text,
       (SELECT j.jobname::text FROM cron.job j WHERE j.jobid = d.jobid)
  FROM cron.job_run_details d WHERE d.jobid = $1 AND d.runid = $2`, r.JobID, r.RunID).Scan(&status, &pid, &start, &end, &user, &db, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return jobRefused("run %d of pg_cron job %d is not in cron.job_run_details (purged, or the monitoring login does not see it: pg_cron's row security shows a login its own jobs only)", r.RunID, r.JobID)
	}
	if err != nil {
		return jobRefused("the run check failed: %v", err)
	}
	switch {
	case deref(name) != r.JobName && deref(name) != "":
		return jobRefused("pg_cron job %d is now named %q, not %q as shown: nothing was sent", r.JobID, deref(name), r.JobName)
	case end != nil || (deref(status) != "running" && deref(status) != "starting" && deref(status) != "sending" && deref(status) != "connecting"):
		return jobRefused("run %d has ended (%s): nothing to stop", r.RunID, orDash(status))
	case start == nil:
		return jobRefused("run %d has no start time yet (pg_cron is still connecting it): try again in a moment", r.RunID)
	case pid == nil || *pid != r.PID:
		return jobRefused("run %d's job_pid is %s, not %d as shown: nothing was sent", r.RunID, intOrNone(pid), r.PID)
	}
	var (
		bs                 *time.Time
		bu, ba, bt, bd, st *string
		super              bool
	)
	err = mon.QueryRow(ctx, backendSQL, r.PID).Scan(&bs, &bu, &ba, &bt, &bd, &super, &st)
	if errors.Is(err, pgx.ErrNoRows) {
		return jobRefused("pid %d is not running any more: nothing to stop", r.PID)
	}
	if err != nil {
		return jobRefused("the target check failed: %v", err)
	}
	res := JobActionResult{PID: r.PID, BackendStart: bs, TargetUser: deref(bu), TargetApp: deref(ba), Datname: deref(bd),
		Statement: fmt.Sprintf("SELECT pg_cancel_backend(%d)", r.PID)}
	slack := 2 * time.Second
	switch {
	case bs == nil || bs.After(start.Add(slack)):
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf("pid %d belongs to a backend that started %s, after the run (%s): the run's backend has ended and the pid was reused",
			r.PID, fmtTime(bs), fmtTime(start))
	case deref(bt) != "client backend":
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf("pid %d is a %s, not the client backend pg_cron opens for a job (cron.use_background_workers = on is not supported by this action)", r.PID, orDash(bt))
	case deref(ba) != "pg_cron":
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf("pid %d's application_name is %q, not pg_cron: it is not the run's session", r.PID, deref(ba))
	case deref(bu) != deref(user) || deref(bd) != deref(db):
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf("pid %d is %s on %s, the run is %s on %s: it is not the run's session", r.PID, orDash(bu), orDash(bd), orDash(user), orDash(db))
	case super:
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf("the run's backend %d belongs to the superuser %s: the actions login holds pg_signal_backend only and a superuser's backend stays out of its reach", r.PID, deref(bu))
	case deref(st) != "active":
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf("the run's backend %d is %s, not running a statement: its command has finished and pg_cron has not recorded the end yet", r.PID, orDash(st))
	}
	return res
}

// agentTarget checks a pgAgent run: still running, its running step a SQL step on the monitored server, and exactly
// one active backend whose statement is the step's code.
func agentTarget(ctx context.Context, mon *pgx.Conn, r JobActionRequest) JobActionResult {
	var status, name *string
	err := mon.QueryRow(ctx, `SELECT l.jlgstatus::text, j.jobname FROM pgagent.pga_joblog l JOIN pgagent.pga_job j ON j.jobid = l.jlgjobid
 WHERE l.jlgid = $1 AND l.jlgjobid = $2`, r.RunID, r.JobID).Scan(&status, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return jobRefused("run %d of pgAgent job %d is not in pgagent.pga_joblog", r.RunID, r.JobID)
	}
	if err != nil {
		return jobRefused("the run check failed: %v", err)
	}
	if deref(name) != r.JobName {
		return jobRefused("pgAgent job %d is now named %q, not %q as shown: nothing was sent", r.JobID, deref(name), r.JobName)
	}
	if deref(status) != "r" {
		return jobRefused("run %d has ended (status %s): nothing to stop", r.RunID, orDash(status))
	}
	var (
		stepName, kind, db, conn, code *string
		stepStart                      *time.Time
	)
	err = mon.QueryRow(ctx, `
SELECT st.jstname, st.jstkind::text, st.jstdbname, st.jstconnstr, st.jstcode, sl.jslstart
  FROM pgagent.pga_jobsteplog sl JOIN pgagent.pga_jobstep st ON st.jstid = sl.jsljstid
 WHERE sl.jsljlgid = $1 AND sl.jslstatus = 'r'
 ORDER BY sl.jslstart DESC LIMIT 1`, r.RunID).Scan(&stepName, &kind, &db, &conn, &code, &stepStart)
	if errors.Is(err, pgx.ErrNoRows) {
		return jobRefused("no step of run %d is running now (pgAgent is between two steps): try again", r.RunID)
	}
	if err != nil {
		return jobRefused("the step check failed: %v", err)
	}
	switch {
	case deref(kind) == "b":
		return jobRefused("step %q is a batch step: it runs in the pgAgent host's shell, not in a backend, and cannot be stopped from SQL", deref(stepName))
	case strings.TrimSpace(deref(conn)) != "":
		return jobRefused("step %q connects through its own connection string: its session may be on another server, and is not looked for", deref(stepName))
	case strings.TrimSpace(deref(code)) == "":
		return jobRefused("step %q has no code to find its session by", deref(stepName))
	}
	// the step's session: active, on the step's database, running the step's code (pg_stat_activity cuts the text at
	// track_activity_query_size: a cut text counts when the code starts with it; current_setting() gives that size with
	// its unit, '1kB', so the bytes come from pg_settings), started no earlier than the step
	rows, err := mon.Query(ctx, `
SELECT a.pid, a.backend_start, a.usename, a.application_name, coalesce(r.rolsuper, false)
  FROM pg_stat_activity a LEFT JOIN pg_roles r ON r.oid = a.usesysid
 WHERE a.backend_type = 'client backend' AND a.state = 'active' AND a.pid <> pg_backend_pid()
   AND a.datname = $1 AND a.query_start >= $2::timestamptz - interval '2 seconds'
   AND (a.query = $3 OR (octet_length(a.query) >= (SELECT s.setting::int FROM pg_settings s WHERE s.name = 'track_activity_query_size') - 4
        AND starts_with($3, a.query)))`,
		deref(db), stepStart, deref(code))
	if err != nil {
		return jobRefused("the session search failed: %v", err)
	}
	type cand struct {
		pid       int
		start     *time.Time
		user, app *string
		super     bool
	}
	var found []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.pid, &c.start, &c.user, &c.app, &c.super); err != nil {
			rows.Close()
			return jobRefused("the session search failed: %v", err)
		}
		found = append(found, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jobRefused("the session search failed: %v", err)
	}
	switch len(found) {
	case 0:
		return jobRefused("no active session on %s runs step %q's code now: the step may have just ended, or runs a statement its code calls", orDash(db), deref(stepName))
	case 1:
	default:
		return jobRefused("%d active sessions on %s run step %q's code: the step's own cannot be told apart, nothing was sent (stop it from Running queries)", len(found), orDash(db), deref(stepName))
	}
	c := found[0]
	res := JobActionResult{PID: c.pid, BackendStart: c.start, TargetUser: deref(c.user), TargetApp: deref(c.app), Datname: deref(db),
		Statement: fmt.Sprintf("SELECT pg_cancel_backend(%d)", c.pid)}
	if c.super {
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf("step %q runs as the superuser %s (pid %d): the actions login holds pg_signal_backend only and a superuser's backend stays out of its reach (run pgAgent as a login of its own)", deref(stepName), deref(c.user), c.pid)
	}
	return res
}

// runNow is pgAgent's Run now: both logins in the same database (the one pgAgent's tables were read in), the actions
// login allowed to set jobnextrun, the job under the name shown, enabled, not running, and a pgAgent that may take it
// connected; then jobnextrun = now() through the actions login.
func runNow(ctx context.Context, mon, act *pgx.Conn, r JobActionRequest) JobActionResult {
	stmt := fmt.Sprintf("UPDATE pgagent.pga_job SET jobnextrun = now() WHERE jobid = %d", r.JobID)
	res := JobActionResult{Statement: stmt}
	var monDB, actDB string
	if err := mon.QueryRow(ctx, `SELECT current_database()`).Scan(&monDB); err != nil {
		return JobActionResult{Outcome: actions.Refused, Detail: fmt.Sprintf("the database check failed: %v", err), Statement: stmt}
	}
	if err := act.QueryRow(ctx, `SELECT current_database()`).Scan(&actDB); err != nil {
		return JobActionResult{Outcome: actions.Failed, Detail: fmt.Sprintf("the actions login's database check failed: %v", err), Statement: stmt}
	}
	if monDB != actDB {
		return JobActionResult{Outcome: actions.Refused, Statement: stmt,
			Detail: fmt.Sprintf("actions_dsn connects to database %q, the instance's dsn to %q, where pgAgent's tables are: Run now writes there, so actions_dsn must name %q", actDB, monDB, monDB)}
	}
	var may bool
	// in this order (a CASE): the schema, its USAGE (naming pga_job without it is an error), then the four columns
	if err := act.QueryRow(ctx, `
SELECT CASE WHEN NOT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'pgagent') THEN false
            WHEN NOT has_schema_privilege('pgagent', 'USAGE') THEN false
            WHEN to_regclass('pgagent.pga_job') IS NULL THEN false
            ELSE has_column_privilege('pgagent.pga_job', 'jobnextrun', 'UPDATE') AND has_column_privilege('pgagent.pga_job', 'jobid', 'SELECT')
                 AND has_column_privilege('pgagent.pga_job', 'jobenabled', 'SELECT') AND has_column_privilege('pgagent.pga_job', 'jobagentid', 'SELECT') END`).Scan(&may); err != nil {
		res.Outcome, res.Detail = actions.Failed, fmt.Sprintf("the actions login's grant check failed: %v", err)
		return res
	}
	if !may {
		res.Outcome, res.Detail = actions.Refused, "the actions login may not set jobnextrun (GRANT USAGE ON SCHEMA pgagent TO pgvigil_actions; GRANT SELECT (jobid, jobenabled, jobagentid), UPDATE (jobnextrun) ON pgagent.pga_job TO pgvigil_actions)"
		return res
	}
	var (
		name, host *string
		enabled    bool
		agent      *int
		agents     int
		hostOK     bool
	)
	err := mon.QueryRow(ctx, `
SELECT j.jobname, j.jobenabled, j.jobagentid, j.jobhostagent,
       (SELECT count(*) FROM pgagent.pga_jobagent)::int,
       (j.jobhostagent = '' OR EXISTS (SELECT 1 FROM pgagent.pga_jobagent a WHERE a.jagstation = j.jobhostagent))
  FROM pgagent.pga_job j WHERE j.jobid = $1`, r.JobID).Scan(&name, &enabled, &agent, &host, &agents, &hostOK)
	if errors.Is(err, pgx.ErrNoRows) {
		return JobActionResult{Outcome: actions.Refused, Detail: fmt.Sprintf("pgAgent job %d is not in pgagent.pga_job", r.JobID), Statement: stmt}
	}
	if err != nil {
		return JobActionResult{Outcome: actions.Refused, Detail: fmt.Sprintf("the job check failed: %v", err), Statement: stmt}
	}
	switch {
	case deref(name) != r.JobName:
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf("pgAgent job %d is now named %q, not %q as shown: nothing was sent", r.JobID, deref(name), r.JobName)
	case !enabled:
		res.Outcome, res.Detail = actions.Refused, "the job is disabled: pgAgent runs no disabled job"
	case agent != nil:
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf("the job is running now (pgAgent %d holds it): stop it first or wait for the run to end", *agent)
	case agents == 0:
		res.Outcome, res.Detail = actions.Refused, "no pgAgent is connected (pgagent.pga_jobagent is empty): nothing would run the job"
	case !hostOK:
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf("the job runs on host agent %q only, and no pgAgent of that host is connected", deref(host))
	}
	if res.Outcome != "" {
		return res
	}
	tag, err := act.Exec(ctx, `UPDATE pgagent.pga_job SET jobnextrun = now() WHERE jobid = $1 AND jobenabled AND jobagentid IS NULL`, r.JobID)
	if err != nil {
		res.Outcome, res.Detail = actions.Failed, fmt.Sprintf("the update failed: %v", err)
		return res
	}
	if tag.RowsAffected() != 1 {
		res.Outcome, res.Detail = actions.Failed, "the job changed between the check and the update (disabled, started or dropped): nothing was set"
		return res
	}
	res.Outcome, res.Detail = actions.Done, "jobnextrun set to now(): pgAgent starts the job at its next poll (within a minute)"
	return res
}

// agentToggle is a pgAgent job's Enable or Disable: both logins in the same database (pgAgent's tables), the actions
// login allowed to change jobenabled (and, for an enable, to read the job's schedules and their exceptions: pgAgent's
// pga_job_trigger, BEFORE UPDATE and not SECURITY DEFINER, computes the next run from pga_schedule through
// pga_next_schedule, which reads pga_exception, as the caller), the job under the name shown and not in the state
// asked; then jobenabled through the actions login, only while it still holds the other state.
func agentToggle(ctx context.Context, mon, act *pgx.Conn, r JobActionRequest) JobActionResult {
	on := r.Kind == JobEnable
	res := JobActionResult{Statement: JobStatement(r.Kind, "pgagent", r.JobID, 0)}
	refuse := func(format string, a ...any) JobActionResult {
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf(format, a...)
		return res
	}
	var monDB, actDB string
	if err := mon.QueryRow(ctx, `SELECT current_database()`).Scan(&monDB); err != nil {
		return refuse("the database check failed: %v", err)
	}
	if err := act.QueryRow(ctx, `SELECT current_database()`).Scan(&actDB); err != nil {
		res.Outcome, res.Detail = actions.Failed, fmt.Sprintf("the actions login's database check failed: %v", err)
		return res
	}
	if monDB != actDB {
		return refuse("actions_dsn connects to database %q, the instance's dsn to %q, where pgAgent's tables are: the change is written there, so actions_dsn must name %q", actDB, monDB, monDB)
	}
	// in this order (a CASE): the schema, its USAGE (naming a table without it is an error), the job's columns, then
	// for an enable the two tables the trigger reads
	var miss string
	if err := act.QueryRow(ctx, `
SELECT CASE WHEN NOT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'pgagent') THEN 'job'
            WHEN NOT has_schema_privilege('pgagent', 'USAGE') THEN 'job'
            WHEN to_regclass('pgagent.pga_job') IS NULL THEN 'job'
            WHEN NOT (has_column_privilege('pgagent.pga_job', 'jobenabled', 'UPDATE') AND has_column_privilege('pgagent.pga_job', 'jobenabled', 'SELECT')
                      AND has_column_privilege('pgagent.pga_job', 'jobid', 'SELECT')) THEN 'job'
            WHEN NOT $1::boolean THEN ''
            WHEN to_regclass('pgagent.pga_schedule') IS NULL OR to_regclass('pgagent.pga_exception') IS NULL THEN 'schedule'
            WHEN NOT (has_table_privilege('pgagent.pga_schedule', 'SELECT') AND has_table_privilege('pgagent.pga_exception', 'SELECT')) THEN 'schedule'
            WHEN EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
                          WHERE n.nspname = 'pgagent' AND p.proname IN ('pga_next_schedule', 'pga_is_leap_year')
                            AND NOT has_function_privilege(p.oid, 'EXECUTE')) THEN 'function'
            ELSE '' END`, on).Scan(&miss); err != nil {
		res.Outcome, res.Detail = actions.Failed, fmt.Sprintf("the actions login's grant check failed: %v", err)
		return res
	}
	switch miss {
	case "job":
		return refuse("the actions login may not change jobenabled (GRANT USAGE ON SCHEMA pgagent TO pgvigil_actions; GRANT SELECT (jobid, jobenabled), UPDATE (jobenabled) ON pgagent.pga_job TO pgvigil_actions)")
	case "schedule":
		return refuse("the actions login may not read the job's schedules, which an enable needs (pgAgent's trigger on pga_job computes the next run as the caller): GRANT SELECT ON pgagent.pga_schedule, pgagent.pga_exception TO pgvigil_actions")
	case "function":
		return refuse("the actions login may not call pgAgent's schedule functions, which an enable needs (the trigger calls them as the caller): GRANT EXECUTE ON FUNCTION pgagent.pga_next_schedule, pgagent.pga_is_leap_year TO pgvigil_actions (with their argument lists)")
	}
	var name *string
	var enabled bool
	err := mon.QueryRow(ctx, `SELECT j.jobname, j.jobenabled FROM pgagent.pga_job j WHERE j.jobid = $1`, r.JobID).Scan(&name, &enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return refuse("pgAgent job %d is not in pgagent.pga_job", r.JobID)
	}
	if err != nil {
		return refuse("the job check failed: %v", err)
	}
	switch {
	case deref(name) != r.JobName:
		return refuse("pgAgent job %d is now named %q, not %q as shown: nothing was sent", r.JobID, deref(name), r.JobName)
	case enabled == on && on:
		return refuse("the job is already enabled: nothing to do, nothing was sent")
	case enabled == on:
		return refuse("the job is already disabled: nothing to do, nothing was sent")
	}
	tag, err := act.Exec(ctx, `UPDATE pgagent.pga_job SET jobenabled = $2 WHERE jobid = $1 AND jobenabled <> $2`, r.JobID, on)
	if err != nil {
		res.Outcome, res.Detail = actions.Failed, fmt.Sprintf("the update failed: %v", err)
		return res
	}
	if tag.RowsAffected() != 1 {
		res.Outcome, res.Detail = actions.Failed, "the job changed between the check and the update (its state changed, or it was dropped): nothing was set"
		return res
	}
	res.Outcome = actions.Done
	if on {
		res.Detail = "jobenabled set to true"
		var next *time.Time
		if err := mon.QueryRow(ctx, `SELECT jobnextrun FROM pgagent.pga_job WHERE jobid = $1`, r.JobID).Scan(&next); err != nil {
			res.Detail += fmt.Sprintf("; its next run was not read back: %v", err)
		} else if next == nil {
			res.Detail += ": no enabled schedule gives it a next run, so pgAgent runs it only once a schedule is enabled"
		} else {
			res.Detail += ": pgAgent's next run of it is " + next.UTC().Format("2006-01-02 15:04 UTC")
		}
		res.Detail += "; the grid shows the change after the next jobs read"
	} else {
		res.Detail = "jobenabled set to false: pgAgent starts no new run of the job; a run going now goes on (Stop ends it); the grid shows the change after the next jobs read"
	}
	return res
}

// cronAlterJob is cron.alter_job's signature as pg_cron 1.4.0 created it (and revoked from public: 'admin should
// decide whether alter_job is safe by explicitly granting execute', pg_cron--1.3--1.4.sql).
const cronAlterJob = "cron.alter_job(bigint,text,text,text,text,boolean)"

// cronAtLeast says whether pg_cron's extversion ('1.6', '1.4-1') is at least major.minor.
func cronAtLeast(v string, major, minor int) bool {
	var a, b int
	if n, _ := fmt.Sscanf(v, "%d.%d", &a, &b); n < 2 {
		return false
	}
	return a > major || (a == major && b >= minor)
}

// cronToggle is a pg_cron job's Enable or Disable: pg_cron 1.4.0 or later (cron.alter_job), the actions login in
// pg_cron's database with USAGE on cron, EXECUTE on cron.alter_job and SELECT on cron.job, the job the actions login's
// OWN (pg_cron's AlterJob adds 'and username = <the caller>' for anyone but a superuser: 'Job N does not exist or you
// don't own it'), under the name shown and not in the state asked; then cron.alter_job(job_id, active) through the
// actions login, and its active read back.
func cronToggle(ctx context.Context, mon, act *pgx.Conn, r JobActionRequest) JobActionResult {
	on := r.Kind == JobEnable
	res := JobActionResult{Statement: JobStatement(r.Kind, "pg_cron", r.JobID, 0)}
	refuse := func(format string, a ...any) JobActionResult {
		res.Outcome, res.Detail = actions.Refused, fmt.Sprintf(format, a...)
		return res
	}
	var ver string
	err := mon.QueryRow(ctx, `SELECT extversion FROM pg_extension WHERE extname = 'pg_cron'`).Scan(&ver)
	if errors.Is(err, pgx.ErrNoRows) {
		return refuse("pg_cron is not installed in the database the instance's dsn connects to")
	}
	if err != nil {
		return refuse("the pg_cron version check failed: %v", err)
	}
	if !cronAtLeast(ver, 1, 4) {
		return refuse("pg_cron %s has no cron.alter_job (it came in pg_cron 1.4.0): the job is enabled or disabled by its owner by hand", ver)
	}
	var me, miss string
	if err := act.QueryRow(ctx, `
SELECT current_user::text,
       CASE WHEN to_regnamespace('cron') IS NULL THEN 'database'
            WHEN NOT has_schema_privilege('cron', 'USAGE') THEN 'grant'
            WHEN to_regprocedure('`+cronAlterJob+`') IS NULL OR to_regclass('cron.job') IS NULL THEN 'grant'
            WHEN NOT (has_function_privilege('`+cronAlterJob+`', 'EXECUTE') AND has_table_privilege('cron.job', 'SELECT')) THEN 'grant'
            ELSE '' END`).Scan(&me, &miss); err != nil {
		res.Outcome, res.Detail = actions.Failed, fmt.Sprintf("the actions login's grant check failed: %v", err)
		return res
	}
	switch miss {
	case "database":
		return refuse("actions_dsn connects to a database without pg_cron's schema: it must name pg_cron's database (cron.database_name), as the instance's dsn does")
	case "grant":
		return refuse("the actions login may not call cron.alter_job or read cron.job (GRANT USAGE ON SCHEMA cron TO pgvigil_actions; GRANT EXECUTE ON FUNCTION %s TO pgvigil_actions: pg_cron 1.4.0 revokes it from public; pg_cron's install grants SELECT ON cron.job to public: where that was revoked, GRANT SELECT ON cron.job TO pgvigil_actions)", cronAlterJob)
	}
	// through the actions login: pg_cron's row security shows a login its own jobs, which are the ones it may change
	var name, owner *string
	var active *bool
	err = act.QueryRow(ctx, `SELECT j.jobname::text, j.username::text, j.active FROM cron.job j WHERE j.jobid = $1`, r.JobID).Scan(&name, &owner, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return refuse("pg_cron job %d is not the actions login's (%s) own, or is gone: pg_cron lets only the job's owner or a superuser change a job", r.JobID, me)
	}
	if err != nil {
		return refuse("the job check failed: %v", err)
	}
	switch {
	case deref(owner) != me:
		return refuse("pg_cron job %d belongs to %s, not to the actions login %s: pg_cron lets only the job's owner or a superuser change a job", r.JobID, orDash(owner), me)
	case deref(name) != r.JobName && deref(name) != "":
		return refuse("pg_cron job %d is now named %q, not %q as shown: nothing was sent", r.JobID, deref(name), r.JobName)
	case active != nil && *active == on && on:
		return refuse("the job is already enabled: nothing to do, nothing was sent")
	case active != nil && *active == on:
		return refuse("the job is already disabled: nothing to do, nothing was sent")
	}
	if _, err := act.Exec(ctx, `SELECT cron.alter_job(job_id := $1, active := $2)`, r.JobID, on); err != nil {
		res.Outcome, res.Detail = actions.Failed, fmt.Sprintf("cron.alter_job failed: %v", err)
		return res
	}
	res.Outcome = actions.Done
	if on {
		res.Detail = "cron.alter_job set active = true: pg_cron runs the job again at its schedule"
	} else {
		res.Detail = "cron.alter_job set active = false: pg_cron starts no new run of the job; a run going now goes on (Stop ends it)"
	}
	var now *bool
	if err := act.QueryRow(ctx, `SELECT j.active FROM cron.job j WHERE j.jobid = $1`, r.JobID).Scan(&now); err != nil {
		res.Detail += fmt.Sprintf("; the read back failed: %v", err)
	} else if now == nil || *now != on {
		// cron.alter_job returns without an error and without a change in a few cases (a concurrent change among them)
		res.Outcome = actions.Failed
		res.Detail = fmt.Sprintf("cron.alter_job returned, but cron.job.active reads %s, not %t: the job was not changed as asked", map[bool]string{true: "true", false: "false"}[now != nil && *now], on)
		return res
	} else {
		res.Detail += fmt.Sprintf("; cron.job.active reads %t now", *now)
	}
	res.Detail += "; the grid shows the change after the next jobs read"
	return res
}

// actionsLogin connects the actions login and checks it: the same server as the monitoring login, no superuser, and
// for a stop pg_signal_backend. A non-nil result is the refusal or failure to return.
func actionsLogin(ctx context.Context, mon *pgx.Conn, d actions.Door, write bool) (*pgx.Conn, *JobActionResult) {
	act, err := jobConn(ctx, d.Actions, "the actions dsn", nil, "pgvigil-actions", !write)
	if err != nil {
		return nil, &JobActionResult{Outcome: actions.Failed, Detail: fmt.Sprintf("the actions login could not connect: %v", err)}
	}
	closeIt := func(res JobActionResult) (*pgx.Conn, *JobActionResult) {
		_ = act.Close(context.WithoutCancel(ctx))
		return nil, &res
	}
	var monStart, actStart time.Time
	if err := mon.QueryRow(ctx, `SELECT pg_postmaster_start_time()`).Scan(&monStart); err != nil {
		return closeIt(JobActionResult{Outcome: actions.Refused, Detail: fmt.Sprintf("the server check failed: %v", err)})
	}
	if err := act.QueryRow(ctx, `SELECT pg_postmaster_start_time()`).Scan(&actStart); err != nil {
		return closeIt(JobActionResult{Outcome: actions.Failed, Detail: fmt.Sprintf("the actions login's server check failed: %v", err)})
	}
	if !monStart.Equal(actStart) {
		return closeIt(JobActionResult{Outcome: actions.Refused, Detail: fmt.Sprintf("actions_dsn reaches another server than the instance's dsn (server started %s vs %s): nothing was sent",
			actStart.UTC().Format(time.RFC3339), monStart.UTC().Format(time.RFC3339))})
	}
	var super, signal bool
	if err := act.QueryRow(ctx, `SELECT r.rolsuper, pg_has_role(current_user, 'pg_signal_backend', 'USAGE') FROM pg_roles r WHERE r.rolname = current_user`).Scan(&super, &signal); err != nil {
		return closeIt(JobActionResult{Outcome: actions.Failed, Detail: fmt.Sprintf("the actions login's role check failed: %v", err)})
	}
	if super {
		return closeIt(JobActionResult{Outcome: actions.Refused, Detail: "the actions login is a superuser: pgvigil refuses it (create pgvigil_actions with pg_signal_backend only; pgvigil roles prints it)"})
	}
	if !write && !signal {
		return closeIt(JobActionResult{Outcome: actions.Refused, Detail: "the actions login does not hold pg_signal_backend (GRANT pg_signal_backend TO pgvigil_actions)"})
	}
	return act, nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func orDash(p *string) string {
	if p == nil || *p == "" {
		return "-"
	}
	return *p
}

func intOrNone(p *int) string {
	if p == nil {
		return "none"
	}
	return fmt.Sprint(*p)
}

func fmtTime(t *time.Time) string {
	if t == nil {
		return "unknown"
	}
	return t.UTC().Format(time.RFC3339Nano)
}
