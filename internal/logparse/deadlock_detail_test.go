package logparse

import (
	"strings"
	"testing"
)

// TestDeadlockWaitForms: each lock tag DescribeLockTag writes (REL_13_STABLE to REL_18_STABLE) and each lock mode is
// stored as written but for an advisory and a user lock's fields; a report with a line that is not the server's sentence
// whole, or whose lines close no cycle, is not stored at all; and a stored report reads as itself.
func TestDeadlockWaitForms(t *testing.T) {
	const back = "\nProcess 202 waits for ShareLock on transaction 778; blocked by process 101."
	line := func(mode, tag string) string {
		return "Process 101 waits for " + mode + " on " + tag + "; blocked by process 202."
	}
	kept := func(l string) string { return l }
	drop := func(string) string { return "" }
	as := func(want string) func(string) string { return func(string) string { return want } }
	cases := []struct {
		in   string
		want func(string) string
	}{
		{line("AccessShareLock", "relation 16384 of database 5"), kept},
		{line("RowShareLock", "extension of relation 16384 of database 5"), kept},
		{line("RowExclusiveLock", "pg_database.datfrozenxid of database 5"), kept},
		{line("ShareUpdateExclusiveLock", "page 7 of relation 16384 of database 5"), kept},
		{line("ShareLock", "tuple (0,2) of relation 16384 of database 5"), kept},
		{line("ShareRowExclusiveLock", "transaction 777"), kept},
		{line("ExclusiveLock", "virtual transaction -1/42"), kept},
		{line("AccessExclusiveLock", "speculative token 3 of transaction 777"), kept},
		{line("ShareLock", "object 1259 of class 2615 of database 5"), kept},
		{line("ShareLock", "remote transaction 9 of subscription 16400 of database 5"), kept},
		{line("ShareLock", "unrecognized locktag type 12"), kept},
		{line("ExclusiveLock", "advisory lock [5,0,4111222,1]"), as(line("ExclusiveLock", "advisory lock [<field>,<field>,<field>,<field>]"))},
		{line("ExclusiveLock", "user lock [5,4111222,1]"), as(line("ExclusiveLock", "user lock [<field>,<field>,<field>]"))},
		// not the server's sentence whole
		{line("PayrollLock", "transaction 777"), drop},
		{line("ShareLock", "transaction Jane"), drop},
		{line("ShareLock", "advisory lock [Jane,0,1,1]"), drop},
		{line("ShareLock", "advisory lock [5,0,1]"), drop},
		{line("ShareLock", "transaction 777") + " Jane Roe", drop},
		{"Process 101 waits for ShareLock on transaction 777; blocked by process Jane.", drop},
		{"Jane Roe: " + line("ShareLock", "transaction 777"), drop},
		// a number the server cannot write
		{line("ShareLock", "transaction 4111111111111111"), drop},
		{line("ShareLock", "tuple (0,411111) of relation 16384 of database 5"), drop},
		{"Process 41111111111 waits for ShareLock on transaction 777; blocked by process 202.", drop},
		// a cycle that does not close
		{"Process 101 waits for ShareLock on transaction 777; blocked by process 303.", drop},
		{"Process 303 waits for ShareLock on transaction 777; blocked by process 202.", drop},
	}
	for _, c := range cases {
		want := c.want(c.in)
		if want != "" {
			want += back
		}
		got := DeadlockDetail(c.in + back)
		if got != want {
			t.Errorf("DLWAIT: red - %q stored as %q, want %q", c.in, got, want)
		}
		if again := DeadlockDetail(got); again != got {
			t.Errorf("DLWAIT: red - the form %q read again is %q", got, again)
		}
	}
}

const dlTwoWaits = "Process 101 waits for ShareLock on transaction 777; blocked by process 202.\n" +
	"Process 202 waits for ShareLock on transaction 778; blocked by process 101."

// TestDeadlockContextForms: the eight CONTEXT sentences of XactLockTableWaitErrorCb keep their words and lose the
// tuple's numbers and the relation's name; any other CONTEXT line is not stored, nor one of two such sentences.
func TestDeadlockContextForms(t *testing.T) {
	for _, s := range []string{"while updating tuple (0,2)", "while deleting tuple (0,2)", "while locking tuple (0,2)",
		"while locking updated version (0,2) of tuple", "while inserting index tuple (0,2)", "while checking uniqueness of tuple (0,2)",
		"while rechecking updated tuple (0,2)", "while checking exclusion constraint on tuple (0,2)"} {
		in := dlTwoWaits + "\nCONTEXT: " + s + ` in relation "payroll ""2026"" of Jane"`
		want := dlTwoWaits + "\nCONTEXT: " + strings.Replace(s, "(0,2)", "(?,?)", 1) + ` in relation "<relation>"`
		got := DeadlockDetail(in)
		if got != want {
			t.Errorf("DLCONTEXT: red - %q stored as %q", s, got)
		}
		if again := DeadlockDetail(got); again != got {
			t.Errorf("DLCONTEXT: red - the form %q read again is %q", got, again)
		}
	}
	in := dlTwoWaits + "\nCONTEXT: PL/pgSQL function pay_jane(integer) line 3 at SQL statement\nwhile updating tuple (0,2) in relation \"payroll\""
	want := dlTwoWaits + "\nCONTEXT: while updating tuple (?,?) in relation \"<relation>\""
	if got := DeadlockDetail(in); got != want {
		t.Errorf("DLCONTEXT: red - a function's line beside the sentence: %q, want %q", got, want)
	}
	// a first CONTEXT line with nothing in it (its text went to the statement) opens the CONTEXT lines too
	for _, first := range []string{"CONTEXT:", "CONTEXT: "} {
		in = dlTwoWaits + "\nProcess 101: UPDATE a\nProcess 202: SELECT g()\n" + first + "\nset who = 1\nPL/pgSQL function pay_jane(integer) line 3 at SQL statement\nwhile updating tuple (0,2) in relation \"payroll\""
		want = dlTwoWaits + "\nCONTEXT: while updating tuple (?,?) in relation \"<relation>\""
		if got := DeadlockDetail(in); got != want {
			t.Errorf("DLCONTEXT: red - an empty first line %q: %q, want %q", first, got, want)
		}
	}
	// a statement that holds such a sentence beside the server's own: which is whose is not known
	in = dlTwoWaits + "\nProcess 101: SELECT 'x\nCONTEXT: while deleting tuple (4111222,1) in relation \"x\"\n'\nCONTEXT: while updating tuple (0,2) in relation \"payroll\""
	if got := DeadlockDetail(in); got != dlTwoWaits {
		t.Errorf("DLCONTEXT: red - two sentences: %q, want the wait lines alone", got)
	}
}

// TestDeadlockKeepsNoStatement: whatever the processes' statements hold, a line of the report's own among them, the form is
// the wait lines, with the server's one CONTEXT sentence.
func TestDeadlockKeepsNoStatement(t *testing.T) {
	for _, st := range []string{
		"Process 101: UPDATE a SET v = 1\n  WHERE id = 2\nProcess 202: UPDATE b",
		"Process 101: SELECT 'x\nProcess 9 waits for ShareLock on transaction 1; blocked by process 2.\n'\nProcess 202: UPDATE b",
		"Process 101: SELECT 'x\nProcess 202: Jane Roe'\nProcess 202: UPDATE b",
		"Process 101: SELECT 'O'Brien', 'Jane Roe'\nProcess 202: SELECT \"Jane",
	} {
		if got := DeadlockDetail(dlTwoWaits + "\n" + st); got != dlTwoWaits {
			t.Errorf("DLSTMT: red - %q stored as %q, want the wait lines alone", st, got)
		}
	}
	// one wait line that is not the server's: none of the report
	bad := strings.Replace(dlTwoWaits, "ShareLock on transaction 777", "PayrollLock on transaction 777", 1) + "\nProcess 101: UPDATE a"
	if got := DeadlockDetail(bad); got != "" {
		t.Errorf("DLSTMT: red - a report with a wait line of another's words stored as %q", got)
	}
	// no wait line, no detail: a RAISE of the same words with a DETAIL of its own
	if got := DeadlockDetail("Jane Roe's row\nProcess 101: Jane Roe"); got != "" {
		t.Errorf("DLSTMT: red - a detail with no wait line stored as %q", got)
	}
	// a report on one line (the demo's rows), its CONTEXT beside it or on another
	one := strings.ReplaceAll(dlTwoWaits, "\n", " ")
	if got := DeadlockDetail(one); got != dlTwoWaits {
		t.Errorf("DLSTMT: red - a report on one line stored as %q", got)
	}
	if got, want := DeadlockDetail(one+"\nCONTEXT: while updating tuple (0,2) in relation \"payroll\""), dlTwoWaits+"\nCONTEXT: while updating tuple (?,?) in relation \"<relation>\""; got != want {
		t.Errorf("DLSTMT: red - a report on one line with its CONTEXT on another stored as %q", got)
	}
}

// TestDeadlockFoldedWaits: an earlier version's row (one line, its numbers '?') reads as its wait lines, the server's
// words from the closed lists, whatever stands after them; and that reads as itself.
func TestDeadlockFoldedWaits(t *testing.T) {
	wait := func(tag string) string { return "Process ? waits for ShareLock on " + tag + "; blocked by process ?" }
	for _, tag := range []string{"transaction ?", "virtual transaction ?/?", "relation ? of database ?", "tuple (?,?) of relation ? of database ?", "advisory lock [?,?,?,?]", "user lock [?,?,?]"} {
		want := wait(tag) + "\n" + wait("transaction ?")
		for _, in := range []string{wait(tag) + " " + wait("transaction ?") + ". Process ?: insert into note values (?Jane Roe? CONTEXT: while updating tuple (?,?) in relation \"payroll\"", want} {
			if got := DeadlockFoldedWaits(in); got != want {
				t.Errorf("DLFOLDED: red - %q reads as %q, want %q", in, got, want)
			}
		}
	}
	for _, in := range []string{wait("Jane Roe"), strings.Replace(wait("transaction ?"), "ShareLock", "Payroll", 1), "Process ?: Jane Roe"} {
		if got := DeadlockFoldedWaits(in); got != "" {
			t.Errorf("DLFOLDED: red - %q reads as %q, want nothing", in, got)
		}
	}
}
