package web

import (
	"testing"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestRoadWriterAtRead: an unmarked log event's detail (stored under full, or by a collector that wrote no mark) read
// under normalized and none is read with the writer its row stored - its level, its pid, and whether its prefix named
// a user, a database or a client - as the capture reads a line (logparse.RoadFormBy). So a session's own WARNING of a
// sentence that an autovacuum worker also writes at LOG shows its form, the worker's line and the archiver's show
// theirs, and a session's RAISE LOG of either still shows nothing. A row with no level (stored before 0079) has no
// writer at hand and reads as before: a sentence whose writer is bound shows nothing.
func TestRoadWriterAtRead(t *testing.T) {
	const skip = `skipping vacuum of "salaries_2026" --- lock not available`
	const skipForm = `skipping vacuum of "<relation>" --- lock not available`
	const arch = "archive command failed with exit code 1\nDETAIL:  The failed archive command was: cp x /mnt/acme-payroll/x"
	cases := []struct {
		name, kind, detail string
		level              any
		pid                any
		session            any
		want               any
	}{
		{"a session's VACUUM (SKIP_LOCKED) skipping a locked table", "vacuum_skipped", skip, "WARNING", int32(4300), true, skipForm},
		{"an autovacuum worker skipping a locked table", "vacuum_skipped", skip, "LOG", int32(79), false, skipForm},
		{"a session's RAISE LOG of the worker's skip", "vacuum_skipped", skip, "LOG", int32(4300), true, nil},
		{"the archiver's own failure", "archive_failed", arch, "LOG", int32(77), false, "archive command failed with exit code 1"},
		{"a session's RAISE LOG of the archiver's sentence", "archive_failed", arch, "LOG", int32(4300), true, nil},
		{"a session's skip stored before 0079 (no level)", "vacuum_skipped", skip, nil, int32(4300), true, nil},
	}
	roles := []string{"logdetail", "logkind", "logroad", "loglevel", "logpid", "logsession"}
	for _, c := range cases {
		for _, pol := range []string{"normalized", "none"} {
			tr := &textRule{byID: map[int]string{1: pol}, engineOf: map[int]string{}, def: pol}
			got := tr.row(1, roles, []any{c.detail, c.kind, nil, c.level, c.pid, c.session})[0]
			if got != c.want {
				t.Errorf("ROADWHOREAD: red - %s, stored under full, read under %s: %v, want %v", c.name, pol, got, c.want)
			}
		}
		tr := &textRule{byID: map[int]string{1: "full"}, engineOf: map[int]string{}, def: "full"}
		if got := tr.row(1, roles, []any{c.detail, c.kind, nil, c.level, c.pid, c.session})[0]; got != c.detail {
			t.Errorf("ROADWHOREAD: red - %s under full: %v, want the detail as stored", c.name, got)
		}
	}
}

// TestCheckpointFlagsAtRead: the IO page's checkpoint flags are the words after 'checkpoint starting:', and a session's
// RAISE LOG can write that sentence with any words. Under normalized and none a word the server's list does not hold
// (xlog.c's LogCheckpointStart words, logparse's 'checkpoint flag') shows as <flag>; under full the words as stored.
func TestCheckpointFlagsAtRead(t *testing.T) {
	for _, c := range []struct{ name, flags, masked string }{
		{"the server's own flags", "immediate force wait", "immediate force wait"},
		{"a session's RAISE LOG of a start line", "immediate Jane Roe", "immediate <flag> <flag>"},
	} {
		for _, pol := range []string{"full", "normalized", "none"} {
			want := c.masked
			if pol == "full" {
				want = c.flags
			}
			tr := &textRule{byID: map[int]string{1: pol}, engineOf: map[int]string{}, def: pol}
			if got := tr.row(1, []string{"ckflags"}, []any{c.flags})[0]; got != want {
				t.Errorf("CKFLAGS: red - %s, read under %s: %v, want %v", c.name, pol, got, want)
			}
		}
	}
}

// TestLogGroupMessageAtRead:the Logs groups page's message is the shape of the stored message, which masks quoted
// runs, digits and '@' only. A group stored under full (no road mark on every row) read under normalized shows the
// listed sentence's form when the road takes the shape with no writer at hand, else the cut mark - never an
// application's words; under none nothing; under full the shape as stored. A group the capture kept reads as itself.
func TestLogGroupMessageAtRead(t *testing.T) {
	cases := []struct {
		name, msg string
		mark      any
		normal    any
	}{
		{"an application's RAISE WARNING stored under full", "Customer Jane Roe closed her account", nil, logparse.RoadCut},
		{"an application's RAISE WARNING, a row with no mark column", "Customer Jane Roe closed her account", "absent", logparse.RoadCut},
		{"a listed sentence any process writes, stored under full", "sorry, too many clients already", nil, "sorry, too many clients already"},
		{"a group the capture kept", `skipping vacuum of "<relation>" --- lock not available`, true, `skipping vacuum of "<relation>" --- lock not available`},
	}
	for _, c := range cases {
		roles, vals := []string{"logmsg", "logroad"}, []any{c.msg, c.mark}
		if c.mark == "absent" {
			roles, vals = []string{"logmsg"}, []any{c.msg}
		}
		for _, p := range []struct {
			pol  string
			want any
		}{{"full", c.msg}, {"normalized", c.normal}, {"none", nil}} {
			tr := &textRule{byID: map[int]string{1: p.pol}, engineOf: map[int]string{}, def: p.pol}
			v := append([]any(nil), vals...)
			if got := tr.row(1, roles, v)[0]; got != p.want {
				t.Errorf("GROUPMSG: red - %s, read under %s: %v, want %v", c.name, p.pol, got, p.want)
			}
		}
	}
}
