package collect

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestExclusionsReadRow: a jobs read whose command exclusions were read sends, beside its rows, the ids it matched
// against ('exclusions_read', for pgvigil.job_exclusions_read: the design's M6 applied state) - an empty list when none
// was live, never null - and RunOnce adds it only where the match ran, after it.
func TestExclusionsReadRow(t *testing.T) {
	r := exclusionsRead([]repo.JobExclusion{{ID: 7, Pattern: "*a*"}, {ID: 9, Pattern: "*b*"}})
	if r["kind"] != "exclusions_read" || !reflect.DeepEqual(r["seen"], []int64{7, 9}) {
		t.Errorf("JOBAPPLIED: red - the read's row is %v, want kind exclusions_read and seen [7 9]", r)
	}
	if s, ok := exclusionsRead(nil)["seen"].([]int64); !ok || s == nil || len(s) != 0 {
		t.Errorf("JOBAPPLIED: red - a read with no live exclusion sends seen %v, want an empty list", exclusionsRead(nil)["seen"])
	}
	b, err := os.ReadFile("collect.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	match, row := strings.Index(src, "matchJobCommands(rows, ex)"), strings.Index(src, "rows = append(rows, exclusionsRead(ex))")
	if match < 0 || row < match || strings.Contains(src[match:max(row, match)], "}") {
		t.Errorf("JOBAPPLIED: red - RunOnce adds the read's row at %d, the match at %d: want it right after the match, in its branch", row, match)
	}
}
