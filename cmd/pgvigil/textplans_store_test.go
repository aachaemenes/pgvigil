package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// tpLit is the constant the planted plans carry, made of parts so no literal here holds it whole.
const tpLit = "(0," + "1)"

// tpPlant stores one text-format plan and one JSON plan of the instance as v0.3.1 stored them under normalized: the text
// plan holds pg_store_plans' 'Tid Cond' line with its constant (v0.3.1's line mask knew only explain's 'TID Cond'), with
// the JSON form v0.3.1's parse gave beside it - keyed by the line's own label, 'Tid Cond', which v0.3.1's JSON mask
// did not know either; the JSON plan's constant was masked at capture.
func tpPlant(ctx context.Context, t *testing.T, conn *pgx.Conn, id int) {
	t.Helper()
	tpPlantText(ctx, t, conn, id, 1)
	masked := `[{"Plan": {"Node Type": "Seq Scan", "Relation Name": "t", "Filter": "(b = $1)"}}]`
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.plans (instance_id, plan_key, source, first_seen, captured_at, queryid, planid, datname,
	    query, format, plan_text, plan)
	  VALUES ($1, 'psp:2:2', 'pg_store_plans', now(), now(), 2, 2, 'app', 'SELECT a FROM t WHERE b = $1', 'json', $2, $3::jsonb)`,
		id, masked, masked); err != nil {
		t.Fatal(err)
	}
}

// tpPlantText stores one text-format plan with the constant, its key psp:<n>:<n> (a collector that runs on stores
// another under a new key).
func tpPlantText(ctx context.Context, t *testing.T, conn *pgx.Conn, id, n int) {
	t.Helper()
	text := "Tid Scan on t  (cost=0.00..4.01 rows=1 width=4)\n  Tid Cond: (ctid = '" + tpLit + "'::tid)"
	parsed := `[{"Plan": {"Node Type": "Tid Scan", "Relation Name": "t", "Tid Cond": "(ctid = '` + tpLit + `'::tid)"}}]`
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.plans (instance_id, plan_key, source, first_seen, captured_at, queryid, planid, datname,
	    query, format, plan_text, plan)
	  VALUES ($1, $2, 'pg_store_plans', now(), now(), $3, $3, 'app', 'SELECT a FROM t WHERE ctid = $1', 'text', $4, $5::jsonb)`,
		id, fmt.Sprintf("psp:%d:%d", n, n), int64(n), text, parsed); err != nil {
		t.Fatal(err)
	}
}

// tpCounts is the instance's stored plans by format, and how many still hold the planted constant anywhere.
func tpCounts(ctx context.Context, t *testing.T, conn *pgx.Conn, id int) (textPlans, jsonPlans, readable int) {
	t.Helper()
	if err := conn.QueryRow(ctx, `SELECT count(*) FILTER (WHERE format = 'text'), count(*) FILTER (WHERE format = 'json'),
	       count(*) FILTER (WHERE strpos(plan_text, $2) > 0 OR strpos(coalesce(plan::text, ''), $2) > 0)
	  FROM pgvigil.plans WHERE instance_id = $1`, id, tpLit).Scan(&textPlans, &jsonPlans, &readable); err != nil {
		t.Fatal(err)
	}
	return
}

// TestMigrateDropsTextPlansUnderNormalized: v0.3.2 keeps no text-format plan under normalized, and the text plans v0.3.1
// stored under it may hold constants no reading of their lines can find. So migrate removes each text-format plan of an
// instance whose stored text is to be in the normalized form wherever one stands, whatever its record says, before any
// pass reads its lines, and records normalized. Under full and none the same
// plan is kept whole; a JSON plan under normalized is kept; a second migrate removes nothing more; a later move of an
// instance from full to normalized removes its text plans then.
func TestMigrateDropsTextPlansUnderNormalized(t *testing.T) {
	a, b, c := gateName("tpn"), gateName("tpf"), gateName("tpx")
	ctx, r, conn, dsn, ids := gateStore(t, a, b, c)
	for _, n := range []string{a, b, c} {
		tpPlant(ctx, t, conn, ids[n])
		t.Cleanup(func() {
			_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.instance_text_settings WHERE instance_id = $1`, ids[n])
		})
	}
	file := append(append(named("normalized", "on", a), named("full", "on", b)...), named("none", "on", c)...)
	var out bytes.Buffer
	if err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "full", MaskSettings: "on", Instances: file}); err != nil {
		t.Fatalf("TP: migrate failed: %v", err)
	}
	if tp, jp, rd := tpCounts(ctx, t, conn, ids[a]); tp != 0 || jp != 1 || rd != 0 {
		t.Errorf("TP normalized: red - after migrate %d text plans, %d JSON plans, %d holding the constant; want 0, 1, 0", tp, jp, rd)
	}
	if !strings.Contains(out.String(), "text plans "+a+": 1 removed") {
		t.Errorf("TP normalized: red - migrate printed no 'text plans %s: 1 removed' line; out %q", a, out.String())
	}
	for _, n := range []string{b, c} {
		if tp, jp, rd := tpCounts(ctx, t, conn, ids[n]); tp != 1 || jp != 1 || rd != 1 {
			t.Errorf("TP %s: red - after migrate %d text plans, %d JSON plans, %d holding the constant; want 1, 1, 1 (kept whole)", n, tp, jp, rd)
		}
		if strings.Contains(out.String(), "text plans "+n+":") {
			t.Errorf("TP %s: red - migrate printed a text plans line for an instance not under normalized; out %q", n, out.String())
		}
	}
	// a second migrate removes nothing more: no text plan stands
	out.Reset()
	if err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "full", MaskSettings: "on", Instances: file}); err != nil {
		t.Fatalf("TP: the second migrate failed: %v", err)
	}
	if tp, jp, _ := tpCounts(ctx, t, conn, ids[a]); tp != 0 || jp != 1 {
		t.Errorf("TP second migrate: red - %d text plans, %d JSON plans; want 0, 1", tp, jp)
	}
	if strings.Contains(out.String(), "text plans "+a+":") {
		t.Errorf("TP second migrate: red - a text plans pass ran again for %s; out %q", a, out.String())
	}
	// a collector still running through migrate (the -no-start upgrade's previous binary) stores a text plan again under
	// a new key after the drop, the record already normalized: run is refused for the instance, and the next migrate
	// removes it - migrate picks by what is stored, not by the record
	tpPlantText(ctx, t, conn, ids[a], 3)
	if err := storeReady(ctx, r, file); err == nil || !strings.Contains(err.Error(), a) || !strings.Contains(err.Error(), "pgvigil migrate") {
		t.Errorf("TP stored again: red - run admitted %s with a text plan standing under normalized (err %v), want it refused with 'pgvigil migrate'", a, err)
	} else {
		t.Logf("TP stored again: run refused: %v", err)
	}
	out.Reset()
	if err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "full", MaskSettings: "on", Instances: file}); err != nil {
		t.Fatalf("TP: the migrate after a text plan stored again failed: %v", err)
	}
	if tp, jp, rd := tpCounts(ctx, t, conn, ids[a]); tp != 0 || jp != 1 || rd != 0 || !strings.Contains(out.String(), "text plans "+a+": 1 removed") {
		t.Errorf("TP stored again: red - after the next migrate %d text plans, %d JSON plans, %d holding the constant, out %q; want 0, 1, 0 and 'text plans %s: 1 removed'",
			tp, jp, rd, out.String(), a)
	}
	if err := storeReady(ctx, r, file); err != nil {
		t.Errorf("TP stored again: red - run refused after the migrate that removed it: %v", err)
	}
	// the instance under full moves to normalized: its text plans go at that migrate
	out.Reset()
	moved := append(append(named("normalized", "on", a), named("normalized", "on", b)...), named("none", "on", c)...)
	if err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "full", MaskSettings: "on", Instances: moved}); err != nil {
		t.Fatalf("TP: the migrate after the move failed: %v", err)
	}
	if tp, jp, rd := tpCounts(ctx, t, conn, ids[b]); tp != 0 || jp != 1 || rd != 0 {
		t.Errorf("TP full -> normalized: red - %d text plans, %d JSON plans, %d holding the constant; want 0, 1, 0", tp, jp, rd)
	}
	t.Logf("TP: out %q", out.String())
}

// TestDoorKeepsNoNormalizedRecordOverTextPlans: an instance first seen after the upgrade whose first run stored text
// plans under full, then moved to normalized with no migrate: the collector's door refuses run for it and writes no
// 'normalized' record over its text plans, and the next migrate removes them.
func TestDoorKeepsNoNormalizedRecordOverTextPlans(t *testing.T) {
	ctx, r, conn, dsn, _ := gateStore(t)
	n := gateName("tpdoor")
	id, err := r.EnsureInstance(ctx, n, "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id) })
	tpPlant(ctx, t, conn, id)
	file := named("normalized", "on", n)
	if err := storeReady(ctx, r, file); err == nil || !strings.Contains(err.Error(), n) || !strings.Contains(err.Error(), "pgvigil migrate") {
		t.Errorf("TPDOOR: red - run admitted %s with a text plan standing under normalized (err %v), want it refused with 'pgvigil migrate'", n, err)
	} else {
		t.Logf("TPDOOR: run refused: %v", err)
	}
	var recs int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.instance_text_settings WHERE instance_id = $1 AND query_text = 'normalized'`, id).Scan(&recs); err != nil {
		t.Fatal(err)
	}
	if recs != 0 {
		t.Errorf("TPDOOR: red - the door wrote a 'normalized' record over a text plan (%d rows), want none", recs)
	}
	var out bytes.Buffer
	if err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "full", MaskSettings: "on", Instances: file}); err != nil {
		t.Fatalf("TPDOOR: migrate failed: %v", err)
	}
	if tp, jp, rd := tpCounts(ctx, t, conn, id); tp != 0 || jp != 1 || rd != 0 || !strings.Contains(out.String(), "text plans "+n+": 1 removed") {
		t.Errorf("TPDOOR: red - after migrate %d text plans, %d JSON plans, %d holding the constant, out %q; want 0, 1, 0 and 'text plans %s: 1 removed'",
			tp, jp, rd, out.String(), n)
	}
	if err := storeReady(ctx, r, file); err != nil {
		t.Errorf("TPDOOR: red - run refused after the migrate that removed them: %v", err)
	}
}
