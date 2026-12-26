package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// pagePlant makes a stored instance one of Admin > Instances, first seen now, its settings as given ("" = none).
func pagePlant(ctx context.Context, t *testing.T, conn *pgx.Conn, name, settings string) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.instance_text_settings s USING pgvigil.instances i WHERE s.instance_id = i.instance_id AND i.name = $1`, name)
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.admin_instances WHERE name = $1`, name)
	})
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.admin_instances (name, engine, dsn_ref, auth, host, created_by, updated_by, settings)
	  VALUES ($1, 'postgres', 'file:/etc/pgvigil/instances/x.dsn', 'password', 'db.example', 'test', 'test', coalesce(nullif($2, ''), '{}')::jsonb)`, name, settings); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `UPDATE pgvigil.instances SET first_seen = now() WHERE name = $1`, name); err != nil {
		t.Fatal(err)
	}
}

// TestPageInstanceTextSettings: an instance of Admin > Instances gets its settings record as a file's does; a changed
// query_text of it owes a rewrite, which migrate makes although no file names it; and one that takes its
// collector's file's is left with the command that rewrites it, which does.
func TestPageInstanceTextSettings(t *testing.T) {
	a, b := gateName("pga"), gateName("pgb")
	ctx, r, conn, dsn, ids := gateStore(t, a, b)
	pagePlant(ctx, t, conn, a, "")
	pagePlant(ctx, t, conn, b, "")
	was := func(in config.Instance) []string {
		t.Helper()
		owed, err := r.TextSettingsOwed(ctx, []repo.TextSettings{effective(in)})
		if err != nil {
			t.Fatal(err)
		}
		return owed
	}
	for _, n := range []string{a, b} {
		if owed := was(config.Instance{Name: n}); len(owed) != 0 {
			t.Fatalf("PAGETEXT: the first question owes %v", owed)
		}
		var qt, ms string
		if err := conn.QueryRow(ctx, `SELECT query_text, mask_settings FROM pgvigil.instance_text_settings WHERE instance_id = $1`, ids[n]).Scan(&qt, &ms); err != nil || qt != "full" || ms != "on" {
			t.Errorf("PAGETEXT: red - %s's record: %q %q, %v; want full, on", n, qt, ms, err)
		}
	}
	// a's own Settings now say normalized; b's still say nothing, and this file's root says normalized
	if _, err := conn.Exec(ctx, `UPDATE pgvigil.admin_instances SET settings = '{"query_text": "normalized"}' WHERE name = $1`, a); err != nil {
		t.Fatal(err)
	}
	normal := config.Instance{Name: a, QueryText: "normalized"}
	if owed := was(normal); len(owed) != 1 {
		t.Errorf("PAGETEXT: red - a changed query_text owes %v, want one line", owed)
	}
	var out bytes.Buffer
	if err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "normalized", MaskSettings: "on"}); err != nil {
		t.Fatalf("PAGETEXT: migrate failed: %v; %s", err, out.String())
	}
	if n := rawCommands(ctx, t, conn, ids[a]); n != 0 || len(was(normal)) != 0 {
		t.Errorf("PAGETEXT: red - after migrate %d raw commands of %s, owed %v; want 0, none", n, a, was(normal))
	}
	if n := rawCommands(ctx, t, conn, ids[b]); n != 1 || !strings.Contains(out.String(), "-rewrite "+b+" -query-text normalized -mask-settings on") {
		t.Errorf("PAGETEXT: red - %s, whose query_text is a file's, holds %d raw commands (want 1), and migrate printed %s", b, n, out.String())
	}
	// the command it printed rewrites that one
	out.Reset()
	cfg := &config.Config{QueryText: "normalized", MaskSettings: "on"}
	cfg.Flags.Rewrite = config.Instance{Name: b, QueryText: "normalized", MaskSettings: "on"}
	if err := rewriteStored(ctx, &out, dsn, cfg); err != nil {
		t.Fatalf("PAGETEXT: migrate -rewrite failed: %v; %s", err, out.String())
	}
	if n := rawCommands(ctx, t, conn, ids[b]); n != 0 || len(was(config.Instance{Name: b, QueryText: "normalized"})) != 0 {
		t.Errorf("PAGETEXT: red - %s holds %d raw commands after migrate -rewrite, want 0; %s", b, n, out.String())
	}
}

// TestServeRefusedOverATextPlan: serve does not start over a text-format plan of an instance recorded as normalized.
func TestServeRefusedOverATextPlan(t *testing.T) {
	a := gateName("svt")
	ctx, r, conn, dsn, ids := gateStore(t, a)
	pagePlant(ctx, t, conn, a, "")
	if _, err := r.TextSettingsOwed(ctx, []repo.TextSettings{{Name: a, QueryText: "normalized", MaskSettings: "on"}}); err != nil {
		t.Fatal(err)
	}
	if err := serveReady(ctx, dsn); err != nil && strings.Contains(err.Error(), a) {
		t.Fatalf("SERVETEXT: red - serve refused before the plan: %v", err)
	}
	tpPlantText(ctx, t, conn, ids[a], 7)
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.plans WHERE instance_id = $1`, ids[a]) })
	if err := serveReady(ctx, dsn); err == nil || !strings.Contains(err.Error(), a) {
		t.Errorf("SERVETEXT: red - serve starts over a text-format plan under normalized: %v", err)
	}
}
