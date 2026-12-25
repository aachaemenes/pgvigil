package textnow

import "testing"

// TestFindingJobMessages: two findings put a job's message into their detail - 'job failing repeatedly' (a PostgreSQL
// job's last message, 0102's job_report_checks) and 'a job failed' (a SQL Server step's message, 0149). Under
// normalized and none the message is not shown and the words say so (a message captured while the instance stood
// under full holds the filled text, and normalized never shows a filled text); the finding's own words before it and
// the sentences after it in 'a job failed' stay; a detail that carries no message stays whole; under full all stays. The
// SQL Server Summary's line ('<check>: <value> - <detail>') is cut the same way.
func TestFindingJobMessages(t *testing.T) {
	w := func(p string) string { return "(not shown: this instance's query_text policy is " + p + ")" }
	cases := []struct{ check, detail, normalized, none string }{
		{"job failing repeatedly",
			"failed 3 times in a row; last success 2026-12-01 10:00 UTC: The job failed for ann.lee@example.com",
			"failed 3 times in a row; last success 2026-12-01 10:00 UTC: " + w("normalized"),
			"failed 3 times in a row; last success 2026-12-01 10:00 UTC: " + w("none")},
		{"job failing repeatedly",
			"failed 4 times in a row; no success in 30 days: ERROR: duplicate key (email)=(ann.lee@example.com)",
			"failed 4 times in a row; no success in 30 days: " + w("normalized"),
			"failed 4 times in a row; no success in 30 days: " + w("none")},
		{"job failing repeatedly",
			"failed 3 times in a row; no success in 30 days",
			"failed 3 times in a row; no success in 30 days",
			"failed 3 times in a row; no success in 30 days"},
		{"a job failed",
			"job nightly failed at 2026-12-01 10:00 UTC at step 2 (load): Violation of PRIMARY KEY constraint 'PK_c'. The duplicate key value is (ann.lee@example.com). It has succeeded since. Next run 2026-12-02 10:00 UTC.",
			"job nightly failed at 2026-12-01 10:00 UTC at step 2 (load): " + w("normalized") + " It has succeeded since. Next run 2026-12-02 10:00 UTC.",
			"job nightly failed at 2026-12-01 10:00 UTC at step 2 (load): " + w("none") + " It has succeeded since. Next run 2026-12-02 10:00 UTC."},
		{"a job failed",
			"job nightly was cancelled at 2026-12-01 10:00 UTC: The job was stopped by ann.lee@example.com",
			"job nightly was cancelled at 2026-12-01 10:00 UTC: " + w("normalized"),
			"job nightly was cancelled at 2026-12-01 10:00 UTC: " + w("none")},
		{"a job failed",
			"job nightly failed at 2026-12-01 10:00 UTC Next run 2026-12-02 10:00 UTC.",
			"job nightly failed at 2026-12-01 10:00 UTC Next run 2026-12-02 10:00 UTC.",
			"job nightly failed at 2026-12-01 10:00 UTC Next run 2026-12-02 10:00 UTC."},
	}
	for i, c := range cases {
		if !Listed(c.check) {
			t.Errorf("JOBFINDING: red - %q is not listed as a check whose detail carries a job's message", c.check)
		}
		for _, m := range []struct{ mode, want string }{{"normalized", c.normalized}, {"none", c.none}, {"full", c.detail}} {
			if _, got := Finding(c.check, "", c.detail, m.mode, "sqlserver"); got != m.want {
				t.Errorf("JOBFINDING %d %s %s: red - the detail reads %q, want %q", i+1, c.check, m.mode, got, m.want)
			}
		}
	}
	line := "a job failed: nightly - job nightly failed at 2026-12-01 10:00 UTC: The job failed for ann.lee@example.com"
	if got, want := SummaryLine(line, "normalized"), "a job failed: nightly - job nightly failed at 2026-12-01 10:00 UTC: "+w("normalized"); got != want {
		t.Errorf("JOBFINDING summary: red - the line reads %q, want %q", got, want)
	}
}
