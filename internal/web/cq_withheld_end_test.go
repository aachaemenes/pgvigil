package web

import "testing"

// TestQueuedWithheldRunEnd: a queued community run whose result the census withholds (a tool it does not class, under
// normalized and none) ends with no count - cq.End.Withheld, so its "rows" is null and 0200 stores NULL - while the
// run's audit row, made before the census, keeps the real count; under full the end carries the count.
func TestQueuedWithheldRunEnd(t *testing.T) {
	glenn := &communityTool{ID: "glenn_berry", Name: "SQL Server Diagnostic Queries", Group: "Glenn Berry", Engine: "sqlserver"}
	for _, c := range []struct {
		policy   string
		withheld bool
		rows     int
	}{{"normalized", true, 0}, {"none", true, 0}, {"full", false, 37}} {
		run := instanceRun{Instance: "pgv-t-ms", Engine: "sqlserver", Outcome: "done", DurationMS: 12, Rows: 37,
			Sets: []resultSet{{Columns: []string{"a"}, Types: []string{"text"}, Rows: [][]any{{"x"}}}}}
		row := map[string]any{"op": "community_run", "tool": glenn.ID, "instance": "pgv-t-ms", "outcome": "done", "rows": run.Rows}
		end := cqRunEnd(glenn, c.policy, "pgv-t-ms", run, row)
		if end.Withheld != c.withheld || end.Rows != c.rows {
			t.Errorf("ENDROWS: red - under %s the end is withheld %v with rows %d, want withheld %v with rows %d", c.policy, end.Withheld, end.Rows, c.withheld, c.rows)
		}
		if row["rows"] != 37 || end.Audit == nil {
			t.Errorf("ENDROWS: red - under %s the audit row reads rows %v (audit set: %v), want the real count 37", c.policy, row["rows"], end.Audit != nil)
		}
	}
}
