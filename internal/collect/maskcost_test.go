package collect

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// maskExplained is what EXPLAIN (ANALYZE, SUMMARY, FORMAT JSON) reports of one statement: its planning time and its
// execution time apart, in milliseconds, and the rows its top node returned.
type maskExplained struct {
	Plan struct {
		ActualRows float64 `json:"Actual Rows"`
		TotalCost  float64 `json:"Total Cost"`
	} `json:"Plan"`
	Planning  float64 `json:"Planning Time"`
	Execution float64 `json:"Execution Time"`
	// JIT is the section EXPLAIN adds when the statement was compiled by the server's JIT; nil when it was not
	JIT *struct {
		Functions int `json:"Functions"`
		Options   struct {
			Inlining     bool `json:"Inlining"`
			Optimization bool `json:"Optimization"`
		} `json:"Options"`
	} `json:"JIT"`
}

// jitText is e's JIT section in words.
func (e maskExplained) jitText() string {
	if e.JIT == nil {
		return "JIT none"
	}
	return fmt.Sprintf("JIT %d functions, inlining %t, optimization %t", e.JIT.Functions, e.JIT.Options.Inlining, e.JIT.Options.Optimization)
}

func maskExplain(ctx context.Context, c *pgx.Conn, q string, args ...any) (maskExplained, error) {
	var raw string
	if err := c.QueryRow(ctx, q, args...).Scan(&raw); err != nil {
		return maskExplained{}, err
	}
	var out []maskExplained
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out) != 1 {
		return maskExplained{}, fmt.Errorf("the plan's JSON: %v (%d plans)", err, len(out))
	}
	return out[0], nil
}

// maskCostLoad is the host's one-minute load average as /proc/loadavg gives it, or "?" where it cannot be read. The
// rows run on the box beside its lab servers, so it is the load those servers worked under.
func maskCostLoad() string {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "?"
	}
	if f := strings.Fields(string(b)); len(f) > 0 {
		return f[0]
	}
	return "?"
}

// maskCostRuns is how many times a shape over many rows is explained: PGVIGIL_MASKCOST_RUNS, else 3. A run that
// compares trees sets 1 and runs the trees in turn, so a change of the box's load falls on every tree alike.
func maskCostRuns() int {
	if n, err := strconv.Atoi(os.Getenv("PGVIGIL_MASKCOST_RUNS")); err == nil && n > 0 {
		return n
	}
	return 3
}

// maskCostPrint tells a set of texts by its count, its bytes and the first 16 hex digits of the sha256 of the texts
// joined by a zero byte: two trees that print the same line measured the same texts.
func maskCostPrint(texts []string) string {
	n := 0
	for _, s := range texts {
		n += len(s)
	}
	h := sha256.Sum256([]byte(strings.Join(texts, "\x00")))
	return fmt.Sprintf("%d texts, %d bytes, sha256 %x", len(texts), n, h[:8])
}

// maskCostOverRows explains maskSQL over every row of table (one text column t) runs times, the read's own shape, and
// logs each run's planning, execution and execution a row, with the server's yardstick and the host's load read just
// before it. It fails on a failed statement, or when the top node did not return rows rows.
func maskCostOverRows(ctx context.Context, t *testing.T, c *pgx.Conn, ver, label, table string, rows, runs int, yardstick func() time.Duration) {
	t.Helper()
	q := `EXPLAIN (ANALYZE, TIMING OFF, SUMMARY, FORMAT JSON) SELECT ` + maskSQL("u.t") + ` FROM ` + table + ` u`
	for run := 1; run <= runs; run++ {
		y, l := yardstick(), maskCostLoad()
		e, err := maskExplain(ctx, c, q)
		if err != nil {
			t.Fatalf("MASKCOST %s %s: %v", ver, label, err)
		}
		if e.Plan.ActualRows != float64(rows) {
			t.Fatalf("MASKCOST %s %s: %v rows, not %d", ver, label, e.Plan.ActualRows, rows)
		}
		t.Logf("MASKCOST %s %s, run %d: %d rows; planning %.3f ms, execution %.3f ms (%.3f ms a row); yardstick %s, load1 %s; cost %.0f, %s",
			ver, label, run, rows, e.Planning, e.Execution, e.Execution/float64(rows), y.Round(time.Millisecond), l, e.Plan.TotalCost, e.jitText())
	}
}

// TestMaskSQLJIT (PGVIGIL_PWDFORMS_DSNS; skipped without): whether the server's JIT compiles a read that sends
// maskSQL, and what it costs. The server compiles a statement when its estimated cost is over jit_above_cost, decided at
// plan time (PostgreSQL's 'When to JIT?' page). On each server it logs pg_jit_available() and the four settings; then
// three tables - the pwdForms texts once (119 rows), five times (595 rows), and the server's own view definitions with
// no password word five times - are each read as one statement with jit on, off, on and off in turn in one session, so
// the cost a statement and the cost a row can be told apart; then the planned cost of the collector's own sessions read
// (EXPLAIN without ANALYZE: the read is not run). A measuring row, no bound: it fails only when a statement fails, or
// when it read no text or no row.
func TestMaskSQLJIT(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	var texts []string
	for _, f := range pwdForms() {
		texts = append(texts, f.text)
	}
	word := sqlLit(pwAnyWordRE)
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		var num string
		if err := c.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&num); err != nil || len(num) < 2 {
			t.Fatalf("the server's version: %v", err)
		}
		ver := num[:2]
		yardstick := func() time.Duration {
			t0 := time.Now()
			if _, err := c.Exec(ctx, `SELECT count(*) FROM generate_series(1, 200000) g WHERE md5(g::text) LIKE '_ab_'`); err != nil {
				t.Fatalf("MASKCOST %s yardstick: %v", ver, err)
			}
			return time.Since(t0)
		}
		var avail bool
		var jit, above, inline, optimize string
		if err := c.QueryRow(ctx, `SELECT pg_jit_available(), current_setting('jit'), current_setting('jit_above_cost'),
       current_setting('jit_inline_above_cost'), current_setting('jit_optimize_above_cost')`).Scan(&avail, &jit, &above, &inline, &optimize); err != nil {
			t.Fatalf("MASKCOST %s the JIT settings: %v", ver, err)
		}
		t.Logf("MASKCOST %s JIT available %t; jit %s, jit_above_cost %s, jit_inline_above_cost %s, jit_optimize_above_cost %s",
			ver, avail, jit, above, inline, optimize)
		for _, tb := range []struct{ name, times string }{{"pgv_jit_once", "1"}, {"pgv_jit_five", "5"}} {
			if _, err := c.Exec(ctx, `CREATE TEMP TABLE `+tb.name+` (t text)`); err != nil {
				t.Fatalf("MASKCOST %s the tables: %v", ver, err)
			}
			if _, err := c.Exec(ctx, `INSERT INTO `+tb.name+` SELECT s FROM unnest($1::text[]) AS s, generate_series(1, `+tb.times+`)`, texts); err != nil {
				t.Fatalf("MASKCOST %s the rows: %v", ver, err)
			}
		}
		if _, err := c.Exec(ctx, `CREATE TEMP TABLE pgv_jit_plain AS SELECT v.t FROM (SELECT pg_get_viewdef(c.oid) AS t
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind = 'v' AND n.nspname IN ('pg_catalog', 'information_schema')) v, generate_series(1, 5) WHERE NOT v.t ~* `+word); err != nil {
			t.Fatalf("MASKCOST %s the view definitions: %v", ver, err)
		}
		for _, tb := range []struct{ name, label string }{
			{"pgv_jit_once", "the texts once"}, {"pgv_jit_five", "the texts five times"}, {"pgv_jit_plain", "no word, five times"},
		} {
			var n int
			if err := c.QueryRow(ctx, `SELECT count(*) FROM `+tb.name).Scan(&n); err != nil || n == 0 {
				t.Fatalf("MASKCOST %s %s: %v (%d rows)", ver, tb.name, err, n)
			}
			for _, j := range []string{"on", "off", "on", "off"} {
				if _, err := c.Exec(ctx, `SET jit = `+j); err != nil {
					t.Fatalf("MASKCOST %s SET jit = %s: %v", ver, j, err)
				}
				maskCostOverRows(ctx, t, c, ver, tb.label+", jit "+j, tb.name, n, 1, yardstick)
			}
		}
		if _, err := c.Exec(ctx, `RESET jit`); err != nil {
			t.Fatalf("MASKCOST %s RESET jit: %v", ver, err)
		}
		qid := "NULL::bigint"
		if num >= "140000" {
			qid = "a.query_id"
		}
		e, err := maskExplain(ctx, c, `EXPLAIN (FORMAT JSON) `+fmt.Sprintf(sessionsSQL, qid, maskSQL("a.query")))
		if err != nil {
			t.Fatalf("MASKCOST %s the sessions read's plan: %v", ver, err)
		}
		t.Logf("MASKCOST %s the sessions read, planned (not run): cost %.0f against jit_above_cost %s and jit_optimize_above_cost %s",
			ver, e.Plan.TotalCost, above, optimize)
		_ = c.Close(ctx)
		cancel()
	}
}

// TestMaskSQLPlanAndExecution (PGVIGIL_PWDFORMS_DSNS: one DSN a lab server, separated by '|'; skipped without): where
// the server copy's time goes, planning or execution, in two shapes.
//
// The first is one statement a text with the text as its parameter ('SELECT ' + maskSQL($1::text)), the form
// TestMaskSQLShortTexts sends: the server plans each call with the text known, so an expression over it can be worked
// out while it plans. It is read three ways: EXPLAIN's planning and execution time a text, and the time the plain
// statement takes a text at the client.
//
// The second is one statement over many rows of a table, the form a read sends maskSQL in (over a column): planned
// once, worked out a row at a time while it executes. The same texts, five times each, stand in a temporary table, and
// the statement is explained three times.
//
// EXPLAIN runs with TIMING OFF, so no clock is read a node and a row; its Execution Time is still the whole run's. A
// fixed server-side CPU yardstick is logged before and after, and before each run over the rows with the host's load,
// so the times can be read against the box's load. The texts are told by their count, bytes and hash, and the rows by
// how many hold a word (the CASE's THEN branch in maskSQL), so a run at another tree shows it measured the same rows.
// PGVIGIL_MASKCOST_ROWS_ONLY (any value) leaves the first shape out; PGVIGIL_MASKCOST_RUNS sets the runs over the
// rows. A measuring row, no bound: it fails only when a statement fails, or when it read no text or no row.
func TestMaskSQLPlanAndExecution(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	var texts []string
	for _, f := range pwdForms() {
		texts = append(texts, f.text)
	}
	if len(texts) == 0 {
		t.Fatal("no text to read")
	}
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		var ver string
		if err := c.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&ver); err != nil || len(ver) < 2 {
			t.Fatalf("the server's version: %v", err)
		}
		ver = ver[:2]
		yardstick := func() time.Duration {
			t0 := time.Now()
			if _, err := c.Exec(ctx, `SELECT count(*) FROM generate_series(1, 200000) g WHERE md5(g::text) LIKE '_ab_'`); err != nil {
				t.Fatalf("MASKCOST %s yardstick: %v", ver, err)
			}
			return time.Since(t0)
		}
		y0 := yardstick()
		t.Logf("MASKCOST %s the texts: %s; the statement over the rows %d bytes", ver, maskCostPrint(texts), len(maskSQL("u.t")))
		if os.Getenv("PGVIGIL_MASKCOST_ROWS_ONLY") == "" {
			maskCostOneEach(ctx, t, c, ver, texts)
		}

		// the second shape: one statement over many rows
		if _, err := c.Exec(ctx, `CREATE TEMP TABLE pgv_mask_cost (t text)`); err != nil {
			t.Fatalf("MASKCOST %s the table: %v", ver, err)
		}
		if _, err := c.Exec(ctx, `INSERT INTO pgv_mask_cost SELECT s FROM unnest($1::text[]) AS s, generate_series(1, 5)`, texts); err != nil {
			t.Fatalf("MASKCOST %s the rows: %v", ver, err)
		}
		var withWord int
		if err := c.QueryRow(ctx, `SELECT count(*) FROM pgv_mask_cost WHERE t ~* `+sqlLit(pwAnyWordRE)).Scan(&withWord); err != nil {
			t.Fatalf("MASKCOST %s the rows with a word: %v", ver, err)
		}
		rows := 5 * len(texts)
		t.Logf("MASKCOST %s one statement over many rows: %d rows, %d of them hold a word", ver, rows, withWord)
		maskCostOverRows(ctx, t, c, ver, "one statement over many rows", "pgv_mask_cost", rows, maskCostRuns(), yardstick)
		t.Logf("MASKCOST %s yardstick %s before, %s after", ver, y0.Round(time.Millisecond), yardstick().Round(time.Millisecond))
		_ = c.Close(ctx)
		cancel()
	}
}

// maskCostOneEach is the first shape of TestMaskSQLPlanAndExecution: one statement a text, the text as its parameter
// (or as a literal where the server refuses EXPLAIN with a parameter), read as EXPLAIN's planning and execution a text
// and as the plain statement's time a text at the client.
func maskCostOneEach(ctx context.Context, t *testing.T, c *pgx.Conn, ver string, texts []string) {
	t.Helper()
	const explain = `EXPLAIN (ANALYZE, TIMING OFF, SUMMARY, FORMAT JSON) SELECT `
	qb := explain + maskSQL("$1::text")
	form := "the text as a parameter"
	if _, err := maskExplain(ctx, c, qb, texts[0]); err != nil { // the patterns made once; and the form tried
		t.Logf("MASKCOST %s: EXPLAIN with a parameter refused (%v): each text is sent as a literal", ver, err)
		form = "the text as a literal"
	}
	var plan, exec float64
	for _, s := range texts {
		q, args := qb, []any{s}
		if form != "the text as a parameter" {
			q, args = explain+maskSQL(sqlLit(s)+"::text"), nil
		}
		e, err := maskExplain(ctx, c, q, args...)
		if err != nil {
			t.Fatalf("MASKCOST %s one statement a text: %v", ver, err)
		}
		if e.Plan.ActualRows != 1 {
			t.Fatalf("MASKCOST %s one statement a text: %v rows, not 1", ver, e.Plan.ActualRows)
		}
		plan += e.Planning
		exec += e.Execution
	}
	qs := `SELECT ` + maskSQL("$1::text")
	var got string
	if err := c.QueryRow(ctx, qs, texts[0]).Scan(&got); err != nil {
		t.Fatalf("MASKCOST %s the plain statement: %v", ver, err)
	}
	t0 := time.Now()
	for _, s := range texts {
		if err := c.QueryRow(ctx, qs, s).Scan(&got); err != nil {
			t.Fatalf("MASKCOST %s the plain statement: %v", ver, err)
		}
	}
	client := time.Since(t0)
	n := float64(len(texts))
	t.Logf("MASKCOST %s one statement a text (%s): %d texts; planning %.3f ms a text, execution %.3f ms a text; the plain statement %.3f ms a text at the client",
		ver, form, len(texts), plan/n, exec/n, float64(client.Microseconds())/n/1000)
}

// TestMaskSQLNoWordRead (PGVIGIL_PWDFORMS_DSNS; skipped without): what a read pays whose texts hold no password word,
// and a read where one row in ten holds one, in the read's own shape (one statement over many rows).
//
// The texts with no word are the server's own view definitions - pg_get_viewdef of every view of pg_catalog and
// information_schema - left out where the mask's word test matches (pwAnyWordRE, the CASE's own condition in maskSQL):
// statements the server's authors wrote, each taking maskSQL's ELSE branch. Each stands five times in a table. The
// mixed read adds the pwdForms texts that hold a word, in turn, until they are one row in ten of it: a site's activity
// holds far fewer such texts, so the mixed figure bounds an ordinary read from above. A measuring row, no bound: it
// fails only when a statement fails, or when it read no text or no row.
func TestMaskSQLNoWordRead(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	var words []string
	for _, f := range pwdForms() {
		words = append(words, f.text)
	}
	word := sqlLit(pwAnyWordRE)
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		var ver string
		if err := c.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&ver); err != nil || len(ver) < 2 {
			t.Fatalf("the server's version: %v", err)
		}
		ver = ver[:2]
		yardstick := func() time.Duration {
			t0 := time.Now()
			if _, err := c.Exec(ctx, `SELECT count(*) FROM generate_series(1, 200000) g WHERE md5(g::text) LIKE '_ab_'`); err != nil {
				t.Fatalf("MASKCOST %s yardstick: %v", ver, err)
			}
			return time.Since(t0)
		}
		rs, err := c.Query(ctx, `SELECT pg_get_viewdef(c.oid), pg_get_viewdef(c.oid) ~* `+word+`
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind = 'v' AND n.nspname IN ('pg_catalog', 'information_schema')
 ORDER BY n.nspname, c.relname`)
		if err != nil {
			t.Fatalf("MASKCOST %s the view definitions: %v", ver, err)
		}
		var plain []string
		left := 0
		for rs.Next() {
			var d string
			var w bool
			if err := rs.Scan(&d, &w); err != nil {
				t.Fatalf("MASKCOST %s the view definitions: %v", ver, err)
			}
			if w {
				left++
				continue
			}
			plain = append(plain, d)
		}
		if err := rs.Err(); err != nil || len(plain) == 0 {
			t.Fatalf("MASKCOST %s the view definitions: %v (%d with no word)", ver, err, len(plain))
		}
		t.Logf("MASKCOST %s the texts with no word: %s (the views of pg_catalog and information_schema; %d left out for holding a word)",
			ver, maskCostPrint(plain), left)
		if _, err := c.Exec(ctx, `CREATE TEMP TABLE pgv_mask_plain (t text)`); err != nil {
			t.Fatalf("MASKCOST %s the table: %v", ver, err)
		}
		if _, err := c.Exec(ctx, `INSERT INTO pgv_mask_plain SELECT s FROM unnest($1::text[]) AS s, generate_series(1, 5)`, plain); err != nil {
			t.Fatalf("MASKCOST %s the rows: %v", ver, err)
		}
		n := 5 * len(plain)
		maskCostOverRows(ctx, t, c, ver, "no word, one statement over many rows", "pgv_mask_plain", n, maskCostRuns(), yardstick)

		if _, err := c.Exec(ctx, `CREATE TEMP TABLE pgv_mask_mixed AS SELECT t FROM pgv_mask_plain`); err != nil {
			t.Fatalf("MASKCOST %s the mixed table: %v", ver, err)
		}
		add := (n + 8) / 9 // one row in ten of the whole
		tag, err := c.Exec(ctx, `INSERT INTO pgv_mask_mixed
SELECT w.s FROM (SELECT s, row_number() OVER () AS i FROM unnest($1::text[]) AS s WHERE s ~* `+word+`) w, generate_series(1, $2::int) g
 ORDER BY g, w.i LIMIT $2::int`, words, add)
		if err != nil {
			t.Fatalf("MASKCOST %s the mixed rows: %v", ver, err)
		}
		if int(tag.RowsAffected()) != add {
			t.Fatalf("MASKCOST %s the mixed rows: %d with a word, not %d", ver, tag.RowsAffected(), add)
		}
		t.Logf("MASKCOST %s the mixed read: %d rows, %d of them hold a word (%.1f %%)", ver, n+add, add, 100*float64(add)/float64(n+add))
		maskCostOverRows(ctx, t, c, ver, "one row in ten with a word, one statement over many rows", "pgv_mask_mixed", n+add, maskCostRuns(), yardstick)
		_ = c.Close(ctx)
		cancel()
	}
}
