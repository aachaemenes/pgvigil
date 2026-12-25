package collect

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// plandoorCase is a statement an operator types into a plan door, the JSON plan EXPLAIN prints for it, and the value
// that must not reach the store ("" = a guard: the statement holds no password and is kept as the policy keeps it).
type plandoorCase struct{ name, stmt, plan, secret string }

func plandoorCases() []plandoorCase {
	seq := func(filter string) string {
		return `[{"Plan": {"Node Type": "Seq Scan", "Parallel Aware": false, "Relation Name": "t40", "Alias": "t40", ` +
			`"Startup Cost": 0.00, "Total Cost": 25.88, "Plan Rows": 6, "Plan Width": 36, "Filter": ` + fmt.Sprintf("%q", filter) + `}}]`
	}
	result := `[{"Plan": {"Node Type": "Result", "Parallel Aware": false, "Startup Cost": 0.00, "Total Cost": 0.26, "Plan Rows": 1, "Plan Width": 4}}]`
	return []plandoorCase{
		{"a pair in a literal the plan's filter quotes", `SELECT * FROM t40 WHERE note = 'host=h password=Ex41pa'`,
			seq(`(note = 'host=h password=Ex41pa'::text)`), "Ex41pa"},
		{"a URL's password in a function's argument", `SELECT dblink_connect('postgresql://u:Ex41pu@h/db')`, result, "Ex41pu"},
		{"PASSWORD and a literal in a literal", `SELECT * FROM t40 WHERE note = 'ALTER ROLE r PASSWORD ''Ex41pr'''`,
			seq(`(note = 'ALTER ROLE r PASSWORD ''Ex41pr'''::text)`), "Ex41pr"},
		{"guard: no password", `SELECT * FROM t40 WHERE v = 1`, seq(`(v = 1)`), ""},
	}
}

// TestPlanDoorsTakeThePasswordMask: the web's plan doors keep no password - the plan the on-demand EXPLAIN and EXPLAIN
// ANALYZE store (PlanToStore: its query, its plan text, its JSON) and EXPLAIN ANALYZE's audit statement
// (AuditStatement) - under each query-text policy and either settings mask; a statement that holds no password is
// stored as the policy alone stores it (the guard row). Red before the doors took the password mask: under full the
// policy keeps the typed text as it is.
func TestPlanDoorsTakeThePasswordMask(t *testing.T) {
	at := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	for _, c := range plandoorCases() {
		for _, mode := range []string{"full", "normalized", "none"} {
			for _, sm := range []bool{false, true} {
				tag := fmt.Sprintf("%s, %s, mask_settings %v", c.name, mode, sm)
				// the audit statement: EXPLAIN ANALYZE's door alone writes one
				got := AuditStatement(c.stmt, mode, sm)
				if c.secret != "" && strings.Contains(got, c.secret) {
					t.Errorf("AUDITSTMT %s: red - the audit row keeps the password: %q", tag, got)
				}
				if c.secret == "" && got != auditPolicyAlone(c.stmt, mode, sm) {
					t.Errorf("AUDITSTMT %s: red - a statement with no password is not kept as the policy keeps it: %q", tag, got)
				}
				// the stored plan: both doors
				for _, src := range []plans.Source{plans.Explained, plans.ExplainAnalyze} {
					r := plans.Build(src, at, "", "app", c.stmt, c.plan)
					stored := PlanToStore(&r, mode, sm)
					if mode == "none" {
						if stored {
							t.Errorf("PLANDOOR %s, %s: red - the policy none stored a plan", src, tag)
						}
						continue
					}
					if !stored {
						t.Errorf("PLANDOOR %s, %s: red - the plan was not stored", src, tag)
						continue
					}
					if c.secret != "" {
						for _, f := range []struct{ what, v string }{{"query", r.Query}, {"plan text", r.PlanText}, {"plan JSON", string(r.Plan)}} {
							if strings.Contains(f.v, c.secret) {
								t.Errorf("PLANDOOR %s, %s: red - the stored %s keeps the password: %.200q", src, tag, f.what, f.v)
							}
						}
						continue
					}
					want := plans.Build(src, at, "", "app", c.stmt, c.plan)
					if !MaskPlan(&want, mode) {
						t.Fatalf("PLANDOOR %s, %s: the policy alone keeps no plan", src, tag)
					}
					if sm {
						MaskPlanSettings(&want)
					}
					if r.Query != want.Query || r.PlanText != want.PlanText || string(r.Plan) != string(want.Plan) || r.PlanKey != want.PlanKey {
						t.Errorf("PLANDOOR %s, %s: red - a plan with no password is not stored as the policy stores it (query %q, key %q against %q)",
							src, tag, r.Query, r.PlanKey, want.PlanKey)
					}
				}
			}
		}
	}
}

// auditPolicyAlone is an audit statement under the query-text policy and the settings mask alone.
func auditPolicyAlone(s, mode string, sm bool) string {
	s = PolicyText(s, mode)
	if sm {
		s = MaskSettingsText(s)
	}
	return s
}
