package plans

import (
	"strings"
	"testing"
	"time"
)

// TestMaskKeepsNoLine: a plan in text format is not kept under normalized, in whatever form: a literal over two lines in a
// condition or in the statement before the plan, one that reads like a node line, a property of no known name; nor is a
// plan in yaml or xml. Its text, its parsed form and its query hold none of them.
func TestMaskKeepsNoLine(t *testing.T) {
	hide := func(string) string { return "?" }
	const node = "Seq Scan on note  (cost=0.00..0.01 rows=1 width=36)"
	msg := "duration: 900.0 ms  plan:\nQuery Text: select 2;\nSELECT 1 -- Jane  (cost=0.00..0.01 rows=1 width=36)\n; insert into p values ('Jane\nJane Scan  (cost=0.00..0.01 rows=1 width=36)\n')\n" + node +
		"\n  Filter: (n = 'a\nBuffers: Jane\nJane'::text)\n  Odd Property: 'Jane'\n  Rows: (never executed) 'Jane'\n  Filter: (t ~~ '%Jane (never executed)%'::text)\n  Tantivy Query: {\"term\":\"Jane\"}\n  Buffers: shared hit=3\nSettings: work_mem = '4MB'\nPlanning Time: 0.100 ms"
	r, ok := FromLogMessage(time.Now(), "d", "u", msg)
	if !ok || !strings.HasPrefix(r.PlanText, node) || !strings.Contains(string(r.Plan), "Seq Scan") {
		t.Fatalf("PLANLINES: red - the plan is not read: %+v", r)
	}
	if Mask(&r, "normalized", hide) {
		t.Errorf("PLANLINES: red - a text plan is kept under normalized: %q", r.PlanText)
	}
	if all := r.Query + r.PlanText + string(r.Plan); strings.Contains(all, "Jane") {
		t.Errorf("PLANLINES: red - %s", all)
	}
	for _, in := range []string{"- Plan:\n    Node Type: \"Result\"\n    Filter: \"(name = 'Jane'::text)\"", "<explain><Filter>(name = 'Jane'::text)</Filter></explain>"} {
		r, ok := FromLogMessage(time.Now(), "d", "u", "duration: 900.0 ms  plan:\n"+in)
		if ok && Mask(&r, "normalized", hide) {
			t.Errorf("PLANLINES: red - a plan in another format is kept: %q", r.PlanText)
		}
	}
}

// TestPlanRootNames: a root whose quoted name holds a colon, a comment's or a quote's marks is a plan's root all the same.
func TestPlanRootNames(t *testing.T) {
	for _, l := range []string{`Seq Scan on "app:orders"  (cost=0.00..1.00 rows=1 width=4)`, `Index Scan using "idx--a" on t  (cost=0.00..1.00 rows=1 width=4)`, `Seq Scan on "o'brien"  (cost=0.00..1.00 rows=1 width=4)`} {
		if _, err := ParseText("Query Text: select 1\n" + l); err != nil {
			t.Errorf("PLANROOT: red - %s: %v", l, err)
		}
	}
}
