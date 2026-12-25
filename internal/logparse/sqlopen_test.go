package logparse

import (
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/sqllex"
)

// TestSplitContext: a statement a CONTEXT line quotes is read to its own end, over its lines and past its own double
// quotes, and no line of it is read as anything else; one with no end takes the lines after it along.
func TestSplitContext(t *testing.T) {
	const f = "PL/pgSQL function trg() line 5 at SQL statement"
	for _, c := range []struct{ name, in, ctx, stmt string }{
		{"one line", "SQL statement \"update a set v = 1\"\n" + f, f, "update a set v = 1"},
		{"a name at a line's end", "SQL statement \"UPDATE \"Customer\"\nSET v = 0\"\n" + f + "\nSQL statement \"insert into \"Order\" values ('J')\"", f, "UPDATE \"Customer\"\nSET v = 0|insert into \"Order\" values ('J')"},
		{"a literal with sentences of the server's in it", "SQL statement \"insert into t values ('x\"\nwhile executing Jane\nSQL statement \"Jane\"\n')\"\n" + f, f, "insert into t values ('x\"\nwhile executing Jane\nSQL statement \"Jane\"\n')"},
		{"a comment that ends in a double quote", "SQL statement \"select 1 -- say \"hi\"\n, 'Jane'\"\n" + f, f, "select 1 -- say \"hi\"\n, 'Jane'"},
		{"a comment at the statement's end", "SQL statement \"select 1 -- the end\"\n" + f, f, "select 1 -- the end"},
		{"no end", f + "\nSQL statement \"select 'Jane\"\nwhile executing Jane", f, ""},
		{"an expression stays in the context, whole", "PL/pgSQL expression \"'x\nSQL statement \"Jane\"'\"\n" + f, "PL/pgSQL expression \"'x\nSQL statement \"Jane\"'\"\n" + f, ""},
		{"a remote command of two lines", "remote SQL command: select 'x\nSQL statement \"Jane\"'\n" + f, f, "select 'x\nSQL statement \"Jane\"'"},
		{"dblink's sentence", "while executing query on dblink connection named \"c\"\nwhile executing Jane Roe", "while executing Jane Roe", "while executing query on dblink connection"},
		{"a COPY line, with every line after it", "COPY t, line 3, column n: \"log:\nremote SQL command: Jane owes 5\"\n" + f, "COPY t, line 3, column n", ""},
		{"a portal's parameters", "unnamed portal with parameters: $1 = 'log:\nremote SQL command: Jane'\n" + f, "unnamed portal with parameters: $1 = 'log:\nremote SQL command: Jane'\n" + f, ""},
		{"a statement of 150 lines that end in a double quote", "SQL statement \"select 1" + strings.Repeat("\n, 2 \"c\"", 150) + "\"\n" + f, f, "select 1" + strings.Repeat("\n, 2 \"c\"", 150)},
		{"one of 300: given up, with what follows", f + "\nSQL statement \"select 1" + strings.Repeat("\n, 2 \"c\"", 300) + "\"\nremote SQL command: Jane", f, ""},
	} {
		ctx, stmt := splitContext(c.in)
		if got := strings.Join(ctx, "\n"); got != c.ctx {
			t.Errorf("SPLITCTX: red - %s: the context %q, want %q", c.name, got, c.ctx)
		}
		if got := strings.Join(stmt, "|"); got != c.stmt {
			t.Errorf("SPLITCTX: red - %s: the statements %q, want %q", c.name, got, c.stmt)
		}
	}
	many := "SQL statement \"select 'x" + strings.Repeat("\n\"", 5000)
	if ctx, stmt := splitContext(many); len(ctx) != 0 || len(stmt) != 0 {
		t.Errorf("SPLITCTX: red - five thousand lines that end so: %d and %d kept", len(ctx), len(stmt))
	}
}

// TestJoinSQL: each statement of a joined text stands on its own: one that ends open is closed before the next.
func TestJoinSQL(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{"select 1", "select 'J'", "select 1;\nselect 'J'"}, {"", "x", "x"}, {"x", "", "x"},
		{"select 1 -- a", "select 'J'", "select 1 -- a\n;\nselect 'J'"}, {"select 'a", "select 'J'", "select 'a';\nselect 'J'"}, {`select E'a\`, "select 'J'", `select E'a\''` + ";\nselect 'J'"},
		{"select /* /* a", "select 'J'", "select /* /* a*/*/;\nselect 'J'"}, {"select $x$a", "select 'J'", "select $x$a$x$;\nselect 'J'"}, {`select "a`, "select 'J'", "select \"a\";\nselect 'J'"},
	} {
		got := joinSQL(c.a, c.b)
		if closer, _ := sqllex.Open(got); got != c.want || closer != "" {
			t.Errorf("JOINSQL: red - %q and %q join as %q (ends in %q), want %q", c.a, c.b, got, closer, c.want)
		}
	}
	if got := joinSQL(`select E'\t'`, `'C:\' || 'J'`); got != `select E'\t'`+";\n"+`'C:\' || 'J'` {
		t.Errorf("JOINSQL: red - an escape literal beside a plain one: %q", got)
	}
	if got := joinSQL("select "+strings.Repeat("/*", 20), "select 'J'"); strings.Contains(got, "J") {
		t.Errorf("JOINSQL: red - a text that cannot be closed took the next one: %q", got)
	}
}

// TestPlanStopsAtItsContext: a nested statement's plan is its own lines, not the CONTEXT's, which hold the statement again.
func TestPlanStopsAtItsContext(t *testing.T) {
	h := "2026-12-22 10:00:00 UTC:10.0.0.6(40000):app@shop:[2001]:"
	ev, err := Parse(strings.NewReader(h + "LOG:  duration: 900.000 ms  plan:\n\tQuery Text: select 1\n\tResult  (cost=0.00..0.01 rows=1 width=4)\n\t  Output: 1\n" +
		h + "CONTEXT:  SQL statement \"insert into note\n\t\tvalues (1, 'Jane Roe')\"\n\tPL/pgSQL function f() line 3 at SQL statement\n"))
	if err != nil || len(ev) != 1 || ev[0].Statement != "Query Text: select 1\nResult  (cost=0.00..0.01 rows=1 width=4)\n  Output: 1" {
		t.Errorf("PLANCTX: red - %+v (%v)", ev, err)
	}
}
