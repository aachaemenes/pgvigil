package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
)

const (
	dlWaitLines = "Process 2001 waits for ShareLock on transaction 777; blocked by process 2002.\n" +
		"Process 2002 waits for ShareLock on transaction 778; blocked by process 2001."
	dlLogTail = "\nProcess 2001: update pay set v = 41 where who = 'Jane Roe'\nProcess 2002: update pay set v = 2\nwhere id = 1"
)

// dlRow is the collector's own row for a deadlock as PostgreSQL logs it, stored under one policy.
func dlRow(t *testing.T, policy string) Row {
	t.Helper()
	ts := "2026-12-22 10:00:00 UTC"
	batch := ts + ":10.0.0.6(40000):app@shop:[2001]:ERROR:  deadlock detected\n" +
		ts + ":10.0.0.6(40000):app@shop:[2001]:DETAIL:  " + strings.ReplaceAll(dlWaitLines+dlLogTail, "\n", "\n\t") + "\n" +
		ts + ":10.0.0.6(40000):app@shop:[2001]:HINT:  See server log for query details.\n" +
		ts + ":10.0.0.6(40000):app@shop:[2001]:CONTEXT:  while updating tuple (0,2) in relation \"payroll\"\n" +
		ts + ":10.0.0.6(40000):app@shop:[2001]:STATEMENT:  update pay set v = 41 where who = 'Jane Roe'\n"
	parsed, err := logparse.ParseIn(strings.NewReader(batch), time.UTC)
	if err != nil || len(parsed) != 1 || parsed[0].Kind != logparse.Deadlock {
		t.Fatalf("the batch parsed to %v (%v), want one deadlock", parsed, err)
	}
	rows := []Row{LogEventRow(parsed[0], "cloudwatch:/g", "pg18")}
	ApplyTextPolicy(rows, policy, config.EnginePostgres)
	return rows[0]
}

// TestDeadlockDetailStored: what a deadlock stores under each policy, from the parsed log to the row the import takes.
func TestDeadlockDetailStored(t *testing.T) {
	const ctx = "\nCONTEXT: while updating tuple (?,?) in relation \"<relation>\""
	want := map[string]string{
		"full":       dlWaitLines + dlLogTail + "\nCONTEXT: while updating tuple (0,2) in relation \"payroll\"",
		"normalized": dlWaitLines + ctx, // no statement of the log under normalized (LiveTextKept)
		"none":       dlWaitLines + ctx,
	}
	keys := map[string]any{}
	for _, pol := range []string{"full", "normalized", "none"} {
		r := dlRow(t, pol)
		if got, _ := r["detail"].(string); got != want[pol] {
			t.Errorf("DLSTORED: red - under %s the detail is %q, want %q", pol, got, want[pol])
		}
		keys[pol] = r["event_key"]
		if (r["statement"] != nil) != (pol == "full") {
			t.Errorf("DLSTORED: red - under %s the statement is %v", pol, r["statement"])
		}
	}
	// the key holds no detail, so the two policies' rows of one entry have one key
	if keys["normalized"] == nil || keys["normalized"] != keys["none"] {
		t.Errorf("DLSTORED: red - the keys %v under normalized and %v under none", keys["normalized"], keys["none"])
	}
}

// TestDeadlockDetailAtRead: a detail stored under full reads under normalized and none as the capture stores it, a form
// as itself, and an earlier version's normalized row as its wait lines, never under none.
func TestDeadlockDetailAtRead(t *testing.T) {
	full, _ := dlRow(t, "full")["detail"].(string)
	norm, _ := dlRow(t, "normalized")["detail"].(string)
	none, _ := dlRow(t, "none")["detail"].(string)
	const oldWaits = "Process ? waits for ShareLock on transaction ?; blocked by process ?\nProcess ? waits for ShareLock on transaction ?; blocked by process ?"
	const old = "Process ? waits for ShareLock on transaction ?; blocked by process ? Process ? waits for ShareLock on transaction ?; blocked by process ? Process ?: update pay set v = ? Process ?: update pay set v = ?"
	for _, c := range []struct{ name, in, pol, want string }{
		{"stored under full, read under normalized", full, "normalized", norm},
		{"stored under full, read under none", full, "none", none},
		{"stored under normalized, read under normalized", norm, "normalized", norm},
		{"stored under normalized, read under none", norm, "none", none},
		{"stored under none, read under normalized", none, "normalized", none},
		{"an earlier version's, read under normalized", old, "normalized", oldWaits},
		{"an earlier version's, read under none", old, "none", ""},
	} {
		if got := DeadlockDetailAtRead(c.in, c.pol); got != c.want {
			t.Errorf("DLREAD: red - %s: %q, want %q", c.name, got, c.want)
		}
	}
	// a literal over two lines is one literal, whatever its second line reads like
	forged := dlWaitLines + "\nProcess 2001: update pay set who = 'x\nProcess 9: Jane Roe'"
	if got := DeadlockDetailAtRead(forged, "normalized"); strings.Contains(got, "Jane") || strings.Contains(got, "Process 9") {
		t.Errorf("DLREAD: red - a literal's words stand: %q", got)
	}
}

// TestDeadlockDetailHidesWords: no word and no number an application wrote stands in a deadlock's detail under
// normalized or none, however its text is cut or whatever line of the report it copies. Each text here holds 'Jane Roe'
// or 'Richard Poe' in a literal or a comment, a name from a CONTEXT line, or a number no server writes.
func TestDeadlockDetailHidesWords(t *testing.T) {
	w := dlWaitLines
	for _, c := range []struct{ name, in string }{
		{"a literal that holds the next process's line", w + "\nProcess 2001: insert into note values ('x\nProcess 2002: Jane Roe called')\nProcess 2002: update pay set v = 2 where who = 'Richard Poe'"},
		{"a comment that holds it", w + "\nProcess 2001: select 1 /* seen:\nProcess 2002: Jane Roe */\nProcess 2002: update pay set who = 'Richard Poe'"},
		{"a dollar-quoted text that holds it", w + "\nProcess 2001: insert into note values ($$x\nProcess 2002: Jane Roe$$)\nProcess 2002: update pay set who = 'Richard Poe'"},
		{"a quoted name that holds it", w + "\nProcess 2001: select 1 as \"x\nProcess 2002: a\", 'Jane Roe'\nProcess 2002: update pay set who = 'Richard Poe'"},
		{"the entry cut inside that literal", w + "\nProcess 2001: insert into note values ('x\nProcess 2002: Jane Roe call"},
		{"the first process's line inside the last statement", w + "\nProcess 2001: update a set v = 1\nProcess 2002: insert into note values ('x\nProcess 2001: Jane Roe')"},
		{"a dollar-quoted text that holds a CONTEXT line", w + "\nProcess 2001: insert into note values ($$Jane Roe called\nCONTEXT: her account$$)\nProcess 2002: update b set v = 1"},
		{"a dollar-quoted text cut, another after it", w + "\nProcess 2001: insert into note values ($$Jane Roe owes\nProcess 2002: select $$ok$$"},
		{"a tagged one cut", w + "\nProcess 2001: do $body$ begin perform 'x'; -- Jane Roe\nProcess 2002: select 1"},
		{"a literal cut", w + "\nProcess 2001: insert into note values ('Jane Roe owes\nProcess 2002: update pay set who = 'Richard Poe'"},
		{"a statement cut in a literal, the next one holds its own line", w + "\nProcess 2001: insert into note values ('some long te\nProcess 2002: insert into log values ('Jane Roe said\nProcess 2002: Richard Poe agreed')"},
		{"a statement cut in a quoted name, the same", w + "\nProcess 2001: select 1 as \"some long na\nProcess 2002: insert into log values ('Jane Roe said\nProcess 2002: Richard Poe agreed')"},
		{"two dollar quotes, the first cut", w + "\nProcess 2001: insert into note values ($$some long te\nProcess 2002: insert into log values ($$Jane Roe\nProcess 2002: Richard Poe$$)"},
		{"three processes, the last one's text opens the second again", "Process 1 waits for ShareLock on transaction 7; blocked by process 2.\nProcess 2 waits for ShareLock on transaction 8; blocked by process 3.\nProcess 3 waits for ShareLock on transaction 9; blocked by process 1." +
			"\nProcess 1: insert into note values ('some long te\nProcess 2: update pay set who = 'Jane Roe'\nProcess 3: insert into log values ('x\nProcess 2: Richard Poe')"},
		{"a comment that a carriage return ends", w + "\nProcess 2001: update a set v = 1 -- note\r, t = 'first\nJane Roe'\nProcess 2002: select 1"},
		{"an escaped carriage return", w + "\nProcess 2001: update a set t = E'\\\r', who = 'Jane Roe'\nProcess 2002: select 1"},
		{"an escape literal that goes on on the next line", w + "\nProcess 2001: select E'a'\n'it\\'s Jane Roe'\nProcess 2002: select 1"},
		{"a dollar tag of another alphabet", w + "\nProcess 2001: select $\u00a7$Jane Roe$\u00a7$\nProcess 2002: select 1"},
		{"an empty first CONTEXT line", w + "\nProcess 2001: select 1\nProcess 2002: select g()\nCONTEXT: \nset who = 'Jane Roe' where id = 1\"\nPL/pgSQL function pay_jane(integer) line 3 at SQL statement\nwhile updating tuple (0,2) in relation \"payroll\""},
		{"a number no server writes, in the server's words", "Process 4111111111111111 waits for ShareLock on transaction 5551234567; blocked by process 42."},
		{"a sentence of the server's inside a literal", w + "\nProcess 2001: select 'x\nCONTEXT: while updating tuple (4111111111111111,5551234) in relation \"payroll\"\n'\nProcess 2002: select 1"},
		{"an earlier version's row with a CONTEXT line", "Process ? waits for ShareLock on transaction ?; blocked by process ? Process ? waits for ShareLock on transaction ?; blocked by process ? Process ?: update a CONTEXT: while updating tuple (?,?) in relation \"payroll\""},
		{"an earlier version's row with a cut literal", "Process ? waits for ShareLock on transaction ?; blocked by process ? Process ? waits for ShareLock on transaction ?; blocked by process ? Process ?: insert into note values (?Richard Poe?"},
	} {
		for _, pol := range []string{"normalized", "none"} {
			got := DeadlockDetailAtRead(c.in, pol)
			for _, word := range []string{"Jane", "Roe", "Richard", "Poe", "jane", "payroll", "account", "4111", "5551234"} {
				if strings.Contains(got, word) {
					t.Errorf("DLHIDES: red - %s, under %s: %q stands in %q", c.name, pol, word, got)
				}
			}
			if again := DeadlockDetailAtRead(got, pol); again != got {
				t.Errorf("DLHIDES: red - %s, under %s: %q read again is %q", c.name, pol, got, again)
			}
			if strings.HasPrefix(c.in, w) && !strings.HasPrefix(got, w) {
				t.Errorf("DLHIDES: red - %s, under %s: the server's wait lines are gone: %q", c.name, pol, got)
			}
		}
	}
}

// TestStatementOpen: a statement cut inside a literal, a comment or a quoted name ends open, a whole one does not.
func TestStatementOpen(t *testing.T) {
	for s, want := range map[string]bool{
		"select 'a''b' from t": false, "select 'a": true, "select 'a''": true, `select E'a\'`: true, `select E'a\''`: false,
		"select 1 /* a": true, "select 1 /* a /* b */": true, "select 1 /* a */": false, "select 1 -- it's": false,
		`select "a""b"`: false, `select "a`: true, "select $$a$$": false, "select $$a": true, "select $x$a$$": true, "select $1": false, "": false,
	} {
		if got := StatementOpen(s); got != want {
			t.Errorf("STMTOPEN: red - %q open %v, want %v", s, got, want)
		}
	}
	// T-SQL's text keeps its own rule: a -- comment runs to the line feed
	if got := normalizeSQLFor("sqlserver", "select 1 -- a\rJane Roe\n, 2"); got != "select ? , ?" {
		t.Errorf("STMTOPEN: red - a T-SQL comment with a carriage return reads %q", got)
	}
	if got := normalizeSQL("insert into note values ($$Jane Roe"); got != "insert into note values (?" {
		t.Errorf("STMTOPEN: red - an unclosed dollar quote reads %q", got)
	}
}

// TestDeadlockOwnLinesFromTheLog: a line behind a tab is text of the entry's own, whatever it reads like: a statement
// that holds saved log text (DETAIL, STATEMENT, HINT, CONTEXT lines) adds nothing to another process's statement and
// takes nothing from its own, under any policy.
func TestDeadlockOwnLinesFromTheLog(t *testing.T) {
	const victim = "insert into log values ('ERROR:  x\nDETAIL:  Jane Roe owes\nSTATEMENT:  Jane pays\nHINT:  Jane\nCONTEXT:  Jane\nRichard Poe')"
	head := "2026-12-22 10:00:00 UTC:10.0.0.6(40000):app@shop:[2001]:"
	tab := func(s string) string { return strings.ReplaceAll(s, "\n", "\n\t") }
	for _, c := range []struct{ name, first, second string }{
		{"the victim's statement holds them", victim, "update b set v = 1"},
		{"the other statement holds them", "update b set v = 1", victim},
	} {
		batch := head + "ERROR:  deadlock detected\n" +
			head + "DETAIL:  " + tab(dlWaitLines+"\nProcess 2001: "+c.first+"\nProcess 2002: "+c.second) + "\n" +
			head + "HINT:  See server log for query details.\n" +
			head + "STATEMENT:  " + tab(c.first) + "\n"
		parsed, err := logparse.ParseIn(strings.NewReader(batch), time.UTC)
		if err != nil || len(parsed) != 1 {
			t.Fatalf("%s: parsed to %v (%v), want one event", c.name, parsed, err)
		}
		if got := parsed[0].Statement; got != c.first {
			t.Errorf("DLOWNLINES: red - %s: the entry's statement reads %q, want %q", c.name, got, c.first)
		}
		for _, pol := range []string{"normalized", "none"} {
			rows := []Row{LogEventRow(parsed[0], "cloudwatch:/g", "pg18")}
			ApplyTextPolicy(rows, pol, config.EnginePostgres)
			text := strings.Join([]string{asText(rows[0]["detail"]), asText(rows[0]["statement"])}, "\n")
			if strings.Contains(text, "Jane") || strings.Contains(text, "Poe") || !strings.HasPrefix(text, dlWaitLines) {
				t.Errorf("DLOWNLINES: red - %s, under %s: stored %q", c.name, pol, text)
			}
		}
	}
}

func asText(v any) string {
	s, _ := v.(string)
	return s
}
