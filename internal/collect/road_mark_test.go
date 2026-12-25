package collect

import "testing"

// TestRoadStoreMarksItsRows: the capture marks a PostgreSQL log event it stored by the road (road_stored, 0760), so
// the read rule can tell its stored form from a line stored as read under full. Under normalized and none every event
// row carries the mark; under full none does.
func TestRoadStoreMarksItsRows(t *testing.T) {
	for _, mode := range []string{"normalized", "none"} {
		for i, r := range roadEvents(roadRows(mode)) {
			if r["road_stored"] != true {
				t.Errorf("ROADMARK: red - %s: event %d stored without the road's mark: %v", mode, i, r["road_stored"])
			}
		}
	}
	for i, r := range roadEvents(roadRows("full")) {
		if _, has := r["road_stored"]; has {
			t.Errorf("ROADMARK: red - full: event %d carries the road's mark", i)
		}
	}
}

// TestRoadDetailAtReadByMark: the read rule reads a marked detail (the capture's form, its writer checked at capture)
// as itself, and an unmarked one with no writer at hand: a sentence only a process with no client session writes (an
// autovacuum worker's cancel, the archiver's failure, the checkpointer's report) keeps no detail there, while a
// session's sentence reads as its form either way.
func TestRoadDetailAtReadByMark(t *testing.T) {
	for _, c := range []struct {
		name, stored string
		marked       bool
		want         string
		ok           bool
	}{
		{"an autovacuum worker's cancel, kept by the capture", "canceling autovacuum task", true, "canceling autovacuum task", true},
		{"an autovacuum worker's cancel, stored under full", "canceling autovacuum task\nCONTEXT:  automatic vacuum of table \"payroll.public.salaries\"", false, "", false},
		{"the archiver's failure, kept by the capture", "archive command failed with exit code 1", true, "archive command failed with exit code 1", true},
		{"the archiver's failure, stored under full", "archive command failed with exit code 1\nDETAIL:  The failed archive command was: cp x /mnt/acme/x", false, "", false},
		{"a session's sentence, stored under full", `too many connections for role "ann.lee"`, false, `too many connections for role "<role>"`, true},
		{"a session's sentence, kept by the capture", `too many connections for role "<role>"`, true, `too many connections for role "<role>"`, true},
	} {
		got, ok := RoadDetailAtRead(c.stored, c.marked)
		if ok != c.ok || got != c.want {
			t.Errorf("ROADMARKREAD: red - %s: read as %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}
