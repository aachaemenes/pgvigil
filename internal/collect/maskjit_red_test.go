package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// maskJITConn opens a session set up as the collector's own (sessionSetup) and gives its server_version_num.
func maskJITConn(t *testing.T, dsn string) (context.Context, context.CancelFunc, *pgx.Conn, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, sessionSetup); err != nil {
		cancel()
		t.Fatalf("the collector's session setup: %v", err)
	}
	var num string
	if err := c.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&num); err != nil {
		cancel()
		t.Fatalf("the server's version: %v", err)
	}
	return ctx, cancel, c, num
}

// maskJITSettings reads, through readMasked, the settings a read's own transaction runs under, and then the same
// settings on the same connection after it, and checks both: inside, read only and the session's statement_timeout,
// and jit off where the server has the setting; after, jit back at the server's own value and the connection outside
// any transaction.
func maskJITSettings(ctx context.Context, t *testing.T, c *pgx.Conn, ver string) {
	t.Helper()
	const q = `SELECT current_setting('transaction_read_only') AS ro, current_setting('statement_timeout') AS st,
       coalesce(current_setting('jit', true), '(none)') AS jit`
	var jit0, st0 string
	if err := c.QueryRow(ctx, `SELECT coalesce(current_setting('jit', true), '(none)'), current_setting('statement_timeout')`).Scan(&jit0, &st0); err != nil {
		t.Fatalf("JITREAD %s the session's settings: %v", ver, err)
	}
	in, err := readMasked(ctx, c, "settings", q, q)
	if err != nil || len(in) != 1 {
		t.Fatalf("JITREAD %s the settings inside a masked read: %v (%d rows)", ver, err, len(in))
	}
	ro, st, jit := fmt.Sprint(in[0]["ro"]), fmt.Sprint(in[0]["st"]), fmt.Sprint(in[0]["jit"])
	wantJIT := "off"
	if jit0 == "(none)" {
		wantJIT = "(none)"
	}
	t.Logf("JITREAD %s inside a masked read: transaction_read_only %s, statement_timeout %s, jit %s (the session: jit %s, statement_timeout %s)",
		ver, ro, st, jit, jit0, st0)
	if ro != "on" || st != st0 {
		t.Errorf("JITREAD %s red - inside a masked read transaction_read_only %s and statement_timeout %s, not on and %s", ver, ro, st, st0)
	}
	if jit != wantJIT {
		t.Errorf("JITREAD %s red - inside a masked read jit reads %s, not %s", ver, jit, wantJIT)
	}
	var jit1, st1 string
	if err := c.QueryRow(ctx, `SELECT coalesce(current_setting('jit', true), '(none)'), current_setting('statement_timeout')`).Scan(&jit1, &st1); err != nil {
		t.Fatalf("JITREAD %s the session's settings after the read: %v", ver, err)
	}
	ts := c.PgConn().TxStatus()
	t.Logf("JITREAD %s after the masked read, on the same connection: jit %s, statement_timeout %s, transaction status %q", ver, jit1, st1, ts)
	if jit1 != jit0 || st1 != st0 || ts != 'I' {
		t.Errorf("JITREAD %s red - after a masked read the connection holds jit %s and statement_timeout %s, transaction status %q; want %s, %s, 'I'",
			ver, jit1, st1, ts, jit0, st0)
	}
}

// maskJITSessionsRead runs the collector's own sessions read through readMasked three times and logs each time, then
// explains it (ANALYZE, FORMAT JSON) through readMasked: the plan must carry no JIT section.
func maskJITSessionsRead(ctx context.Context, t *testing.T, c *pgx.Conn, ver, num string) {
	t.Helper()
	qid := "NULL::bigint"
	if num >= "140000" {
		qid = "a.query_id"
	}
	q, qn := fmt.Sprintf(sessionsSQL, qid, maskSQL("a.query")), fmt.Sprintf(sessionsSQL, qid, notReadSQL("a.query"))
	for run := 1; run <= 3; run++ {
		t0 := time.Now()
		rows, err := readMasked(ctx, c, "sessions", q, qn)
		if err != nil {
			t.Fatalf("JITREAD %s the sessions read: %v", ver, err)
		}
		t.Logf("JITREAD %s the sessions read through readMasked, run %d: %d rows in %s, load1 %s", ver, run, len(rows),
			time.Since(t0).Round(time.Millisecond), maskCostLoad())
	}
	const explain = `EXPLAIN (ANALYZE, FORMAT JSON) `
	pr, err := readMasked(ctx, c, "sessions", explain+q, explain+qn)
	if err != nil || len(pr) != 1 {
		t.Fatalf("JITREAD %s the sessions read's plan: %v (%d rows)", ver, err, len(pr))
	}
	var v any
	for _, x := range pr[0] {
		v = x
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("JITREAD %s the sessions read's plan: %v", ver, err)
	}
	var plan []maskExplained
	if s, ok := v.(string); ok {
		b = []byte(s)
	}
	if err := json.Unmarshal(b, &plan); err != nil || len(plan) != 1 {
		t.Fatalf("JITREAD %s the sessions read's plan: %v (%.200s)", ver, err, b)
	}
	e := plan[0]
	t.Logf("JITREAD %s the sessions read explained through readMasked: planned cost %.0f, execution %.3f ms, %s", ver, e.Plan.TotalCost, e.Execution, e.jitText())
	if e.JIT != nil {
		t.Errorf("JITREAD %s red - the sessions read through readMasked was compiled by the server's JIT (%s); a masked read runs with jit off", ver, e.jitText())
	}
}

// TestMaskedReadJIT: a read that sends maskSQL runs with the server's JIT off and leaves its connection as it found it.
// PGVIGIL_PWDFORMS_DSNS (the lab's servers from PostgreSQL 13): in a session set up as the collector's, at the server's
// own jit, the collector's sessions read through readMasked, timed three times and then explained - its plan must
// carry no JIT section - and the settings inside a masked read and after it (maskJITSettings). PGVIGIL_PG10_DSN (a
// PostgreSQL 10 server, which has no jit setting): the settings rows, no error. PGVIGIL_NOJIT_DSN (a server whose JIT
// provider cannot load, so pg_jit_available() is false): the sessions read and the settings rows. Each part is skipped
// without its DSN, and says so.
func TestMaskedReadJIT(t *testing.T) {
	ran := 0
	for _, dsn := range strings.Split(os.Getenv("PGVIGIL_PWDFORMS_DSNS"), "|") {
		if dsn == "" {
			continue
		}
		ctx, cancel, c, num := maskJITConn(t, dsn)
		ver := num[:2]
		var avail bool
		var jit string
		if err := c.QueryRow(ctx, `SELECT pg_jit_available(), current_setting('jit')`).Scan(&avail, &jit); err != nil {
			t.Fatalf("JITREAD %s the JIT settings: %v", ver, err)
		}
		t.Logf("JITREAD %s JIT available %t, jit %s (the server's own)", ver, avail, jit)
		maskJITSessionsRead(ctx, t, c, ver, num)
		maskJITSettings(ctx, t, c, ver)
		_ = c.Close(ctx)
		cancel()
		ran++
	}
	if dsn := os.Getenv("PGVIGIL_PG10_DSN"); dsn != "" {
		ctx, cancel, c, num := maskJITConn(t, dsn)
		t.Logf("JITREAD 10 the server: server_version_num %s", num)
		maskJITSettings(ctx, t, c, num[:2])
		_ = c.Close(ctx)
		cancel()
		ran++
	} else {
		t.Log("JITREAD 10 not run: PGVIGIL_PG10_DSN is not set")
	}
	if dsn := os.Getenv("PGVIGIL_NOJIT_DSN"); dsn != "" {
		ctx, cancel, c, num := maskJITConn(t, dsn)
		var avail bool
		if err := c.QueryRow(ctx, `SELECT pg_jit_available()`).Scan(&avail); err != nil {
			t.Fatalf("JITREAD no provider: %v", err)
		}
		t.Logf("JITREAD no provider: server_version_num %s, JIT available %t", num, avail)
		if avail {
			t.Errorf("JITREAD no provider: pg_jit_available() reads true - the server under this row has a JIT provider")
		}
		maskJITSessionsRead(ctx, t, c, "no provider", num)
		maskJITSettings(ctx, t, c, "no provider")
		_ = c.Close(ctx)
		cancel()
		ran++
	} else {
		t.Log("JITREAD no provider not run: PGVIGIL_NOJIT_DSN is not set")
	}
	if ran == 0 {
		t.Skip("no lab server: PGVIGIL_PWDFORMS_DSNS, PGVIGIL_PG10_DSN and PGVIGIL_NOJIT_DSN are not set")
	}
}
