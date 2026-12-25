package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// TestTextPlanKeepsOnlyNamesBesideATouchedStatement: a text plan beside a statement the settings mask touched keeps
// a value its nodes repeat where no head stands - a custom plan prints a bound parameter's value as a constant in a
// Filter, an UPDATE's constant comes back in a scan's Output - so such a plan's text is stored as <masked> whole (its
// nodes and numbers stand in its parsed JSON: TestTextPlanBesideATouchedStatementIsTheMarkWhole). A plan the mask does
// not touch is stored byte for byte. Each case goes through the collector's step and through MaskPlanSettings (the Explain
// door's and the stored plans' rewrite).
func TestTextPlanKeepsOnlyNamesBesideATouchedStatement(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		row   plans.Row
		value string
		keep  []string
	}{
		{"auto_explain text, a bound value the custom plan's Filter repeats", plans.Row{Source: plans.AutoExplain, CapturedAt: at, Format: "text",
			Query: "SELECT set_config($1, $2, false), y FROM t WHERE y = $2",
			PlanText: "Query Text: SELECT set_config($1, $2, false), y FROM t WHERE y = $2\n" +
				"Query Parameters: $1 = 'app.api_token', $2 = 'Tp1v'\n" +
				"Seq Scan on t  (cost=0.00..35.50 rows=10 width=64) (actual time=0.010..0.012 rows=1 loops=1)\n" +
				"  Filter: (y = 'Tp1v'::text)\n" +
				"  Rows Removed by Filter: 3\n" +
				"  Buffers: shared hit=1\n" +
				"Planning:\n" +
				"  Buffers: shared hit=4\n" +
				"Planning Time: 0.050 ms\n" +
				"Execution Time: 0.030 ms"},
			"Tp1v", []string{maskedSetting}},
		{"pg_store_plans text, an UPDATE's constant in a scan's Output", plans.Row{Source: plans.PgStorePlans, CapturedAt: at, Format: "text",
			Query: "UPDATE cfg SET api_key = 'Tp2v' WHERE id = 1",
			PlanText: "Update on public.cfg  (cost=0.15..8.17 rows=0 width=0)\n" +
				"  ->  Index Scan using cfg_pkey on public.cfg  (cost=0.15..8.17 rows=1 width=38)\n" +
				"        Output: 'Tp2v'::text, ctid\n" +
				"        Index Cond: (cfg.id = 1)\n" +
				"  ->  Sort  (cost=1.01..1.02 rows=1 width=4)\n" +
				"        Sort Method: quicksort  Memory: 25kB\n" +
				"        Sort Key: ('Tp2v'::text)\n" +
				"        a line of neither shape that holds 'Tp2v'\n" +
				"  SubPlan 1\n" +
				"    ->  Result  (cost=0.00..0.01 rows=1 width=32)"},
			"Tp2v", []string{maskedSetting}},
	}
	for _, c := range cases {
		for _, road := range []string{"the collector", "MaskPlanSettings"} {
			r := c.row
			r.PlanKey = plans.DigestKey(r.Source, "app", r.Query, r.PlanText, at)
			var pt string
			if road == "the collector" {
				m := r.Map()
				applySettingsMask([]Row{m}, "on")
				pt, _ = m["plan_text"].(string)
				if q, _ := m["query"].(string); strings.Contains(q, c.value) {
					t.Errorf("TEXTPLAN %s through %s: red - the query keeps %q: %q", c.name, road, c.value, q)
				}
			} else {
				MaskPlanSettings(&r)
				pt = r.PlanText
				if strings.Contains(r.Query, c.value) {
					t.Errorf("TEXTPLAN %s through %s: red - the query keeps %q: %q", c.name, road, c.value, r.Query)
				}
			}
			if strings.Contains(pt, c.value) {
				t.Errorf("TEXTPLAN %s through %s: red - the text plan keeps %q: %q", c.name, road, c.value, pt)
			}
			lines := map[string]bool{}
			for _, l := range strings.Split(pt, "\n") {
				lines[l] = true
			}
			for _, k := range c.keep {
				if !lines[k] {
					t.Errorf("TEXTPLAN %s through %s: red - the line %q is not in the stored plan: %q", c.name, road, k, pt)
				}
			}
		}
	}
	// a text plan the mask does not touch is stored byte for byte
	plain := plans.Row{Source: plans.PgStorePlans, CapturedAt: at, Format: "text", Query: "SELECT name FROM t WHERE id = $1",
		PlanText: "Seq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n  Filter: (id = 7)\n  Buffers: shared hit=1"}
	m := plain.Map()
	applySettingsMask([]Row{m}, "on")
	if pt, _ := m["plan_text"].(string); pt != plain.PlanText {
		t.Errorf("TEXTPLAN untouched: red - the plan changed: %q", pt)
	}
	if MaskPlanSettings(&plain) || plain.PlanText != "Seq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n  Filter: (id = 7)\n  Buffers: shared hit=1" {
		t.Errorf("TEXTPLAN untouched through MaskPlanSettings: red - the plan changed: %q", plain.PlanText)
	}
}
