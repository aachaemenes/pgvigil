package collect

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// planRowText is every text a plan row stores (its query, its plan_text, its JSON form), in one string for a search.
func planRowText(r Row) string {
	b, _ := json.Marshal(r["plan"])
	return fmt.Sprint(r["query"]) + "\n" + fmt.Sprint(r["plan_text"]) + "\n" + string(b)
}

// TestPlanParametersWithheldBesideACutStatement: a plan's parameter list is the sibling of its statement. auto_explain
// logs a parameter's value in full by default, as its own member ("Query Parameters") in a JSON plan and as its own
// line in a text one. So in a plan the settings mask touched - its query or a string of its document changed, or its
// statement holds a set_config call whose argument list holds no string constant, the value then standing in the
// list alone - no value is kept in any column the row stores. A plan the mask did not touch stays byte for byte.
func TestPlanParametersWithheldBesideACutStatement(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cases := []struct{ name, msg, value string }{
		{"JSON, the Query Text cut and its Query Parameters member", "duration: 1.000 ms  plan:\n{\n" +
			"  \"Query Text\": \"SELECT set_config('app.api_token', $1, false)\",\n" +
			"  \"Query Parameters\": \"$1 = 'Pk1qp'\",\n" +
			"  \"Plan\": {\"Node Type\": \"Result\", \"Startup Cost\": 0.00, \"Total Cost\": 0.01, \"Plan Rows\": 1, \"Plan Width\": 32}\n}", "Pk1qp"},
		{"JSON, set_config with no string constant and its Query Parameters member", "duration: 1.000 ms  plan:\n{\n" +
			"  \"Query Text\": \"SELECT set_config($1, $2, false)\",\n" +
			"  \"Query Parameters\": \"$1 = 'app.api_token', $2 = 'Pk2qp'\",\n" +
			"  \"Plan\": {\"Node Type\": \"Result\", \"Startup Cost\": 0.00, \"Total Cost\": 0.01, \"Plan Rows\": 1, \"Plan Width\": 32}\n}", "Pk2qp"},
		{"text, set_config with no string constant and its Query Parameters line", "duration: 1.000 ms  plan:\n" +
			"Query Text: SELECT set_config($1, $2, false)\n" +
			"Query Parameters: $1 = 'app.api_token', $2 = 'Pk2qpt'\n" +
			"Result  (cost=0.00..0.01 rows=1 width=32)", "Pk2qpt"},
		{"JSON VERBOSE, an UPDATE's SET of a covered column and the constant in a scan's Output", "duration: 1.000 ms  plan:\n{\n" +
			"  \"Query Text\": \"UPDATE cfg SET api_key = 'Pk3out'\",\n" +
			"  \"Plan\": {\"Node Type\": \"ModifyTable\", \"Operation\": \"Update\", \"Relation Name\": \"cfg\", \"Schema\": \"public\", \"Alias\": \"cfg\",\n" +
			"    \"Plans\": [{\"Node Type\": \"Seq Scan\", \"Parent Relationship\": \"Outer\", \"Relation Name\": \"cfg\", \"Schema\": \"public\", \"Alias\": \"cfg\",\n" +
			"      \"Output\": [\"'Pk3out'::text\", \"ctid\"]}]}\n}", "Pk3out"},
		{"JSON, a member on neither list in a touched plan", "duration: 1.000 ms  plan:\n{\n" +
			"  \"Query Text\": \"SET app.api_token = 'Pk5q'\",\n" +
			"  \"Plan\": {\"Node Type\": \"Result\", \"A Member Not Read\": \"Pk5new\", \"Plan Rows\": 1}\n}", "Pk5new"},
	}
	for _, c := range cases {
		p, ok := plans.FromLogMessage(at, "app", "u", c.msg)
		if !ok {
			t.Fatalf("PLANPARAMS %s: the log message did not build a plan", c.name)
		}
		r := p.Map()
		if !strings.Contains(planRowText(r), c.value) {
			t.Fatalf("PLANPARAMS %s: the plan row holds no %q before the mask: the row proves nothing", c.name, c.value)
		}
		applySettingsMask([]Row{r}, "on")
		if got := planRowText(r); strings.Contains(got, c.value) {
			t.Errorf("PLANPARAMS %s: red - %q stands after the mask: %.300q", c.name, c.value, got)
		}
		if f, _ := r["format"].(string); f == "json" {
			if pt, _ := r["plan_text"].(string); !json.Valid([]byte(pt)) {
				t.Errorf("PLANPARAMS %s: red - plan_text is no valid JSON document: %.200q", c.name, pt)
			}
		}
	}
	// the names a plan prints from the catalog and from explain.c's own words stay in a touched plan
	p, _ := plans.FromLogMessage(at, "app", "u", cases[3].msg)
	r := p.Map()
	applySettingsMask([]Row{r}, "on")
	for _, keep := range []string{`"Node Type": "ModifyTable"`, `"Node Type": "Seq Scan"`, `"Relation Name": "cfg"`, `"Operation": "Update"`, `"Parent Relationship": "Outer"`} {
		if pt, _ := r["plan_text"].(string); !strings.Contains(pt, keep) {
			t.Errorf("PLANPARAMS keep: red - %s is gone from a touched plan: %.300q", keep, pt)
		}
	}
	// a plan the mask does not touch is stored byte for byte
	plain := "duration: 1.000 ms  plan:\n{\n  \"Query Text\": \"SELECT name FROM t WHERE id = 7\",\n" +
		"  \"Plan\": {\"Node Type\": \"Seq Scan\", \"Relation Name\": \"t\", \"Alias\": \"t\", \"Filter\": \"(id = 7)\", \"Output\": [\"name\"]}\n}"
	p, _ = plans.FromLogMessage(at, "app", "u", plain)
	r = p.Map()
	before := planRowText(r)
	applySettingsMask([]Row{r}, "on")
	if after := planRowText(r); after != before {
		t.Errorf("PLANPARAMS untouched: red - a plan the mask does not touch changed:\n%.300q\n%.300q", before, after)
	}
}

// TestExplainDoorFilterWithheldBesideACutQuery: serve's Explain door stores a JSON plan with no Query Text member. When
// the door's query is cut, a constant the plan repeats in a condition no head stands in (a Filter) is not kept.
func TestExplainDoorFilterWithheldBesideACutQuery(t *testing.T) {
	q := "SELECT set_config('app.api_token', 'Pk4f', false), x FROM t WHERE y = 'Pk4f'"
	doc := `[{"Plan": {"Node Type": "Seq Scan", "Relation Name": "t", "Alias": "t", "Filter": "(y = 'Pk4f'::text)"}}]`
	r := plans.Build(plans.Explained, time.Date(2026, 12, 6, 12, 0, 0, 123456789, time.UTC), "", "app", q, doc)
	if !strings.Contains(string(r.Plan)+r.PlanText, "Pk4f") {
		t.Fatalf("EXPLAINFILTER: the door's row holds no value before the mask: the row proves nothing")
	}
	MaskPlanSettings(&r)
	if got := r.Query + "\n" + r.PlanText + "\n" + string(r.Plan); strings.Contains(got, "Pk4f") {
		t.Errorf("EXPLAINFILTER: red - the value stands after the mask: %.300q", got)
	}
	if !strings.Contains(r.PlanText, `"Relation Name"`) || !strings.Contains(r.PlanText, `"t"`) {
		t.Errorf("EXPLAINFILTER: red - the relation's name is gone: %.300q", r.PlanText)
	}
}

// TestLogEventParametersWithheldBesideACutStatement: a log event's DETAIL that opens 'parameters:' is the list of the
// values bound to its statement. It is withheld whole when the statement's text was changed by the settings mask, and
// when the statement holds a set_config call whose argument list holds no string constant. A plan the server logged as
// an event (its statement the plan as written) keeps no Query Parameters value in that case either.
func TestLogEventParametersWithheldBesideACutStatement(t *testing.T) {
	cases := []struct{ name, statement, detail, value string }{
		{"a statement the mask cut", "SELECT set_config('app.api_token', $1, false)", "parameters: $1 = 'Pk7e'", "Pk7e"},
		{"set_config with no string constant", "SELECT set_config($1, $2, false)", "parameters: $1 = 'app.api_token', $2 = 'Pk7d'", "Pk7d"},
		{"a JSON plan as an event", "{\n  \"Query Text\": \"SELECT set_config($1, $2, false)\",\n  \"Query Parameters\": \"$1 = 'app.api_token', $2 = 'Pk8j'\",\n  \"Plan\": {\"Node Type\": \"Result\"}\n}", "", "Pk8j"},
		{"a text plan as an event", "Query Text: SELECT set_config($1, $2, false)\nQuery Parameters: $1 = 'app.api_token', $2 = 'Pk8t'\nResult  (cost=0.00..0.01 rows=1 width=32)", "", "Pk8t"},
	}
	for _, c := range cases {
		r := Row{"kind": "event", "kind_of": "statement", "statement": c.statement}
		if c.detail != "" {
			r["detail"] = c.detail
		}
		if strings.HasPrefix(c.name, "a ") && strings.Contains(c.name, "plan as an event") {
			r["kind_of"] = "plan"
		}
		applySettingsMask([]Row{r}, "on")
		if got := fmt.Sprint(r["statement"]) + "\n" + fmt.Sprint(r["detail"]); strings.Contains(got, c.value) {
			t.Errorf("EVENTPARAMS %s: red - %q stands after the mask: %.300q", c.name, c.value, got)
		}
	}
	// a parameter list beside a statement the mask does not touch is kept
	r := Row{"kind": "event", "kind_of": "statement", "statement": "SELECT name FROM t WHERE id = $1", "detail": "parameters: $1 = '7'"}
	applySettingsMask([]Row{r}, "on")
	if r["detail"] != "parameters: $1 = '7'" {
		t.Errorf("EVENTPARAMS untouched: red - a parameter list beside an untouched statement changed: %q", r["detail"])
	}
}
