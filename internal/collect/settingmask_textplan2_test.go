package collect

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// TestTextPlanLinesOnlyInExplainsShapes: beside a statement the settings mask touched, a text plan, and a plan that is
// not in text format (auto_explain's xml or yaml), is the mark whole. A constant printed over several lines can make a later line of
// any shape: a label of its own with ': ' in it, an opening 'CTE ' or an opening '->'. Each case is built as a capture
// is (plans.Build, so its parsed JSON is there too) and goes through the collector's step and MaskPlanSettings; the
// value must stand in neither the stored text plan nor its parsed JSON.
func TestTextPlanLinesOnlyInExplainsShapes(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	upd := "UPDATE cfg SET api_key = E'p1\\nTp3v: rest', note = 'x' WHERE id = 1"
	cases := []struct {
		name, query, plan, value string
		src                      plans.Source
		keep                     []string
	}{
		{"a constant printed over two lines with ': ' in the second", upd,
			"Update on public.cfg  (cost=0.15..8.17 rows=0 width=0)\n" +
				"  ->  Index Scan using cfg_pkey on public.cfg  (cost=0.15..8.17 rows=1 width=38)\n" +
				"        Output: 'p1\n" +
				"Tp3v: rest'::text, ctid\n" +
				"        Index Cond: (cfg.id = 1)",
			"Tp3v", plans.PgStorePlans,
			[]string{maskedSetting}},
		{"an xml plan beside set_config with bound parameters", "SELECT set_config($1, $2, false), $3::text",
			"<explain xmlns=\"http://www.postgresql.org/2009/explain\">\n" +
				"  <Query>\n" +
				"    <Query-Text>SELECT set_config($1, $2, false), $3::text</Query-Text>\n" +
				"    <Query-Parameters>$1 = 'app.api_token', $2 = 'Tp4v', $3 = 'a: b'</Query-Parameters>\n" +
				"    <Plan>\n" +
				"      <Node-Type>Result</Node-Type>\n" +
				"    </Plan>\n" +
				"  </Query>\n" +
				"</explain>",
			"Tp4v", plans.AutoExplain, []string{maskedSetting}},
		{"a constant's later line that opens 'CTE '", "UPDATE cfg SET api_key = E'p1\\nCTE Tp5v', note = 'x' WHERE id = 1",
			"Update on public.cfg  (cost=0.15..8.17 rows=0 width=0)\n" +
				"  ->  Seq Scan on public.cfg  (cost=0.00..1.01 rows=1 width=38)\n" +
				"        Output: 'p1\n" +
				"CTE Tp5v'::text, ctid",
			"Tp5v", plans.PgStorePlans, []string{maskedSetting}},
		{"a constant's later line that opens '->'", "UPDATE cfg SET api_key = E'p1\\n->  Tp6v', note = 'x' WHERE id = 1",
			"Update on public.cfg  (cost=0.15..8.17 rows=0 width=0)\n" +
				"  ->  Seq Scan on public.cfg  (cost=0.00..1.01 rows=1 width=38)\n" +
				"        Output: 'p1\n" +
				"->  Tp6v'::text, ctid",
			"Tp6v", plans.PgStorePlans, []string{maskedSetting}},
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
			if strings.Contains(pt, c.value) {
				t.Errorf("TEXTPLAN2 %s through %s: red - the text plan keeps %q: %q", c.name, road, c.value, pt)
			}
			if strings.Contains(pj, c.value) {
				t.Errorf("TEXTPLAN2 %s through %s: red - the parsed plan keeps %q: %s", c.name, road, c.value, pj)
			}
			if c.src == plans.AutoExplain && pt != maskedSetting {
				t.Errorf("TEXTPLAN2 %s through %s: red - a plan in another format is not the mark whole: %q", c.name, road, pt)
			}
			lines := map[string]bool{}
			for _, l := range strings.Split(pt, "\n") {
				lines[l] = true
			}
			for _, k := range c.keep {
				if !lines[k] {
					t.Errorf("TEXTPLAN2 %s through %s: red - the line %q is not in the stored plan: %q", c.name, road, k, pt)
				}
			}
		}
	}
}
