package collect

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/plans"
)

// A JSON plan the log reader finds makes a plan row under full alone, the constant whole in it: a statement read from the
// server's log is not kept under normalized or none, its plan with it (LiveTextKept). The JSON branch of plans.Mask, which
// a pg_store_plans plan and the web's EXPLAIN take under normalized, keeps the plan with the constant gone.
func TestLogPlanRowsJSONUnderEachPolicy(t *testing.T) {
	at := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	lit := "zq-" + "lit"
	js := "{\n  \"Query Text\": \"SELECT * FROM t WHERE note = '" + lit + "'\",\n  \"Plan\": {\n    \"Node Type\": \"Seq Scan\",\n" +
		"    \"Relation Name\": \"t\",\n    \"Filter\": \"(note = '" + lit + "'::text)\"\n  }\n}"
	rows := []Row{{"kind": "event", "kind_of": string(logparse.Plan), "at": at, "duration_ms": 1.5, "datname": "db", "usename": "app", "statement": js}}
	for _, mode := range []string{"normalized", "none"} {
		if out := planRowsFromLog("serverlog", rows, mode); len(out) != 0 {
			t.Errorf("%s: %d plan rows from one auto_explain JSON plan, want 0", mode, len(out))
		}
	}
	pr := plans.Build(plans.Explained, at, "", "db", "SELECT * FROM t WHERE note = '"+lit+"'", js)
	if !PlanToStore(&pr, "normalized", true) || pr.Format != "json" || pr.PlanText == "" || pr.Query == "" || len(pr.Plan) == 0 {
		t.Fatalf("normalized: the JSON plan is not kept whole: %+v", pr)
	}
	if b, _ := json.Marshal(pr); strings.Contains(string(b), lit) {
		t.Errorf("normalized: the kept plan holds the constant: %s", b)
	}
	full := planRowsFromLog("serverlog", rows, "full")
	if len(full) != 1 {
		t.Fatalf("full: %d plan rows, want 1", len(full))
	}
	if b, _ := json.Marshal(full[0]["plan"]); !strings.Contains(string(b), lit) {
		t.Errorf("full: the row's plan lost the constant: %s", b)
	}
}
