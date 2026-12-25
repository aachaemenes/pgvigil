package mssql

import (
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
)

// TestWaitingTaskStatementBySQLServerRules (F1 of the personal data mask: the roads design 2's B1 table left out are
// covered by the default once the engine is wired; this reads one of them): a waiting task's statement, the row
// waitingTaskRow builds, through the policy RunOnce applies to every SQL Server collection's rows - under normalized a
// bracketed name kept whole, its value cut, a double-quoted run cut.
func TestWaitingTaskStatementBySQLServerRules(t *testing.T) {
	row := waitingTaskRow(collect.Row{"session_id": 55, "wait_type": "LCK_M_U",
		"statement": `UPDATE [Customer's Email] SET v = 'ann.lee@example.com' WHERE n = "Bob Smith"`})
	rows := []collect.Row{row}
	collect.ApplyTextPolicy(rows, "normalized", config.EngineSQLServer)
	got, _ := rows[0]["statement"].(string)
	if !strings.Contains(got, "[Customer's Email]") || strings.Contains(got, "ann.lee@example.com") || strings.Contains(got, "Bob Smith") {
		t.Errorf("F1DARLING: red - a waiting task's statement under normalized: %q (want the bracketed name kept, the values cut)", got)
	}
}
