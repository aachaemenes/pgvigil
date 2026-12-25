package plans

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestKeepKeysHoldNoExpression: a member listed as a name kept in a withheld plan is never one the normalizer treats as
// an expression (exprKeys): the two lists share no key.
func TestKeepKeysHoldNoExpression(t *testing.T) {
	for k := range keepKeys {
		if exprKeys[k] {
			t.Errorf("KEEPKEYS: red - %q is both kept by name and read as an expression", k)
		}
	}
}

// TestKeepOnlyWithholdsEveryValueButTheNames: KeepOnly keeps the listed names, passes Query Text through its function,
// keeps numbers, booleans and the structure, and replaces every other string - a list's elements and a member no list
// names among them - by the mark.
func TestKeepOnlyWithholdsEveryValueButTheNames(t *testing.T) {
	doc := `[{"Query Text": "Q", "Query Parameters": "$1 = 'Kv1'", "Plan": {"Node Type": "Seq Scan", "Relation Name": "t",
	"Alias": "t", "Filter": "(y = 'Kv2'::text)", "Output": ["'Kv3'::text", "ctid"], "A Member Not Read": "Kv4",
	"Plan Rows": 1, "Parallel Aware": false, "Sort Methods Used": ["quicksort"],
	"Plans": [{"Node Type": "Result", "Settings": {"work_mem": "Kv5"}}]}}]`
	var v any
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatal(err)
	}
	if !KeepOnly(v, "<m>", func(s string) string { return s + "!" }) {
		t.Fatal("KEEPONLY: red - nothing changed")
	}
	b, _ := json.Marshal(v)
	got := string(b)
	for _, gone := range []string{"Kv1", "Kv2", "Kv3", "Kv4", "Kv5", "ctid"} {
		if strings.Contains(got, gone) {
			t.Errorf("KEEPONLY: red - %q stands: %s", gone, got)
		}
	}
	for _, kept := range []string{`"Node Type":"Seq Scan"`, `"Relation Name":"t"`, `"Alias":"t"`, `"Plan Rows":1`,
		`"Parallel Aware":false`, `"Sort Methods Used":["quicksort"]`, `"Query Text":"Q!"`, `"Node Type":"Result"`} {
		if !strings.Contains(got, kept) {
			t.Errorf("KEEPONLY: red - %s is gone: %s", kept, got)
		}
	}
}
