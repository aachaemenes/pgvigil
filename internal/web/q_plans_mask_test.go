package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/actions"
	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/plans"
)

// TestExplainDoorsKeepNoPassword: what the two EXPLAIN doors store and log - the audit row's statement and detail,
// serve's log lines, the stored plan - holds no password the operator's statement carries, under every query_text
// policy, and the server's message keeps the words the masked statement still shows.
func TestExplainDoorsKeepNoPassword(t *testing.T) {
	const value = "Pw15door"
	stmt := `SELECT * FROM app_orders WHERE id = 'host=h password=` + value + `'::int`
	for _, c := range []struct{ detail, keeps string }{
		{`EXPLAIN ANALYZE failed: ERROR: invalid input syntax for type integer: "host=h password=` + value + `" (SQLSTATE 22P02)`, "invalid input syntax for type integer"},
		{`EXPLAIN ANALYZE failed: ERROR: relation "app_orders" does not exist (SQLSTATE 42P01)`, `relation "app_orders" does not exist`},
		{`EXPLAIN ANALYZE failed: FEHLER: ungültige Eingabesyntax für Typ integer: „host=h password=` + value + `“`, "<masked>"},
	} {
		for _, mode := range []string{"full", "normalized", "none"} {
			row, res := explainAudited(time.Now(), actions.ExplainRequest{Statement: stmt}, actions.Result{Outcome: actions.Failed, Detail: c.detail}, mode, true)
			logged := res.Detail
			b, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), value) || strings.Contains(logged, value) {
				t.Errorf("%s: the value stands: %s | %s", mode, b, logged)
			}
			if !strings.Contains(logged, c.keeps) {
				t.Errorf("%s: the detail lost %q: %q", mode, c.keeps, logged)
			}
		}
		var out bytes.Buffer
		logExplain(slog.New(slog.NewTextHandler(&out, nil)), "pg1", "app", "dba", stmt, "full", true, errors.New(c.detail))
		if strings.Contains(out.String(), value) {
			t.Errorf("serve's log line holds the value: %s", out.String())
		}
	}
	plan := `[{"Plan": {"Node Type": "Seq Scan", "Relation Name": "users", "Filter": "(password = 'kept filter'::text)"}, "Query Text": "ignored"}]`
	for _, mode := range []string{"full", "normalized"} {
		row := plans.Build(plans.Explained, time.Now(), "", "app", `SELECT dblink_connect('host=h password=`+value+`')`, plan)
		if !collect.PlanToStore(&row, mode, true) {
			t.Fatalf("%s keeps no plan", mode)
		}
		b, _ := json.Marshal(row)
		if strings.Contains(string(b), value) {
			t.Errorf("%s: the stored plan holds the value: %s", mode, b)
		}
		if !strings.Contains(string(b), "Seq Scan") || !strings.Contains(string(b), "users") {
			t.Errorf("%s: the plan lost its nodes: %s", mode, b)
		}
	}
}
