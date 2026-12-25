package collect

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestSlowEventsKeyedApartUnderEveryPolicy (PGVIGIL_REPO_DSN): server log entries read as the file reader reads them -
// parsed, built into rows (logEventRow), passed through the text policy and the settings mask, imported - one row per
// entry by its key. Two slow statements of one pid in one whole second whose durations differ are TWO rows under full,
// normalized and none: the key keeps the message's head (the duration and the word before the statement) under every
// policy and drops only the statement's literals (normalized) or the statement (none). The limits the README names: under
// none two slow statements of one pid, one second and one printed duration are ONE row; under normalized so are two
// whose statements are one text once normalized - and two whose statements differ after it are two.
func TestSlowEventsKeyedApartUnderEveryPolicy(t *testing.T) {
	ctx, r, conn, id := storeForRows(t, "slowkey-policy")
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, now); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
	sec := now.Add(-time.Minute).Format("2006-01-02 15:04:05")
	line := func(pid int, msg string) string {
		return sec + " UTC:[local]:app@shop:[" + strconv.Itoa(pid) + "]:LOG:  " + msg + "\n"
	}
	read := func(text, mode string) {
		t.Helper()
		parsed, err := logparse.ParseIn(strings.NewReader(text), time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		var rows []Row
		for _, p := range parsed {
			rows = append(rows, logEventRow(p, "serverlog", "f"))
		}
		applyTextPolicy(rows, mode)
		applySettingsMask(rows, "on")
		if err := r.Import(ctx, id, "serverlog", now, rows); err != nil {
			t.Fatal(err)
		}
	}
	count := func(pid int) int64 {
		var n int64
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND pid = $2`, id, pid).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for i, mode := range []string{"full", "normalized", "none"} {
		pid := 4300 + i
		read(line(pid, "duration: 150.2 ms  statement: SELECT * FROM t WHERE id = 1")+
			line(pid, "duration: 420.9 ms  statement: SELECT * FROM t WHERE id = 2"), mode)
		if n := count(pid); n != 2 {
			t.Errorf("SLOWKEY %s: red - %d row(s) of two slow statements of one pid in one second whose durations differ, want 2", mode, n)
		}
	}
	read(line(4310, "duration: 150.2 ms  statement: SELECT 1")+line(4310, "duration: 150.2 ms  statement: SELECT 2"), "none")
	if n := count(4310); n != 1 {
		t.Errorf("SLOWKEY limit none: %d row(s) of two slow statements of one pid, second and printed duration, want 1 (README names it)", n)
	}
	read(line(4311, "duration: 150.2 ms  statement: SELECT * FROM t WHERE id = 1")+
		line(4311, "duration: 150.2 ms  statement: SELECT * FROM t WHERE id = 2"), "normalized")
	if n := count(4311); n != 1 {
		t.Errorf("SLOWKEY limit normalized: %d row(s) of two statements one text once normalized, want 1 (README names it)", n)
	}
	read(line(4312, "duration: 150.2 ms  statement: SELECT * FROM t WHERE id = 1")+
		line(4312, "duration: 150.2 ms  statement: SELECT * FROM u WHERE id = 1"), "normalized")
	if n := count(4312); n != 2 {
		t.Errorf("SLOWKEY normalized: %d row(s) of two statements that differ once normalized, want 2", n)
	}
}
