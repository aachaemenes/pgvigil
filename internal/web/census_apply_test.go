package web

import (
	"fmt"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/collect"
)

// TestCensusAppliedToAToolsResult: a community tool's result by the instance's statement-text policy, through the
// census - under full every cell as read; under normalized a kept column stays, a statement is normalized, and a
// document, a column the census leaves full only (sp_BlitzWho's Cached_Parameter_Info, the plan's compiled values)
// and a column it does not name (a later version's) are emptied; under none the statement is emptied too.
func TestCensusAppliedToAToolsResult(t *testing.T) {
	const q = "SELECT * FROM dbo.cust WHERE email = 'ann.lee@example.com'"
	cols := []string{"session_id", "login_name", "query_text", "query_plan", "Cached_Parameter_Info", "a_later_column"}
	mk := func() []resultSet {
		return []resultSet{{Columns: append([]string(nil), cols...),
			Rows: [][]any{{int64(55), "app_login", q, "<ShowPlanXML/>", "@email = 'ann.lee@example.com'", "x"}}}}
	}
	want := map[string][]any{
		"full":       {int64(55), "app_login", q, "<ShowPlanXML/>", "@email = 'ann.lee@example.com'", "x"},
		"normalized": {int64(55), "app_login", collect.NormalizeSQL("sqlserver", q), nil, nil, nil},
		"none":       {int64(55), "app_login", nil, nil, nil, nil},
	}
	for _, policy := range []string{"full", "normalized", "none"} {
		sets := mk()
		censusSets("sp_BlitzWho", "sqlserver", policy, sets)
		for j, c := range cols {
			if got := sets[0].Rows[0][j]; fmt.Sprint(got) != fmt.Sprint(want[policy][j]) {
				t.Errorf("CENSUSAPPLY %s %s: red - the cell reads %v, want %v", policy, c, got, want[policy][j])
			}
		}
	}
}
