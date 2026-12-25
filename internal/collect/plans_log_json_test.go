package collect

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// The route README gives an operator who wants plans kept under normalized: auto_explain.log_format = json. A JSON plan
// the log reader finds goes through planRowsFromLog under normalized as one row, its format json, with the constant
// gone from its plan_text, its plan and its query; under full the same row keeps the constant whole. A guard of the
// route as built (the JSON branch of plans.Mask), not a red of a fault.
func TestLogPlanRowsJSONKeptMaskedUnderNormalized(t *testing.T) {
	at := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	lit := "zq-" + "lit"
	js := "{\n  \"Query Text\": \"SELECT * FROM t WHERE note = '" + lit + "'\",\n  \"Plan\": {\n    \"Node Type\": \"Seq Scan\",\n" +
		"    \"Relation Name\": \"t\",\n    \"Filter\": \"(note = '" + lit + "'::text)\"\n  }\n}"
	rows := []Row{{"kind": "event", "kind_of": string(logparse.Plan), "at": at, "duration_ms": 1.5, "datname": "db", "usename": "app", "statement": js}}
	out := planRowsFromLog("serverlog", rows, "normalized")
	if len(out) != 1 {
		t.Fatalf("normalized: %d plan rows from one auto_explain JSON plan, want 1", len(out))
	}
	if f, _ := out[0]["format"].(string); f != "json" {
		t.Errorf("normalized: the row's format is %q, want json", f)
	}
	for _, k := range []string{"plan_text", "query", "plan"} {
		b, _ := json.Marshal(out[0][k])
		if strings.Contains(string(b), lit) {
			t.Errorf("normalized: the row's %s holds the constant: %s", k, b)
		}
		if out[0][k] == nil {
			t.Errorf("normalized: the row has no %s", k)
		}
	}
	full := planRowsFromLog("serverlog", rows, "full")
	if len(full) != 1 {
		t.Fatalf("full: %d plan rows, want 1", len(full))
	}
	if b, _ := json.Marshal(full[0]["plan"]); !strings.Contains(string(b), lit) {
		t.Errorf("full: the row's plan lost the constant: %s", b)
	}
}
