package collect

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// TestTextPlanKeptLinesOnlyInExplainsValues: beside a statement the settings mask touched, a constant printed over
// several lines can make a later line that opens with a kept label, and its value must stand in neither the stored
// text plan (now the mark whole) nor its parsed JSON (a member only in a form explain writes for that label: explain.c,
// tuplesort.c and tuplestore.c at REL_13_STABLE to REL_18_STABLE). The guard plan holds explain's own lines under those
// labels.
func TestTextPlanKeptLinesOnlyInExplainsValues(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	forged := func(line string) (string, string) {
		return "UPDATE cfg SET api_key = E'p1\\n" + line + "', note = 'x' WHERE id = 1",
			"Update on public.cfg  (cost=0.15..8.17 rows=0 width=0)\n" +
				"  ->  Seq Scan on public.cfg  (cost=0.00..1.01 rows=1 width=38)\n" +
				"        Output: 'p1\n" +
				line + "'::text, ctid"
	}
	type tc struct {
		name, query, plan, value string
		keep                     []string
	}
	var cases []tc
	for _, f := range []struct{ name, line, value string }{
		{"a constant's later line under 'Sort Method'", "Sort Method: Kv1x", "Kv1x"},
		{"a constant's later line in the sort line's own shape", "Sort Method: Kv2x  Memory: 1kB", "Kv2x"},
		{"a constant's later line under 'Cache Mode'", "Cache Mode: Kv3x", "Kv3x"},
		{"a constant's later line under 'Conflict Resolution'", "Conflict Resolution: Kv4x", "Kv4x"},
		{"a constant's later line under 'Conflict Arbiter Indexes'", "Conflict Arbiter Indexes: Kv5x", "Kv5x"},
		{"a constant's later line under 'Storage'", "Storage: Kv6x", "Kv6x"},
		{"a constant's later line under 'Alias', which explain's text format never writes on a line", "Alias: Kv7x", "Kv7x"},
		// indented as a property of the node above, so the text parser makes a member of it too
		{"an indented later line under 'Cache Mode'", "        Cache Mode: Kv8x", "Kv8x"},
		{"an indented later line in the sort line's own shape", "        Sort Method: Kv9x  Memory: 1kB", "Kv9x"},
	} {
		q, p := forged(f.line)
		cases = append(cases, tc{f.name, q, p, f.value, []string{maskedSetting}})
	}
	guard := []string{
		"  Conflict Resolution: NOTHING",
		"  Conflict Arbiter Indexes: cfg_pkey, cfg_name_key",
		"        Sort Method: quicksort  Memory: 25kB",
		"              Cache Mode: logical",
		"                    Storage: Memory  Maximum Storage: 17kB",
	}
	cases = append(cases, tc{"explain's own lines under kept labels", "UPDATE cfg SET api_key = 'Kv0x' WHERE id = 1",
		"Update on public.cfg  (cost=0.15..8.17 rows=0 width=0)\n" + guard[0] + "\n" + guard[1] + "\n" +
			"  ->  Sort  (cost=1.02..1.03 rows=1 width=38)\n" + guard[2] + "\n" +
			"        ->  Memoize  (cost=0.01..0.02 rows=1 width=38)\n" + guard[3] + "\n" +
			"              ->  Materialize  (cost=0.00..1.01 rows=1 width=38)\n" + guard[4] + "\n" +
			"                    ->  Seq Scan on public.cfg  (cost=0.00..1.01 rows=1 width=38)",
		"Kv0x", []string{maskedSetting}})
	for _, c := range cases {
		for _, road := range []string{"the collector", "MaskPlanSettings"} {
			r := plans.Build(plans.PgStorePlans, at, "", "app", c.query, c.plan)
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
				t.Errorf("KEPTVALUES %s through %s: red - the text plan keeps %q: %q", c.name, road, c.value, pt)
			}
			if strings.Contains(pj, c.value) {
				t.Errorf("KEPTVALUES %s through %s: red - the parsed plan keeps %q: %s", c.name, road, c.value, pj)
			}
			lines := map[string]bool{}
			for _, l := range strings.Split(pt, "\n") {
				lines[l] = true
			}
			for _, k := range c.keep {
				if !lines[k] {
					t.Errorf("KEPTVALUES %s through %s: red - the line %q is not in the stored plan: %q", c.name, road, k, pt)
				}
			}
		}
	}
}
