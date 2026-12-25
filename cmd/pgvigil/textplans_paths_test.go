package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
)

// TestMigrateRewriteDropsTextPlans: migrate -rewrite <name> -query-text normalized removes the instance's text-format
// plans as migrate does for a file's instance under normalized, prints the line, and keeps its JSON plan.
func TestMigrateRewriteDropsTextPlans(t *testing.T) {
	a := gateName("tprw")
	ctx, _, conn, dsn, ids := gateStore(t, a)
	tpPlant(ctx, t, conn, ids[a])
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.instance_text_settings WHERE instance_id = $1`, ids[a])
	})
	cfg := &config.Config{QueryText: "full", MaskSettings: "on"}
	cfg.Flags.Rewrite = config.Instance{Name: a, QueryText: "normalized", MaskSettings: "on"}
	var out bytes.Buffer
	if err := rewriteStored(ctx, &out, dsn, cfg); err != nil {
		t.Fatalf("TPRW: migrate -rewrite failed: %v; out %q", err, out.String())
	}
	if tp, jp, rd := tpCounts(ctx, t, conn, ids[a]); tp != 0 || jp != 1 || rd != 0 {
		t.Errorf("TPRW: red - after migrate -rewrite %d text plans, %d JSON plans, %d holding the constant; want 0, 1, 0", tp, jp, rd)
	}
	if !strings.Contains(out.String(), "text plans "+a+": 1 removed") {
		t.Errorf("TPRW: red - migrate -rewrite printed no 'text plans %s: 1 removed' line; out %q", a, out.String())
	}
}

// TestMigrateTextPlansProbeOrDropFails: a failed probe, and a failed drop, end the instance's rewrite there - migrate
// prints 'not rewritten <name>: <the error> - stop its collector ...', writes no record for it and ends with an error
// that names it - and its text plans stand for the next migrate.
func TestMigrateTextPlansProbeOrDropFails(t *testing.T) {
	probe0, drop0 := textPlansStand, dropTextPlans
	t.Cleanup(func() { textPlansStand, dropTextPlans = probe0, drop0 })
	for _, c := range []struct {
		name, err string
		probe     func(context.Context, collect.StoreDB, int) (bool, error)
		drop      func(context.Context, collect.TxConn, int, *collect.RangeStats) (int64, error)
	}{
		{"the probe fails", "tpfail-probe", func(context.Context, collect.StoreDB, int) (bool, error) {
			return false, errors.New("tpfail-probe")
		}, drop0},
		{"the drop fails", "tpfail-drop", probe0, func(context.Context, collect.TxConn, int, *collect.RangeStats) (int64, error) {
			return 0, errors.New("tpfail-drop")
		}},
	} {
		a := gateName("tpfl")
		ctx, _, conn, dsn, ids := gateStore(t, a)
		tpPlant(ctx, t, conn, ids[a])
		t.Cleanup(func() {
			_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.instance_text_settings WHERE instance_id = $1`, ids[a])
		})
		textPlansStand, dropTextPlans = c.probe, c.drop
		var out bytes.Buffer
		err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "full", MaskSettings: "on", Instances: named("normalized", "on", a)})
		textPlansStand, dropTextPlans = probe0, drop0
		if err == nil || !strings.Contains(err.Error(), a) {
			t.Errorf("TPFAIL %s: red - migrate ended with %v, want an error that names %s; out %q", c.name, err, a, out.String())
		}
		if want := "not rewritten " + a + ": " + c.err + " - stop its collector"; !strings.Contains(out.String(), want) {
			t.Errorf("TPFAIL %s: red - migrate printed no line %q; out %q", c.name, want, out.String())
		}
		var recs int
		if qerr := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.instance_text_settings WHERE instance_id = $1`, ids[a]).Scan(&recs); qerr != nil {
			t.Fatal(qerr)
		}
		if recs != 0 {
			t.Errorf("TPFAIL %s: red - migrate wrote %d record(s) for %s after the failed %s", c.name, recs, a, c.name)
		}
		if tp, _, _ := tpCounts(ctx, t, conn, ids[a]); tp != 1 {
			t.Errorf("TPFAIL %s: red - %d text plans stand after the failed pass, want 1 (left for the next migrate)", c.name, tp)
		}
	}
}
