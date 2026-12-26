package collect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/plans"
)

// planOfFilter is a plan, in both formats, whose one Filter compares a column with the literal lit as the server prints it.
func planOfFilter(format, lit string) plans.Row {
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	cond := "(note = " + lit + "::text)"
	if format == "text" {
		return plans.Build(plans.PgStorePlans, at, "", "app", "SELECT 1", "Seq Scan on t  (cost=0.00..1.01 rows=1 width=32)\n  Filter: "+cond+"\n  Buffers: shared hit=1")
	}
	b, _ := json.Marshal([]any{map[string]any{"Plan": map[string]any{"Node Type": "Seq Scan", "Relation Name": "t", "Filter": cond}}})
	return plans.Build(plans.PgStorePlans, at, "", "app", "SELECT 1", string(b))
}

// TestPlanPasswordForms: every form of the password table, standing in a plan's condition as the server prints it, leaves
// no value in the plan's text or its JSON; what stands around the literal stays, and a second pass changes nothing.
func TestPlanPasswordForms(t *testing.T) {
	forms := append(pwdForms(), pwdForm{name: "an E'' value with an escaped quote", text: `ALTER ROLE r PASSWORD E'foo\'Pf1tail'`, secret: "Pf1tail"})
	n, red := 0, 0
	for _, f := range forms {
		if f.secret == "" {
			continue
		}
		lit := "'" + strings.ReplaceAll(f.text, "'", "''") + "'"
		if strings.Contains(f.text, `\`) {
			lit = "E'" + strings.NewReplacer(`\`, `\\`, "'", "''").Replace(f.text) + "'"
		}
		for _, format := range []string{"text", "json"} {
			n++
			r := planOfFilter(format, lit)
			maskPlanPasswords(&r)
			var doc any
			if err := json.Unmarshal(r.Plan, &doc); err != nil {
				t.Fatalf("PLANFORMS %s, %s: the plan does not read: %v", f.name, format, err)
			}
			filter := findFilter(doc)
			if strings.Contains(r.PlanText, f.secret) || strings.Contains(filter, f.secret) {
				red++
				t.Errorf("PLANFORMS: red - %s, %s keeps its value: %q; %q", f.name, format, r.PlanText, filter)
			}
			if !strings.HasPrefix(filter, "(note = ") || !strings.HasSuffix(filter, "::text)") {
				t.Errorf("PLANFORMS: red - %s, %s: the text around the literal is gone: %q", f.name, format, filter)
			}
			again := r
			again.Plan = append(json.RawMessage(nil), r.Plan...)
			if remaskPlan(&again) {
				t.Errorf("PLANFORMS: red - %s, %s: a second pass changes it: %q to %q", f.name, format, r.PlanText, again.PlanText)
			}
		}
	}
	t.Logf("PLANFORMS %d plans, %d readable", n, red)
}

// TestCutJSONPlanKeepsNoPassword: a JSON plan cut before its end, which does not read as JSON, keeps no password a
// condition holds inside a JSON string.
func TestCutJSONPlanKeepsNoPassword(t *testing.T) {
	r := plans.Row{Source: plans.PgStorePlans, Format: "json", PlanText: `[{"Plan":{"Node Type":"Seq Scan","Filter":"(note = 'ALTER ROLE r PASSWORD $$Cj1v$$'::text)"`}
	maskPlanPasswords(&r)
	if strings.Contains(r.PlanText, "Cj1v") || !strings.Contains(r.PlanText, "Seq Scan") {
		t.Errorf("PLANCUT: red - %q", r.PlanText)
	}
}

// remaskPlan runs the mask over r again: true when its query, text or JSON changed.
func remaskPlan(r *plans.Row) bool {
	q, pt, p := r.Query, r.PlanText, string(r.Plan)
	maskPlanPasswords(r)
	return r.Query != q || r.PlanText != pt || string(r.Plan) != p
}

// TestStoredPlanTakesTheReadsMask (PGVIGIL_REPO_DSN): a plan an earlier release stored with a password inside a literal, its
// instance's password pass recorded done, is masked by migrate's rewrite under each mask_settings; the plan beside it
// stays, and a second rewrite changes nothing.
func TestStoredPlanTakesTheReadsMask(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "plan-remask")
	const secret = "Rp1stored"
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.plans WHERE instance_id = $1`, id) })
	for _, ms := range []string{"on", "off"} {
		if _, err := conn.Exec(ctx, `DELETE FROM pgvigil.plans WHERE instance_id = $1`, id); err != nil {
			t.Fatal(err)
		}
		bad := planOfFilter("json", `'ALTER ROLE r PASSWORD $$`+secret+`$$'`)
		good := planOfFilter("json", `'nothing here'`)
		for i, r := range []plans.Row{bad, good} {
			if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.plans (instance_id, plan_key, source, first_seen, captured_at, datname, query, format, plan_text, plan)
			  VALUES ($1, $2, 'pg_store_plans', now(), now(), 'app', $3, 'json', $4, $5::jsonb)`, id, r.PlanKey+[]string{"", "b"}[i], r.Query, r.PlanText, string(r.Plan)); err != nil {
				t.Fatal(err)
			}
		}
		in := config.Instance{Name: "plan-remask", QueryText: "full", MaskSettings: ms}
		w, err := RewriteStored(ctx, conn, id, in)
		if err != nil {
			t.Fatal(err)
		}
		var keys string
		if err := conn.QueryRow(ctx, `SELECT string_agg(plan_key, ' ' ORDER BY plan_id) FROM pgvigil.plans WHERE instance_id = $1`, id).Scan(&keys); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(keys, bad.PlanKey) || !strings.Contains(keys, good.PlanKey+"b") {
			t.Errorf("PLANREMASK mask_settings %s: red - the keys are %q; want the masked plan's made again, the other's (%sb) as it was", ms, keys, good.PlanKey)
		}
		var held, kept int
		if err := conn.QueryRow(ctx, `SELECT count(*) FILTER (WHERE strpos(plan_text || plan::text, $2) > 0), count(*) FILTER (WHERE strpos(plan_text, 'nothing here') > 0)
		  FROM pgvigil.plans WHERE instance_id = $1`, id, secret).Scan(&held, &kept); err != nil {
			t.Fatal(err)
		}
		if held != 0 || kept != 1 || w.Plans != 1 {
			t.Errorf("PLANREMASK mask_settings %s: red - %d plans hold the password, %d of 1 kept, %d counted; want 0, 1, 1", ms, held, kept, w.Plans)
		}
		if again, err := RewriteStored(ctx, conn, id, in); err != nil || again.Plans != 0 {
			t.Errorf("PLANREMASK mask_settings %s: red - a second rewrite changed %d plans (%v), want 0", ms, again.Plans, err)
		}
	}
}

// findFilter is the first Filter in a decoded plan.
func findFilter(v any) string {
	switch x := v.(type) {
	case map[string]any:
		if s, ok := x["Filter"].(string); ok {
			return s
		}
		for _, e := range x {
			if s := findFilter(e); s != "" {
				return s
			}
		}
	case []any:
		for _, e := range x {
			if s := findFilter(e); s != "" {
				return s
			}
		}
	}
	return ""
}

// TestPlansWithNoValueStay: the mask changes no plan that holds no password - each plan the plans package keeps as a
// server wrote it, and conditions with quotes of every kind.
func TestPlansWithNoValueStay(t *testing.T) {
	files, err := filepath.Glob("../plans/testdata/*.*")
	if err != nil || len(files) < 20 {
		t.Fatalf("PLANSTAY: %d plan files, %v", len(files), err)
	}
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	var rows []plans.Row
	names := []string{}
	for _, f := range files {
		if e := filepath.Ext(f); (e != ".json" && e != ".txt") || filepath.Base(f) == "shapes.txt" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		rows, names = append(rows, plans.Build(plans.PgStorePlans, at, "", "app", "SELECT 1", string(b))), append(names, filepath.Base(f))
	}
	for _, lit := range []string{`'it''s a key'`, `'{"token": "x"}'`, `E'a\\b''c'`, `'"'`, `''`, `'2026-12-25 00:00:00+00'`, `'%pass%'`, `'O''Brien, 5''10"'`} {
		for _, format := range []string{"text", "json"} {
			rows, names = append(rows, planOfFilter(format, lit)), append(names, format+" "+lit)
		}
	}
	changed := 0
	for i, r := range rows {
		was, plan := r.PlanText, string(r.Plan)
		if remaskPlan(&r) {
			changed++
			t.Errorf("PLANSTAY: red - %s changed: %q to %q; %s to %s", names[i], was, r.PlanText, plan, r.Plan)
		}
	}
	t.Logf("PLANSTAY %d plans, %d changed", len(rows), changed)
}
