package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// Under normalized no text-format plan is kept: a line mask cannot read every label every writer prints (pg_store_plans
// writes 'Tid Cond:', explain 'TID Cond:') nor a message cut before its root, so a pg_store_plans text plan and an
// auto_explain text plan are dropped - no row, no plan_text - while the same text plan under full is kept whole and a
// JSON plan with a literal under normalized is kept with the literal masked by its structure.
func TestNoTextPlanUnderNormalized(t *testing.T) {
	at := time.Unix(0, 0)
	tid := plansRow(at, 1, 2, 3, 4, "Tid Scan on t  (cost=0.00..4.01 rows=1 width=10)\n  Tid Cond: (ctid = '(0,1)'::tid)", 1, 1.5, "db", "app")
	if tid.Format != "text" {
		t.Fatalf("the pg_store_plans plan read as %q", tid.Format)
	}
	if kept := plans.Mask(&tid, "normalized", normalizeSQL); kept || tid.PlanText != "" {
		t.Errorf("a pg_store_plans text plan under normalized: kept %v, plan_text %q", kept, tid.PlanText)
	}

	msg := "duration: 1.000 ms  plan:\nQuery Text: SELECT * FROM t WHERE note = 'zq-lit'\n" +
		"Seq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n  Filter: (note = 'zq-lit'::text)"
	ae, ok := plans.FromLogMessage(at, "db", "app", msg)
	if !ok || ae.Format != "text" {
		t.Fatalf("the auto_explain plan did not read as text: %v %q", ok, ae.Format)
	}
	if kept := plans.Mask(&ae, "normalized", normalizeSQL); kept || ae.PlanText != "" {
		t.Errorf("an auto_explain text plan under normalized: kept %v, plan_text %q", kept, ae.PlanText)
	}

	whole, _ := plans.FromLogMessage(at, "db", "app", msg)
	before := whole.PlanText
	if kept := plans.Mask(&whole, "full", normalizeSQL); !kept || whole.PlanText != before || !strings.Contains(whole.PlanText, "zq-lit") {
		t.Errorf("the same text plan under full: kept %v, plan_text %q (want it whole)", kept, whole.PlanText)
	}

	js := plansRow(at, 1, 2, 3, 5, `[{"Plan": {"Node Type": "Seq Scan", "Relation Name": "t", "Filter": "(note = 'zq-lit'::text)", "Plan Rows": 1}}]`,
		1, 1.5, "db", "app")
	if js.Format != "json" {
		t.Fatalf("the JSON plan read as %q", js.Format)
	}
	if kept := plans.Mask(&js, "normalized", normalizeSQL); !kept || strings.Contains(js.PlanText, "zq-lit") || strings.Contains(string(js.Plan), "zq-lit") ||
		!strings.Contains(js.PlanText, "Seq Scan") {
		t.Errorf("a JSON plan under normalized: kept %v, plan_text %q (want it kept, the literal masked)", kept, js.PlanText)
	}
}
