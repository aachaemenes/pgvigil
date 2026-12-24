package collect

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestMatchJobCommands: F8's road in the collector - each job's and each run's command as read, before the text
// policy cuts it, is matched against the instance's live command exclusions (JobCommandMatch), and the ids that took
// it ride the row as command_exclusions for import_jobs to store (0741). The design's M6 reads three states, and the
// row carries each apart: a list ('{}' when the match read the command and no exclusion took it, also with no live
// exclusion: 'matched none'); null ('not matched': a NULL command, pgAgent's, or a command the match does not read
// whole, over JobCommandMax - the store's callers fall back to the stored command); and no key at all, which only a
// read whose exclusions read failed sends (RunOnce does not call the match), so the store keeps the last result. A
// row of another kind is not touched.
func TestMatchJobCommands(t *testing.T) {
	carried := func(r Row) string {
		v, ok := r["command_exclusions"]
		if !ok {
			return "<absent>"
		}
		if v == nil {
			return "null"
		}
		return fmt.Sprint(v)
	}
	rows := []Row{
		{"kind": "job", "command": "VACUUM ANALYZE public.orders"},
		{"kind": "run", "command": "pg_dump -Fc sales"},
		{"kind": "job", "command": nil},
		{"kind": "job", "command": "SELECT 1"},
		{"kind": "step", "command": "VACUUM"},
		{"kind": "job", "command": "REINDEX TABLE public.orders"},
		{"kind": "run", "command": "CHECKPOINT"},
	}
	ex := []repo.JobExclusion{{ID: 1, Pattern: "*vacuum*"}, {ID: 2, Pattern: "pg_dump*"}, {ID: 3, Pattern: "select ?"}}
	matchJobCommands(rows, ex)
	want := []string{"[1]", "[2]", "null", "[3]", "<absent>", "[]", "[]"}
	for i, r := range rows {
		if got := carried(r); got != want[i] {
			t.Errorf("JOBROWMATCH: red - row %d (%v %v) carries command_exclusions %s, want %s", i, r["kind"], r["command"], got, want[i])
		}
	}
	// a read that found no live command exclusion: each command it read is 'matched none'
	none := []Row{{"kind": "job", "command": "VACUUM"}, {"kind": "run", "command": "VACUUM"}, {"kind": "job", "command": nil}}
	matchJobCommands(none, []repo.JobExclusion{})
	for i, w := range []string{"[]", "[]", "null"} {
		if got := carried(none[i]); got != w {
			t.Errorf("JOBROWMATCH: red - with no live exclusion, row %d (%v %v) carries command_exclusions %s, want %s", i, none[i]["kind"], none[i]["command"], got, w)
		}
	}
	// a command the match does not read whole (over JobCommandMax: JobCommandMatch says 'not matched') is not
	// 'matched none': it carries null, so the store's callers fall back to the stored command for it
	long := []Row{{"kind": "job", "command": "VACUUM " + strings.Repeat("x", JobCommandMax)}}
	matchJobCommands(long, ex)
	if got := carried(long[0]); got != "null" {
		t.Errorf("JOBROWMATCH: red - a command over %d characters carries command_exclusions %s, want null ('not matched')", JobCommandMax, got)
	}
}
