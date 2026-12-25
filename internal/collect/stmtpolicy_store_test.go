package collect

// The store row of statement text and plans under a narrowed query_text. A repository keeps the first text it reads
// of a statement (the statements import inserts it once per instance and queryid) and keeps a captured plan as it
// was captured, so an instance narrowed from full to normalized or none goes on showing the text stored before: on the
// Statements page and in three findings that quote it (temp-file spills, the worst plan of the last 7 days, a
// statement's regression). The owner's statements file clears them for the instances a site lists.
//
// Instance A reads a monitored server under full and is then narrowed to PGVIGIL_STMTPOLICY_MODE (none or
// normalized); instance B reads the same server under full throughout and is not listed. Two statements run on the
// server, each with a mark in a comment (pg_stat_statements keeps a statement's first text with its comments; the
// normalized form drops comments): A's mark and B's mark, so each instance stores both texts. Each instance gets the
// three findings' rows for its own statement: an hour of over 1 GB of temp files, a captured plan that removed most of
// the rows it read, and a regression computed now.
//
// PGVIGIL_REPO_DSN is a throwaway repository, PGVIGIL_STMTPOLICY_SERVER_DSN a superuser's keyword-form dsn of a server
// whose shared_preload_libraries holds PGVIGIL_STMTPOLICY_EXTENSION: pg_stat_statements (the default; the statements
// collection reads it) or pg_stat_monitor 2.x with no pg_stat_statements (the statements_monitor collection reads it,
// and the repository keeps each statement's first text in statements_monitor_total and hands it to the statements
// import at every read; the server's pgsm_bucket_time at most 10 s, since a read takes only finished buckets). The row
// makes the database stmtpol_<key>, the extension in it, and removes it. Each mark is in a comment and in a literal:
// pg_stat_statements keeps the comment and puts $n for the literal, pg_stat_monitor keeps the literal.
// PGVIGIL_STMTPOLICY_STATEMENTS is the statements file (scripts/clear-stored-definitions.sql by default).
// Its search reads every text, json, character and array column of every repository table with an instance_id column
// (statements_monitor_total among them, checked) in A's rows.
// The row wants, in this order: under full both marks stored for both instances (else it cannot judge); after A's
// read under the narrowed policy A's stored text still A's statement and its temp-file finding still quoting A's mark,
// with A's three findings showing (the fault it closes, as every build before this one leaves it); after the
// statements with A listed, neither mark in any row of A in a table that names an instance, none of A's three findings
// quoting it, and B's rows byte-equal; the statements a second time saying that A, listed, changed nothing, and
// nothing else; and A's next read under the narrowed policy storing what that policy stores (under none no text,
// under normalized a text with no mark), read back, with neither mark in any row of A after it.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
	"github.com/jackc/pgx/v5"
)

func TestStatementTextClearedOnAStore(t *testing.T) {
	repoDSN := os.Getenv("PGVIGIL_REPO_DSN")
	serverDSN := os.Getenv("PGVIGIL_STMTPOLICY_SERVER_DSN")
	if repoDSN == "" || serverDSN == "" {
		t.Skip("PGVIGIL_REPO_DSN and PGVIGIL_STMTPOLICY_SERVER_DSN not both set")
	}
	mode := os.Getenv("PGVIGIL_STMTPOLICY_MODE")
	if mode == "" {
		mode = "none"
	}
	if mode != "none" && mode != "normalized" {
		t.Fatalf("PGVIGIL_STMTPOLICY_MODE %q: none or normalized", mode)
	}
	stmts := os.Getenv("PGVIGIL_STMTPOLICY_STATEMENTS")
	if stmts == "" {
		stmts = "../../scripts/clear-stored-definitions.sql"
	}
	ext, collector := os.Getenv("PGVIGIL_STMTPOLICY_EXTENSION"), "statements"
	switch ext {
	case "", "pg_stat_statements":
		ext = "pg_stat_statements"
	case "pg_stat_monitor":
		collector = "statements_monitor"
	default:
		t.Fatalf("PGVIGIL_STMTPOLICY_EXTENSION %q: pg_stat_statements or pg_stat_monitor", ext)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	markA, markB := "StA9x"+key, "StB4y"+key
	db := "stmtpol_" + key
	// the run's own table: a server keeps the statements of a database dropped by an earlier run under the same query id
	// (the id does not depend on the database), and the repository keeps the first text of an id
	tbl := "stp_" + key
	ctx := context.Background()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	r, err := repo.Open(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	rc, err := pgx.Connect(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rc.Close(ctx) })
	if !slices.Contains(stmtPolicyColumns(ctx, t, rc), "statements_monitor_total.query") {
		t.Fatalf("the search does not read statements_monitor_total.query: the row cannot judge a pg_stat_monitor instance")
	}
	admin, err := pgx.Connect(ctx, serverDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(ctx) })
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+db); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)") })
	sc, err := pgx.Connect(ctx, serverDSN+" dbname="+db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sc.Close(ctx) })
	for _, s := range []string{
		"CREATE EXTENSION IF NOT EXISTS " + ext,
		"CREATE TABLE " + tbl + " (id int PRIMARY KEY, note text)",
		"INSERT INTO " + tbl + " SELECT g, 'n' || g FROM generate_series(1, 1000) g",
	} {
		if _, err := sc.Exec(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	// a pg_stat_monitor read takes only finished buckets: each run waits one bucket and a second
	var bucket time.Duration
	if ext == "pg_stat_monitor" {
		var secs int
		if err := sc.QueryRow(ctx, `SELECT setting::int FROM pg_settings WHERE name = 'pg_stat_monitor.pgsm_bucket_time'`).Scan(&secs); err != nil {
			t.Fatal(err)
		}
		if secs > 10 {
			t.Fatalf("pg_stat_monitor.pgsm_bucket_time is %d s: the row wants a server started with 10 s or less", secs)
		}
		bucket = time.Duration(secs+1) * time.Second
	}
	// the comment inside the statement: PostgreSQL 18's pg_stat_statements keeps a statement's text from its first
	// token, so a leading comment is not kept there (13 kept it)
	stmtA := "SELECT /* " + markA + " */ count(*) FROM " + tbl + " WHERE note = 'n7' AND note <> '" + markA + "'"
	stmtB := "SELECT /* " + markB + " */ count(*) FROM " + tbl + " WHERE id > 3 AND note <> '" + markB + "'"
	run := func() {
		t.Helper()
		for _, s := range []string{stmtA, stmtB, stmtA, stmtB} {
			if _, err := sc.Exec(ctx, s); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
		time.Sleep(bucket)
	}

	inA := config.Instance{Name: "stmtpol-a-" + key, DSNRaw: serverDSN + " dbname=" + db}
	inB := config.Instance{Name: "stmtpol-b-" + key, DSNRaw: serverDSN + " dbname=" + db, QueryText: "full"}
	read := func(in config.Instance, qt string) {
		t.Helper()
		in.QueryText = qt
		res := RunOnce(ctx, quiet, r, in, collector)
		if res.Err != nil {
			t.Fatalf("%s's statements under %s: %v", in.Name, qt, res.Err)
		}
		t.Logf("%s's statements under %s: %d rows%s", in.Name, qt, res.Rows, res.Note)
	}

	// under full: both instances read both statements twice (the second read gives each a delta: they still run)
	run()
	read(inA, "full")
	read(inB, "full")
	run()
	read(inA, "full")
	read(inB, "full")
	idA, idB := defPolicyInstance(ctx, t, rc, inA.Name), defPolicyInstance(ctx, t, rc, inB.Name)
	qidA, qidB := stmtPolicyQueryid(ctx, t, rc, idA, markA), stmtPolicyQueryid(ctx, t, rc, idA, markB)
	for _, x := range []struct {
		id   int
		mark string
	}{{idA, markA}, {idA, markB}, {idB, markA}, {idB, markB}} {
		if stmtPolicyQueryid(ctx, t, rc, x.id, x.mark) == 0 {
			var texts []string
			if rows, err := rc.Query(ctx, `SELECT left(query, 200) FROM pgvigil.statement_text WHERE instance_id = $1 AND strpos(query, $2) > 0`, x.id, tbl); err == nil {
				texts, _ = pgx.CollectRows(rows, pgx.RowTo[string])
			}
			t.Fatalf("under full instance %d stored no text holding %s: the row cannot judge (its texts naming %s: %q)", x.id, x.mark, tbl, texts)
		}
	}
	var deltas int
	if err := rc.QueryRow(ctx, `SELECT count(*) FROM pgvigil.statements_delta WHERE instance_id = $1 AND queryid = $2`, idA, qidA).Scan(&deltas); err != nil {
		t.Fatal(err)
	}
	t.Logf("A's statement still runs: %d delta row(s) of queryid %d", deltas, qidA)
	if deltas == 0 {
		t.Errorf("A's statement has no delta row: the row does not show a statement that still runs")
	}

	// the three findings' rows, each instance for its own statement (as the temp-file read, a captured plan and the
	// regression computation write them)
	seed := func(id int, qid int64) {
		t.Helper()
		var q string
		if err := rc.QueryRow(ctx, `SELECT query FROM pgvigil.statement_text WHERE instance_id = $1 AND queryid = $2`, id, qid).Scan(&q); err != nil {
			t.Fatal(err)
		}
		doc := fmt.Sprintf(`{"Query Text": %q, "Plan": {"Node Type": "Seq Scan", "Relation Name": "stp_t", "Schema": "public", "Alias": "stp_t",`+ // the plan's own words, not the run's table
			` "Plan Rows": 1000, "Actual Rows": 10, "Actual Loops": 1, "Filter": "(note = 'n7'::text)", "Rows Removed by Filter": 200000},`+
			` "Execution Time": 900}`, q)
		for _, s := range []struct {
			sql  string
			args []any
		}{
			{`SELECT pgvigil.ensure_month_partition('temp_sample', now())`, nil},
			{`INSERT INTO pgvigil.temp_sample (instance_id, snapshot_at, source, dbid, userid, queryid, toplevel, datname, usename, temp_written_bytes)
			  VALUES ($1, date_trunc('hour', now()), 'statement', 16384, 10, $2, true, 'stp', 'stp', 2147483648)`, []any{id, qid}},
			{`INSERT INTO pgvigil.plans (instance_id, plan_key, source, first_seen, captured_at, queryid, datname, usename, query, duration_ms,
			                             analyzed, format, plan_text, plan)
			  VALUES ($1, $5, 'explain', now(), now(), $2, 'stp', 'stp', $3, 900, true, 'json', $4, $6::jsonb)`,
				[]any{id, qid, q, doc, fmt.Sprintf("explain:stp:%d", qid), doc}},
			{`INSERT INTO pgvigil.compare_findings_cache (instance_id, queryid, computed_at, value, detail)
			  VALUES ($1, $2, now(), 'x12.0 pages a call',
			          'the statement ran 1500 calls in the 24 hours at 900 pages a call and 1200 ms in all (1 day earlier: 75 pages a call): ' || $3)`,
				[]any{id, qid, q}},
		} {
			if _, err := rc.Exec(ctx, s.sql, s.args...); err != nil {
				t.Fatalf("%s: %v", s.sql, err)
			}
		}
	}
	seed(idA, qidA)
	seed(idB, stmtPolicyQueryid(ctx, t, rc, idB, markB))

	// A narrowed: its next read keeps the text stored before (the fault this row closes)
	run()
	read(inA, mode)
	fa := stmtPolicyFindings(ctx, t, rc, idA)
	t.Logf("A's three findings under %s before the statements: %s", mode, strings.Join(fa, " | "))
	if len(fa) < 3 {
		t.Errorf("A's three findings did not all show (%d): the row cannot judge the findings", len(fa))
	}
	if q := stmtPolicyQueryid(ctx, t, rc, idA, markA); q != qidA {
		t.Fatalf("after A's read under %s its stored text holding %s is queryid %d, not %d: the row cannot judge", mode, markA, q, qidA)
	}
	spills := false
	for _, f := range fa {
		spills = spills || (strings.HasPrefix(f, "temp-file spills: ") && strings.Contains(f, markA))
	}
	if !spills {
		t.Fatalf("after A's read under %s its temp-file finding does not quote %s: the row cannot judge", mode, markA)
	}
	if hits := stmtPolicySearch(ctx, t, rc, idA, markA); len(hits) == 0 {
		t.Errorf("before the statements A holds no mark: the fault this row closes did not show")
	} else {
		t.Logf("before the statements A's mark in: %s", strings.Join(hits, ", "))
	}
	beforeB := stmtPolicyTexts(ctx, t, rc, idB)

	// the owner's statements with A listed
	text, err := os.ReadFile(stmts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text), defPolicyListed) {
		t.Fatalf("the statements hold no list of instances (%s)", defPolicyListed)
	}
	listed := strings.Replace(string(text), defPolicyListed, "'"+inA.Name+"'", 1)
	first := defPolicyRun(ctx, t, rc, listed)
	t.Logf("the statements' first run: %s", strings.Join(first, " | "))
	for _, l := range first {
		if strings.Contains(l, inB.Name) {
			t.Errorf("the statements changed rows of an instance they were not given: %s", l)
		}
	}
	for _, mark := range []string{markA, markB} {
		hits := stmtPolicySearch(ctx, t, rc, idA, mark)
		t.Logf("after the statements: %s in %d column(s) of A's rows: %s", mark, len(hits), strings.Join(hits, ", "))
		for _, h := range hits {
			t.Errorf("after the statements %s is still stored for A in %s", mark, h)
		}
	}
	for _, f := range stmtPolicyFindings(ctx, t, rc, idA) {
		if strings.Contains(f, markA) || strings.Contains(f, markB) {
			t.Errorf("after the statements A's finding still quotes the text: %s", f)
		}
	}
	if got := stmtPolicyTexts(ctx, t, rc, idB); got != beforeB {
		t.Errorf("an instance not listed (on full) had its statement text, plans or findings' rows changed by the statements")
	}
	if fb := stmtPolicyFindings(ctx, t, rc, idB); !strings.Contains(strings.Join(fb, " "), markB) {
		t.Errorf("B's findings no longer quote B's statement: %v", fb)
	}
	defPolicyLines(t, "the statements' second run", defPolicyRun(ctx, t, rc, listed), []string{defPolicyNothing(inA.Name)})

	// what A's next read under the narrowed policy stores, read back
	run()
	read(inA, mode)
	var stored []string
	rows, err := rc.Query(ctx, `SELECT queryid::text || ': ' || coalesce(query, '(no text)') FROM pgvigil.statement_text
	                             WHERE instance_id = $1 AND queryid IN ($2, $3) ORDER BY queryid`, idA, qidA, qidB)
	if err != nil {
		t.Fatal(err)
	}
	if stored, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	t.Logf("A's statement text after its next read under %s: %d row(s): %s", mode, len(stored), strings.Join(stored, " | "))
	switch mode {
	case "none":
		if len(stored) != 0 {
			t.Errorf("under none A's next read stored text: %v", stored)
		}
	case "normalized":
		if len(stored) == 0 {
			t.Errorf("under normalized A's next read stored no text for its two statements")
		}
	}
	for _, s := range stored {
		if strings.Contains(s, markA) || strings.Contains(s, markB) {
			t.Errorf("A's next read under %s stored a mark: %s", mode, s)
		}
	}
	for _, mark := range []string{markA, markB} {
		hits := stmtPolicySearch(ctx, t, rc, idA, mark)
		t.Logf("after A's next read: %s in %d column(s) of A's rows: %s", mark, len(hits), strings.Join(hits, ", "))
		for _, h := range hits {
			t.Errorf("after A's next read under %s, %s is stored for A again in %s", mode, mark, h)
		}
	}
	t.Logf("A's three findings after its next read: %s", strings.Join(stmtPolicyFindings(ctx, t, rc, idA), " | "))
}

// stmtPolicyQueryid is the queryid of an instance's stored statement whose text holds s (0: none).
func stmtPolicyQueryid(ctx context.Context, t *testing.T, c *pgx.Conn, id int, s string) int64 {
	t.Helper()
	var q int64
	if err := c.QueryRow(ctx, `SELECT coalesce(min(queryid), 0) FROM pgvigil.statement_text WHERE instance_id = $1 AND strpos(query, $2) > 0`,
		id, s).Scan(&q); err != nil {
		t.Fatal(err)
	}
	return q
}

// stmtPolicyFindings is an instance's rows of the three findings that quote a statement, each '<check>: <value>: <detail>'.
func stmtPolicyFindings(ctx context.Context, t *testing.T, c *pgx.Conn, id int) []string {
	t.Helper()
	rows, err := c.Query(ctx, `
SELECT setting || ': ' || coalesce(value, '') || ': ' || coalesce(detail, '') FROM (
  SELECT setting, value, detail FROM pgvigil.memory_findings WHERE instance_id = $1 AND setting = 'temp-file spills' AND value LIKE '% in an hour'
  UNION ALL SELECT setting, value, detail FROM pgvigil.plan_findings WHERE instance_id = $1
  UNION ALL SELECT setting, value, detail FROM pgvigil.compare_findings WHERE instance_id = $1) f ORDER BY 1`, id)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// stmtPolicyTexts is one md5 over an instance's statement text, plans, temp-file rows and regression rows.
func stmtPolicyTexts(ctx context.Context, t *testing.T, c *pgx.Conn, id int) string {
	t.Helper()
	var sum string
	if err := c.QueryRow(ctx, `
SELECT coalesce(md5(string_agg(x, '|' ORDER BY x)), '-') FROM (
  SELECT 's' || s.queryid || coalesce(s.query, '') AS x FROM pgvigil.statement_text s WHERE s.instance_id = $1
  UNION ALL SELECT 'p' || p.plan_key || coalesce(p.query, '') || p.plan_text FROM pgvigil.plans p WHERE p.instance_id = $1
  UNION ALL SELECT 'c' || c.queryid || c.detail FROM pgvigil.compare_findings_cache c WHERE c.instance_id = $1
  UNION ALL SELECT 't' || m.queryid || m.temp_written_bytes FROM pgvigil.temp_sample m WHERE m.instance_id = $1) t`, id).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	return sum
}

// stmtPolicySearch is every table.column of stmtPolicyColumns whose values hold s in a row of instance id.
func stmtPolicySearch(ctx context.Context, t *testing.T, c *pgx.Conn, id int, s string) []string {
	t.Helper()
	cols := stmtPolicyColumns(ctx, t, c)
	var hits []string
	for _, tc := range cols {
		rel, att, _ := strings.Cut(tc, ".")
		var n int
		q := fmt.Sprintf(`SELECT count(*) FROM pgvigil.%s WHERE instance_id = $2 AND strpos(%s::text, $1) > 0`,
			pgx.Identifier{rel}.Sanitize(), pgx.Identifier{att}.Sanitize())
		if err := c.QueryRow(ctx, q, s, id).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if n > 0 {
			hits = append(hits, fmt.Sprintf("%s (%d)", tc, n))
		}
	}
	sort.Strings(hits)
	t.Logf("searched %d column(s) of the instance's rows", len(cols))
	return hits
}

// stmtPolicyColumns is every 'table.column' of the repository's own tables that name an instance (an instance_id
// column; a partitioned table once, by its parent) whose type is text, json, jsonb, character or a text array.
func stmtPolicyColumns(ctx context.Context, t *testing.T, c *pgx.Conn) []string {
	t.Helper()
	rows, err := c.Query(ctx, `
SELECT cl.relname::text, a.attname::text
  FROM pg_class cl
  JOIN pg_namespace n ON n.oid = cl.relnamespace
  JOIN pg_attribute a ON a.attrelid = cl.oid AND a.attnum > 0 AND NOT a.attisdropped
 WHERE n.nspname = 'pgvigil' AND cl.relkind IN ('r', 'p') AND NOT cl.relispartition
   AND a.atttypid IN ('text'::regtype, 'varchar'::regtype, 'bpchar'::regtype, 'json'::regtype, 'jsonb'::regtype,
                      'text[]'::regtype, 'varchar[]'::regtype, 'name'::regtype)
   AND EXISTS (SELECT 1 FROM pg_attribute i WHERE i.attrelid = cl.oid AND i.attname = 'instance_id' AND NOT i.attisdropped)`)
	if err != nil {
		t.Fatal(err)
	}
	var cols []string
	for rows.Next() {
		var rel, att string
		if err := rows.Scan(&rel, &att); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, rel+"."+att)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(cols)
	return cols
}
