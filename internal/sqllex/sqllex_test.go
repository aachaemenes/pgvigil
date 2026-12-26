package sqllex

import "testing"

// TestOpen: how a text ends, by PostgreSQL's lexer rules.
func TestOpen(t *testing.T) {
	for s, want := range map[string]string{
		"select 'a''b'": "", "select 'a": "'", `select E'a\'`: "'", `select "a""`: `"`, "select 1 /* a /* b */": "*/", "select $x$ a $$": "$x$",
		"select $\uff11$a": "$\uff11$", "select $1, 'a'": "", "select a$b$ from t": "", "select 1$$a": "$$", "select $1$$a": "$$", "select 1E'a\\'": "'", "select 0x1F$$a": "$$", "select 1.5e3$$a": "$$", "select \u00a0E'a\\'": "", "select e1$$a": "", "select x\u00a7$a$, 'y $a$ z'": "", "select E'a'\n'it\\'s'": "", "": "",
	} {
		if got, _ := Open(s); got != want {
			t.Errorf("SQLLEX: red - %q ends in %q, want %q", s, got, want)
		}
	}
	for s, want := range map[string]bool{"select 1 -- a": true, "select 1 -- a\n": false, "select '-- a'": false, "select 1 -- a\r, 2": false} {
		if _, got := Open(s); got != want {
			t.Errorf("SQLLEX: red - %q ends in a line comment %v, want %v", s, got, want)
		}
	}
}

// TestNormalizeKeepsNames: a name that only looks like a literal's rest stays: PostgreSQL reads a digit past ASCII as a
// name's character, a '?' right after an operand is jsonb's operator, and a name right after a literal is its alias. What
// stands for a literal still takes the digits an earlier normalizer left behind it, and a second pass changes nothing.
func TestNormalizeKeepsNames(t *testing.T) {
	for s, want := range map[string]string{
		"SELECT (r).\u0661 FROM t":      "SELECT (r).\u0661 FROM t",
		"SELECT t.j?_1 FROM t":          "SELECT t.j? _1 FROM t",
		"SELECT t.j?b0 FROM t":          "SELECT t.j? b0 FROM t",
		"SELECT (t.j)?xa FROM t":        "SELECT (t.j)? xa FROM t",
		"SELECT 'a'_1 FROM t":           "SELECT ? _1 FROM t",
		"SELECT 'a'x1F FROM t":          "SELECT ? x1F FROM t",
		"SELECT $$a$$.5, (r).5":         "SELECT ??, (r)?",
		"SELECT ?xDEAD, ?_000 FROM t":   "SELECT ?, ? FROM t",
		"SELECT 0xDEAD, 1_000, 'a' 'b'": "SELECT ?, ?, ? ?",
	} {
		got, _, _ := Normalize(s, true)
		if got != want {
			t.Errorf("SQLLEX: red - %q normalizes to %q, want %q", s, got, want)
		}
		if again, _, _ := Normalize(got, true); again != got {
			t.Errorf("SQLLEX: red - a second pass of %q gives %q", got, again)
		}
	}
}
