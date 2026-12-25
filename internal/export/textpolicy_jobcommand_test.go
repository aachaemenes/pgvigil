package export

import "testing"

// TestExportJobCommandIsAStatement: a job's and a run's command leave the export as its pages read them (the '@stmt'
// read role of the Jobs pages): a statement - normalized by its instance's engine under normalized, withheld under
// none - never withheld whole as other text; a run's message stays other text.
func TestExportJobCommandIsAStatement(t *testing.T) {
	for _, c := range []struct {
		table string
		cols  []string
	}{{"jobs", []string{"command"}}, {"job_runs", []string{"command", "return_message"}}} {
		if got := textRole(c.table, "command", c.cols); got != roleStmt {
			t.Errorf("EXPORTTEXT: red - %s.command's role is %q, want %q as its pages read it", c.table, got, roleStmt)
		}
	}
	if got := textRole("job_runs", "return_message", []string{"command", "return_message"}); got != roleText {
		t.Errorf("EXPORTTEXT: guard - job_runs.return_message's role is %q, want %q", got, roleText)
	}
}
