package kits

import (
	"encoding/json"
	"os"
	"sort"
	"testing"
)

// TestCensusNamesPinnedColumns: every column the census names stands in a pinned run's result (shapes.json: no stale
// name and no column the pinned version does not return), a column it does not name - a later version's - reads full
// only, and the pinned runs' text columns the census leaves full only are counted (a read, printed).
func TestCensusNamesPinnedColumns(t *testing.T) {
	b, err := os.ReadFile("shapes.json")
	if err != nil {
		t.Fatal(err)
	}
	var shapes struct {
		Runs []Run `json:"runs"`
	}
	if err := json.Unmarshal(b, &shapes); err != nil {
		t.Fatal(err)
	}
	has := map[string]map[string]bool{}
	full := map[string]int{}
	for _, r := range shapes.Runs {
		if has[r.Tool] == nil {
			has[r.Tool] = map[string]bool{}
		}
		for _, s := range r.Sets {
			for _, c := range s.Columns {
				has[r.Tool][c.Name] = true
				if c.Type == "text" && CensusOf(r.Tool, c.Name) == CensusFullOnly {
					full[r.Tool]++
				}
			}
		}
	}
	for tool, cols := range census {
		if has[tool] == nil {
			continue // pgvigil's own PostgreSQL reads hold no pinned run: their names are read against their SQL in web
		}
		for col := range cols {
			if !has[tool][col] {
				t.Errorf("CENSUS: red - %s's %s is named but no pinned run of it returns that column", tool, col)
			}
		}
	}
	if c := CensusOf("sp_BlitzWho", "Cached_Parameter_Info"); c != CensusFullOnly {
		t.Errorf("CENSUS: red - a column the census does not name reads %q, want full only", c)
	}
	if c := CensusOf("sp_LogHunter", "text"); c != CensusMessage {
		t.Errorf("CENSUS: red - sp_LogHunter's text reads %q, want message", c)
	}
	var tools []string
	for tool := range full {
		tools = append(tools, tool)
	}
	sort.Strings(tools)
	for _, tool := range tools {
		t.Logf("CENSUS: %s - %d text columns full only", tool, full[tool])
	}
}
