package dbadash

import (
	"strings"
	"testing"
)

// TestMaskBatchBySQLServerRules (F1 of the personal data mask: the DBA Dash import, import.go's maskBatch): a statement
// DBA Dash collected is SQL Server's, normalized by T-SQL's rules under normalized - a bracketed name kept whole, its
// values cut.
func TestMaskBatchBySQLServerRules(t *testing.T) {
	batch := []map[string]any{{"statement": "SELECT [Customer's Email] FROM dbo.t WHERE x = 'ann.lee@example.com'"}}
	maskBatch(batch, "normalized")
	got, _ := batch[0]["statement"].(string)
	if !strings.Contains(got, "[Customer's Email]") || strings.Contains(got, "ann.lee@example.com") {
		t.Errorf("F1DBADASH: red - DBA Dash's statement under normalized: %q (want the bracketed name kept, the value cut)", got)
	}
}
