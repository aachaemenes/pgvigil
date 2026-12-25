package plans

import (
	"strings"
	"testing"
	"time"
)

// TestMaskKeepsNoLine: a text plan keeps no line of a literal under normalized: one over two lines in a condition or in the
// statement before the plan, one that reads like a node line, a property of no known name; its numbers and settings stay. A
// plan in a form no line of which is known is not kept.
func TestMaskKeepsNoLine(t *testing.T) {
	hide := func(string) string { return "?" }
	const node = "Seq Scan on note  (cost=0.00..0.01 rows=1 width=36)"
	msg := "duration: 900.0 ms  plan:\nQuery Text: select 2;\nSELECT 1 -- Jane  (cost=0.00..0.01 rows=1 width=36)\n; insert into p values ('Jane\nJane Scan  (cost=0.00..0.01 rows=1 width=36)\n')\n" + node +
		"\n  Filter: (n = 'a\nBuffers: Jane\nJane'::text)\n  Odd Property: 'Jane'\n  Rows: (never executed) 'Jane'\n  Filter: (t ~~ '%Jane (never executed)%'::text)\n  Tantivy Query: {\"term\":\"Jane\"}\n  Buffers: shared hit=3\nSettings: work_mem = '4MB'\nPlanning Time: 0.100 ms"
	r, ok := FromLogMessage(time.Now(), "d", "u", msg)
	if !ok || !Mask(&r, "normalized", hide) {
		t.Fatalf("PLANLINES: red - the plan is not kept: %+v", r)
	}
	all := r.Query + r.PlanText + string(r.Plan)
	if strings.Contains(all, "Jane") {
		t.Errorf("PLANLINES: red - %s", all)
	}
	for _, w := range []string{node, "Filter: ?", "Odd Property: ?", "shared hit=3", "work_mem = '4MB'", "Planning Time: 0.100 ms"} {
		if !strings.Contains(r.PlanText, w) {
			t.Errorf("PLANLINES: red - %q is gone from %q", w, r.PlanText)
		}
	}
	if !strings.Contains(string(r.Plan), "Seq Scan") || !strings.Contains(string(r.Plan), "Query Text") {
		t.Errorf("PLANLINES: red - the parsed form is %s", r.Plan)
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
