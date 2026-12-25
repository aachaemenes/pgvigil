package collect

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// TestJSONPlanMaskedInsideTheDocument (PGVIGIL_REPO_DSN): two JSON-format auto_explain plans of one second whose Query
// Text opens with a covered SET and whose nodes differ, read from the log (plans.FromLogMessage), masked by the rows'
// step under mask_settings on and imported: TWO plans rows, each plan_text a valid JSON document the page's own reader
// (plans.NormalizeJSON) takes, its nodes kept, no byte of either value stored. The mask runs on each string value
// inside the document - the cut goes to that string's end, never across the document - and the digest is made over it.
func TestJSONPlanMaskedInsideTheDocument(t *testing.T) {
	ctx, r, conn, id := storeForRows(t, "settext-jsonplan")
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	msg := func(val, cost string) string {
		return "duration: 1.000 ms  plan:\n{\n  \"Query Text\": \"SET app.tenant_key = '" + val + "'; SELECT 1\",\n" +
			"  \"Plan\": {\"Node Type\": \"Result\", \"Startup Cost\": 0.00, \"Total Cost\": " + cost + ", \"Plan Rows\": 1, \"Plan Width\": 4}\n}"
	}
	var rows []Row
	for _, c := range [][2]string{{"pgvjp1", "0.01"}, {"pgvjp2", "0.02"}} {
		p, ok := plans.FromLogMessage(at, "app", "u", msg(c[0], c[1]))
		if !ok || p.Format != "json" {
			t.Fatalf("JSONPLAN: the log message did not build a JSON plan (%v %q)", ok, p.Format)
		}
		rows = append(rows, p.Map())
	}
	applySettingsMask(rows, "on")
	if err := r.Import(ctx, id, "plans", at, rows); err != nil {
		t.Fatal(err)
	}
	rs, err := conn.Query(ctx, `SELECT plan_text, coalesce(query, '') FROM pgvigil.plans WHERE instance_id = $1`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	n := 0
	for rs.Next() {
		var pt, q string
		if err := rs.Scan(&pt, &q); err != nil {
			t.Fatal(err)
		}
		n++
		if strings.Contains(pt, "pgvjp") || strings.Contains(q, "pgvjp") {
			t.Errorf("JSONPLAN: red - a value stands: plan_text %.120q, query %q", pt, q)
		}
		if !json.Valid([]byte(pt)) {
			t.Errorf("JSONPLAN: red - plan_text is no valid JSON document: %.160q", pt)
		} else if _, err := plans.NormalizeJSON([]byte(pt)); err != nil {
			t.Errorf("JSONPLAN: red - the page's reader refuses plan_text: %v", err)
		}
		if !strings.Contains(pt, "Total Cost") {
			t.Errorf("JSONPLAN: red - plan_text lost its nodes: %.160q", pt)
		}
	}
	if n != 2 {
		t.Errorf("JSONPLAN: red - %d plans rows, want TWO (their nodes differ)", n)
	}
}
