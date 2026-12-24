package export

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestExportTextByPolicy: a carried text cell leaves by its instance's query_text policy as its page reads it (the
// export road, form (a)): a statement is normalized by its engine under normalized and withheld under none; any other
// text (a message, a document, a full-only result) is withheld under normalized and none; pgvigil's own words (a
// collection's note, SQL it generated) leave as stored. A withheld cell says so in words, in its column's own form
// (text, a JSON text, a JSON list), never an empty cell. Every one of the six text tables names its text columns.
func TestExportTextByPolicy(t *testing.T) {
	text := []string{"return_message", "command"}
	for _, c := range []struct{ table, col, want string }{
		{"statement_text", "query", roleStmt}, {"plans", "query", roleLive}, {"plans", "plan_text", roleText},
		{"plans", "plan_key", roleKeep}, {"job_runs", "return_message", roleText}, {"collection_log", "note", roleKeep},
		{"log_events", "statement", roleLive}, {"log_events", "message", roleText},
		// the page's own rule (the column read of 08:3x): a definition the index page shows under every setting is kept,
		// a plan the plan page shows under full only is withheld
		{"index_state", "index_def", roleKeep}, {"mssql_qs_plan", "plan_xml", roleText},
	} {
		cols := text
		if c.table != "job_runs" {
			cols = []string{c.col}
		}
		if got := textRole(c.table, c.col, cols); got != c.want {
			t.Errorf("EXPORTTEXT: red - %s.%s's role is %q, want %q", c.table, c.col, got, c.want)
		}
	}
	for _, tbl := range []string{"mssql_pc_text", "mssql_statement_text", "pi_sql", "plans", "query_text", "statement_text"} {
		if len(textRoles[tbl]) == 0 {
			t.Errorf("EXPORTTEXT: red - the text table %s names no text column", tbl)
		}
	}
	const stmt = "SELECT name FROM customers WHERE email = 'ann.lee@example.com'"
	withheld := func(p string) string { return "withheld: this instance's query_text policy is " + p }
	jsonOf := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	for _, c := range []struct {
		name, role string
		kind       kind
		policy     string
		in         any
		want       string // "" = the cell as it came
	}{
		{"a statement under full", roleStmt, kString, "full", stmt, ""},
		{"a statement under no policy", roleStmt, kString, "", stmt, ""},
		{"a statement under none", roleStmt, kString, "none", stmt, withheld("none")},
		{"a statement of the log under normalized", roleLive, kString, "normalized", stmt, withheld("normalized")},
		{"a statement of the log under full", roleLive, kString, "full", stmt, ""},
		{"a message under normalized", roleText, kString, "normalized", "Login failed for user 'ann.lee'", withheld("normalized")},
		{"a message under none", roleText, kString, "none", "Login failed for user 'ann.lee'", withheld("none")},
		{"a plan's JSON under none", roleText, kJSON, "none", `{"Plan":{"Filter":"(email = 'ann.lee@example.com')"}}`, jsonOf(withheld("none"))},
		{"a list under normalized", roleText, kList, "normalized", `["ann.lee@example.com"]`, jsonOf([]string{withheld("normalized")})},
		{"pgvigil's note under none", roleKeep, kString, "none", "permission denied for table t", ""},
	} {
		got := exportCell(c.role, c.kind, "postgres", c.policy, c.in)
		want := c.want
		if want == "" {
			want = c.in.(string)
		}
		if got != want {
			t.Errorf("EXPORTTEXT: red - %s leaves as %v, want %v", c.name, got, want)
		}
	}
	if s, _ := exportCell(roleStmt, kString, "postgres", "normalized", stmt).(string); s == "" || strings.Contains(s, "ann.lee") || !strings.Contains(s, "customers") {
		t.Errorf("EXPORTTEXT: red - a statement under normalized leaves as %q, want it normalized (the table kept, the literal gone)", s)
	}
	if got := exportCell(roleText, kString, "postgres", "none", nil); got != nil {
		t.Errorf("EXPORTTEXT: red - a NULL cell under none leaves as %v, want NULL (nothing was stored to withhold)", got)
	}
}
