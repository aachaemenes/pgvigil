package plans

import (
	"strings"
	"testing"
	"time"
)

// unparsedTextPlan is a text plan the parser cannot read - no node line carries (cost=...) or (actual ...), as in a
// message cut short or a form ParseText does not know - whose query runs over two lines, the second a line of no
// 'Key: value' form.
const unparsedTextPlan = "Query Text: SELECT a FROM t\n  WHERE b = 'zq-lit'\nSeq Scan on t\n  Filter: (b = 'zq-lit'::text)"

// Under normalized a text plan with no parsed plan keeps no plan: the mask reads a 'Key: value' line alone, and without
// the parser the query's end in the text is not known (a literal over two lines would leave its second half). A text
// plan cut at the store's 2 MB has no parsed plan either. A parsed text plan is not kept under normalized either (no
// text-format plan is); full keeps both whole.
func TestMaskKeepsNoUnparsedTextPlan(t *testing.T) {
	up := func(s string) string { return "#" + strings.ToUpper(s) + "#" }
	big := "Seq Scan on t  (cost=0.00..1.00 rows=1 width=4)\n  Filter: (b = 'zq-lit'::text)\n" + strings.Repeat("  Output: 'zq-lit'\n", maxPlanText/18+1)
	for _, c := range []struct {
		name, text string
	}{
		{"no node line the parser reads, the query over two lines", unparsedTextPlan},
		{"cut at the store's 2 MB", big},
	} {
		r := Build(AutoExplain, time.Unix(0, 0), "", "db", "", c.text)
		if r.Format != "text" || r.Plan != nil {
			t.Fatalf("%s: the row's form is not a text plan with no parsed plan (format %q, plan %d bytes)", c.name, r.Format, len(r.Plan))
		}
		if Mask(&r, "normalized", up) {
			t.Errorf("%s: normalized kept the plan (%q ...)", c.name, r.PlanText[:min(len(r.PlanText), 80)])
		}
		full := Build(AutoExplain, time.Unix(0, 0), "", "db", "", c.text)
		before := full.PlanText
		if !Mask(&full, "full", up) || full.PlanText != before {
			t.Errorf("%s: full changed or dropped the plan", c.name)
		}
	}
	parsed := Build(AutoExplain, time.Unix(0, 0), "", "db", "", "Seq Scan on t  (cost=0.00..1.00 rows=1 width=4)\n  Filter: (b = 'zq-lit'::text)")
	if parsed.Plan == nil {
		t.Fatal("the parsed text plan did not parse")
	}
	if Mask(&parsed, "normalized", up) || parsed.PlanText != "" {
		t.Errorf("a parsed text plan: normalized kept it (no text-format plan is kept under normalized): %q", parsed.PlanText)
	}
}
