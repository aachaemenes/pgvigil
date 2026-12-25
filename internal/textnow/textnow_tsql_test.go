package textnow

import (
	"strings"
	"testing"
)

// TestFindingByItsEngine (F1 of the personal data mask: cutStmt, the findings and the alert sends): a finding's quoted
// statement is normalized by its instance's own engine - a SQL Server lead blocker's [..] name kept whole and its value
// cut; the SQL Server Summary's line the same; a PostgreSQL finding keeps its double-quoted names.
func TestFindingByItsEngine(t *testing.T) {
	stmt := "SELECT [Customer's Email] FROM dbo.t WHERE x = 'ann.lee@example.com'"
	_, d := Finding("a lead blocker", "", "x. The statement: "+stmt, "normalized", "sqlserver")
	if !strings.Contains(d, "[Customer's Email]") || strings.Contains(d, "ann.lee@example.com") {
		t.Errorf("F1TEXTNOW: red - a SQL Server finding's statement normalized: %q (want the bracketed name kept, the value cut)", d)
	}
	line := SummaryLine("a lead blocker"+": x. The statement: "+stmt, "normalized")
	if !strings.Contains(line, "[Customer's Email]") || strings.Contains(line, "ann.lee@example.com") {
		t.Errorf("F1TEXTNOW: red - the SQL Server Summary's line normalized: %q", line)
	}
	_, p := Finding("temp-file spills", "", `did not fit work_mem. SELECT "Customer Email" FROM t WHERE x = 'ann.lee@example.com'`, "normalized", "postgres")
	if !strings.Contains(p, `"Customer Email"`) || strings.Contains(p, "ann.lee@example.com") {
		t.Errorf("F1TEXTNOW: red - a PostgreSQL finding's statement normalized: %q (want the quoted name kept, the value cut)", p)
	}
}
