package logparse

import (
	"strings"
	"testing"
)

// TestRoadWriterRows: a listed sentence is kept only where its writer could have written it. The server writes each
// sentence at its own levels, from a process with a client session or from one without (the archiver, the checkpointer,
// the postmaster, an autovacuum worker); an application's RAISE in a session copies the words but not the writer. So a
// sentence only a process with no session writes is cut from an event with a session, every sentence is cut at a level
// its source never passes, and a lock wait's 'process %d' must be the event's own pid. The server's own lines stay kept.
func TestRoadWriterRows(t *testing.T) {
	const at = "2026-12-16 10:00:00 UTC:"
	session := func(pid, level string) string {
		return at + "10.0.0.5(51000):app@orders:[" + pid + "]:" + level + ":  "
	}
	background := func(pid, level string) string { return at + ":@:[" + pid + "]:" + level + ":  " }
	const ck = "checkpoint complete: wrote 3 buffers (0.0%); 0 WAL file(s) added, 0 removed, 1 recycled; write=0.302 s, " +
		"sync=0.002 s, total=0.313 s; sync files=2, longest=0.001 s, average=0.001 s; distance=16384 kB, estimate=16384 kB; " +
		"lsn=CAFE/BABE, redo lsn=CAFE/BAB0"
	const wait = "process 4211 still waiting for ShareLock on transaction 991 after 1000.123 ms"
	for _, c := range []struct {
		name, line string
		kept       bool
	}{
		{"a session's RAISE WARNING of the archiver's sentence", session("4300", "WARNING") + "archive command failed with exit code 4111111111111111", false},
		{"a session's RAISE LOG of the archiver's sentence", session("4300", "LOG") + "archive command failed with exit code 4111111111111111", false},
		{"the archiver's own line", background("77", "LOG") + "archive command failed with exit code 1", true},
		{"the archiver's sentence at a level its source never passes", background("77", "ERROR") + "archive command failed with exit code 1", false},
		{"a session's RAISE LOG of a checkpoint line holding hex positions", session("4300", "LOG") + ck, false},
		{"the checkpointer's own line", background("78", "LOG") + ck, true},
		{"a lock wait whose process is not the event's pid", session("4300", "LOG") + wait, false},
		{"a lock wait of the event's own pid", session("4211", "LOG") + wait, true},
		{"a session's VACUUM skipping a locked table", session("4300", "WARNING") + `skipping vacuum of "t" --- lock not available`, true},
		{"an autovacuum worker skipping a locked table", background("79", "LOG") + `skipping vacuum of "t" --- lock not available`, true},
		{"a session's RAISE LOG of the autovacuum worker's skip", session("4300", "LOG") + `skipping vacuum of "t" --- lock not available`, false},
		{"a session's RAISE ERROR of a deadlock's sentence (the edge left: no slot to check)", session("4300", "ERROR") + "deadlock detected", true},
		{"the postmaster's out of memory (LOG)", background("1", "LOG") + "out of memory", true},
		{"a backend's out of memory before its handler is set (ERROR printed as FATAL)", session("4300", "FATAL") + "out of memory", true},
		{"an out of memory inside a critical section (ERROR printed as PANIC)", background("78", "PANIC") + "out of memory", true},
		{"an allocator's out of memory in a session", session("4300", "ERROR") + "out of memory", true},
		{"out of memory at a level no source passes", session("4300", "WARNING") + "out of memory", false},
	} {
		evs, err := Parse(strings.NewReader(c.line + "\n"))
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) != 1 {
			t.Errorf("ROADWRITER: red - %s: %d events, want 1", c.name, len(evs))
			continue
		}
		if got := evs[0].Road; (got != RoadCut) != c.kept {
			t.Errorf("ROADWRITER: red - %s: stored as %q, want kept=%v", c.name, got, c.kept)
		}
	}
}

// TestRoadWritersCoverTheList: every entry of the list has its row of writers, in the list's order, with at least one
// writer; a pid slot names a number slot of its entry.
func TestRoadWritersCoverTheList(t *testing.T) {
	if len(roadWho) != len(roadList) {
		t.Fatalf("ROADWRITER: red - %d rows of writers for %d entries", len(roadWho), len(roadList))
	}
	for i, s := range roadList {
		r := roadWho[i]
		if !strings.HasPrefix(s.Format, r.head) {
			t.Errorf("ROADWRITER: red - entry %d %q: its row's head is %q", i+1, s.Format, r.head)
		}
		if len(r.writers) == 0 {
			t.Errorf("ROADWRITER: red - entry %d %q: no writer", i+1, s.Format)
		}
		if r.pidSlot > 0 && (r.pidSlot > len(s.Slots) || s.Slots[r.pidSlot-1].Type != SlotNumber) {
			t.Errorf("ROADWRITER: red - entry %d %q: pid slot %d is not a number slot", i+1, s.Format, r.pidSlot)
		}
	}
}
