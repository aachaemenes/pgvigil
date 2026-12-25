package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/plans"
)

// The log reader's plan rows under the collector's own normalizer: a parsed text plan whose constant runs over two lines
// is not kept under normalized (no text-format plan is), and is kept whole under full; a 'Query Text:' or 'Query Parameters:' line that holds a node's shape is never the plan's first line - under
// full the row keeps the plan from its real first node - and under normalized no such text plan is kept (no text-format
// plan is).
func TestLogPlanRowsTextGapsUnderNormalized(t *testing.T) {
	at := time.Date(2026, 12, 9, 17, 0, 0, 0, time.UTC)
	row := func(text string) []Row {
		return []Row{{"kind": "event", "kind_of": string(logparse.Plan), "at": at, "duration_ms": 1.5, "datname": "db", "usename": "app", "statement": text}}
	}
	open := "Query Text: SELECT * FROM t WHERE note = $1\nSeq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n  Filter: (note = 'Dear John,\nyour code is zq-lit'::text)"
	if out := planRowsFromLog("serverlog", row(open), "normalized"); len(out) != 0 {
		t.Errorf("a constant over two lines: the log reader kept %d plan row(s) under normalized: %v", len(out), out[0]["plan_text"])
	}
	if out := planRowsFromLog("serverlog", row(open), "full"); len(out) != 1 || !strings.Contains(out[0]["plan_text"].(string), "zq-lit") {
		t.Errorf("a constant over two lines: under full the log reader must keep the plan whole, got %v", out)
	}
	r, ok := plans.FromLogMessage(at, "db", "app", "duration: 1.5 ms  plan:\n"+open)
	if !ok || r.Plan == nil {
		t.Fatal("the plan with a constant over two lines did not parse: the row's premise does not hold")
	}
	if MaskPlan(&r, "normalized") {
		t.Errorf("MaskPlan kept the plan with a constant over two lines: %q", r.PlanText)
	}
	for _, text := range []string{
		"Query Text: SELECT 1 WHERE note = '(never executed)' AND k = 'zq-lit'\nResult  (cost=0.00..0.01 rows=1 width=4)",
		"Query Text: SELECT $1\nQuery Parameters: $1 = 'Seq Scan on t  (cost=0.00..1.00 rows=1 width=4) zq-lit'\nResult  (cost=0.00..0.01 rows=1 width=4)",
	} {
		if out := planRowsFromLog("serverlog", row(text), "normalized"); len(out) != 0 {
			t.Errorf("%q: %d plan row(s) under normalized, want none (no text-format plan is kept under normalized)", text, len(out))
		}
		out := planRowsFromLog("serverlog", row(text), "full")
		if len(out) != 1 {
			t.Errorf("%q: %d plan row(s) under full, want 1", text, len(out))
			continue
		}
		if pt, _ := out[0]["plan_text"].(string); !strings.HasPrefix(pt, "Result") {
			t.Errorf("%q: under full the plan row does not start at its first node: %q", text, pt)
		}
	}
}
