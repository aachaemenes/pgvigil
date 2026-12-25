package collect

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// storePlansPwPlan is a text plan in pg_store_plans' default format whose Filter line (and, with its verbose setting
// on, Output line) quotes a statement's literal that holds a connection pair.
const storePlansPwPlan = "Seq Scan on t41  (cost=0.00..25.88 rows=6 width=36)\n" +
	"  Output: id, note, 'host=h password=Ex41so'::text\n" +
	"  Filter: (note = 'host=h password=Ex41sp'::text)"

// storePlansPwJSON is the same plan with pg_store_plans.plan_format set to json.
const storePlansPwJSON = `{"Plan": {"Node Type": "Seq Scan", "Relation Name": "t41", "Startup Cost": 0.00, "Total Cost": 25.88, ` +
	`"Plan Rows": 6, "Plan Width": 36, "Output": ["id", "note", "'host=h password=Ex41so'::text"], ` +
	`"Filter": "(note = 'host=h password=Ex41sp'::text)"}}`

// TestStorePlansRowTakesThePasswordMask: a pg_store_plans plan whose Filter and Output lines quote a password is
// stored with no password (storePlanRow: the stored plans' password mask before the policy), a text plan under full, a
// JSON plan under full and under normalized; under normalized no text plan is stored at all, whatever it holds. A plan
// that holds no password is stored as the policy alone stores it. Red before the read took the password mask: under
// full the policy keeps the plan's text as the server gave it.
func TestStorePlansRowTakesThePasswordMask(t *testing.T) {
	at := time.Unix(100, 0)
	for _, c := range []struct{ mode, format, plan string }{
		{"", "text", storePlansPwPlan}, {"full", "text", storePlansPwPlan}, {"normalized", "text", storePlansPwPlan},
		{"full", "json", storePlansPwJSON}, {"normalized", "json", storePlansPwJSON},
	} {
		mode := c.mode + " " + c.format
		r := plansRow(at, 16384, 10, 42, 7, c.plan, 12, 3456.5, "app", "app_user")
		stored := storePlanRow(&r, c.mode)
		if c.mode == "normalized" && c.format == "text" {
			if stored {
				t.Errorf("STOREPLANSPW %q: red - a text plan is stored under normalized: %.240q", mode, r.PlanText)
			}
			continue
		}
		if !stored {
			t.Errorf("STOREPLANSPW %q: red - the plan was not stored", mode)
			continue
		}
		for _, f := range []struct{ what, v string }{{"query", r.Query}, {"plan text", r.PlanText}, {"plan JSON", string(r.Plan)}} {
			if strings.Contains(f.v, "Ex41s") {
				t.Errorf("STOREPLANSPW %q: red - the stored %s keeps the password: %.240q", mode, f.what, f.v)
			}
		}
		if r.PlanKey != "psp:16384:10:42:7" {
			t.Errorf("STOREPLANSPW %q: red - the plan's key changed to %q", mode, r.PlanKey)
		}
		// the guard: a plan with no password, stored as the policy alone stores it
		plain := strings.NewReplacer("host=h password=Ex41so", "plain note", "host=h password=Ex41sp", "other note").Replace(c.plan)
		g, w := plansRow(at, 1, 1, 1, 1, plain, 1, 1, "app", ""), plansRow(at, 1, 1, 1, 1, plain, 1, 1, "app", "")
		if !storePlanRow(&g, c.mode) || !MaskPlan(&w, c.mode) || g.PlanText != w.PlanText || string(g.Plan) != string(w.Plan) || g.Query != w.Query {
			t.Errorf("STOREPLANSPW %q, a guard: red - a plan with no password is not stored as the policy stores it: %q", mode, g.PlanText)
		}
	}
}

// TestStorePlansMaskOnALabServer (PGVIGIL_LAB_PGSTOREPLANS_DSN: a superuser on a lab server with pg_store_plans in
// shared_preload_libraries; skipped without): a statement whose literal holds a connection pair is run with
// pg_store_plans.verbose on, pg_store_plans' own row is read to show the plan holds the value (its Output or Filter
// line), and the collector's read stores it with no password under full.
func TestStorePlansMaskOnALabServer(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_LAB_PGSTOREPLANS_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_LAB_PGSTOREPLANS_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("STOREPLANSLAB connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, q := range []string{`CREATE EXTENSION IF NOT EXISTS pg_store_plans`, `SET pg_store_plans.verbose = on`,
		`CREATE TABLE IF NOT EXISTS t41 (id int, note text)`, `SELECT pg_store_plans_reset()`,
		`SELECT id, note, 'host=h password=Ex41lo' FROM t41 WHERE note = 'host=h password=Ex41lf'`} {
		if _, err := conn.Exec(ctx, q, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatalf("STOREPLANSLAB %s: %v", q, err)
		}
	}
	var raw string
	if err := conn.QueryRow(ctx, `SELECT coalesce(string_agg(plan, E'\n---\n'), '') FROM pg_store_plans WHERE plan LIKE '%Ex41l%'`).Scan(&raw); err != nil {
		t.Fatalf("STOREPLANSLAB reading pg_store_plans: %v", err)
	}
	t.Logf("STOREPLANSLAB pg_store_plans' plans hold the values %d times (Output %v, Filter %v); the text: %.600q",
		strings.Count(raw, "Ex41l"), strings.Contains(raw, "Ex41lo"), strings.Contains(raw, "Ex41lf"), raw)
	if !strings.Contains(raw, "Ex41l") {
		t.Fatalf("STOREPLANSLAB: no plan of pg_store_plans holds the value: the leg shows nothing")
	}
	rows, err := plansCollector{}.read(ctx, conn, "full")
	if err != nil {
		t.Fatalf("STOREPLANSLAB the collector's read: %v", err)
	}
	n := 0
	for _, r := range rows {
		for k, v := range r {
			if s, ok := v.(string); ok && strings.Contains(s, "Ex41l") {
				t.Errorf("STOREPLANSLAB: red - the stored %s keeps the password: %.240q", k, s)
			}
		}
		if s, _ := r["plan_text"].(string); strings.Contains(s, "t41") {
			n++
			t.Logf("STOREPLANSLAB stored under full: %.600q", s)
		}
	}
	if n == 0 {
		t.Errorf("STOREPLANSLAB: red - the read stored no plan of t41")
	}
}
