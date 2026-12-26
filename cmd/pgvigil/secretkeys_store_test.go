package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestMigrateMasksStoredScramKeys: a SCRAM key an earlier release stored - in a job, a log event, a user mapping's
// options - its instance's password pass recorded done, is masked by migrate, for an instance the file names and for one
// it does not; until then run, collect and serve are refused for it. What the earlier release left whole stays whole: a
// plan whose filter names a column password, a failed EXPLAIN ANALYZE's message. A second migrate runs no pass again.
func TestMigrateMasksStoredScramKeys(t *testing.T) {
	a, b := gateName("ska"), gateName("skb")
	ctx, r, conn, dsn, ids := gateStore(t, a, b)
	const plan = "Seq Scan on users\n  Filter: (password = '<masked>'::text)"
	const failed = `invalid input syntax for type integer: "abc"`
	for _, n := range []string{a, b} {
		pagePlant(ctx, t, conn, n, "")
		if _, err := r.TextSettingsOwed(ctx, []repo.TextSettings{{Name: n, QueryText: "full", MaskSettings: "on"}}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			for _, tb := range []string{"log_events", "plans", "actions_log"} {
				_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.`+tb+` WHERE instance_id = $1`, ids[n])
			}
		})
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`UPDATE pgvigil.instance_text_settings SET secret_keys_masked = false WHERE instance_id = $1`, []any{ids[n]}}, // as 0765 finds it
			{`INSERT INTO pgvigil.jobs (instance_id, scheduler, job_id, snapshot_at, command, first_seen)
			  VALUES ($1, 'pg_cron', 77, now(), $2, now())`, []any{ids[n], "SELECT dblink_connect('host=h scram_client_key=Sk1stored dbname=d')"}},
			{`INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key, statement)
			  VALUES ($1, now(), 'slow', 1, 'serverlog:f', 'sk1', $2)`, []any{ids[n], "SELECT dblink_connect('host=h scram_server_key=Sk1stored dbname=d')"}},
			{`INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key, statement)
			  VALUES ($1, now(), 'slow', 2, 'serverlog:f', 'sk2', $2)`, []any{ids[n], "ALTER USER MAPPING FOR u SERVER s OPTIONS (ADD scram_client_key 'Sk1stored')"}},
			{`INSERT INTO pgvigil.plans (instance_id, plan_key, source, first_seen, captured_at, format, plan_text, query, datname)
			  VALUES ($1, 'sk:1', 'auto_explain', now(), now(), 'text', $2, 'SELECT 1 FROM users WHERE password = ''<masked>''', 'app')`, []any{ids[n], plan}},
			{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, statement, detail)
			  VALUES ($1, 'x', now(), 'u', 'explain_analyze', 0, 'r', 'failed', 'SELECT a ? ''b'' FROM t', $2)`, []any{ids[n], failed}},
		} {
			if _, err := conn.Exec(ctx, q.sql, q.args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	held := func(n string) (c int) {
		t.Helper()
		if err := conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.jobs WHERE instance_id = $1 AND strpos(command, 'Sk1stored') > 0) +
		  (SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND strpos(statement, 'Sk1stored') > 0)`, ids[n]).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if x := held(a); x != 3 {
		t.Fatalf("SCRAMKEYS: %d planted keys readable before migrate, want 3 (the plants)", x)
	}
	file := named("full", "on", a)
	if err := storeReady(ctx, r, file); err == nil || !strings.Contains(err.Error(), a) || !strings.Contains(err.Error(), "SCRAM keys") {
		t.Errorf("SCRAMKEYS: red - run and collect admitted while the pass is owed (err %v), want %s named", err, a)
	}
	if err := serveReady(ctx, dsn); err == nil || !strings.Contains(err.Error(), a) || !strings.Contains(err.Error(), b) {
		t.Errorf("SCRAMKEYS: red - serve admitted while the pass is owed (err %v), want %s and %s named", err, a, b)
	}
	cfg := &config.Config{QueryText: "full", MaskSettings: "on", Instances: file}
	var out bytes.Buffer
	if err := rewriteStored(ctx, &out, dsn, cfg); err != nil {
		t.Fatalf("SCRAMKEYS: migrate failed: %v; %s", err, out.String())
	}
	for _, n := range []string{a, b} {
		if x := held(n); x != 0 {
			t.Errorf("SCRAMKEYS: red - after migrate %d keys stand for %s, want 0; %s", x, n, out.String())
		}
		var p, d string
		if err := conn.QueryRow(ctx, `SELECT coalesce((SELECT plan_text FROM pgvigil.plans WHERE instance_id = $1), 'gone'),
		  coalesce((SELECT detail FROM pgvigil.actions_log WHERE instance_id = $1), 'gone')`, ids[n]).Scan(&p, &d); err != nil {
			t.Fatal(err)
		}
		if p != plan || d != failed {
			t.Errorf("SCRAMKEYS: red - the pass changed what names no key of %s: the plan %q, the message %q", n, p, d)
		}
	}
	if err := storeReady(ctx, r, file); err != nil {
		t.Errorf("SCRAMKEYS: red - run refused after the pass: %v", err)
	}
	if err := serveReady(ctx, dsn); err != nil && (strings.Contains(err.Error(), a) || strings.Contains(err.Error(), b)) {
		t.Errorf("SCRAMKEYS: red - serve refused after the pass: %v", err)
	}
	out.Reset()
	if err := rewriteStored(ctx, &out, dsn, cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "secret keys "+a) || strings.Contains(out.String(), "secret keys "+b) {
		t.Errorf("SCRAMKEYS: red - a second migrate runs the pass again: %s", out.String())
	}
}

// TestSecretKeysRecordFromTheDoor: the record the collector's door makes (import_text_settings) says the pass is done
// for an instance first seen after 0765, and not for one first seen before it, which it refuses in the same answer.
func TestSecretKeysRecordFromTheDoor(t *testing.T) {
	a, b := gateName("sknew"), gateName("skold")
	ctx, r, conn, _, ids := gateStore(t, a, b)
	pagePlant(ctx, t, conn, a, "")
	pagePlant(ctx, t, conn, b, "")
	// b was first seen between v0.3.2's file and 0765, and no collector asked for it since
	var was, cut string
	if err := conn.QueryRow(ctx, `SELECT (SELECT applied_at::text FROM pgvigil.schema_version WHERE version = '0765_secret_keys.sql'),
	  (SELECT applied_at::text FROM pgvigil.schema_version WHERE version = '0062_rewrite_stored_text.sql')`).Scan(&was, &cut); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `UPDATE pgvigil.schema_version SET applied_at = $1::text::timestamptz WHERE version = '0765_secret_keys.sql'`, was)
	})
	if _, err := conn.Exec(ctx, `UPDATE pgvigil.schema_version SET applied_at = $1::text::timestamptz + interval '2 seconds' WHERE version = '0765_secret_keys.sql'`, cut); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `UPDATE pgvigil.instances SET first_seen = $2::text::timestamptz + CASE WHEN instance_id = $1 THEN interval '1 second' ELSE interval '3 seconds' END
	  WHERE instance_id = ANY ($3::int[])`, ids[b], cut, []int{ids[a], ids[b]}); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]bool{a: true, b: false} {
		err := storeReady(ctx, r, named("full", "on", n))
		if want && err != nil {
			t.Errorf("KEYSDOOR: red - run refused for an instance first seen after 0765: %v", err)
		}
		if !want && (err == nil || !strings.Contains(err.Error(), "SCRAM keys")) {
			t.Errorf("KEYSDOOR: red - run admitted for an instance first seen before 0765 with no record (err %v)", err)
		}
		var sk bool
		if err := conn.QueryRow(ctx, `SELECT secret_keys_masked FROM pgvigil.instance_text_settings WHERE instance_id = $1`, ids[n]).Scan(&sk); err != nil || sk != want {
			t.Errorf("KEYSDOOR: red - the record of %s says %v (%v), want %v", n, sk, err, want)
		}
	}
}
