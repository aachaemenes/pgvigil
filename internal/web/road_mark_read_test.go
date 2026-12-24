package web

import "testing"

// TestRoadMarkAtRead: a log event's detail read under normalized and none. The capture stores a message kind's detail
// by the road with the event's writer at hand and marks the row (road_stored, 0760); a marked detail reads as itself.
// A detail stored under full carries no mark: no writer is at hand at the read, so a sentence only a process with no
// client session writes (an autovacuum worker's cancel, the archiver's failure) keeps no detail there - an
// application's RAISE in the same words would otherwise show a name it typed - while a session's sentence reads as its
// form. A reply with no mark column reads as unmarked.
func TestRoadMarkAtRead(t *testing.T) {
	cases := []struct {
		name, kind, detail string
		mark               any
		want               any
	}{
		{"an autovacuum worker's cancel stored under full", "autovacuum_cancel",
			"canceling autovacuum task\nCONTEXT:  automatic vacuum of table \"payroll.public.salaries\"", nil, nil},
		{"an autovacuum worker's cancel kept by the capture", "autovacuum_cancel", "canceling autovacuum task", true,
			"canceling autovacuum task"},
		{"the archiver's failure stored under full", "archive_failed",
			"archive command failed with exit code 1\nDETAIL:  The failed archive command was: cp x /mnt/acme-payroll/x", nil, nil},
		{"the archiver's failure kept by the capture", "archive_failed", "archive command failed with exit code 1", true,
			"archive command failed with exit code 1"},
		{"a session's sentence stored under full", "connection_limit", `too many connections for role "ann.lee"`, nil,
			`too many connections for role "<role>"`},
	}
	for _, c := range cases {
		for _, pol := range []string{"normalized", "none"} {
			tr := &textRule{byID: map[int]string{1: pol}, engineOf: map[int]string{}, def: pol}
			got := tr.row(1, []string{"logdetail", "logkind", "logroad"}, []any{c.detail, c.kind, c.mark})[0]
			if got != c.want {
				t.Errorf("ROADMARK: red - %s, read under %s: %v, want %v", c.name, pol, got, c.want)
			}
		}
		// under full the detail as stored, marked or not
		tr := &textRule{byID: map[int]string{1: "full"}, engineOf: map[int]string{}, def: "full"}
		if got := tr.row(1, []string{"logdetail", "logkind", "logroad"}, []any{c.detail, c.kind, c.mark})[0]; got != c.detail {
			t.Errorf("ROADMARK: red - %s under full: %v, want the detail as stored", c.name, got)
		}
	}
}
