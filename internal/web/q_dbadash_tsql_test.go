package web

import (
	"strings"
	"testing"
)

// TestDBADashStatementBySQLServerRules (F1 of the personal data mask: q_dbadash.go's dbadashStatement, shown and never
// stored): DBA Dash's statement shown under normalized is normalized by T-SQL's rules - a bracketed name kept whole,
// its values cut.
func TestDBADashStatementBySQLServerRules(t *testing.T) {
	got, _ := dbadashStatement("normalized", "SELECT [Customer's Email] FROM dbo.t WHERE x = 'ann.lee@example.com'").(string)
	if !strings.Contains(got, "[Customer's Email]") || strings.Contains(got, "ann.lee@example.com") {
		t.Errorf("F1WEB: red - DBA Dash's statement shown under normalized: %q (want the bracketed name kept, the value cut)", got)
	}
}
