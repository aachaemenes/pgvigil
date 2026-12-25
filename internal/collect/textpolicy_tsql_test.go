package collect

import (
	"strings"
	"testing"
)

// TestNormalizeSQLServerRules (F2 and F3 of the personal data mask): SQL Server text is normalized by T-SQL's rules.
// A [..] run is an identifier, ]] doubling a ] inside it - kept whole, an apostrophe or a double quote inside it
// included, never taken for a string; a double-quoted run is cut to ? on every road (B1 is always cut: no session or
// plan fact is read for it), so two statements that differ only in a double-quoted name fold into one shape. A
// PostgreSQL statement keeps its double-quoted names, as before.
func TestNormalizeSQLServerRules(t *testing.T) {
	cases := []struct {
		engine, in string
		keep, cut  []string
		why        string
	}{
		{"sqlserver", "SELECT [Customer's Email] FROM dbo.t WHERE x = 'ann.lee@example.com'",
			[]string{"[Customer's Email]"}, []string{"ann.lee@example.com"}, "a bracketed name with an apostrophe"},
		{"sqlserver", `SELECT [a"b], [x]]y] FROM dbo.t WHERE y = 'v7secret'`,
			[]string{`[a"b]`, "[x]]y]"}, []string{"v7secret"}, "a double quote and a ]] inside brackets"},
		{"sqlserver", `SELECT * FROM dbo.t WHERE name = "Bob Smith"`,
			nil, []string{"Bob Smith"}, "a double-quoted run cut"},
		{"sqlserver", `SELECT "Customer Email" FROM dbo.t`,
			nil, []string{"Customer Email"}, "a double-quoted name cut too (the cost said in the docs)"},
		{"postgres", `SELECT "Customer Email" FROM t WHERE x = 'ann.lee@example.com'`,
			[]string{`"Customer Email"`}, []string{"ann.lee@example.com"}, "PostgreSQL keeps its quoted names"},
	}
	for _, c := range cases {
		got := NormalizeSQL(c.engine, c.in)
		for _, k := range c.keep {
			if !strings.Contains(got, k) {
				t.Errorf("TSQL: red - %s (%s): %q lost %q", c.why, c.engine, got, k)
			}
		}
		for _, x := range c.cut {
			if strings.Contains(got, x) {
				t.Errorf("TSQL: red - %s (%s): %q still holds %q", c.why, c.engine, got, x)
			}
		}
	}
	// one shape for two statements that differ only in a double-quoted name (SQL Server)
	a := NormalizeSQL("sqlserver", `SELECT "A" FROM dbo.t`)
	b := NormalizeSQL("sqlserver", `SELECT "B" FROM dbo.t`)
	if a != b {
		t.Errorf("TSQL: red - two statements that differ in a double-quoted name are two shapes: %q, %q", a, b)
	}
}
