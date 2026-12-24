package web

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// dlGraph is a deadlock's lock graph in one line: each process, what it waits for and who blocks it, then the locks.
func dlGraph(d pgDeadlock) string {
	var b strings.Builder
	for _, p := range d.Processes {
		fmt.Fprintf(&b, "[%s wants %s on %s, blocked by %s, victim %v]", p.Process, deref(p.WaitsMode), deref(p.WaitsOn), p.BlockedBy, p.Victim)
	}
	fmt.Fprintf(&b, " %d locks", len(d.Resources))
	return b.String()
}

// TestPgDeadlockGraphUnderEveryPolicy: the page draws one graph from a deadlock's detail whatever the policy it reads
// it under: the log's own pids, transactions and modes. The statements follow the policy, and no relation is named by
// the mark that stands for it.
func TestPgDeadlockGraphUnderEveryPolicy(t *testing.T) {
	const full = "Process 101 waits for ShareLock on transaction 900; blocked by process 202.\nProcess 202 waits for ShareLock on transaction 901; blocked by process 101.\n" +
		"Process 101: UPDATE a SET v = 1 WHERE id = 2\nProcess 202: UPDATE b SET v = 2\n  WHERE id = 1\nCONTEXT: while updating tuple (0,2) in relation \"payroll\""
	want := dlGraph(parsePgDeadlock(full, "", 101))
	if !strings.HasPrefix(want, "[process 101 wants ShareLock on transaction 900, blocked by process 202, victim true]") || !strings.HasSuffix(want, " 2 locks") {
		t.Fatalf("the graph under full: %s", want)
	}
	for pol, st := range map[string]string{"normalized": "", "none": ""} {
		tr := &textRule{byID: map[int]string{1: pol}, engineOf: map[int]string{1: "postgres"}, def: pol}
		v := tr.row(1, pgDeadlockRoles, []any{"UPDATE a", full, string(logparse.Deadlock)})
		det := strOf(v[1])
		if deref(det) != collect.DeadlockDetailAtRead(full, pol) || deref(det) == "" {
			t.Errorf("PGDLPOLICY: red - under %s the page reads the detail %q", pol, deref(det))
		}
		d := parsePgDeadlock(deref(det), deref(strOf(v[0])), 101)
		if got := dlGraph(d); got != want {
			t.Errorf("PGDLPOLICY: red - under %s the graph is %s, want %s", pol, got, want)
			continue
		}
		if got := deref(d.Processes[0].Statement); got != "" {
			t.Errorf("PGDLPOLICY: red - under %s the victim's statement is %q, want none", pol, got)
		}
		if got := deref(d.Processes[1].Statement); got != st {
			t.Errorf("PGDLPOLICY: red - under %s the blocker's statement is %q, want %q", pol, got, st)
		}
		for _, p := range d.Processes {
			if strings.Contains(deref(p.Relation), logparse.DeadlockRelationToken) || deref(p.Relation) == "payroll" {
				t.Errorf("PGDLPOLICY: red - under %s %s names the relation %q", pol, p.Process, deref(p.Relation))
			}
		}
	}
}

// TestPgDeadlockLocksWithMarks: locks whose numbers are marks are told apart by their holders - two advisory locks under
// normalized, and an earlier version's row, which reads as its wait lines.
func TestPgDeadlockLocksWithMarks(t *testing.T) {
	adv := "Process 101 waits for ExclusiveLock on advisory lock [5,0,4111,1]; blocked by process 202.\nProcess 202 waits for ExclusiveLock on advisory lock [5,0,4222,1]; blocked by process 101."
	if d := parsePgDeadlock(collect.DeadlockDetailAtRead(adv, "none"), "", 101); len(d.Resources) != 2 || d.Processes[0].lockKind != "advisory" {
		t.Errorf("PGDLMARKS: red - two advisory locks under none: %s", dlGraph(d))
	}
	old := "Process ? waits for ShareLock on transaction ?; blocked by process ?. Process ? waits for ShareLock on transaction ?; blocked by process ?. Process ?: UPDATE a SET v = ? Process ?: UPDATE b SET v = ?"
	d := parsePgDeadlock(collect.DeadlockDetailAtRead(old, "normalized"), "", 101)
	if len(d.Processes) != 2 || len(d.Resources) != 2 || d.Processes[0].Process != "process #1" || d.Processes[1].BlockedBy != "process #1" ||
		d.Processes[0].Statement != nil || d.Processes[1].Statement != nil {
		t.Errorf("PGDLMARKS: red - an earlier version's row: %s", dlGraph(d))
	}
}

// TestPgDeadlockStatementHoldsAReport: a statement whose text holds the report's own lines adds no process and cuts no
// statement, under full too.
func TestPgDeadlockStatementHoldsAReport(t *testing.T) {
	const st = "SELECT 'x\nProcess 9 waits for ShareLock on transaction 1; blocked by process 2.\nProcess 9: y'"
	in := "Process 101 waits for ShareLock on transaction 900; blocked by process 202.\nProcess 202 waits for ShareLock on transaction 901; blocked by process 101.\nProcess 101: " + st + "\nProcess 202: UPDATE b"
	d := parsePgDeadlock(in, "", 101)
	if len(d.Processes) != 2 || deref(d.Processes[0].Statement) != st || deref(d.Processes[1].Statement) != "UPDATE b" {
		t.Errorf("PGDLFORGED: red - %s, the first statement %q", dlGraph(d), deref(d.Processes[0].Statement))
	}
	long := strings.Repeat("x", 1015)                                    // with SELECT ' the 1,023 bytes a server on its default setting keeps
	indented := strings.Repeat(" ", 40) + "'" + strings.Repeat("x", 974) // the same 1,023 bytes over three lines
	crlf := "'" + strings.Repeat("x", 1002)                              // 1,016 bytes with the seven line ends, 1,023 as the client sent them
	const waits = "Process 101 waits for ShareLock on transaction 900; blocked by process 202.\nProcess 202 waits for ShareLock on transaction 901; blocked by process 101.\n"
	for _, c := range []struct{ name, in, first, second string }{
		{"the next process's own line in a literal", waits + "Process 101: SELECT 'x\nProcess 202: y'\nProcess 202: UPDATE b", "SELECT 'x\nProcess 202: y'", "UPDATE b"},
		{"a statement cut inside a literal", waits + "Process 101: SELECT 'x\nProcess 202: UPDATE b", "SELECT 'x", "UPDATE b"},
		{"a process's line in the last statement", waits + "Process 101: UPDATE a\nProcess 202: SELECT 'x\nProcess 9: y'", "UPDATE a", "SELECT 'x\nProcess 9: y'"},
		{"a line with no number in a literal", waits + "Process 101: SELECT 'x\nProcess ?: y'\nProcess 202: UPDATE b", "SELECT 'x\nProcess ?: y'", "UPDATE b"},
		{"a statement the server cut in a literal, the next one holds its own line", waits + "Process 101: SELECT '" + long + "\nProcess 202: SELECT 'x\nProcess 202: y'", "SELECT '" + long, "SELECT 'x\nProcess 202: y'"},
		{"a cut statement of several lines, indented and with blank ones", waits + "Process 101: SELECT\n\n" + indented + "\nProcess 202: SELECT 'x\nProcess 202: y'", "SELECT\n\n" + indented, "SELECT 'x\nProcess 202: y'"},
		{"a cut statement whose lines lost their carriage returns", waits + "Process 101: SELECT" + strings.Repeat("\n", 7) + crlf + "\nProcess 202: SELECT 'x\nProcess 202: y'", "SELECT" + strings.Repeat("\n", 7) + crlf, "SELECT 'x\nProcess 202: y'"},
		{"a line with no number in a literal as long as a cut one", waits + "Process 101: SELECT '" + long + "\nProcess ?: y'\nProcess 202: UPDATE b", "SELECT '" + long + "\nProcess ?: y'", "UPDATE b"},
		{"the report's other words in a literal", waits + "Process 101: SELECT 'Use this.\nCONTEXT:\nHINT: the text'\nProcess 202: UPDATE b", "SELECT 'Use this.\nCONTEXT:\nHINT: the text'", "UPDATE b"},
		{"an empty first CONTEXT line", waits + "Process 101: UPDATE a\nProcess 202: UPDATE b\nCONTEXT: \nPL/pgSQL function f() line 3 at SQL statement", "UPDATE a", "UPDATE b"},
		{"one line, its CONTEXT on another", strings.ReplaceAll(waits, "\n", " ") + "Process 101: UPDATE a Process 202: UPDATE b\nCONTEXT: while updating tuple (0,2) in relation \"t\"", "UPDATE a", "UPDATE b"},
	} {
		d := parsePgDeadlock(c.in, "", 101)
		if len(d.Processes) != 2 || deref(d.Processes[0].Statement) != c.first || deref(d.Processes[1].Statement) != c.second {
			t.Errorf("PGDLFORGED: red - %s: %s", c.name, dlGraph(d))
			for _, p := range d.Processes {
				t.Logf("%s: %q", p.Process, deref(p.Statement))
			}
		}
	}
}

// TestPgDeadlockGroups: deadlocks with one pair of statements, or on one relation, are one group; two that name neither
// (query_text none, row locks) are two.
func TestPgDeadlockGroups(t *testing.T) {
	none := []string{noStatementText, noStatementText}
	for _, c := range []struct {
		name   string
		shapes []string
		rels   string
		one    bool
	}{
		{"no statement, no relation", none, "", false},
		{"no statement, a relation", none, "public.a", true},
		{"two statements", []string{"update a", "update b"}, "", true},
		{"one statement", []string{noStatementText, "update a"}, "", true},
	} {
		if got := pgDeadlockSig(c.shapes, c.rels, "ShareLock on transaction", "k1") == pgDeadlockSig(c.shapes, c.rels, "ShareLock on transaction", "k2"); got != c.one {
			t.Errorf("PGDLGROUPS: red - %s: one group %v, want %v", c.name, got, c.one)
		}
	}
}
