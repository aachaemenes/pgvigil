package collect

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestLogTextHidesWords: from the server's own log lines to the row the import takes, no word of a literal stands under
// normalized or none: a password beside other values, a password cut in one process's statement, a dollar quote's tag of
// another alphabet's digits, a function's statements with quoted names, a bind parameter over two lines.
func TestLogTextHidesWords(t *testing.T) {
	h := "2026-12-22 10:00:00 UTC:10.0.0.6(40000):app@shop:[2001]:"
	slow := func(s string) string {
		return h + "LOG:  duration: 900.000 ms  statement: " + strings.ReplaceAll(s, "\n", "\n\t")
	}
	dl := func(first, second, ctx, stmt string) string {
		return h + "ERROR:  deadlock detected\n" + h + "DETAIL:  " + strings.ReplaceAll(dlWaitLines+"\nProcess 2001: "+first+"\nProcess 2002: "+second, "\n", "\n\t") + "\n" + ctx + h + "STATEMENT:  " + strings.ReplaceAll(stmt, "\n", "\n\t")
	}
	context := h + "CONTEXT:  SQL statement \"UPDATE \"Customer\"\n\tSET balance = 0 WHERE id = 7\"\n\tPL/pgSQL function trg() line 5 at SQL statement\n\tSQL statement \"insert into \"Order\" values ('Jane Roe')\"\n"
	for _, c := range []struct{ name, in, form string }{ // form: the statement as its normalized form would read
		{"password= with blanks in it", slow("update users set password='my dog rex', name = 'Jane Roe' where id = 7"), "update users set password=?, name = ? where id = ?"},
		{"password= with no blank after", slow("update users set password='h4sh',name='Jane Roe' where id = 7"), "update users set password=?,name=? where id = ?"},
		{"password= in doubled quotes, inside a literal", slow("select dblink('host=h password=''my dog''', 'select ''Jane Roe''')"), "select dblink(?, ?)"},
		{"password= at a literal's end", slow("select dblink('host=h password=my', 'Jane Roe')"), "select dblink(?, ?)"},
		{"another mask's value at a literal's end", slow("select f('net use x: my-dog-rex', 'Jane Roe')"), "select f(?, ?)"},
		{"a dollar tag that is a full-width digit", slow("insert into note values ($\uff11$Jane Roe$\uff11$)"), "insert into note values (?)"},
		{"a name that ends past ASCII before a dollar", slow("select 1 as x\U0001f512$a$, 'y $a$ Jane Roe'"), "select ? as x\U0001f512$a$, ?"},
		{"a parameter over two lines", h + "LOG:  duration: 900.000 ms  execute <unnamed>: select * from t where a = $1\n" + h + "DETAIL:  parameters: $1 = 'first line\n\tJane Roe'", "select * from t where a = $1"},
		{"a password from a call", slow("update users set password=crypt('my dog', gen_salt('bf')) where name = 'Jane Roe'"), "update users set password=<masked>"},
		{"a parameter for a password", slow("update users set password=$1,name='Jane Roe',city='New York' where id = 7"), "update users set password=$1,name=?,city=? where id = ?"},
		{"a dollar quote that ends in a password", slow("select dblink($$host=h password=abc$$, $$Jane Roe$$)"), "select dblink(?, ?)"},
		{"a literal that ends in the word", slow(`update labels set k = 'Password ', hint = E'Don\'t share', owner = 'Jane Roe'`), "update labels set k = ?, hint = ?, owner = ?"},
		{"a dollar quote after a number", slow("insert into note values (1$$Jane Roe$$)"), "insert into note values (??)"},
		{"a bare password with a comment's opening", slow("psql postgres://app:my--dog@db/x"), "psql postgres://app:<masked>"},
		{"a COPY value over two lines", h + "ERROR:  invalid input syntax for type integer\n" + h + "CONTEXT:  COPY notes, line 3, column n: \"log:\n\tremote SQL command: Jane Roe owes 5\"\n" + h + "STATEMENT:  copy notes from stdin", "copy notes from stdin"},
		{"dblink's connection name", h + "ERROR:  relation \"t\" does not exist\n" + h + "CONTEXT:  while executing command on dblink connection named \"Jane Roe\"\n" + h + "STATEMENT:  select dblink_exec('Jane Roe', 'update t set v = 1')", "while executing command on dblink connection; select dblink_exec(?, ?)"},
		{"an expression after an escape literal", h + "ERROR:  column \"nope\" does not exist\n" + h + "QUERY:  'C:\\' || 'Jane Roe' || nope\n" + h + "CONTEXT:  PL/pgSQL function f(integer) line 3 at RETURN\n\tSQL statement \"SELECT f(1) WHERE s = E'\\t'\"", "SELECT f(?) WHERE s = ?; ?"}, // 'C:\' reads two ways: the rest goes with it
		{"a deadlock, a password cut in the first statement", dl("alter role a password 'my dog", "update b set who = 'Jane Roe'", "", "select 1"), "select ?"},
		{"a deadlock, a password cut in the first statement before bare words", dl("alter role a password 'my dog", "Jane Roe", "", "select 1"), "select ?"},
		{"a deadlock, a password cut that holds the next one's line", dl("alter role a password 'my dog", "Jane Roe\nProcess 2002: update b set who = 'Jane Roe'", "", "select 1"), "select ?"},
		{"a deadlock in nested functions", dl("select f()", "update b set v = 1", context, "select f()"), "select f(); UPDATE \"Customer\" SET balance = ? WHERE id = ?; insert into \"Order\" values (?)"},
	} {
		for _, pol := range []string{"normalized", "none"} {
			at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
			raw := logRows([]cwEvent{{Stream: "s", Time: at, Message: c.in}}, "cloudwatch:/g", at, time.UTC, false)
			rows := logRows([]cwEvent{{Stream: "s", Time: at, Message: c.in}}, "cloudwatch:/g", at, time.UTC, false)
			applyTextPolicy(rows, pol)
			seen := false
			for _, r := range rows {
				if r["kind"] != "event" {
					continue
				}
				seen = true
				for _, k := range []string{"statement", "detail", "message"} {
					for _, word := range []string{"Jane", "Roe", "dog", "rex"} {
						if strings.Contains(asText(r[k]), word) {
							t.Errorf("LOGHIDES: red - %s, under %s: %q stands in the %s %q", c.name, pol, word, k, r[k])
						}
					}
				}
				if r["statement"] != nil {
					t.Errorf("LOGHIDES: red - %s, under %s: a statement of the log is kept: %q", c.name, pol, r["statement"])
				}
			}
			for _, r := range raw {
				if got := policyText(config.EnginePostgres, asText(r["statement"])); pol == "normalized" && r["kind"] == "event" && got != c.form {
					t.Errorf("LOGHIDES: red - %s: the normalized form reads %q, want %q", c.name, got, c.form)
				}
			}
			if !seen {
				t.Errorf("LOGHIDES: %s: no event", c.name)
			}
		}
		// stored under full, read under the stricter settings
		at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
		rows := logRows([]cwEvent{{Stream: "s", Time: at, Message: c.in}}, "cloudwatch:/g", at, time.UTC, false)
		applyTextPolicy(rows, "full")
		for _, r := range rows {
			if r["kind"] != "event" {
				continue
			}
			for _, k := range []string{"statement", "detail"} {
				if strings.Contains(asText(r[k]), "dog") && !strings.Contains(c.name, "another mask") && k == "statement" {
					t.Errorf("LOGHIDES: red - %s, under full: a password's word stands in the statement %q", c.name, r[k])
				}
			}
			if d := asText(r["detail"]); r["kind_of"] == "deadlock" && (strings.Contains(DeadlockDetailAtRead(d, "normalized"), "Jane") || strings.Contains(d, "dog")) {
				t.Errorf("LOGHIDES: red - %s: stored under full as %q, read under normalized as %q", c.name, d, DeadlockDetailAtRead(d, "normalized"))
			}
		}
	}
}

// TestLogMaskUnderFull: under full a log event keeps its text but for its passwords: one the literal-aware mask does not
// know stands to the log's own rules, and a password the server cut in one process's statement takes none of the next's.
func TestLogMaskUnderFull(t *testing.T) {
	h := "2026-12-22 10:00:00 UTC:10.0.0.6(40000):app@shop:[2001]:"
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	row := func(in string) Row {
		rows := logRows([]cwEvent{{Stream: "s", Time: at, Message: in}}, "cloudwatch:/g", at, time.UTC, false)
		applyTextPolicy(rows, "full")
		return rows[0]
	}
	const st = "alter role a valid until '2030-01-01' password 'my-dog'"
	if got := asText(row(h + "LOG:  duration: 900.000 ms  statement: " + st)["statement"]); got != "alter role a valid until '2030-01-01' password '<masked>'" {
		t.Errorf("LOGFULL: red - the statement reads %q", got)
	}
	for in, want := range map[string]string{
		"alter role app\n\t-- the new password:\n\tpassword 'my-dog'":                    "'<masked>'",
		"alter role app valid until '2027-01-01' password 'my-dog":                       "password '<masked>'",
		"create role a login createdb password '" + strings.Repeat("my-dog", 4000) + "'": "password '<masked>'",
	} {
		if got := asText(row(h + "LOG:  duration: 900.000 ms  statement: " + in)["statement"]); strings.Contains(got, "dog") || !strings.HasSuffix(got, want) {
			t.Errorf("LOGFULL: red - %.60q reads %q", in, got)
		}
	}
	// a plan's passwords, in both forms, and the plan still read
	for name, plan := range map[string]string{
		"text": "Query Text: select * from dblink('host=h user=u password=my-dog', 'select id from t') x(id int)\n\tFunction Scan on dblink x  (cost=0.00..10.00 rows=1000 width=4)",
		"json": `{"Query Text": "select dblink_exec('c', $$alter role a password 'my-dog'$$), dblink('h password=my,dog user=a')", "Plan": {"Node Type": "Result", "Startup Cost": 0.0, "Total Cost": 0.01, "Plan Rows": 1, "Plan Width": 4}}`,
	} {
		rows := logRows([]cwEvent{{Stream: "s", Time: at, Message: h + "LOG:  duration: 900.000 ms  plan:\n\t" + plan}}, "cloudwatch:/g", at, time.UTC, false)
		got := planRowsFromLog("logs", rows, "full")
		if len(got) != 1 || got[0]["plan"] == nil || strings.Contains(fmt.Sprint(got[0]), "dog") {
			t.Errorf("LOGFULL: red - the %s plan reads %v", name, got)
		}
	}
	in := h + "ERROR:  deadlock detected\n" + h + "DETAIL:  " + strings.ReplaceAll(dlWaitLines+"\nProcess 2001: alter role a password 'my-dog\nProcess 2002: update b set who = 'Jane Roe'", "\n", "\n\t")
	if got := asText(row(in)["detail"]); strings.Contains(got, "dog") || !strings.HasSuffix(got, "\nProcess 2002: update b set who = 'Jane Roe'") {
		t.Errorf("LOGFULL: red - the detail reads %q", got)
	}
}

// TestDeadlockLinesAsWritten: a statement's lines in a deadlock's detail stand under full as the server wrote them, their
// blanks too: the page reads a cut statement by its length.
func TestDeadlockLinesAsWritten(t *testing.T) {
	h := "2026-12-22 10:00:00 UTC:10.0.0.6(40000):app@shop:[2001]:"
	const first = "update pay\n    set v = 41  \n\n  where id = 2"
	in := h + "ERROR:  deadlock detected\n" + h + "DETAIL:  " + strings.ReplaceAll(dlWaitLines+"\nProcess 2001: "+first+"\nProcess 2002: select 1", "\n", "\n\t") + "\n"
	parsed, err := logparse.ParseIn(strings.NewReader(in), time.UTC)
	if err != nil || len(parsed) != 1 || !strings.Contains(parsed[0].Detail, "\nProcess 2001: "+first+"\nProcess 2002: ") {
		t.Errorf("DLRAW: red - parsed to %+v (%v)", parsed, err)
	}
}

// TestKeyBlockUnderNormalized: a private key pasted into a text is masked though its first line reads as a -- comment.
func TestKeyBlockUnderNormalized(t *testing.T) {
	rows := []Row{{"statement": "select 1\n-----BEGIN PRIVATE KEY-----\nMIIabcd\n-----END PRIVATE KEY-----\n, 'Jane'"}}
	applyTextPolicy(rows, "normalized")
	if got := asText(rows[0]["statement"]); strings.Contains(got, "MIIabcd") || strings.Contains(got, "Jane") {
		t.Errorf("KEYBLOCK: red - %q", got)
	}
}

// leakWord stands in every literal and comment of a random statement: nothing that keeps no literal may show it.
const leakWord = "Zqx"

// leakGen writes random statements of the lexer's own pieces: literals of every form whose text holds the marks other
// readers go by (quotes, password=, the report's and the log's own lines), beside the words the credential masks look for.
// It writes them so that PostgreSQL's lexer reads each literal as one: a blank before a prefix that a name would take in, a
// comma where a literal would go on.
type leakGen struct {
	*rand.Rand
	stray int // 1: a stray quote among the pieces
}

func (g leakGen) pick(s ...string) string { return s[g.Intn(len(s))] }

// inner is a literal's text.
func (g leakGen) inner() string {
	var b strings.Builder
	at := g.Intn(5)
	for k := 0; k < 5; k++ {
		if k == at {
			b.WriteString(leakWord)
		}
		b.WriteString(g.pick("", "", " ", "a", "'", "''", `"`, `\`, "$$", "$a$", "--", "/*", "*/", "\n", "password=", "Password ", "pwd=", "PASSWORD 'x'", "password='", "identified by ",
			"net use x: ab", "-P ab", "/DE ab", "://u:p@h", "ConvertTo-SecureString ab", ",", "; ", "(", ")", "1", "\nProcess 2002: ", "\nProcess 2001: ", "\nCONTEXT: ", "\nSQL statement \"", "\"\n",
			"\nremote SQL command: ", "\nDETAIL:  ", "\nSTATEMENT:  ", "\nPL/pgSQL function f() line 1 at SQL statement", "\u00a7", "\uff11", "\n  ->  Result  (cost=0.00..0.01 rows=1 width=4)", "\nFilter: ", ": "))
	}
	return b.String()
}

// piece is one token; after is what came before it.
func (g leakGen) piece(before string) string {
	last := byte(' ')
	if before != "" {
		last = before[len(before)-1]
	}
	name := last == '_' || last >= 0x80 || last|0x20 >= 'a' && last|0x20 <= 'z'
	number := last >= '0' && last <= '9'
	in := g.inner()
	gap := ""
	if name || last == '\'' || last == '$' || last == '"' {
		gap = g.pick(" ", ",", "(")
	}
	switch g.Intn(16 + g.stray) {
	case 16: // a quote no one closes or doubled: the server refuses the statement and logs it
		return gap + g.pick("'", `"`, "'O'"+leakWord+"'")
	case 0, 1, 2:
		return gap + "'" + strings.ReplaceAll(in, "'", "''") + "'"
	case 3, 4:
		if number {
			gap = " "
		}
		esc := strings.NewReplacer(`\`, `\\`, "'", g.pick("''", `\'`)).Replace(in)
		return gap + g.pick("E", "e") + "'" + esc + "'" + ","
	case 5:
		return gap + g.pick("N", "U&", "b") + "'" + strings.ReplaceAll(in, "'", "''") + "'"
	case 6, 7:
		tag := "$" + g.pick("", "t", "q1", "\uff11", "\u00a7") + "$"
		if name || last == '$' {
			gap = " "
		}
		return gap + tag + strings.ReplaceAll(strings.ReplaceAll(in, tag, ""), "$", "") + tag
	case 8:
		return " -- " + strings.ReplaceAll(in, "\n", " ") + "\n"
	case 9:
		return " /*" + strings.NewReplacer("*", "", "/", "").Replace(in) + "*/ "
	case 10, 11:
		return gap + g.pick("password=", "password = ", "PASSWORD ", "pwd=", "alter role a password ", "identified by ", "secret=", "net use x: ", "sslkey=", "with password = ", "crypt(")
	case 12:
		if number || last == '.' {
			gap = " "
		}
		return gap + g.pick("1", "$1", "2.5", "0x1F", "1e5", "$2,")
	case 13:
		return gap + `"` + g.pick("c", "a b", "it's", "password=") + `"`
	default:
		return g.pick(",", "(", ")", " ", "\n", "=", " where a = ", " x ", " name", "; ")
	}
}

func (g leakGen) statement() string {
	s := "select "
	for k := 2 + g.Intn(8); k > 0; k-- {
		s += g.piece(s)
	}
	return s
}

// cut is the statement as a server keeps it: whole, or its first bytes.
func (g leakGen) cut(s string) string {
	if g.Intn(3) == 0 {
		r := []rune(s)
		return string(r[:7+g.Intn(len(r)-6)])
	}
	return s
}

func leakRounds(n int) (rounds int, seed int64) {
	rounds, seed = n, 1223
	if v, err := strconv.Atoi(os.Getenv("PGVIGIL_LEAK_ROUNDS")); err == nil {
		rounds = v
	}
	if v, err := strconv.ParseInt(os.Getenv("PGVIGIL_LEAK_SEED"), 10, 64); err == nil {
		seed = v
	}
	return rounds, seed
}

// TestNoLiteralLeaks: over random statements, on every road a statement takes from a PostgreSQL server: the log's slow
// statements, deadlocks, errors with their CONTEXT and QUERY and auto_explain's plans, and a live session's text - each with
// broken quotes among them - keep no statement and no plan under normalized and none, and no word of one in what is kept;
// a parsed statement's normalized form holds no word of a literal or a comment, and reads as itself.
func TestNoLiteralLeaks(t *testing.T) {
	rounds, seed := leakRounds(1500)
	g, parsed := leakGen{rand.New(rand.NewSource(seed)), 1}, leakGen{rand.New(rand.NewSource(seed + 2)), 0}
	h := "2026-12-22 10:00:00 UTC:10.0.0.6(40000):app@shop:[2001]:"
	tab := func(s string) string { return strings.ReplaceAll(s, "\n", "\n\t") }
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	bad := 0
	leak := func(road, in, got string) {
		if bad++; bad <= 6 {
			t.Errorf("NOLEAK: red - %s: %q gives %q", road, in, got)
		}
	}
	for i := 0; i < rounds && bad < 200; i++ {
		a, b, c := g.statement(), g.statement(), g.statement()
		logs := map[string]string{
			"slow":     h + "LOG:  duration: 900.000 ms  statement: " + tab(a),
			"deadlock": h + "ERROR:  deadlock detected\n" + h + "DETAIL:  " + tab(dlWaitLines+"\nProcess 2001: "+g.cut(a)+"\nProcess 2002: "+g.cut(b)) + "\n" + h + "CONTEXT:  SQL statement \"" + tab(c) + "\"\n\tPL/pgSQL function f() line 3 at SQL statement\n\tSQL statement \"" + tab(b) + "\"\n" + h + "STATEMENT:  " + tab(a),
			"error":    h + "ERROR:  column \"nope\" does not exist\n" + h + "QUERY:  " + tab(a) + "\n" + h + "CONTEXT:  remote SQL command: " + tab(b) + "\n\tPL/pgSQL function f() line 3 at RETURN\n\tSQL statement \"" + tab(c) + "\"\n" + h + "STATEMENT:  " + tab(b),
			"plan":     h + "LOG:  duration: 900.000 ms  plan:\n\tQuery Text: " + tab(a) + "\n\tSeq Scan on note  (cost=0.00..0.01 rows=1 width=36)\n\t  Filter: (n = '" + tab(strings.ReplaceAll(g.inner(), "'", "''")) + "'::text)\n\t  Buffers: shared hit=3\n" + h + "CONTEXT:  SQL statement \"" + tab(a) + "\"\n\tPL/pgSQL function f() line 3 at SQL statement",
		}
		for road, in := range logs {
			for _, pol := range []string{"normalized", "none", "full"} {
				rows := logRows([]cwEvent{{Stream: "s", Time: at, Message: in}}, "cloudwatch:/g", at, time.UTC, false)
				plans := planRowsFromLog("logs", rows, pol)
				applyTextPolicy(rows, pol)
				got := ""
				for _, r := range rows {
					if r["kind"] != "event" {
						continue
					}
					st, d := asText(r["statement"]), asText(r["detail"])
					switch {
					case pol == "full" && r["kind_of"] == "deadlock":
						d = DeadlockDetailAtRead(d, "normalized")
					case pol == "full":
						d = ""
					}
					if pol == "full" { // read under a stricter setting it is not shown (the web's livestmt, TestLiveStatementsAtRead)
						st = ""
					}
					got += st + "|" + d
					if pol != "full" && r["statement"] != nil {
						leak(road+" under "+pol+" keeps a statement", in, st)
					}
				}
				if pol != "full" && len(plans) > 0 {
					leak(road+" under "+pol+" keeps a plan", in, fmt.Sprint(plans[0]))
				}
				for _, p := range plans {
					if pol != "full" {
						got += fmt.Sprint(p)
					}
				}
				if strings.Contains(strings.ToLower(got), strings.ToLower(leakWord)) {
					leak(road+" under "+pol, in, got)
				}
			}
		}
		rows := []Row{{"query": maskText(g.cut(a)), "query_hash": int64(1)}}
		dropLiveText("activity", rows, "normalized")
		if applyTextPolicy(rows, "normalized"); rows[0]["query"] != nil || rows[0]["query_hash"] != nil {
			leak("live", a, fmt.Sprint(rows[0]))
		}
		// a statement the server parsed (pg_stat_statements keeps no other): its form, after the server's own mask, by the
		// same rules (TestNoLiteralLeaksParsed asks a server)
		st := parsed.statement()
		rows = []Row{{"query": maskText(st)}}
		applyTextPolicy(rows, "normalized")
		got := asText(rows[0]["query"])
		if strings.Contains(got, leakWord) {
			leak("parsed", st, got)
		}
		if NormalizeSQL(config.EnginePostgres, got) != got {
			leak("a form read again", got, NormalizeSQL(config.EnginePostgres, got))
		}
	}
	t.Logf("NOLEAK: %d rounds, seed %d, %d leaks", rounds, seed, bad)
}

// TestNoLiteralLeaksParsed (PGVIGIL_REPO_DSN): a parsed statement's text through the server's own mask.
func TestNoLiteralLeaksParsed(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	rounds, seed := leakRounds(3000)
	g := leakGen{rand.New(rand.NewSource(seed + 1)), 0}
	for i := 0; i < rounds; i++ {
		s := g.statement()
		var live string
		if err := c.QueryRow(ctx, "SELECT "+maskSQL("$1::text"), s).Scan(&live); err != nil {
			t.Fatal(err)
		}
		rows := []Row{{"query": live}}
		applyTextPolicy(rows, "normalized")
		if got := asText(rows[0]["query"]); strings.Contains(got, leakWord) {
			t.Fatalf("NOLEAKPARSED: red - %q, masked by the server as %q, gives %q", s, live, got)
		}
	}
}

// TestLiveTextIsKeptUnderFullAlone: the text columns of every PostgreSQL collection that reads the log or a live session are
// empty under normalized and none, and stand under full; pg_stat_statements' keep their normalized form.
func TestLiveTextIsKeptUnderFullAlone(t *testing.T) {
	const broken = "select 'O'Brien', 'Jane Roe'"
	for collection, col := range map[string]string{"activity": "query", "vacuum": "query", "pi": "query", "pgaudit": "statement"} {
		for _, pol := range []string{"full", "normalized", "none"} {
			rows := []Row{{col: broken, "query_hash": int64(7)}}
			dropLiveText(collection, rows, pol)
			applyTextPolicy(rows, pol)
			if (rows[0][col] != nil) != (pol == "full") {
				t.Errorf("LIVETEXT: red - %s under %s keeps %q", collection, pol, rows[0][col])
			}
			if collection == "activity" && pol != "full" && rows[0]["query_hash"] != nil {
				t.Errorf("LIVETEXT: red - activity under %s keeps the hash of a text", pol)
			}
		}
	}
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	for _, pol := range []string{"full", "normalized", "none"} {
		for kind, kept := range map[logparse.Kind]bool{logparse.Slow: pol == "full", logparse.Error: pol == "full", logparse.LockWait: pol == "full"} {
			rows := []Row{LogEventRow(logparse.Event{Kind: kind, At: at, Statement: "select 'O'Brien'"}, "f", "s")}
			applyTextPolicy(rows, pol)
			if (rows[0]["statement"] != nil) != kept {
				t.Errorf("LIVETEXT: red - a %s event under %s keeps %v", kind, pol, rows[0]["statement"])
			}
		}
	}
	rows := []Row{{"query": "select 1 from t where a = 'x'"}}
	dropLiveText("statements", rows, "normalized")
	applyTextPolicy(rows, "normalized")
	if rows[0]["query"] != "select ? from t where a = ?" {
		t.Errorf("LIVETEXT: red - pg_stat_statements' text reads %q", rows[0]["query"])
	}
	for _, c := range []struct {
		engine, mode string
		want         bool
	}{{"postgres", "full", true}, {"postgres", "", true}, {"postgres", "normalized", false}, {"postgres", "none", false}, {"", "normalized", false}, {"sqlserver", "normalized", true}, {"sqlserver", "none", false}} {
		if got := LiveTextKept(c.engine, c.mode); got != c.want {
			t.Errorf("LIVETEXT: red - %q under %q kept %v, want %v", c.engine, c.mode, got, c.want)
		}
	}
}

// TestLockWaitDetail: a lock wait's detail is the server's own sentence, its numbers as marks, or nothing.
func TestLockWaitDetail(t *testing.T) {
	for in, want := range map[string]any{"Process holding the lock: 812. Wait queue: 813, 9.": "Process holding the lock: ? Wait queue: ?, ?", "Jane Roe": nil} {
		rows := []Row{LogEventRow(logparse.Event{Kind: logparse.LockWait, Detail: in}, "f", "s")}
		applyTextPolicy(rows, "normalized")
		if rows[0]["detail"] != want {
			t.Errorf("LOCKWAIT: red - %q reads %v, want %v", in, rows[0]["detail"], want)
		}
	}
}

// TestJobStepOutput: a pgAgent step's output is a server's or a program's text, as a run's is: kept under full alone.
func TestJobStepOutput(t *testing.T) {
	for pol, kept := range map[string]bool{"full": true, "normalized": false, "none": false} {
		rows := []Row{{"job_id": int64(1), "step_log_id": int64(9), "output": "Key (email)=(jane@roe.example) already exists."}}
		applyTextPolicy(rows, pol)
		if (rows[0]["output"] != nil) != kept {
			t.Errorf("STEPOUT: red - under %s the output is %v", pol, rows[0]["output"])
		}
	}
}
