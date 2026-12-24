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
