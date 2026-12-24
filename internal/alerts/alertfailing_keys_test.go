package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestAlertChannelFailingKeysMatch (PGVIGIL_REPO_DSN; skipped without it): pgvigil.alert_failing_keys() returns the
// exact same critical finding keys as 0154_alert_scope.sql's inline ck CTE, and pgvigil.alert_channel_failing keeps
// its exact 8 columns and escalates a failing channel whose failed attempts carried a critical finding's key to
// critical while leaving a failing channel without one at warning (0762, ALERT PASS BASE COST (iii)).
func TestAlertChannelFailingKeysMatch(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rp, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer rp.Close()
	if _, err := rp.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	suffix := time.Now().UnixNano() % 1000000000
	instName := fmt.Sprintf("pgv-t-fk-%d", suffix)
	ruleName := fmt.Sprintf("pgv-t-fk-%d-rule", suffix)
	chCrit := fmt.Sprintf("pgv-t-fk-%d-c", suffix)
	chRule := fmt.Sprintf("pgv-t-fk-%d-r", suffix)
	chWarn := fmt.Sprintf("pgv-t-fk-%d-w", suffix)

	id, err := rp.EnsureInstance(ctx, instName, "rds", "16.0", 160000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ruleID int64
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, q := range []struct {
			sql string
			arg any
		}{
			{`DELETE FROM pgvigil.alert_log WHERE channel = ANY($1)`, []string{chCrit, chRule, chWarn}},
			{`DELETE FROM pgvigil.alert_channels WHERE name = ANY($1)`, []string{chCrit, chRule, chWarn}},
			{`DELETE FROM pgvigil.alert_rule_state WHERE instance_id = $1`, id},
			{`DELETE FROM pgvigil.databases WHERE instance_id = $1`, id},
			{`DELETE FROM pgvigil.instances WHERE instance_id = $1`, id},
		} {
			if _, err := pool.Exec(c, q.sql, q.arg); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
		if ruleID != 0 {
			if _, err := pool.Exec(c, `DELETE FROM pgvigil.alert_rules WHERE rule_id = $1`, ruleID); err != nil {
				t.Logf("cleanup alert_rules: %v", err)
			}
		}
	}()

	now := time.Now().UTC().Truncate(time.Second)
	// A database with xid_age >= 1,000,000,000 produces a critical 'database xid age' finding in pgvigil.findings.
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.databases
		(instance_id, dbid, datname, snapshot_at, is_template, conn_limit, xid_age, first_seen, is_present)
		VALUES ($1, 16384, 'critdb', $2, false, -1, 1500000000, $2, true)`, id, now); err != nil {
		t.Fatal(err)
	}

	// A critical alert_rule_state row produces a critical finding in pgvigil.alert_rule_findings.
	if err := pool.QueryRow(ctx, `INSERT INTO pgvigil.alert_rules
		(name, metric, op, warning, critical, for_minutes, scope, instance_id, instance_name, created_by, created_at)
		VALUES ($1, 'sessions.active', 'above', 10, 50, 5, 'instance', $2, $3, 'test', $4)
		RETURNING rule_id`, ruleName, id, instName, now).Scan(&ruleID); err != nil {
		t.Fatalf("seed alert_rules: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.alert_rule_state
		(instance_id, metric, database, op_family, rule_id, state, held, value, threshold, sample_at, beyond_since, since, evaluated_at)
		VALUES ($1, 'sessions.active', '', 'threshold', $2, 'critical', false, 75, 50, $3, $3, $3, $3)`, id, ruleID, now); err != nil {
		t.Fatalf("seed alert_rule_state: %v", err)
	}

	var critKey string
	if err := pool.QueryRow(ctx, `SELECT pgvigil.alert_key(f.instance_id, f.source, f.setting, f.value)
		FROM pgvigil.findings f
		WHERE f.instance_id = $1 AND f.severity = 'critical' AND f.setting = 'database xid age'`, id).Scan(&critKey); err != nil {
		t.Fatalf("critical finding key: %v", err)
	}
	var ruleCritKey string
	if err := pool.QueryRow(ctx, `SELECT pgvigil.alert_key(r.instance_id, r.source, r.setting, r.value)
		FROM pgvigil.alert_rule_findings r
		WHERE r.instance_id = $1 AND r.rule_id = $2 AND r.severity = 'critical'`, id, ruleID).Scan(&ruleCritKey); err != nil {
		t.Fatalf("critical alert_rule_findings key: %v", err)
	}

	for _, ts := range []time.Time{now.Add(-3 * time.Second), now} {
		if _, err := pool.Exec(ctx, `SELECT pgvigil.alert_log_partition($1)`, ts); err != nil {
			t.Fatal(err)
		}
	}
	for _, ch := range []string{chCrit, chRule, chWarn} {
		if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.alert_channels
			(name, kind, destination, min_severity, repeat_secs, recovery, is_configured, configured_at, updated_at)
			VALUES ($1, 'webhook', 'https://example.invalid/hook', 'warning', 3600, true, true, $2, $2)`, ch, now); err != nil {
			t.Fatal(err)
		}
	}
	for i := 3; i >= 1; i-- {
		ts := now.Add(-time.Duration(i) * time.Second)
		if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.alert_log
			(snapshot_at, channel, kind, destination, n_firing, outcome, error, keys)
			VALUES ($1, $2, 'webhook', 'https://example.invalid/hook', 1, 'failed', '500 boom', $3),
			       ($1, $4, 'webhook', 'https://example.invalid/hook', 1, 'failed', '500 boom', $5),
			       ($1, $6, 'webhook', 'https://example.invalid/hook', 1, 'failed', '500 boom', $7)`,
			ts, chCrit, []string{critKey}, chRule, []string{ruleCritKey}, chWarn, []string{"pgv-t-noncritical-key"}); err != nil {
			t.Fatal(err)
		}
	}

	// Compare pgvigil.alert_failing_keys() against 0154's inline ck CTE (symmetric set difference must be empty)
	// and check both the findings arm key and the alert_rule_findings arm key are present (red if either arm is dropped).
	var onlyNew, onlyOld int
	var hasCritKey, hasRuleCritKey bool
	if err := pool.QueryRow(ctx, `
		WITH fn_keys AS (
			SELECT DISTINCT key FROM pgvigil.alert_failing_keys()
		), old_keys AS (
			SELECT DISTINCT pgvigil.alert_key(cf.instance_id, cf.source, cf.setting, cf.value) AS key
			  FROM (SELECT f2.instance_id, f2.source, f2.setting, f2.value FROM pgvigil.findings f2 WHERE f2.severity = 'critical'
			        UNION ALL
			        SELECT r.instance_id, r.source, r.setting, r.value FROM pgvigil.alert_rule_findings r WHERE r.severity = 'critical') cf
		)
		SELECT (SELECT count(*) FROM (SELECT key FROM fn_keys EXCEPT SELECT key FROM old_keys) a),
		       (SELECT count(*) FROM (SELECT key FROM old_keys EXCEPT SELECT key FROM fn_keys) b),
		       EXISTS (SELECT 1 FROM fn_keys WHERE key = $1),
		       EXISTS (SELECT 1 FROM fn_keys WHERE key = $2)`, critKey, ruleCritKey).Scan(&onlyNew, &onlyOld, &hasCritKey, &hasRuleCritKey); err != nil {
		t.Fatalf("FAILINGKEYS: red - comparing alert_failing_keys() to inline ck: %v", err)
	}
	if onlyNew != 0 || onlyOld != 0 {
		t.Errorf("FAILINGKEYS: red - alert_failing_keys() differs from inline ck (only_in_fn=%d, only_in_inline=%d)", onlyNew, onlyOld)
	}
	if !hasCritKey {
		t.Errorf("FAILINGKEYS: red - alert_failing_keys() did not contain test critical findings key %q", critKey)
	}
	if !hasRuleCritKey {
		t.Errorf("FAILINGKEYS: red - alert_failing_keys() did not contain test critical alert_rule_findings key %q", ruleCritKey)
	}

	// Verify alert_channel_failing escalates chCrit and chRule to critical and keeps chWarn at warning.
	for _, tc := range []struct {
		ch   string
		want string
	}{
		{chCrit, "critical"},
		{chRule, "critical"},
		{chWarn, "warning"},
	} {
		var sev, setting, source string
		if err := pool.QueryRow(ctx, `SELECT severity, setting, source
			FROM pgvigil.alert_channel_failing WHERE value = $1`, tc.ch).Scan(&sev, &setting, &source); err != nil {
			t.Errorf("FAILINGKEYS: red - alert_channel_failing row for %s: %v", tc.ch, err)
			continue
		}
		if sev != tc.want || setting != "alert channel failing" || source != "pgvigil repository" {
			t.Errorf("FAILINGKEYS: red - alert_channel_failing(%s) = (%q, %q, %q); want (%q, %q, %q)",
				tc.ch, sev, setting, source, tc.want, "alert channel failing", "pgvigil repository")
		}
	}

	// Verify alert_channel_failing keeps 0154's exact column names, order, and types.
	rows, err := pool.Query(ctx, `SELECT a.attname::text, format_type(a.atttypid, a.atttypmod)
		FROM pg_attribute a
		WHERE a.attrelid = 'pgvigil.alert_channel_failing'::regclass AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got [][2]string
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			t.Fatal(err)
		}
		got = append(got, [2]string{name, typ})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	wantCols := [][2]string{
		{"instance_id", "integer"},
		{"severity", "text"},
		{"setting", "text"},
		{"value", "text"},
		{"suggested", "text"},
		{"detail", "text"},
		{"source", "text"},
		{"at", "timestamp with time zone"},
	}
	if len(got) != len(wantCols) {
		t.Fatalf("FAILINGKEYS: red - alert_channel_failing columns = %v; want %v", got, wantCols)
	}
	for i := range wantCols {
		if got[i] != wantCols[i] {
			t.Errorf("FAILINGKEYS: red - alert_channel_failing col %d = %v; want %v", i+1, got[i], wantCols[i])
		}
	}
}

// TestAlertFailingKeysFunctionForm (PGVIGIL_REPO_DSN; skipped without it): pgvigil.alert_failing_keys() exists, is
// LANGUAGE sql STABLE (not SECURITY DEFINER), and carries a non-null SET clause (proconfig not null) so PostgreSQL
// does not inline it into alert_channel_failing, and alert_channel_failing reads alert_failing_keys() rather than
// pgvigil.findings directly (0762, ALERT PASS BASE COST (iii)). Red before 0762, green after.
func TestAlertFailingKeysFunctionForm(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rp, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer rp.Close()
	if _, err := rp.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var lang, volatile string
	var secdef, hasConfig bool
	var cfg []string
	err = pool.QueryRow(ctx, `SELECT l.lanname::text, p.provolatile::text, p.prosecdef,
		p.proconfig IS NOT NULL, coalesce(p.proconfig, '{}')
		FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		JOIN pg_language l ON l.oid = p.prolang
		WHERE n.nspname = 'pgvigil' AND p.proname = 'alert_failing_keys' AND p.pronargs = 0`).
		Scan(&lang, &volatile, &secdef, &hasConfig, &cfg)
	if errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("FAILINGKEYS: red - pgvigil.alert_failing_keys() does not exist (0762 not applied)")
	}
	if err != nil {
		t.Fatal(err)
	}
	if lang != "sql" {
		t.Errorf("FAILINGKEYS: red - alert_failing_keys language = %q; want %q", lang, "sql")
	}
	if volatile != "s" {
		t.Errorf("FAILINGKEYS: red - alert_failing_keys provolatile = %q; want %q (STABLE)", volatile, "s")
	}
	if secdef {
		t.Errorf("FAILINGKEYS: red - alert_failing_keys is SECURITY DEFINER; want SECURITY INVOKER")
	}
	if !hasConfig || len(cfg) == 0 {
		t.Errorf("FAILINGKEYS: red - alert_failing_keys has no SET clause (proconfig is NULL/empty; PostgreSQL will inline it)")
	}

	var viewDef string
	if err := pool.QueryRow(ctx, `SELECT pg_get_viewdef('pgvigil.alert_channel_failing'::regclass)`).Scan(&viewDef); err != nil {
		t.Fatal(err)
	}
	low := strings.ToLower(viewDef)
	if !strings.Contains(low, "alert_failing_keys") {
		t.Errorf("FAILINGKEYS: red - alert_channel_failing view does not call alert_failing_keys()")
	}
	if strings.Contains(low, "findings") {
		t.Errorf("FAILINGKEYS: red - alert_channel_failing view still directly references a findings view:\n%s", viewDef)
	}
}

type explainPlanNode struct {
	NodeType     string            `json:"Node Type"`
	FunctionName string            `json:"Function Name"`
	RelationName string            `json:"Relation Name"`
	Plans        []explainPlanNode `json:"Plans"`
}

func walkExplainPlan(n explainPlanNode, fn func(explainPlanNode)) {
	fn(n)
	for _, child := range n.Plans {
		walkExplainPlan(child, fn)
	}
}

// TestAlertChannelFailingPlanNotInlined (PGVIGIL_REPO_DSN; skipped without it; no superuser needed):
// EXPLAIN (FORMAT JSON) SELECT severity FROM pgvigil.alert_channel_failing holds a Function Scan on
// alert_failing_keys and scans none of the findings arms' tables in the outer plan (0762, MINOR 4).
// Red if alert_failing_keys() is absent or inlined into alert_channel_failing; green with 0762 applied.
func TestAlertChannelFailingPlanNotInlined(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rp, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer rp.Close()
	if _, err := rp.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var raw string
	if err := pool.QueryRow(ctx, `EXPLAIN (FORMAT JSON) SELECT severity FROM pgvigil.alert_channel_failing`).Scan(&raw); err != nil {
		t.Fatalf("FAILINGKEYS: red - EXPLAIN alert_channel_failing: %v", err)
	}
	var doc []struct {
		Plan explainPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || len(doc) != 1 {
		t.Fatalf("FAILINGKEYS: red - parse EXPLAIN JSON: %v (len=%d)\n%s", err, len(doc), raw)
	}

	hasFnScan := false
	unexpected := map[string]bool{}
	walkExplainPlan(doc[0].Plan, func(n explainPlanNode) {
		if n.NodeType == "Function Scan" && n.FunctionName == "alert_failing_keys" {
			hasFnScan = true
		}
		if n.RelationName != "" {
			if n.RelationName != "alert_channels" && n.RelationName != "alert_log" && !strings.HasPrefix(n.RelationName, "alert_log_") {
				unexpected[n.RelationName] = true
			}
		}
	})
	if !hasFnScan {
		t.Errorf("FAILINGKEYS: red - outer plan of alert_channel_failing has no Function Scan on alert_failing_keys:\n%s", raw)
	}
	if len(unexpected) > 0 {
		rels := make([]string, 0, len(unexpected))
		for r := range unexpected {
			rels = append(rels, r)
		}
		sort.Strings(rels)
		t.Errorf("FAILINGKEYS: red - outer plan of alert_channel_failing scans non-channel tables (findings arms inlined?): %v", rels)
	}
}
