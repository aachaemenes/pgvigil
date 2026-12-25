package export

import (
	"slices"
	"testing"
)

// TestExportDropsJobMessages: the export is one of the roads a job's message leaves by: job_runs' return_message, mssql_job_runs' message and failed_message, and mssql_jobs' last_message are text
// columns, dropped unless the export is asked to carry text - a copy of the store an admin asks for, never a read
// under a mode. A GUARD: green when written.
func TestExportDropsJobMessages(t *testing.T) {
	want := map[string][]string{
		"job_runs":       {"return_message"},
		"mssql_job_runs": {"message", "failed_message"},
		"mssql_jobs":     {"last_message"},
	}
	seen := map[string]bool{}
	for _, tb := range Catalog() {
		cols, ok := want[tb.Name]
		if !ok {
			continue
		}
		seen[tb.Name] = true
		for _, c := range cols {
			if !slices.Contains(tb.Text, c) {
				t.Errorf("EXPORTJOBMSG: red - %s's %s is not a text column: it would leave in every export", tb.Name, c)
			}
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("EXPORTJOBMSG: red - the export's catalog holds no %s", name)
		}
	}
}
