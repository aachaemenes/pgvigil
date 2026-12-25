package plans

import (
	"strings"
	"testing"
	"time"
)

// A node line is a whole line: its name, then its cost group (or its actual or 'never executed' group) to the line's
// end. A line that only holds such a group inside it - a statement's next line, a bound value's next line, an
// expression with a constant '(never executed)' - is no node line: it is never the plan's root nor the place the plan
// text starts, and the mask reads it as any other line. Under normalized no literal of these inputs stays in the plan
// text, the parsed plan or the query, and the query keeps every line of the statement.
func TestMaskNodeLineIsAWholeLine(t *testing.T) {
	up := func(s string) string { return "#" + strings.ToUpper(s) + "#" }
	for _, c := range []struct {
		name, text, query string
	}{
		{"a statement's second line holds '(never executed)'",
			"Query Text: SELECT * FROM t\nWHERE note <> '(never executed)' AND k = 'zq-lit'\nSeq Scan on t  (cost=0.00..1.01 rows=1 width=32)",
			"WHERE NOTE <>"},
		{"a bound value's second line holds '(never executed)'",
			"Query Text: SELECT * FROM t WHERE note = $1 AND k = $2\nQuery Parameters: $1 = 'a\n(never executed)', $2 = 'zq-lit'\nSeq Scan on t  (cost=0.00..1.01 rows=1 width=32)",
			"AND K = $2"},
		{"a Filter line with two constants, one of them '(never executed)'",
			"Query Text: SELECT * FROM t WHERE k = $1 AND note = $2\nSeq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n  Filter: ((k = 'zq-lit'::text) AND (note = '(never executed)'::text))",
			"AND NOTE = $2"},
	} {
		r, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(c.text))
		if !ok || r.Format != "text" || r.Plan == nil {
			t.Fatalf("%s: the row is not a parsed text plan (ok %v, format %q, plan %d bytes)", c.name, ok, r.Format, len(r.Plan))
		}
		if !strings.HasPrefix(r.PlanText, "Seq Scan on t") {
			t.Errorf("%s: the plan text does not start at the plan's root: %q", c.name, r.PlanText)
		}
		if Mask(&r, "normalized", up) || r.PlanText != "" {
			t.Errorf("%s: normalized kept the text plan (no text-format plan is kept under normalized): %q", c.name, r.PlanText)
			continue
		}
		if !strings.Contains(r.Query, c.query) {
			t.Errorf("%s: the query is cut: %q, want it to hold %q", c.name, r.Query, c.query)
		}
	}
}

// A text plan has one node line with no arrow, its root: explain writes '->  ' before every other node (explain.c
// REL_18_STABLE L1621-L1632; pg_store_plans' text writer the same, pgsp_json_text.c L358-L359). A second node line with
// no arrow is a line of the statement before the plan (in a comment or any text the open-literal rule does not see):
// under normalized such a plan is not kept, at whatever column that line stands. Under full it is kept as written. A
// plan whose subplans, init plans and CTEs stand under arrows keeps its plan (a guard: it passes before and after).
func TestMaskKeepsNoPlanWithTwoRoots(t *testing.T) {
	up := func(s string) string { return "#" + strings.ToUpper(s) + "#" }
	root := "Result  (cost=0.00..0.01 rows=1 width=4)"
	for _, c := range []struct{ name, text string }{
		{"a node line at column 0 inside a comment of the statement",
			"Query Text: SELECT 1 /*\nSeq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n*/ , 'zq-lit'\n" + root},
		{"an indented node line inside a comment of the statement",
			"Query Text: SELECT 1 /*\n    Seq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n*/ , 'zq-lit'\n" + root},
	} {
		r, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(c.text))
		if !ok || r.Plan == nil {
			t.Fatalf("%s: the row is not a parsed text plan", c.name)
		}
		full := r
		before := full.PlanText
		if Mask(&r, "normalized", up) {
			t.Errorf("%s: normalized kept the plan: plan text %q, query %q", c.name, r.PlanText, r.Query)
		}
		if !Mask(&full, "full", up) || full.PlanText != before {
			t.Errorf("%s: full changed or dropped the plan", c.name)
		}
	}
	nested := "Query Text: WITH c AS (SELECT * FROM t WHERE k = 'zq-lit') SELECT * FROM c\n" +
		"CTE Scan on c  (cost=1.01..1.03 rows=1 width=32)\n" +
		"  CTE c\n" +
		"    ->  Seq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n" +
		"          Filter: (k = 'zq-lit'::text)\n" +
		"  InitPlan 2\n" +
		"    ->  Result  (cost=0.00..0.01 rows=1 width=4)\n" +
		"  SubPlan 1\n" +
		"    ->  Result  (cost=0.00..0.01 rows=1 width=4)"
	r, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(nested))
	if !ok || r.Plan == nil {
		t.Fatal("the plan with a CTE, an init plan and a subplan did not parse")
	}
	if Mask(&r, "normalized", up) || r.PlanText != "" {
		t.Errorf("a plan with one root and its subplans under arrows: normalized kept the text plan (no text-format plan is kept under normalized): %q", r.PlanText)
	}
}

// The root is the one node line with no arrow: explain writes '->  ' before every other node. A node-shaped line with
// an arrow in a statement's or a bound value's later line, before the plan, is never where the plan starts nor its
// root - the plan starts at the root after it, and under normalized no literal of the head's lines stays in the plan
// text, the parsed plan or the query. A plan with a node-shaped line and no arrow there (the root's shape) holds two
// roots and keeps no plan (a guard of the two-root rule); so does a property line whose value ends in a node's figures
// with its constant open (it is read as its 'Key: value' first).
func TestMaskRootHasNoArrow(t *testing.T) {
	up := func(s string) string { return "#" + strings.ToUpper(s) + "#" }
	plan := "Insert on kb  (cost=0.00..0.01 rows=0 width=0)\n  ->  Result  (cost=0.00..0.01 rows=1 width=32)"
	for _, c := range []struct{ name, text string }{
		{"a bound value's later line holds a node line with its arrow",
			"Query Text: INSERT INTO kb (body) VALUES ($1)\nQuery Parameters: $1 = 'Slow query today:\n->  Seq Scan on t  (cost=0.00..1.00 rows=1 width=4)\nask Dana about zq-lit'\n" + plan},
		{"a statement's later line holds a node line with its arrow",
			"Query Text: INSERT INTO kb (body) VALUES ($b$Slow query:\n->  Seq Scan on t  (cost=0.00..1.00 rows=1 width=4)\nask Dana about zq-lit$b$)\n" + plan},
	} {
		r, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(c.text))
		if !ok || r.Format != "text" || r.Plan == nil {
			t.Fatalf("%s: the row is not a parsed text plan (ok %v, format %q, plan %d bytes)", c.name, ok, r.Format, len(r.Plan))
		}
		if !strings.HasPrefix(r.PlanText, "Insert on kb") {
			t.Errorf("%s: the plan text does not start at the root: %q", c.name, r.PlanText)
		}
		if Mask(&r, "normalized", up) || r.PlanText != "" {
			t.Errorf("%s: normalized kept the text plan (no text-format plan is kept under normalized): %q", c.name, r.PlanText)
		}
	}
	for _, c := range []struct{ name, text string }{
		{"a bound value's later line holds a node line with no arrow",
			"Query Text: INSERT INTO kb (body) VALUES ($1)\nQuery Parameters: $1 = 'Slow query today:\nSeq Scan on t  (cost=0.00..1.00 rows=1 width=4)\nask Dana about zq-lit'\n" + plan},
		{"a statement's later line holds a node line with no arrow",
			"Query Text: INSERT INTO kb (body) VALUES ($b$Slow query:\nSeq Scan on t  (cost=0.00..1.00 rows=1 width=4)\nask Dana about zq-lit$b$)\n" + plan},
		{"a property line ends in a node's figures with its constant open",
			"Query Text: SELECT 1\nSeq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n  Filter: (note = 'Run (never executed)\nzq-lit'::text)"},
	} {
		r, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(c.text))
		if !ok || r.Plan == nil {
			t.Fatalf("%s: the row is not a parsed text plan", c.name)
		}
		if Mask(&r, "normalized", up) {
			t.Errorf("%s: normalized kept the plan: plan text %q, query %q", c.name, r.PlanText, r.Query)
		}
	}
	stored := Row{Format: "text", Plan: []byte(`{}`), PlanText: "->  Seq Scan on t  (cost=0.00..1.00 rows=1 width=4)\nask Dana about zq-lit'\n" + plan}
	if Mask(&stored, "normalized", up) {
		t.Errorf("a plan text whose first line is a node line with an arrow (no root of explain's) was kept: %q", stored.PlanText)
	}
}

// After the root explain writes at column 0 only its top-level lines - Planning:, Planning Time:, Execution Time:,
// Trigger ..., JIT:, Settings:, Query Identifier:, Serialization: (explain.c REL_18_STABLE L605, L625, L675, L740, L814,
// L920, L1015, L1126; REL_13_STABLE the same less Query Identifier and Serialization). Any other line at column 0 after
// the root is not explain's (a constant's next line, whatever key its value stands under): under normalized the plan is
// not kept. A plan holding every top-level line keeps its plan (a guard: it passes before and after).
func TestMaskKeepsNoPlanWithAStrayTopLine(t *testing.T) {
	up := func(s string) string { return "#" + strings.ToUpper(s) + "#" }
	head := "Query Text: SELECT 1\nCustom Scan (Thing) on t  (cost=0.00..1.01 rows=1 width=32)\n"
	r, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(head+"  Thing Arg: 'Dear John,\nzq-lit'"))
	if !ok || r.Plan == nil {
		t.Fatal("the plan with a constant over two lines under a key the mask does not read did not parse")
	}
	if Mask(&r, "normalized", up) {
		t.Errorf("a constant over two lines under a key that is not an expression key: normalized kept the plan: %q", r.PlanText)
	}
	all := "Query Text: SELECT 1\nSeq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n  Filter: (k = 'zq-lit'::text)\n" +
		"Planning:\n  Buffers: shared hit=1\nPlanning Time: 0.100 ms\nTrigger t_audit: time=0.010 calls=1\n" +
		"JIT:\n  Functions: 2\nSettings: work_mem = '64MB'\nQuery Identifier: 123\nSerialization: output=1kB  format=text\n" +
		"Execution Time: 0.200 ms"
	k, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(all))
	if !ok || k.Plan == nil {
		t.Fatal("the plan with every top-level line did not parse")
	}
	if Mask(&k, "normalized", up) || k.PlanText != "" {
		t.Errorf("a plan with every top-level line explain writes: normalized kept the text plan (no text-format plan is kept under normalized): %q", k.PlanText)
	}
}

// The lines explain writes are read by explain's own quoting: a constant is written with every quote doubled, and with
// every backslash doubled when standard_conforming_strings is off; a backslash never escapes a quote (ruleutils.c
// REL_18_STABLE simple_quote_literal L11904-L11923; pg_store_plans' text writer writes each value as its JSON holds it,
// pgsp_json_text.c L268-L269 and L1024-L1025). Under normalized no text-format plan is kept, whichever way its lines
// read: a closed constant that ends in a backslash, in either setting's form, and a constant open at its line's end
// (its quote doubled, its next line on the next line) are each dropped. auto_explain's 'Query Text:' line holds the
// statement as the client sent it (a guard: it passes before and after).
func TestMaskReadsAPlanLineByExplainsQuoting(t *testing.T) {
	up := func(s string) string { return "#" + strings.ToUpper(s) + "#" }
	head := "Query Text: SELECT 1\nSeq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n"
	for _, c := range []struct{ name, line string }{
		{"'C:\\' as explain writes it with standard_conforming_strings on", "  Filter: (path = 'C:\\'::text)"},
		{"'C:\\\\' as explain writes it with standard_conforming_strings off", "  Filter: (path = 'C:\\\\'::text)"},
		{"replace's '\\' with standard_conforming_strings on", "  Output: replace(path, '\\'::text, '/'::text)"},
		{"replace's '\\\\' with standard_conforming_strings off", "  Output: replace(path, '\\\\'::text, '/'::text)"},
		{"a value tab\\' and a newline, standard_conforming_strings on", "  Filter: (path = 'tab\\''\nzq-lit'::text)"},
		{"a value tab\\' and a newline, standard_conforming_strings off", "  Filter: (path = 'tab\\\\''\nzq-lit'::text)"},
	} {
		r, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(head+c.line))
		if !ok || r.Plan == nil {
			t.Fatalf("%s: the row is not a parsed text plan", c.name)
		}
		if Mask(&r, "normalized", up) || r.PlanText != "" {
			t.Errorf("%s: normalized kept the text plan (no text-format plan is kept under normalized): %q", c.name, r.PlanText)
		}
	}
	stored := Row{Format: "text", Plan: []byte(`{}`), PlanText: "Query Text: SELECT * FROM t WHERE p = 'C:\\'\nResult  (cost=0.00..0.01 rows=1 width=4)"}
	if Mask(&stored, "normalized", up) {
		t.Errorf("a 'Query Text:' line ending 'C:\\' is open where a backslash escapes its quote: the plan was kept: %q", stored.PlanText)
	}
}

// explain writes a sample scan's method and its arguments after 'Sampling:' in text format (explain.c REL_18_STABLE
// show_tablesample L3054): under normalized the text plan is not kept (no text-format plan is), closed or open at the
// line's end.
func TestMaskMasksSampling(t *testing.T) {
	up := func(s string) string { return "#" + strings.ToUpper(s) + "#" }
	head := "Query Text: SELECT 1\nSample Scan on t  (cost=0.00..1.01 rows=1 width=32)\n"
	r, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(head+"  Sampling: bernoulli ('10'::real) REPEATABLE ('42'::double precision)"))
	if !ok || r.Plan == nil {
		t.Fatal("the sample scan's plan did not parse")
	}
	if Mask(&r, "normalized", up) || r.PlanText != "" {
		t.Errorf("a Sampling line: normalized kept the text plan (no text-format plan is kept under normalized): %q", r.PlanText)
	}
	open, ok := FromLogMessage(time.Unix(0, 0), "db", "app", autoExplainMsg(head+"  Sampling: f ('zq\nlit'::text)"))
	if !ok || open.Plan == nil {
		t.Fatal("the sample scan's plan with an open constant did not parse")
	}
	if Mask(&open, "normalized", up) {
		t.Errorf("a Sampling constant open at its line's end: normalized kept the plan: %q", open.PlanText)
	}
}
