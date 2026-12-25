package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// A slow statement's log event is keyed over its first line, and that line holds the statement ('duration: ... ms
// statement: ...'). Under normalized the key is made over the first line with the statement after its head normalized
// (the head - the duration and the word before the statement - kept as written), under none over the line's time,
// level, pid and that head: no key is a digest of a literal the policy does not keep. Under mask_settings on
// the normalized key is made over the line the settings mask wrote. Under full the key is the reader's as before, and
// an event whose first line is the server's own message (a lock wait) keeps its key under every policy. No carrier
// field goes on to the import.
func TestLogEventKeyUnderTextPolicy(t *testing.T) {
	at := time.Date(2026, 12, 9, 21, 0, 0, 0, time.UTC)
	pre := "2026-12-09 21:00:00 UTC|LOG|10|"
	head := "duration: 1.000 ms  statement: " // the message's head: its duration and the word before the statement
	slow := func(stmt string) logparse.Event {
		return logparse.Event{Kind: logparse.Slow, At: at, PID: 10, Statement: stmt, Key: pre + head + stmt}
	}
	carriers := func(r Row) []string {
		var out []string
		for k := range r {
			if strings.HasPrefix(k, "event_key_") {
				out = append(out, k)
			}
		}
		return out
	}
	lit := slow("SELECT * FROM t WHERE note = 'zq-secret'")
	set := slow("SET app.db_pwd TO pgvsetk9")
	for _, ms := range []string{"on", "off"} {
		for _, c := range []struct {
			mode string
			ev   logparse.Event
			want string
		}{
			{"normalized", lit, logEventKey("slow", "f", pre+head+normalizeSQL("SELECT * FROM t WHERE note = 'zq-secret'"))},
			{"none", lit, logEventKey("slow", "f", pre+head)},
			{"full", lit, logEventKey("slow", "f", lit.Key)},
			{"none", set, logEventKey("slow", "f", pre+head)},
		} {
			rows := []Row{logEventRow(c.ev, "s", "f")}
			applyTextPolicy(rows, c.mode)
			applySettingsMask(rows, ms)
			if k := rows[0]["event_key"]; k != c.want {
				t.Errorf("%s, mask_settings %s, %q: the key is %v, want %s", c.mode, ms, c.ev.Statement, k, c.want)
			}
			if cs := carriers(rows[0]); len(cs) > 0 {
				t.Errorf("%s, mask_settings %s: carrier field(s) %v go on to the import", c.mode, ms, cs)
			}
		}
		rows := []Row{logEventRow(set, "s", "f")}
		applyTextPolicy(rows, "normalized")
		applySettingsMask(rows, ms)
		msg := "SET app.db_pwd TO pgvsetk9"
		if ms == "on" {
			msg = "SET app.db_pwd TO <masked>"
		}
		if k, want := rows[0]["event_key"], logEventKey("slow", "f", pre+head+normalizeSQL(msg)); k != want {
			t.Errorf("normalized, mask_settings %s, a covered setting's value: the key is %v, want the one over %q normalized", ms, k, msg)
		}
	}
	wait := logparse.Event{Kind: logparse.LockWait, At: at, PID: 10, Statement: "UPDATE t SET a = 'zq-w'",
		Key: pre + "process 10 still waiting for ShareLock on transaction 7 after 1000.123 ms"}
	for _, mode := range []string{"normalized", "none"} {
		rows := []Row{logEventRow(wait, "s", "f")}
		applyTextPolicy(rows, mode)
		applySettingsMask(rows, "on")
		if k := rows[0]["event_key"]; k != logEventKey("lock_wait", "f", wait.Key) {
			t.Errorf("%s: a lock wait's key changed (%v): its first line is the server's message", mode, k)
		}
	}
}
