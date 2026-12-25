package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// gateStore is a migrated repository (PGVIGIL_REPO_DSN; the test is skipped without it) with one instance per name, each
// first seen before this binary's files were applied (as a v0.3.0 store's instances were) and each holding one pg_cron
// job whose command carries the marker gateMark and the instance's name. The instances go when the test ends.
func gateStore(t *testing.T, names ...string) (context.Context, *repo.Repo, *pgx.Conn, string, map[string]int) {
	t.Helper()
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
	r, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	ids := map[string]int{}
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	for _, n := range names {
		id, err := r.EnsureInstance(ctx, n, "onprem", "fixture", 160000, false, []string{"fixture"})
		if err != nil {
			t.Fatal(err)
		}
		ids[n] = id
		t.Cleanup(func() {
			for _, q := range []string{`DELETE FROM pgvigil.job_runs WHERE instance_id = $1`, `DELETE FROM pgvigil.jobs WHERE instance_id = $1`,
				`DELETE FROM pgvigil.instances WHERE instance_id = $1`} {
				_, _ = conn.Exec(ctx, q, id)
			}
		})
		if _, err := conn.Exec(ctx, `UPDATE pgvigil.instances SET first_seen = '2026-01-01' WHERE instance_id = $1`, id); err != nil {
			t.Fatal(err)
		}
		if err := r.Import(ctx, id, "jobs", at, []map[string]any{{"kind": "job", "scheduler": "pg_cron", "job_id": 1,
			"command": "SELECT app.notify('" + gateMark + "-" + n + "@example.com')"}}); err != nil {
			t.Fatal(err)
		}
	}
	return ctx, r, conn, dsn, ids
}

const gateMark = "pgvgate7"

// gateName is a name unique to this run of the test.
func gateName(s string) string { return "gate-" + s + "-" + time.Now().UTC().Format("150405.000000") }

// rawCommands is how many of the instance's stored pg_cron commands still hold the marker as v0.3.0 stored it.
func rawCommands(ctx context.Context, t *testing.T, conn *pgx.Conn, id int) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND strpos(command, $2) > 0`, id, gateMark).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func named(qt, ms string, names ...string) []config.Instance {
	var out []config.Instance
	for _, n := range names {
		out = append(out, config.Instance{Name: n, QueryText: qt, MaskSettings: ms})
	}
	return out
}

// TestRunRefusedBeforeTheRewrite: a store migrated by this binary whose instances still hold v0.3.0's rows. run and
// collect are refused for the instances of their own file, and serve for every stored instance, until migrate's
// rewrite has committed for them; after it they are admitted.
func TestRunRefusedBeforeTheRewrite(t *testing.T) {
	a, b := gateName("a"), gateName("b")
	ctx, r, conn, dsn, ids := gateStore(t, a, b)
	file := named("normalized", "on", a, b)
	err := storeReady(ctx, r, file)
	if err == nil || !strings.Contains(err.Error(), a) || !strings.Contains(err.Error(), b) || !strings.Contains(err.Error(), "pgvigil migrate") {
		t.Errorf("GATE: red - run admitted before the rewrite (err %v), want both instances named with 'pgvigil migrate'", err)
	}
	if err := serveReady(ctx, dsn); err == nil || !strings.Contains(err.Error(), a) {
		t.Errorf("GATE: red - serve admitted before the rewrite (err %v), want %s named", err, a)
	}
	var out bytes.Buffer
	if err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "normalized", MaskSettings: "on", Instances: file}); err != nil {
		t.Fatalf("GATE: the rewrite failed: %v", err)
	}
	if err := storeReady(ctx, r, file); err != nil {
		t.Errorf("GATE: red - run refused after the rewrite: %v", err)
	}
	if err := serveReady(ctx, dsn); err != nil && (strings.Contains(err.Error(), a) || strings.Contains(err.Error(), b)) {
		t.Errorf("GATE: red - serve still names a rewritten instance: %v", err)
	}
	t.Logf("GATE: rewrite out %q; raw commands left %d and %d", out.String(), rawCommands(ctx, t, conn, ids[a]), rawCommands(ctx, t, conn, ids[b]))
}

// TestMigrateGoesOnPastAFailure: one instance's rewrite fails. The instances after it are rewritten, the failure is
// printed and returned (migrate exits non-zero), and run stays refused for the failed instance alone.
func TestMigrateGoesOnPastAFailure(t *testing.T) {
	a, b := gateName("a"), gateName("b") // a sorts first: the loop meets the failure before b
	ctx, r, conn, dsn, ids := gateStore(t, a, b)
	saved := rewriteInstance
	t.Cleanup(func() { rewriteInstance = saved })
	rewriteInstance = func(ctx context.Context, db collect.TxConn, id int, in config.Instance) (collect.Rewritten, error) {
		if in.Name == a {
			return collect.Rewritten{}, errors.New("planted failure")
		}
		return saved(ctx, db, id, in)
	}
	var out bytes.Buffer
	file := named("normalized", "on", a, b)
	err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "normalized", MaskSettings: "on", Instances: file})
	if err == nil || !strings.Contains(err.Error(), a) {
		t.Errorf("FAILPAST: red - migrate returned %v, want an error naming %s", err, a)
	}
	if n := rawCommands(ctx, t, conn, ids[b]); n != 0 {
		t.Errorf("FAILPAST: red - %s after the failed instance still holds %d raw commands, want 0", b, n)
	}
	if n := rawCommands(ctx, t, conn, ids[a]); n != 1 {
		t.Errorf("FAILPAST: the failed instance holds %d raw commands, want 1 (its transaction rolled back)", n)
	}
	if err := storeReady(ctx, r, named("normalized", "on", b)); err != nil {
		t.Errorf("FAILPAST: red - run refused for the rewritten instance: %v", err)
	}
	if err := storeReady(ctx, r, named("normalized", "on", a)); err == nil {
		t.Errorf("FAILPAST: red - run admitted for the failed instance")
	}
	t.Logf("FAILPAST: err %v; out %q", err, out.String())
}

// TestMigrateLeavesAnUnnamedInstance: an instance the store holds and the migrating host's file does not name is never
// rewritten under settings guessed from that file. Its line names the one command that rewrites it; serve stays refused
// until it has run; the command rewrites it under the settings it is given.
func TestMigrateLeavesAnUnnamedInstance(t *testing.T) {
	b, c := gateName("b"), gateName("c")
	ctx, r, conn, dsn, ids := gateStore(t, b, c)
	var out bytes.Buffer
	err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "none", MaskSettings: "on", Instances: named("normalized", "on", b)})
	if err != nil {
		t.Fatalf("UNNAMED: the rewrite failed: %v", err)
	}
	if n := rawCommands(ctx, t, conn, ids[c]); n != 1 {
		t.Errorf("UNNAMED: red - the unnamed instance was rewritten under the file's settings: %d raw commands left, want 1", n)
	}
	if !strings.Contains(out.String(), "-rewrite "+c) {
		t.Errorf("UNNAMED: red - migrate's lines do not name the command for %s: %q", c, out.String())
	}
	if err := storeReady(ctx, r, named("normalized", "on", b)); err != nil {
		t.Errorf("UNNAMED: red - run refused for its own named instance: %v", err)
	}
	if err := serveReady(ctx, dsn); err == nil || !strings.Contains(err.Error(), c) {
		t.Errorf("UNNAMED: red - serve admitted while %s owes the rewrite (err %v)", c, err)
	}
	p := filepath.Join(t.TempDir(), "pgvigil.yaml")
	yaml := "repository:\n  dsn: \"" + dsn + "\"\ninstances:\n  - name: " + b + "\n    dsn: \"host=127.0.0.1 port=1\"\n"
	if err := os.WriteFile(p, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := runMigrate(ctx, log, []string{"-config", p, "-rewrite", c, "-query-text", "normalized", "-mask-settings", "on"}); err != nil {
		t.Errorf("UNNAMED: red - the named command failed: %v", err)
	}
	if n := rawCommands(ctx, t, conn, ids[c]); n != 0 {
		t.Errorf("UNNAMED: red - the command left %d raw commands, want 0", n)
	}
	if err := serveReady(ctx, dsn); err != nil && strings.Contains(err.Error(), c) {
		t.Errorf("UNNAMED: red - serve still names %s after its command: %v", c, err)
	}
	t.Logf("UNNAMED: out %q", out.String())
}

// TestRunRefusedWhenTheSettingsChanged: the mark records the settings the stored text is in. A file that now says
// otherwise (mask_settings turned on after a rewrite under off) refuses run for that instance, naming it and the two
// settings, until migrate rewrites it under the new ones - so the first read under on never writes the unmasked old
// value into the history before the stored copies are masked.
func TestRunRefusedWhenTheSettingsChanged(t *testing.T) {
	d := gateName("d")
	ctx, r, conn, dsn, ids := gateStore(t, d)
	secret := gateMark + "-secret"
	if err := r.Import(ctx, ids[d], "instance", time.Now().UTC().Add(-2*time.Hour), []map[string]any{{"platform": "onprem",
		"non_default_settings": []any{map[string]any{"name": "app.jwt_secret", "value": secret}}}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := rewriteStored(ctx, &out, dsn, &config.Config{Instances: named("full", "off", d)}); err != nil {
		t.Fatalf("SETCHANGE: the rewrite under off failed: %v", err)
	}
	if err := storeReady(ctx, r, named("full", "off", d)); err != nil {
		t.Errorf("SETCHANGE: red - run refused under the settings of its rewrite: %v", err)
	}
	err := storeReady(ctx, r, named("full", "on", d))
	if err == nil || !strings.Contains(err.Error(), d) || !strings.Contains(err.Error(), "mask_settings") {
		t.Errorf("SETCHANGE: red - run admitted with mask_settings turned on after a rewrite under off (err %v)", err)
	}
	if err := rewriteStored(ctx, &out, dsn, &config.Config{Instances: named("full", "on", d)}); err != nil {
		t.Fatalf("SETCHANGE: the rewrite under on failed: %v", err)
	}
	if err := storeReady(ctx, r, named("full", "on", d)); err != nil {
		t.Errorf("SETCHANGE: red - run refused after the rewrite under on: %v", err)
	}
	var hist, state int
	_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.instance_setting_history WHERE instance_id = $1
	                                  AND (strpos(old_value, $2) > 0 OR strpos(new_value, $2) > 0)),
	                               (SELECT count(*) FROM pgvigil.instance_state WHERE instance_id = $1 AND strpos(non_default_settings::text, $2) > 0)`,
		ids[d], secret).Scan(&hist, &state)
	if hist != 0 || state != 0 {
		t.Errorf("SETCHANGE: red - the secret stands in %d history rows and %d settings lists after the rewrite under on, want 0 and 0", hist, state)
	}
	t.Logf("SETCHANGE: refusal %v; out %q", err, out.String())
}

// TestMigrateCommandRewrites runs the migrate command itself on a config file that names one instance: its stored
// pg_cron command is in the instance's form afterwards (the command's call of the rewrite deleted = red).
func TestMigrateCommandRewrites(t *testing.T) {
	e := gateName("e")
	ctx, _, conn, dsn, ids := gateStore(t, e)
	p := filepath.Join(t.TempDir(), "pgvigil.yaml")
	yaml := "repository:\n  dsn: \"" + dsn + "\"\ninstances:\n  - name: " + e + "\n    dsn: \"host=127.0.0.1 port=1\"\n    query_text: normalized\n"
	if err := os.WriteFile(p, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := runMigrate(ctx, log, []string{"-config", p}); err != nil {
		t.Fatalf("MIGRATECMD: migrate failed: %v", err)
	}
	if n := rawCommands(ctx, t, conn, ids[e]); n != 0 {
		t.Errorf("MIGRATECMD: red - the migrate command left %d raw pg_cron commands, want 0", n)
	}
}
