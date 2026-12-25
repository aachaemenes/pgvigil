package mssql

import (
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/collect"
)

// TestErrorLogDeadlockBlockAndSentences: a deadlock graph the trace flags write into the error log (1222's
// 'deadlock-list', 1204's 'Deadlock encountered .... Printing deadlock information': the deadlocks guide's own
// examples) opens a block, and every line of that process at that instant is the graph's - a statement line with no
// marker of its own too, and one that holds 'detected' and a literal over two lines: each such row is marked deadlock
// (the policy stores none of them under normalized). The startup and availability classes are the server's own
// sentences: a line that opens with the match ('SQL Server is exiting') takes the class, a word inside a line
// ('... was detected for Smith') does not, and the line falls to the broad class.
func TestErrorLogDeadlockBlockAndSentences(t *testing.T) {
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	sh := &errorLogShred{}
	var rows []collect.Row
	feed := func(sec int, process, text string) {
		rows = append(rows, sh.add(errorLogLine{at: at.Add(time.Duration(sec) * time.Millisecond), process: process, text: text})...)
	}
	// 1222 at one instant
	feed(0, "spid14s", "deadlock-list")
	feed(0, "spid14s", " deadlock victim=process689978")
	feed(0, "spid14s", "  process-list")
	feed(0, "spid14s", "     UPDATE dbo.cust SET note = 'detected at")
	feed(0, "spid14s", "the door' WHERE name = 'Smith';")
	// 1204 a second later
	feed(1000, "spid14s", "Deadlock encountered .... Printing deadlock information")
	feed(1000, "spid14s", "Wait-for graph")
	feed(1000, "spid14s", "   Input Buf: Language Event: UPDATE dbo.cust SET note = 'a fraud detected' WHERE name = 'Smith'")
	// another process's lines at the same instant: not the graph's
	feed(1000, "spid55", "The CLR wrote: a fraud was detected for Smith")
	feed(1000, "Server", "SQL Server is exiting.")
	rows = append(rows, sh.flush()...)
	byText := map[string]collect.Row{}
	for _, r := range rows {
		if m, ok := r["message"].(string); ok {
			byText[m] = r
		}
	}
	for _, m := range []string{"     UPDATE dbo.cust SET note = 'detected at",
		"   Input Buf: Language Event: UPDATE dbo.cust SET note = 'a fraud detected' WHERE name = 'Smith'"} {
		r, ok := byText[m]
		if !ok {
			t.Errorf("DLBLOCK: red - the graph's line %q is not a row (its 'detected' keeps it)", m)
			continue
		}
		if r["deadlock"] != true {
			t.Errorf("DLBLOCK: red - the graph's line %q is not marked deadlock: %v", m, r)
		}
	}
	for _, r := range rows {
		if r["process"] == "spid14s" && r["deadlock"] != true {
			t.Errorf("DLBLOCK: red - a row of the graph's process at its instant is not marked: %v", r)
		}
		if r["process"] != "spid14s" && r["deadlock"] != nil {
			t.Errorf("DLBLOCK: red - another process's row is marked deadlock: %v", r)
		}
	}
	if r, ok := byText["The CLR wrote: a fraud was detected for Smith"]; !ok || r["class"] != "general" {
		t.Errorf("DLBLOCK: red - a word inside a line takes the startup class: %v", r)
	}
	if r, ok := byText["SQL Server is exiting."]; !ok || r["class"] != "startup" {
		t.Errorf("DLBLOCK: red - the server's own sentence 'SQL Server is exiting.' does not take the startup class: %v", r)
	}
}
