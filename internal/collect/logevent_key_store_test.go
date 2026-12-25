package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestLogEventKeyFromTheFirstLine (PGVIGIL_REPO_DSN): server log entries under mask_settings on, each read as the
// file reader reads them - parsed, built into rows (logEventRow), masked (applySettingsMask) and imported - one row per
// entry by its key, the md5 over the entry's first line passed through the mask:
//   - an entry read once without its STATEMENT line and again with it is ONE row, its masked statement filled in;
//   - two slow entries of one pid in one whole second that differ in their duration are TWO rows;
//   - the limit: two entries equal in time text, level, pid and every byte before the value are ONE row.
func TestLogEventKeyFromTheFirstLine(t *testing.T) {
	ctx, r, conn, id := storeForRows(t, "logevent-key")
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, now); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
	sec := now.Add(-time.Minute).Format("2006-01-02 15:04:05")
	line := func(frac string, pid, level, msg string) string {
		return sec + frac + " UTC:[local]:app@shop:[" + pid + "]:" + level + ":  " + msg + "\n"
	}
	read := func(text string) {
		t.Helper()
		parsed, err := logparse.ParseIn(strings.NewReader(text), time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		var rows []Row
		for _, p := range parsed {
			rows = append(rows, logEventRow(p, "serverlog", "f"))
		}
		applySettingsMask(rows, "on")
		if err := r.Import(ctx, id, "serverlog", now, rows); err != nil {
			t.Fatal(err)
		}
	}
	count := func(pid int) (n int64, stmts []string) {
		rs, err := conn.Query(ctx, `SELECT coalesce(statement, '') FROM pgvigil.log_events WHERE instance_id = $1 AND pid = $2 ORDER BY 1`, id, pid)
		if err != nil {
			t.Fatal(err)
		}
		defer rs.Close()
		for rs.Next() {
			var s string
			_ = rs.Scan(&s)
			n++
			stmts = append(stmts, s)
		}
		return n, stmts
	}
	// (a) the split: the lock wait's first line, then the same entry with its STATEMENT line
	first := line(".250", "4242", "LOG", "process 4242 still waiting for ShareLock on transaction 5 after 1000.123 ms")
	read(first)
	read(first + line(".250", "4242", "STATEMENT", "SET app.api_token = 'pgvkey1'; UPDATE t SET a = 1"))
	if n, s := count(4242); n != 1 || s[0] != "SET app.api_token = <masked>" {
		t.Errorf("EVENTKEY split: red - %d rows %q, want ONE row whose statement reads the masked text", n, s)
	}
	// (b) the merge: two slow entries of one pid in one whole second, their durations apart
	read(line("", "4243", "LOG", "duration: 150.2 ms  statement: SET LOCAL app.tenant_key = 'pgvkey2'; SELECT 1") +
		line("", "4243", "LOG", "duration: 180.9 ms  statement: SET LOCAL app.tenant_key = 'pgvkey3'; SELECT 1"))
	if n, s := count(4243); n != 2 {
		t.Errorf("EVENTKEY merge: red - %d rows %q, want TWO (their durations differ)", n, s)
	}
	// (c) the limit: equal in everything before the value
	read(line("", "4244", "LOG", "duration: 150.2 ms  statement: SET LOCAL app.tenant_key = 'pgvkey4'; SELECT 1") +
		line("", "4244", "LOG", "duration: 150.2 ms  statement: SET LOCAL app.tenant_key = 'pgvkey5'; SELECT 1"))
	if n, s := count(4244); n != 1 {
		t.Errorf("EVENTKEY limit: %d rows %q, want ONE (equal before the value: README names it)", n, s)
	}
	var kept int64
	_ = conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND (strpos(statement, 'pgvkey') > 0)`, id).Scan(&kept)
	if kept != 0 {
		t.Errorf("EVENTKEY: red - %d rows keep a value", kept)
	}
}
