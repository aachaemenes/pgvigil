package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestCensusWithholdsAToolItDoesNotName: a tool the census names nothing of (Glenn Berry's diagnostic script: full
// only, named so in the docs) is withheld whole under normalized and none - its run says so in a sentence naming the
// tool and the mode, never an empty grid - and shows as read under full; a tool the census names is never withheld.
func TestCensusWithholdsAToolItDoesNotName(t *testing.T) {
	glenn := &communityTool{ID: "glenn_berry", Name: "SQL Server Diagnostic Queries", Group: "Glenn Berry"}
	for _, policy := range []string{"normalized", "none"} {
		w := censusWithheld(glenn, policy)
		if !strings.Contains(w, "SQL Server Diagnostic Queries") || !strings.Contains(w, "Glenn Berry") || !strings.Contains(w, `"`+policy+`"`) {
			t.Errorf("WITHHELD: red - under %s the run reads %q, want a sentence naming the script, its author and the mode", policy, w)
		}
	}
	for _, policy := range []string{"full", ""} {
		if w := censusWithheld(glenn, policy); w != "" {
			t.Errorf("WITHHELD: red - under %q the script is withheld: %q", policy, w)
		}
	}
	if w := censusWithheld(&communityTool{ID: "sp_Blitz", Name: "sp_Blitz"}, "normalized"); w != "" {
		t.Errorf("WITHHELD: red - sp_Blitz, which the census names, is withheld: %q", w)
	}
}

// TestWithheldRunShowsNoCount: a withheld result is not shown, never zero - the run's reply carries no row count (so
// the page draws no '0 rows' line above the sentence) and a queued run's outcome line says withheld, not '0 row(s)'; a
// run that is not withheld keeps both as before.
func TestWithheldRunShowsNoCount(t *testing.T) {
	glenn := &communityTool{ID: "glenn_berry", Name: "SQL Server Diagnostic Queries", Group: "Glenn Berry"}
	read := func() instanceRun {
		return instanceRun{Instance: "pgv-t-ms", Engine: "sqlserver", Outcome: "done", DurationMS: 12, Rows: 37,
			Sets: []resultSet{{Columns: []string{"a"}, Types: []string{"text"}, Rows: [][]any{{"x"}}}}}
	}
	run := read()
	censusRun(glenn, "normalized", &run)
	b, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"rows"`) {
		t.Errorf("WITHHELD: red - a withheld run's reply carries a row count: %s", b)
	}
	if line := cqRunLine(glenn, "pgv-t-ms", &run); !strings.Contains(line, "withheld") || strings.Contains(line, "row(s)") {
		t.Errorf("WITHHELD: red - a withheld queued run's outcome line reads %q, want it withheld, with no count", line)
	}
	shown := read()
	censusRun(glenn, "full", &shown)
	if b, _ := json.Marshal(shown); !strings.Contains(string(b), `"rows":37`) {
		t.Errorf("WITHHELD: red - a run under full lost its row count: %s", b)
	}
	if line := cqRunLine(glenn, "pgv-t-ms", &shown); line != "SQL Server Diagnostic Queries on pgv-t-ms: 1 set(s), 37 row(s)" {
		t.Errorf("WITHHELD: red - a run under full's outcome line reads %q", line)
	}
}

// TestWithheldRunSendsAnEmptySetList: a withheld run's reply carries its sets as an empty list, never null - the page
// reads the list's length on the withheld path, and a null there throws before the sentence is drawn - under
// normalized and under none; a run under full keeps its sets as read.
func TestWithheldRunSendsAnEmptySetList(t *testing.T) {
	glenn := &communityTool{ID: "glenn_berry", Name: "SQL Server Diagnostic Queries", Group: "Glenn Berry"}
	for _, policy := range []string{"normalized", "none"} {
		run := instanceRun{Instance: "pgv-t-ms", Engine: "sqlserver", Outcome: "done", Rows: 2,
			Sets: []resultSet{{Columns: []string{"a"}, Types: []string{"text"}, Rows: [][]any{{"x"}, {"y"}}}}}
		censusRun(glenn, policy, &run)
		b, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"sets":[]`) || strings.Contains(string(b), `"sets":null`) {
			t.Errorf("EMPTYSETS: red - under %s a withheld run's reply carries %s, want \"sets\":[]", policy, b)
		}
	}
	run := instanceRun{Instance: "pgv-t-ms", Engine: "sqlserver", Outcome: "done", Rows: 1,
		Sets: []resultSet{{Columns: []string{"a"}, Types: []string{"text"}, Rows: [][]any{{"x"}}}}}
	censusRun(glenn, "full", &run)
	if b, _ := json.Marshal(run); strings.Contains(string(b), `"sets":[]`) || !strings.Contains(string(b), `"columns":["a"]`) {
		t.Errorf("EMPTYSETS: red - under full the run lost its sets: %s", b)
	}
}
