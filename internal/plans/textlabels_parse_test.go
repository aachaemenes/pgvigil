package plans

import (
	"strings"
	"testing"
)

// A constant printed over several lines makes later lines that open 'Label: '. Under a label explain's text format
// never writes (textLabelSites: 'Command', 'Join Type', 'Index Name', 'Strategy', 'Scan Direction', 'Sort Space Type'
// and the rest), or under a kept text label in no form explain writes for it ('Cache Mode'), the line is no member of
// the parsed plan; the node line's own members, and a member under a label the text format writes, are made as before.
func TestParsePropOnlyUnderTextLabels(t *testing.T) {
	plan := "Update on public.jobs  (cost=0.15..8.17 rows=0 width=0)\n" +
		"  ->  Seq Scan on public.jobs  (cost=0.00..1.01 rows=1 width=38)\n" +
		"        Output: 'a\n" +
		"        Command: pg_dump --password Fb5v\n" +
		"        Join Type: Pw7jt\n" +
		"        Schema: Pw7sc\n" +
		"        Alias: Pw7al\n" +
		"        Index Name: Pw7ix\n" +
		"        Relation Name: Pw7rn\n" +
		"        Node Type: Pw7nt\n" +
		"        Strategy: Pw7st\n" +
		"        Scan Direction: Pw7sd\n" +
		"        Sort Space Type: Pw7ss\n" +
		"        Cache Mode: Pw7cm\n" +
		"        Filter: x'::text, ctid\n" +
		"        Filter: (id = 1)"
	obj, err := ParseText(plan)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				if k == "Output" { // the constant itself, whole over its lines (planLines): the one place it stands
					continue
				}
				b.WriteString(k + "=")
				walk(e)
				b.WriteString(";")
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case string:
			b.WriteString(x)
		}
	}
	walk(obj)
	got := b.String()
	for _, v := range []string{"Fb5v", "Pw7jt", "Pw7sc", "Pw7al", "Pw7ix", "Pw7rn", "Pw7nt", "Pw7st", "Pw7sd", "Pw7ss", "Pw7cm"} {
		if strings.Contains(got, v) {
			t.Errorf("the parsed plan holds %q, from a later line of a constant: %s", v, got)
		}
	}
	scan := obj["Plan"].(map[string]any)["Plans"].([]any)[0].(map[string]any)
	if scan["Node Type"] != "Seq Scan" || scan["Relation Name"] != "jobs" || scan["Schema"] != "public" || scan["Alias"] != "jobs" {
		t.Errorf("the node line's own members changed: %v", scan)
	}
	if scan["Filter"] != "(id = 1)" {
		t.Errorf("Filter = %v, want the node's own filter, never the constant's later line that opens the same way", scan["Filter"])
	}
}
