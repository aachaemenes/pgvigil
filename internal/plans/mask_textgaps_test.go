package plans

import (
	"strings"
	"testing"
	"time"
)

// autoExplainMsg is an auto_explain message as the log reader hands it to FromLogMessage.
func autoExplainMsg(text string) string { return "duration: 1.5 ms  plan:\n" + text }

// A text plan the parser reads whole can still hold a constant printed over two lines (a bound value with a newline in
// a custom plan), which no reading of its lines can find. Under normalized no text-format plan is kept: a value whose
// literal is still open at its line's end (a quote doubled before the line's end included, a dollar quote too) and a
// literal that closes on its own line alike. Under full every plan is kept whole.
func TestMaskKeepsNoPlanWithALiteralOpenAtALineEnd(t *testing.T) {
	up := func(s string) string { return "#" + strings.ToUpper(s) + "#" }
	head := "Query Text: SELECT * FROM t WHERE note = $1\nSeq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n"
	for _, c := range []struct {
		name, text string
	}{
		{"a '..' constant over two lines", head + "  Filter: (note = 'Dear John,\nyour code is zq-lit'::text)"},
		{"a backslash before a doubled quote, as explain writes a value tab\\' and a newline", head + "  Filter: (note = 'tab\\''\nzq-lit'::text)"},
		{"a dollar quote over two lines", head + "  Filter: (note = f($$a\nzq-lit$$))"},
	} {
		r, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(c.text))
		if !ok || r.Format != "text" || r.Plan == nil {
			t.Fatalf("%s: the row is not a parsed text plan (ok %v, format %q, plan %d bytes)", c.name, ok, r.Format, len(r.Plan))
		}
		full := r
		before := full.PlanText
		if Mask(&r, "normalized", up) {
			t.Errorf("%s: normalized kept the plan: %q", c.name, r.PlanText)
		}
		if strings.Contains(r.PlanText, "zq-lit") {
			t.Errorf("%s: the plan text still holds the literal's second line: %q", c.name, r.PlanText)
		}
		if !Mask(&full, "full", up) || full.PlanText != before {
			t.Errorf("%s: full changed or dropped the plan", c.name)
		}
	}
	closed, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(head+"  Filter: (note = 'zq-lit'::text)"))
	if !ok || closed.Plan == nil {
		t.Fatal("the control plan did not parse")
	}
	if Mask(&closed, "normalized", up) || closed.PlanText != "" {
		t.Errorf("a literal that closes on its line: normalized kept the text plan (no text-format plan is kept under normalized): %q", closed.PlanText)
	}
}

// auto_explain writes the statement after 'Query Text:' and the bound values after 'Query Parameters:', each at column 0
// before the plan. Such a line is never a node line, even when the statement or a value holds a node's shape ('(never
// executed)', '(cost=...)'): the plan starts at the first node line after them and their literals go through the query
// column's normalizer, never through the plan text as written. Under normalized the text plan is not kept at all.
func TestQueryHeadLineIsNoNodeLine(t *testing.T) {
	up := func(s string) string { return "#" + strings.ToUpper(s) + "#" }
	root := "Result  (cost=0.00..0.01 rows=1 width=4)"
	for _, c := range []struct {
		name, text string
	}{
		{"the statement holds '(never executed)'", "Query Text: SELECT 1 WHERE note = '(never executed)' AND k = 'zq-lit'\n" + root},
		{"a bound value holds a node line", "Query Text: SELECT $1\nQuery Parameters: $1 = 'Seq Scan on t  (cost=0.00..1.00 rows=1 width=4) zq-lit'\n" + root},
	} {
		r, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(c.text))
		if !ok || r.Plan == nil {
			t.Fatalf("%s: the row is not a parsed text plan", c.name)
		}
		if r.PlanText != root {
			t.Errorf("%s: the plan text is not the plan alone: %q", c.name, r.PlanText)
		}
		if Mask(&r, "normalized", up) || r.PlanText != "" {
			t.Errorf("%s: normalized kept the text plan (no text-format plan is kept under normalized): %q", c.name, r.PlanText)
		}
		if strings.Contains(r.PlanText, "zq-lit") || strings.Contains(r.Query, "zq-lit") {
			t.Errorf("%s: the literal is kept under normalized: plan %q, query %q", c.name, r.PlanText, r.Query)
		}
	}
	// a row whose plan text still carries the head lines (as a text cut before this rule kept them) is not kept either
	stored := Row{Format: "text", Plan: []byte(`{}`), PlanText: "Query Text: SELECT 1 WHERE note = '(never executed)' AND k = 'zq-lit'\n" + root}
	if Mask(&stored, "normalized", up) || stored.PlanText != "" {
		t.Errorf("a text plan holding its head lines: normalized kept it (no text-format plan is kept under normalized): %q", stored.PlanText)
	}
}
