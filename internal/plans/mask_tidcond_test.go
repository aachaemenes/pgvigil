package plans

import (
	"strings"
	"testing"
	"time"
)

// pg_store_plans' text writer prints
// a TID condition as 'Tid Cond: ' (pgsp_json_text.c L490) while its JSON names it 'TID Cond' (pgsp_json.c L105,
// explain's key). Under normalized neither form keeps the ctid constant: the text plan is not kept at all (v0.3.2 keeps
// no text-format plan under normalized), and the JSON plan is kept with 'TID Cond' masked.
func TestTidCondKeepsNoConstantUnderNormalized(t *testing.T) {
	lit := "(0," + "1)"
	norm := func(s string) string { return strings.ReplaceAll(s, "'"+lit+"'", "?") }
	text := Build(PgStorePlans, time.Unix(0, 0), "psp:1:1", "db", "SELECT a FROM t WHERE ctid = $1",
		"Tid Scan on t  (cost=0.00..4.01 rows=1 width=4)\n  Tid Cond: (ctid = '"+lit+"'::tid)")
	if kept := Mask(&text, "normalized", norm); kept && (strings.Contains(text.PlanText, lit) || strings.Contains(string(text.Plan), lit)) {
		t.Errorf("TID COND ON v0.3.2, the text form: kept with the constant - text %q, plan %s", text.PlanText, text.Plan)
	} else {
		t.Logf("TID COND ON v0.3.2, the text form: kept %v (text %q)", kept, text.PlanText)
	}
	js := Build(PgStorePlans, time.Unix(0, 0), "psp:2:2", "db", "SELECT a FROM t WHERE ctid = $1",
		`[{"Plan": {"Node Type": "Tid Scan", "Relation Name": "t", "TID Cond": "(ctid = '`+lit+`'::tid)"}}]`)
	if kept := Mask(&js, "normalized", norm); kept && (strings.Contains(js.PlanText, lit) || strings.Contains(string(js.Plan), lit)) {
		t.Errorf("TID COND ON v0.3.2, the JSON form: kept with the constant - %s", js.Plan)
	} else {
		t.Logf("TID COND ON v0.3.2, the JSON form: kept %v (plan %s)", kept, js.Plan)
	}
}
