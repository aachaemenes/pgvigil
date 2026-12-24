package web

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestCommunityAuditByPolicy: a community run's audit row follows the instance's statement-text policy as B4 rules it
// (design 2's table, the lead's addition): a script tool's typed statement is normalized by its engine under
// normalized and left out under none; a shipped tool's own statement (pgvigil's words, the values bound apart) stays
// under every policy; the params' values are kept under full only, their names and the database always. And every
// place that writes such a row calls it: the live run, the live refusals (a demo instance, the run's own) and the
// queued run and refusal.
func TestCommunityAuditByPolicy(t *testing.T) {
	script := &communityTool{ID: "glenn_berry", Name: "SQL Server Diagnostic Queries", Engine: "sqlserver", Kind: "script"}
	proc := &communityTool{ID: "sp_Blitz", Name: "sp_Blitz", Engine: "sqlserver", Kind: "proc"}
	typed := "SELECT name FROM dbo.Customers WHERE email = 'ann.lee@example.com'"
	exec := "EXEC dbo.sp_Blitz @CheckUserDatabaseObjects = @p1"
	row := func(stmt string) map[string]any {
		return map[string]any{"op": "community_run", "statement": stmt,
			"params": map[string]any{"values": map[string]string{"@CheckUserDatabaseObjects": "ann.lee@example.com"}, "database": "Sales"}}
	}
	for _, policy := range []string{"full", ""} {
		if got := communityAuditByPolicy(row(typed), script, policy); fmt.Sprint(got) != fmt.Sprint(row(typed)) {
			t.Errorf("AUDITROW: red - under %q the row reads %v, want it as typed", policy, got)
		}
	}
	if s, _ := communityAuditByPolicy(row(typed), script, "normalized")["statement"].(string); s == "" || strings.Contains(s, "ann.lee") {
		t.Errorf("AUDITROW: red - a script tool's typed statement under normalized reads %q, want it normalized", s)
	}
	if s := communityAuditByPolicy(row(typed), script, "none")["statement"]; s != nil {
		t.Errorf("AUDITROW: red - a script tool's typed statement under none reads %v, want none", s)
	}
	for _, policy := range []string{"normalized", "none"} {
		p := communityAuditByPolicy(row(exec), proc, policy)
		if p["statement"] != exec {
			t.Errorf("AUDITROW: red - a shipped tool's own statement under %s reads %v, want it as built", policy, p["statement"])
		}
		for name, r := range map[string]map[string]any{"a shipped tool's": p, "a script tool's": communityAuditByPolicy(row(typed), script, policy)} {
			vals := fmt.Sprint(r["params"])
			if strings.Contains(vals, "ann.lee") || !strings.Contains(vals, "@CheckUserDatabaseObjects") || !strings.Contains(vals, "Sales") {
				t.Errorf("AUDITROW: red - %s params under %s read %s, want the names and the database without a value", name, policy, vals)
			}
		}
	}
	for file, want := range map[string]int{"q_community.go": 3, "cq_community.go": 2} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(b), "communityAuditByPolicy("); n != want {
			t.Errorf("AUDITROW: red - %s calls communityAuditByPolicy %d times, want %d (each place that writes a run's audit row)", file, n, want)
		}
	}
}
