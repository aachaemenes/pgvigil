package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The job report's API (task 38; DBADash's Jobs tab): GET /api/jobsreport?instance=<id>&from=&to= is one
// instance's report (every job with its last run, the 7- and 30-day runs, failures and durations, the
// failures in a row, the next run, and a duration trend over the window); without instance it is the fleet
// root (every failing, missed or over-average job). The existing jobs handler (/api/jobs: the job list and the
// window's runs) stays as it is. The overview check below feeds the Summary column Jobs beside the "jobs"
// check (check_group 'jobs report': the Jobs group takes both).

func init() {
	overviewChecks = append(overviewChecks, struct{ name, sql string }{"jobs report", `
SELECT c.instance_id, c.severity, c.check_name, c.object, c.at, c.detail
  FROM pgvigil.job_report_checks c JOIN pgvigil.instances i USING (instance_id)
 WHERE i.is_active`})
}

// jobReportCols are the job report's columns, shared by the instance and the fleet grids.
const jobReportCols = `
       r.scheduler, r.job_id, r.job_name, r.schedule, r.active, r.is_present, r.datname, r.run_as,
       r.last_status, r.last_start, r.last_end, r.last_duration_secs, r.last_running, r.last_message AS "last_message@jobmsg",
       r.runs_7d, r.failures_7d, r.avg_7d_secs, r.max_7d_secs, r.runs_30d, r.failures_30d, r.avg_30d_secs, r.max_30d_secs,
       r.last_ok, r.fail_streak, r.base_avg_secs, r.over_average, r.missed, r.next_run, r.prior_due, r.schedule_note,
       left(r.command, 1000) AS "command@stmt", r.snapshot_at`

// sqlJobReport is one instance's jobs, the ones with a problem first.
const sqlJobReport = `
SELECT` + jobReportCols + `
  FROM pgvigil.job_report r
 WHERE r.instance_id = $1
 ORDER BY r.is_present DESC, (coalesce(r.active, true) AND (r.fail_streak >= 3 OR r.missed OR r.over_average)) DESC,
          r.scheduler, r.job_name NULLS LAST, r.job_id`

// sqlJobTrend is each job's runs per $4-second bucket of the window: the count, failures, average and maximum.
const sqlJobTrend = `
SELECT to_timestamp(floor(extract(epoch FROM r.start_time) / $4) * $4) AS snapshot_at, r.scheduler, r.job_id,
       coalesce(j.job_name, r.job_id::text) AS job_name, count(*) AS runs,
       count(*) FILTER (WHERE r.status IN ('failed', 'internal error', 'aborted')) AS failures,
       round(avg(r.duration_secs)::numeric, 1) AS avg_secs, round(max(r.duration_secs)::numeric, 1) AS max_secs
  FROM pgvigil.job_runs r
  LEFT JOIN pgvigil.jobs j ON j.instance_id = r.instance_id AND j.scheduler = r.scheduler AND j.job_id = r.job_id
 WHERE r.instance_id = $1 AND r.start_time > $2 AND r.start_time <= $3
 GROUP BY 1, 2, 3, 4
 ORDER BY 1, 2, 3`

// sqlJobReportChecks are the instance's job report checks now.
const sqlJobReportChecks = `
SELECT severity, check_name AS "check_name@fcheck", object, at, detail AS "detail@fdetail" FROM pgvigil.job_report_checks WHERE instance_id = $1
 ORDER BY CASE severity WHEN 'critical' THEN 0 ELSE 1 END, check_name, object`

// sqlJobFleet is every active instance's job with a problem: failing now (the last finished run failed),
// missed or over its average; the worst first.
const sqlJobFleet = `
SELECT r.instance_id AS "instance_id@inst", r.instance, r.platform,` + jobReportCols + `
  FROM pgvigil.job_report r JOIN pgvigil.instances i USING (instance_id)
 WHERE i.is_active AND r.is_present AND coalesce(r.active, true) AND (r.fail_streak > 0 OR r.missed OR r.over_average)
 ORDER BY (r.fail_streak >= 3 OR r.missed) DESC, r.fail_streak DESC, r.instance, r.scheduler, r.job_name NULLS LAST`

// sqlJobFleetCounts is the fleet's jobs in four numbers.
const sqlJobFleetCounts = `
SELECT count(*) AS jobs, count(*) FILTER (WHERE r.fail_streak > 0) AS failing,
       count(*) FILTER (WHERE r.missed) AS missed, count(*) FILTER (WHERE r.over_average) AS over_average,
       count(DISTINCT r.instance_id) AS instances
  FROM pgvigil.job_report r JOIN pgvigil.instances i USING (instance_id)
 WHERE i.is_active AND r.is_present AND coalesce(r.active, true)`

// sqlJobStatusFleet is the fleet Jobs page's 'Job status' grid (DBA Dash's root Jobs, AgentJobsReport_Get): every job
// of the instances $1 (NULL = every active instance) judged by job_status_view (0137: DBA Dash's default rule with no
// threshold row), with the job's own columns (enabled, category, description) and, for a SQL Agent job, the step of its
// newest failed step inside the horizon (a step that failed: run_status 0; the failed rows' index), for a pgAgent job
// its newest failed step in the step log. 'last run failed'
// is DBA Dash's IsLastFail: a last run that failed or was cancelled (a cancelled run is a failure there, 0137). Ordered
// as DBA Dash orders it: the last run failed first, then the newest failure, then critical, warning.
// B9-10: running_since - the job runs now since then (SQL Agent: mssql_jobs.running_since from the newest read;
// pg_cron / pgAgent: the job's NEWEST run when it has no end and the newest read of its job still saw it - pg_jobs_running's
// rule (0102) on one backward probe of job_runs_job_start_idx: pg_cron and pgAgent never run a job beside itself);
// last_secs - the last finished run's seconds (SQL Agent: its newest step-0 row; PostgreSQL: its newest run with an end).
const sqlJobStatusFleet = `
SELECT v.instance_id, i.name AS instance, i.engine, i.platform, v.scheduler, v.job_id, v.job_name,
       coalesce(m.enabled, g.active) AS enabled, m.category, m.description,
       v.status, v.reason, v.level, v.threshold_id, v.last_outcome, coalesce(v.last_outcome IN ('failed', 'cancelled'), false) AS last_run_failed,
       v.last_failed_at, v.last_succeeded_at, v.fail_24h, v.fail_7d, v.step_fail_24h, v.step_fail_7d, fs.step_id AS failed_step_id,
       fs.step_name AS failed_step, v.horizon_min, lr.running_since, lr.last_secs
  FROM pgvigil.job_status_view(coalesce($1::int[], ARRAY(SELECT x.instance_id FROM pgvigil.instances x WHERE x.is_active))) v
  JOIN pgvigil.instances i ON i.instance_id = v.instance_id AND i.is_active
  LEFT JOIN pgvigil.mssql_jobs m ON v.scheduler = 'sqlagent' AND m.instance_id = v.instance_id AND m.job_id = v.job_id
  LEFT JOIN pgvigil.jobs g ON v.scheduler <> 'sqlagent' AND g.instance_id = v.instance_id AND g.scheduler = v.scheduler AND g.job_id::text = v.job_id
  LEFT JOIN LATERAL ((SELECT r.step_id::bigint AS step_id, r.step_name FROM pgvigil.mssql_job_runs r
                       WHERE v.scheduler = 'sqlagent' AND v.last_failed_at IS NOT NULL AND r.instance_id = v.instance_id AND r.job_id = v.job_id
                         AND r.run_status = 0 AND r.step_id > 0 AND r.snapshot_at > now() - make_interval(mins => v.horizon_min)
                       ORDER BY r.snapshot_at DESC LIMIT 1)
                     UNION ALL
                     -- pgAgent's newest failed step (0102's step log); the CASE keeps a SQL Agent job's text id from the cast
                     (SELECT s.step_id, s.step_name FROM pgvigil.job_step_runs s
                       WHERE v.scheduler = 'pgagent' AND v.last_failed_at IS NOT NULL AND s.instance_id = v.instance_id
                         AND s.job_id = CASE WHEN v.scheduler = 'pgagent' THEN v.job_id::bigint END
                         AND s.status = 'failed' AND s.start_time > now() - make_interval(mins => v.horizon_min)
                       ORDER BY s.start_time DESC LIMIT 1)) fs ON true
  LEFT JOIN LATERAL (SELECT CASE WHEN v.scheduler = 'sqlagent' THEN m.running_since
                                 ELSE (SELECT CASE WHEN x.end_time IS NULL AND x.status NOT IN ('succeeded', 'failed', 'internal error', 'aborted')
                                                        AND g.is_present AND x.snapshot_at >= g.snapshot_at - interval '1 second' THEN x.start_time END
                                         FROM pgvigil.job_runs x
                                        WHERE x.instance_id = v.instance_id AND x.scheduler = v.scheduler
                                          AND x.job_id = CASE WHEN v.scheduler <> 'sqlagent' THEN v.job_id::bigint END
                                        ORDER BY x.start_time DESC LIMIT 1) END AS running_since,
                            CASE WHEN v.scheduler = 'sqlagent'
                                 THEN (SELECT r.duration_s::float8 FROM pgvigil.mssql_job_runs r
                                        WHERE r.instance_id = v.instance_id AND r.job_id = v.job_id AND r.step_id = 0
                                        ORDER BY r.snapshot_at DESC LIMIT 1)
                                 ELSE (SELECT x.duration_secs FROM pgvigil.job_runs x
                                        WHERE x.instance_id = v.instance_id AND x.scheduler = v.scheduler
                                          AND x.job_id = CASE WHEN v.scheduler <> 'sqlagent' THEN v.job_id::bigint END
                                          AND x.end_time IS NOT NULL
                                        ORDER BY x.start_time DESC LIMIT 1) END AS last_secs) lr ON true
 ORDER BY coalesce(v.last_outcome IN ('failed', 'cancelled'), false) DESC, v.last_failed_at DESC NULLS LAST,
          CASE v.status WHEN 'crit' THEN 0 WHEN 'warn' THEN 1 ELSE 2 END, i.name, v.scheduler, v.job_name`

// sqlJobStatsFleet is the four columns of DBA Dash's root Jobs that need 7 days of runs (Succeed Count 24 h and 7
// days, Max and Avg Duration), per job of the instances $1 (NULL = every active instance): its own part, read after the
// status grid is drawn. Read from 0139's hourly table through job_stats_7day, with DBA Dash
// 4.24.1's arithmetic (AgentJob7Day.sql: step 0, the hours that started within 1 / 7 days, the average of each hour's
// total / (failed + succeeded), whole seconds), not from every run; 'building' when the instance's hours of the 7 days
// are not built yet (its four values are then NULL; the page says 'being built'). B9-10: failed_7d, the step-0
// failures of the same hours (0139's failed holds the cancels and aborts, 0149's rule), so the page's 'failure rate 7
// days' is failed / (failed + succeeded) over one window; NULL while building.
const sqlJobStatsFleet = `WITH f AS (
  SELECT h.instance_id, h.scheduler, h.job_id, sum(h.failed) AS failed FROM pgvigil.job_stats_hourly h
   WHERE h.instance_id = ANY (coalesce($1::int[], ARRAY(SELECT x.instance_id FROM pgvigil.instances x WHERE x.is_active)))
     AND h.step_id = 0 AND h.snapshot_at >= now() - interval '168 hours'
   GROUP BY h.instance_id, h.scheduler, h.job_id)
SELECT s.instance_id, s.scheduler, s.job_id, s.ok_24h, s.ok_7d, s.max_secs_7d, s.avg_secs_7d, s.building,
       CASE WHEN NOT s.building THEN coalesce(f.failed, 0) END AS failed_7d
  FROM pgvigil.job_stats_7day($1::int[]) s
  LEFT JOIN f ON f.instance_id = s.instance_id AND f.scheduler = s.scheduler AND f.job_id = s.job_id`

// idsParam reads ?ids=1,2,3 (the instances of the page's view): nil when absent, an error on anything but positive ids.
func idsParam(r *http.Request) ([]int32, error) {
	v := r.URL.Query().Get("ids")
	if v == "" {
		return nil, nil
	}
	parts := strings.Split(v, ",")
	if len(parts) > 10000 {
		return nil, errors.New("ids: at most 10000 instances")
	}
	ids := make([]int32, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 32)
		if err != nil || n < 0 {
			return nil, errors.New("ids must be instance ids separated by commas (0 = no instance: a view with none)")
		}
		ids = append(ids, int32(n))
	}
	return ids, nil
}

// JobsReport is one instance's job report (?instance=) or, without it, the fleet's problem jobs.
func (s *Server) JobsReport(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("instance") == "" {
		ids, err := idsParam(r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		var idsArg any // a nil []int32 is sent as an empty array, not NULL
		if ids != nil {
			idsArg = ids
		}
		// 'status' (job_status_view, both engines) and 'stats' are read only by name (?part=status, ?part=stats), each
		// alone: a slow one never takes PostgreSQL's schedule checks down with it, nor they it; a reply with no part
		// name is today's two parts
		parts := []part{
			{"counts", sqlJobFleetCounts, nil},
			{"jobs", sqlJobFleet, nil},
			{"status", sqlJobStatusFleet, []any{idsArg}},
			{"stats", sqlJobStatsFleet, []any{idsArg}},
		}
		if r.URL.Query().Get("part") == "" {
			parts = parts[:2]
		}
		s.multiPart(w, r, parts)
		return
	}
	id, from, to, err := params(r, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// an hourly trend up to three days, daily beyond
	bucket := 3600
	if to.Sub(from) > 72*time.Hour {
		bucket = 86400
	}
	s.multi(w, r, []part{
		{"jobs", sqlJobReport, []any{id}},
		{"trend", sqlJobTrend, []any{id, from, to, bucket}},
		{"checks", sqlJobReportChecks, []any{id}},
		s.policyPart(id),
	})
}
