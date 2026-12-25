package collect

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// TestTextPlanBesideATouchedStatementIsTheMarkWhole: beside a statement the settings mask touched, a text plan's
// text is stored as the mark whole, as an xml or yaml plan already is - no line of it is kept, since a constant
// printed over several lines can make a later line of any shape - and the plan's parsed JSON, built from the text as a
// capture is (plans.Build), keeps its nodes and their numbers (plans.KeepOnly) for the Plan page to draw. A text plan
// the mask does not touch is stored byte for byte. Each case goes through the collector's step and through
// MaskPlanSettings (the Explain door's and the stored plans' rewrite).
func TestTextPlanBesideATouchedStatementIsTheMarkWhole(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name, query, plan, value string
		src                      plans.Source
		nodes                    []string // node types and numbers the parsed JSON keeps
	}{
		{"auto_explain text, a bound value the custom plan's Filter repeats", "SELECT set_config($1, $2, false), y FROM t WHERE y = $2",
			"Query Text: SELECT set_config($1, $2, false), y FROM t WHERE y = $2\n" +
				"Query Parameters: $1 = 'app.api_token', $2 = 'Fb1v'\n" +
				"Seq Scan on t  (cost=0.00..35.50 rows=10 width=64) (actual time=0.010..0.012 rows=1 loops=1)\n" +
				"  Filter: (y = 'Fb1v'::text)\n" +
				"  Rows Removed by Filter: 3\n" +
				"Planning Time: 0.050 ms\n" +
				"Execution Time: 0.030 ms",
			"Fb1v", plans.AutoExplain, []string{"Seq Scan", "35.5"}},
		{"pg_store_plans text, an UPDATE's constant in a scan's Output", "UPDATE cfg SET api_key = 'Fb2v' WHERE id = 1",
			"Update on public.cfg  (cost=0.15..8.17 rows=0 width=0)\n" +
				"  ->  Index Scan using cfg_pkey on public.cfg  (cost=0.15..8.17 rows=1 width=38)\n" +
				"        Output: 'Fb2v'::text, ctid\n" +
				"        Index Cond: (cfg.id = 1)",
			"Fb2v", plans.PgStorePlans, []string{"Index Scan", "8.17"}},
		{"a constant's later line in a kept line's own shape", "UPDATE cfg SET api_key = E'p1\\nSort Method: quicksort  Memory: 1kB', note = 'x' WHERE id = 1",
			"Update on public.cfg  (cost=0.15..8.17 rows=0 width=0)\n" +
				"  ->  Seq Scan on public.cfg  (cost=0.00..1.01 rows=1 width=38)\n" +
				"        Output: 'p1\n" +
				"Sort Method: quicksort  Memory: 1kB'::text, ctid",
			"", plans.PgStorePlans, []string{"Seq Scan", "1.01"}},
		{"a constant's later line in a node line's shape", "UPDATE cfg SET api_key = E'p1\\nFb4v  (cost=0.00..1.00 rows=1 width=1)', note = 'x' WHERE id = 1",
			"Update on public.cfg  (cost=0.15..8.17 rows=0 width=0)\n" +
				"  ->  Seq Scan on public.cfg  (cost=0.00..1.01 rows=1 width=38)\n" +
				"        Output: 'p1\n" +
				"Fb4v  (cost=0.00..1.00 rows=1 width=1)'::text, ctid",
			"Fb4v", plans.PgStorePlans, []string{"Seq Scan"}},
		// explain's text format never writes a 'Command: ' line (only its non-text branch writes that member), so an
		// indented later line of a constant that opens with it is no member of the parsed plan
		{"a constant's indented later line that opens 'Command: '", "UPDATE jobs SET secret_cfg = E'name: x\\nCommand: pg_dump --password Fb5v' WHERE id = 1",
			"Update on public.jobs  (cost=0.15..8.17 rows=0 width=0)\n" +
				"  ->  Seq Scan on public.jobs  (cost=0.00..1.01 rows=1 width=38)\n" +
				"        Output: 'name: x\n" +
				"        Command: pg_dump --password Fb5v'::text, ctid",
			"Fb5v", plans.PgStorePlans, []string{"Seq Scan"}},
	}
	for _, c := range cases {
		for _, road := range []string{"the collector", "MaskPlanSettings"} {
			r := plans.Build(c.src, at, "", "app", c.query, c.plan)
			var pt, pj string
			if road == "the collector" {
				m := r.Map()
				applySettingsMask([]Row{m}, "on")
				pt, _ = m["plan_text"].(string)
				b, _ := json.Marshal(m["plan"])
				pj = string(b)
			} else {
				MaskPlanSettings(&r)
				pt, pj = r.PlanText, string(r.Plan)
			}
			if pt != maskedSetting {
				t.Errorf("FORMB %s through %s: red - the text plan is stored as %q, want the mark whole", c.name, road, pt)
			}
			if c.value != "" && strings.Contains(pj, c.value) {
				t.Errorf("FORMB %s through %s: red - the parsed plan keeps %q: %s", c.name, road, c.value, pj)
			}
			for _, n := range c.nodes {
				if !strings.Contains(pj, n) {
					t.Errorf("FORMB %s through %s: red - the parsed plan lost %q, which the page draws: %s", c.name, road, n, pj)
				}
			}
		}
	}
	plain := plans.Build(plans.PgStorePlans, at, "", "app", "SELECT name FROM t WHERE id = $1",
		"Seq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n  Filter: (id = 7)")
	m := plain.Map()
	applySettingsMask([]Row{m}, "on")
	if pt, _ := m["plan_text"].(string); pt != plain.PlanText {
		t.Errorf("FORMB untouched: red - the plan changed: %q", pt)
	}
}
