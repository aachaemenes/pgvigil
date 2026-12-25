package repo

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// subscriptionStateStore opens and migrates the store PGVIGIL_REPO_DSN names, with one connection of its own beside it
func subscriptionStateStore(t *testing.T) (context.Context, *Repo, *pgx.Conn) {
	t.Helper()
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set: nothing of this test ran")
	}
	ctx := context.Background()
	r, err := Open(ctx, dsn)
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
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return ctx, r, conn
}

// TestSubscriptionStateNotKnownOnAStore: a replication read whose subscription row holds no enabled flag (on
// PostgreSQL 13 a monitoring login cannot read pg_subscription.oid, so the read matches a subscription to its
// database by its name alone, and one name in two databases leaves its database and its flag unknown) is stored with
// the state 'not known', never 'disabled'; a row with its flag keeps 'disabled' or 'enabled'. Each reader of that
// state reads the word as stored: replication_latest; replication_checks, which has no subscription arm and so lists
// none of the three (neither an all-clear nor a 'disabled' finding); and the Grafana replication board's
// newest-snapshot panel, its SQL read from deploy/grafana/dashboards/06-replication.json as written.
func TestSubscriptionStateNotKnownOnAStore(t *testing.T) {
	ctx, r, conn := subscriptionStateStore(t)
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	id, err := r.EnsureInstance(ctx, "subsstate-"+key, "postgres", "13.23", 130023, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	})
	one, two, three, db := "pcs_one_"+key, "pcs_two_"+key, "pcs_three_"+key, "psa_"+key
	note := "the database is not known: PostgreSQL 13 lets this login match a subscription to its database by its name alone, and 2 databases hold a subscription named " + one
	payload, err := json.Marshal([]map[string]any{
		{"kind": "subscription", "subid": 16401, "subname": one, "datname": nil, "enabled": nil, "publications": nil, "note": note},
		// the second subscription of that name, in the other database: the read sends both rows under one key, each
		// with its own subid, and no reader may merge them
		{"kind": "subscription", "subid": 16404, "subname": one, "datname": nil, "enabled": nil, "publications": nil, "note": note},
		{"kind": "subscription", "subid": 16402, "subname": two, "datname": db, "enabled": false, "publications": "p"},
		{"kind": "subscription", "subid": 16403, "subname": three, "datname": db, "enabled": true, "publications": "p"},
	})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	if _, err := conn.Exec(ctx, `SELECT pgvigil.import_replication($1, $2, $3::jsonb)`, id, at, string(payload)); err != nil {
		t.Fatalf("the import: %v", err)
	}
	want := map[string]struct {
		n      int
		state  string
		active any
	}{":" + one: {2, "not known", nil}, db + ":" + two: {1, "disabled", false}, db + ":" + three: {1, "enabled", true}}
	type row struct {
		state  *string
		active *bool
	}
	// every row a reader gives is kept, so a reader that merged the two rows of one key shows as one row
	check := func(reader string, got map[string][]row) {
		t.Helper()
		for k, w := range want {
			if len(got[k]) != w.n {
				t.Errorf("%s %s: %d row(s), want %d", reader, k, len(got[k]), w.n)
			}
			for _, g := range got[k] {
				s, a := "<nil>", any(nil)
				if g.state != nil {
					s = *g.state
				}
				if g.active != nil {
					a = *g.active
				}
				t.Logf("%s %s: state %q, active %v", reader, k, s, a)
				if s != w.state || a != w.active {
					t.Errorf("%s %s: state %q, active %v - want %q, %v", reader, k, s, a, w.state, w.active)
				}
			}
		}
	}
	read := func(reader, sql string, args ...any) {
		t.Helper()
		rows, err := conn.Query(ctx, sql, args...)
		if err != nil {
			t.Fatalf("%s: %v", reader, err)
		}
		got := map[string][]row{}
		for rows.Next() {
			var k string
			var g row
			if err := rows.Scan(&k, &g.state, &g.active); err != nil {
				t.Fatalf("%s: %v", reader, err)
			}
			got[k] = append(got[k], g)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s: %v", reader, err)
		}
		check(reader, got)
	}
	read("sample", `SELECT key, state, active FROM pgvigil.replication_sample WHERE instance_id = $1 AND snapshot_at = $2 AND kind = 'subscription'`, id, at)
	read("replication_latest", `SELECT key, state, active FROM pgvigil.replication_latest WHERE instance_id = $1 AND kind = 'subscription'`, id)

	// replication_checks: no row of the three - no subscription arm, so a 'not known' row is no finding and no all-clear
	var checks []string
	rows, err := conn.Query(ctx, `SELECT check_name || ' ' || coalesce(object, '') FROM pgvigil.replication_checks WHERE instance_id = $1`, id)
	if err != nil {
		t.Fatalf("replication_checks: %v", err)
	}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatalf("replication_checks: %v", err)
		}
		checks = append(checks, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("replication_checks: %v", err)
	}
	t.Logf("replication_checks of the instance: %d row(s) %v", len(checks), checks)
	for _, c := range checks {
		if strings.Contains(c, key) {
			t.Errorf("replication_checks lists a subscription of this read: %s", c)
		}
	}

	// the Grafana board's newest-snapshot panel, its SQL as the JSON holds it
	b, err := os.ReadFile("../../deploy/grafana/dashboards/06-replication.json")
	if err != nil {
		t.Fatalf("the Grafana board: %v", err)
	}
	var board struct {
		Panels []struct {
			Title   string `json:"title"`
			Targets []struct {
				RawSQL string `json:"rawSql"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(b, &board); err != nil {
		t.Fatalf("the Grafana board: %v", err)
	}
	panel := ""
	for _, p := range board.Panels {
		for _, q := range p.Targets {
			if strings.Contains(q.RawSQL, "r.state, r.active") && strings.Contains(q.RawSQL, "FROM pgvigil.replication_latest r") {
				panel = q.RawSQL
			}
		}
	}
	if panel == "" {
		t.Fatal("the Grafana board has no panel reading replication_latest's state and active")
	}
	read("grafana panel", `SELECT g.key, g.state, g.active FROM (`+panel+`) g WHERE g.instance_id = $1 AND g.kind = 'subscription'`, id)
}

// replicationPreCall finds each call of a renamed import_replication layer in a function's text
var replicationPreCall = regexp.MustCompile(`pgvigil\.(import_replication_pre[0-9]+)\(`)

// TestSubscriptionStateWrapperOnAStore: after migrate, import_replication is a wrapper that calls a renamed layer
// import_replication_pre<n> and sets 'not known'; it and every layer it calls keep the parameter names the first
// importer has (p_instance_id, p_snapshot_at, p_payload), since a later file that re-makes import_replication with
// CREATE OR REPLACE cannot rename a parameter and its migration would stop there; and no import_replication_pre<n>
// stands that no function of the schema calls.
func TestSubscriptionStateWrapperOnAStore(t *testing.T) {
	ctx, _, conn := subscriptionStateStore(t)
	var def string
	if err := conn.QueryRow(ctx, `SELECT pg_get_functiondef('pgvigil.import_replication(int, timestamptz, jsonb)'::regprocedure)`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	called := map[string]bool{}
	for _, m := range replicationPreCall.FindAllStringSubmatch(def, -1) {
		called[m[1]] = true
	}
	t.Logf("import_replication calls %d renamed layer(s): %v", len(called), called)
	if len(called) == 0 || !strings.Contains(def, "'not known'") {
		t.Errorf("import_replication after migrate is not the wrapper (no call of an import_replication_pre<n>, or no 'not known'):\n%s", def)
	}
	names := func(fn string) string {
		t.Helper()
		var n []string
		if err := conn.QueryRow(ctx, `SELECT proargnames FROM pg_proc WHERE oid = to_regprocedure('pgvigil.'||$1||'(integer, timestamp with time zone, jsonb)')`, fn).Scan(&n); err != nil {
			t.Fatalf("%s: %v", fn, err)
		}
		return strings.Join(n, ",")
	}
	for _, fn := range append([]string{"import_replication"}, subscriptionLayers(called)...) {
		got := names(fn)
		t.Logf("%s parameters: %s", fn, got)
		if got != "p_instance_id,p_snapshot_at,p_payload" {
			t.Errorf("%s parameters: %s, want p_instance_id,p_snapshot_at,p_payload", fn, got)
		}
	}
	rows, err := conn.Query(ctx, `
SELECT p.proname
  FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
 WHERE n.nspname = 'pgvigil' AND p.proname ~ '^import_replication_pre[0-9]+$'
   AND NOT EXISTS (SELECT 1 FROM pg_proc c JOIN pg_namespace cn ON cn.oid = c.pronamespace
                    WHERE cn.nspname = 'pgvigil' AND c.oid <> p.oid AND c.prosrc LIKE '%' || p.proname || '(%')`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		t.Errorf("%s stands and no function of the schema calls it", n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// TestSubscriptionStateAsCollectorOnAStore: the collector's login calls import_replication through its door - the
// wrapper and the importer it calls run as their owner (SECURITY DEFINER, apply_roles' search_path) and the collector
// may execute both - after a migrate, and again after 0062's text is run a second time by hand: CREATE OR REPLACE
// keeps a function's owner and grants but resets its other properties, so the file ends with apply_roles() and the
// wrapper made again keeps the door. Each half imports one flagless subscription row as the collector and reads it
// back 'not known'.
func TestSubscriptionStateAsCollectorOnAStore(t *testing.T) {
	ctx, r, conn := subscriptionStateStore(t)
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	id, err := r.EnsureInstance(ctx, "subsrole-"+key, "postgres", "13.23", 130023, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = conn.Exec(bg, `SELECT pgvigil.apply_roles()`)
		_, _ = conn.Exec(bg, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	})
	door := func(t *testing.T, half string) {
		t.Helper()
		for _, fn := range []string{"import_replication", "import_replication_pre0062"} {
			var definer, exec bool
			var conf []string
			err := conn.QueryRow(ctx, `
SELECT p.prosecdef, coalesce(p.proconfig, '{}'), has_function_privilege('pgvigil_collector', p.oid, 'EXECUTE')
  FROM pg_proc p WHERE p.oid = to_regprocedure('pgvigil.'||$1||'(integer, timestamp with time zone, jsonb)')`, fn).Scan(&definer, &conf, &exec)
			if err != nil {
				t.Fatalf("%s %s: %v", half, fn, err)
			}
			t.Logf("%s %s: security definer %v, config %v, collector may execute %v", half, fn, definer, conf, exec)
			if !definer || !exec || strings.Join(conf, ",") != "search_path=pgvigil, pg_catalog, pg_temp" {
				t.Errorf("%s %s: not the collector's door (security definer %v, config %v, collector may execute %v)", half, fn, definer, conf, exec)
			}
		}
		name := "pcs_role_" + key + "_" + strings.ReplaceAll(half, " ", "_")
		payload, err := json.Marshal([]map[string]any{{"kind": "subscription", "subid": 16501, "subname": name, "datname": nil, "enabled": nil, "publications": nil}})
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC().Truncate(time.Second)
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE pgvigil_collector`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SELECT pgvigil.import_replication($1, $2, $3::jsonb)`, id, at, string(payload)); err != nil {
			t.Errorf("%s: the import as pgvigil_collector: %v", half, err)
			return
		}
		if _, err := tx.Exec(ctx, `RESET ROLE`); err != nil {
			t.Fatal(err)
		}
		var state string
		if err := tx.QueryRow(ctx, `SELECT state FROM pgvigil.replication_sample WHERE instance_id = $1 AND snapshot_at = $2 AND kind = 'subscription' AND key = $3`, id, at, ":"+name).Scan(&state); err != nil {
			t.Fatalf("%s: the row read back: %v", half, err)
		}
		t.Logf("%s: the import as pgvigil_collector stored %q", half, state)
		if state != "not known" {
			t.Errorf("%s: state %q, want \"not known\"", half, state)
		}
	}
	door(t, "after migrate")
	text, err := migrations.ReadFile("sql/0062_subscription_state.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, string(text)); err != nil {
		t.Fatalf("0062's text run again by hand: %v", err)
	}
	door(t, "after a second run by hand")
}

// subscriptionLayers lists a set's names
func subscriptionLayers(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
