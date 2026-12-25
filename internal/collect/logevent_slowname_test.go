package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// A slow statement run through the extended protocol is logged with the prepared statement's name, and the portal's, in
// its head ('duration: <n> ms  execute <name>[/<portal>]: ...', 'bind <name>: ...', 'parse <name>: ...' - postgres.c);
// a driver can make that name from the statement's text (pgx v5's statement cache: 'stmtcache_' and 48 hex digits of a
// SHA-256 of the SQL). Under none and under normalized the key keeps only the head's duration and verb: two events that
// differ only by the name give one key, and two of one pid and printed time whose durations differ still give two.
func TestSlowEventKeyHoldsNoStatementName(t *testing.T) {
	at := time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC)
	pre := "2026-12-10 21:00:00 UTC|LOG|10|"
	stmt := "SELECT * FROM t WHERE note = 'zq-secret'"
	key := func(mode, dur, head string) any {
		ev := logparse.Event{Kind: logparse.Slow, At: at, PID: 10, Statement: stmt, Key: pre + "duration: " + dur + " ms  " + head + ": " + stmt}
		rows := []Row{logEventRow(ev, "s", "f")}
		applyTextPolicy(rows, mode)
		return rows[0]["event_key"]
	}
	hexA, hexB := strings.Repeat("0a1b2c", 8), strings.Repeat("9f8e7d", 8)
	for _, c := range []struct{ a, b string }{
		{"execute stmtcache_" + hexA, "execute stmtcache_" + hexB},
		{"execute S_1", "execute S_2"},
		{"execute fetch from S_1/C_1", "execute fetch from S_2/C_2"},
		{"bind S_1", "bind S_2"},
		{"parse S_1", "parse S_2"},
		// a name that holds ':' (node-postgres takes the name as given: {name: 'user:by-id'}); the head ends at the first
		// ': ', the one postgres.c writes after the name
		{"execute user:by-id", "execute user:by-name"},
		{"bind user:by-id", "bind user:by-name"},
	} {
		for _, mode := range []string{"none", "normalized"} {
			if ka, kb := key(mode, "1.000", c.a), key(mode, "1.000", c.b); ka != kb {
				t.Errorf("%s: %q and %q give two keys (%v, %v): the key holds the name", mode, c.a, c.b, ka, kb)
			}
			if k1, k2 := key(mode, "1.000", c.a), key(mode, "2.000", c.a); k1 == k2 {
				t.Errorf("%s: %q at 1.000 ms and 2.000 ms give one key %v", mode, c.a, k1)
			}
		}
	}
}
