package web

import (
	"strings"
	"testing"
)

// TestJobQueriesTagTheirMessages: every job page's query that sends a job's message tags it jobmsg (the read rule of
// TestJobMessageByPolicyNow), a SQL Server history message with its road 'history', and a fleet query places each
// row by its instance (inst): the timeline, the jobs page's grids and runs on both engines, the job report and its
// fleet, the SQL Server jobs page and its failed runs, and a PostgreSQL job's drill page.
func TestJobQueriesTagTheirMessages(t *testing.T) {
	road := `'history'::text AS "@jobroad"`
	for _, c := range []struct {
		name, sql string
		want      []string
	}{
		{"sqlTimelineList", sqlTimelineList, []string{`AS "message@jobmsg"`, `AS "@jobroad"`, `AS "instance_id@inst"`}},
		{"sqlJobsGridPG", sqlJobsGridPG, []string{`AS "last_failure@jobmsg"`}},
		{"sqlJobsGridMS", sqlJobsGridMS, []string{`AS "last_failure@jobmsg"`, road}},
		{"sqlJobRunsPG", sqlJobRunsPG, []string{`AS "message@jobmsg"`}},
		{"sqlJobRunsMS", sqlJobRunsMS, []string{`AS "message@jobmsg"`, road}},
		{"sqlJobReport", sqlJobReport, []string{`AS "last_message@jobmsg"`}},
		{"sqlJobFleet", sqlJobFleet, []string{`AS "last_message@jobmsg"`, `AS "instance_id@inst"`}},
		{"sqlMSSQLJobs", sqlMSSQLJobs, []string{`AS "last_message@jobmsg"`}},
		{"sqlMSSQLJobsFailed", sqlMSSQLJobsFailed, []string{`AS "message@jobmsg"`, `AS "outcome_message@jobmsg"`, road}},
		// the roads a grep of the message columns found besides: a job's steps on the timeline, the PostgreSQL jobs
		// page's runs, and the jobs report's checks, whose 'job failing repeatedly' detail quotes the last message (0102 L244)
		{"sqlTimelineSteps", sqlTimelineSteps, []string{`AS "message@jobmsg"`}},
		{"sqlJobRuns", sqlJobRuns, []string{`AS "return_message@jobmsg"`}},
		{"sqlJobReportChecks", sqlJobReportChecks, []string{`AS "check_name@fcheck"`, `AS "detail@fdetail"`}},
		// the job's drill page: its report row's last message and its runs' messages (placed by the request's instance)
		{"sqlDrillJob", sqlDrillJob, []string{`AS "last_message@jobmsg"`}},
		{"sqlDrillJobRuns", sqlDrillJobRuns, []string{`AS "return_message@jobmsg"`}},
	} {
		for _, w := range c.want {
			if !strings.Contains(c.sql, w) {
				t.Errorf("JOBMSGTAG: red - %s carries no %s", c.name, w)
			}
		}
	}
	// the daily checks' reply (the Summary's Jobs column among them): each row placed by its instance and a finding's
	// detail by its check, so 'job failing repeatedly' and 'a job failed' follow the policy there too
	cols := strings.Join(overviewColumns, ",")
	for _, w := range []string{"instance_id@inst", "check_name@fcheck", "detail@fdetail"} {
		if !strings.Contains(cols, w) {
			t.Errorf("JOBMSGTAG: red - the daily checks' columns %v carry no %s", overviewColumns, w)
		}
	}
}
