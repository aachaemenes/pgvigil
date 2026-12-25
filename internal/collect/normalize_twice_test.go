package collect

import (
	"testing"
)

// normalizeShapes are the shapes the normalizer's own row reads (TestNormalizeSQL's inputs), the pg_cron rows' commands,
// and the parts that end a token early or late: an unpaired quote of each kind, a dollar quote with no end, a comment
// between two tokens, a number after a literal or a quoted identifier, an IN list, a parameter, a space of another kind.
var normalizeShapes = []string{
	"SELECT * FROM t1 WHERE id = 42 AND name = 'bob'",
	"select col2, 3.5e10 from s.t2 where x in (1, 2,3) and y = $1",
	"insert into a values (E'it''s', 'o''k', -7)",
	"do $body$ begin perform 1; end $body$; select $$raw 'x'$$",
	"ALTER ROLE app PASSWORD '<masked>' VALID UNTIL '2030-01-01'",
	"select   *\n  from  t\twhere a = 1  ",
	"select ts - interval '1 day', 0.5 * price, ip = '10.0.0.1'::inet from o",
	`select E'it\'s' , 'secret-1' from t`,
	"/* app: user's dashboard */ select 'secret-6' from t where a = 7",
	"-- don't log this\nselect 'secret-7' from t",
	`select "it's" from t where k = 'secret-8'`,
	"select $a$ x $b$ secret-10 $a$",
	"select .5, a-1, t.col3, 2.",
	"/* outer /* nested 'x' */ still comment */ select 1",
	"select U&'d\\0061t\\+000061' , B'1010', x'FF', n'txt' , nope'",
	"select 'unterminated and the rest is literal; select secret",
	"select e from t where $2 = e",
	"select \"a\"\"b\" from \"we're\"",
	"UPDATE customers SET email = 'ann.lee@example.com' WHERE name = 'Smith'",
	"SELECT cron.schedule('purge', '0 3 * * *', $$DELETE FROM events WHERE ts < now() - interval '30 days'$$)",
	"CALL app.refresh_rollups()", "VACUUM (ANALYZE) app.events",
	"'a''b'", `E'x\'y'`, "$q$ body 'z' $q$", "$$x$$", "-- c\n", "/**/", "/* a /* b */ c */", `"Q""t"`, `"we're"`,
	"IN (1, 2, 3)", "in(?,?)", "x.5", ".5", "1e10", "1e-", "-7", "$1", "t1", "U&'d\\0061t'", "B'101'", "X'FF'", "N'n'",
	"nope'", "'unterminated", `"unterminated`, "$a$ unterminated", "$a", "$", "?", "a  \t\n b", " x y", "ß5",
	"E'\\", "e'", "$_$", "$9$", "a$b$c",
	// a '..' literal that reads two ways (plainEnd: cut to the text's end) and one that reads one way (an even run)
	`'C:\'`, `'a\'b'`, `N'a\'b'`, `'a\\'`,
}

// TestNormalizeTwiceIsByteEqual: a normalized text normalized again is the same bytes, over every shape above alone and
// every two of them joined with nothing, a space, a newline and an empty comment between. The stored-text rewrite
// re-normalizes what it already normalized, so a second rewrite changes no row only when this holds. A shape that
// changes twice is a fault of the normalizer: it is printed with both forms and counted, never left out.
func TestNormalizeTwiceIsByteEqual(t *testing.T) {
	texts := append([]string{}, normalizeShapes...)
	for _, a := range normalizeShapes {
		for _, b := range normalizeShapes {
			for _, j := range []string{"", " ", "\n", "/**/"} {
				texts = append(texts, a+j+b)
			}
		}
	}
	faults := 0
	for _, s := range texts {
		once := normalizeSQL(s)
		if twice := normalizeSQL(once); twice != once {
			faults++ // every one printed: each is read, none assumed to be of a class already named
			t.Errorf("NORMTWICE: red - a shape changes twice: %q -> %q -> %q", s, once, twice)
		}
	}
	t.Logf("NORMTWICE: %d texts, %d change on a second pass", len(texts), faults)
}

// TestNormalizeAfterALiteral: a token written right after a literal ends is read as a token's start, as PostgreSQL's
// lexer reads it - a number or a dollar-quoted text right after a dollar quote's closing sign, and a dollar quote right
// after a number, are cut to ? on the first pass; v0.3.0 read the closing '$' (or the number's last digit) as part of an
// identifier and kept what followed as given. Each case is cut once, and a second pass changes nothing.
func TestNormalizeAfterALiteral(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"a number after a dollar quote", "$$x$$1e10", "??"},
		{"a decimal after a dollar quote", "select $$raw$$.5", "select ??"},
		{"a dollar quote after a dollar quote", "$$x$$$q$ body 'z' $q$", "??"},
		{"a dollar quote after a number", "select 1$q$ x $q$", "select ??"},
	} {
		once := normalizeSQL(c.in)
		if once != c.want {
			t.Errorf("NORMLITERAL %s: red - %q -> %q (want %q)", c.name, c.in, once, c.want)
		}
		if twice := normalizeSQL(once); twice != once {
			t.Errorf("NORMLITERAL %s: red - a second pass changes it: %q -> %q", c.name, once, twice)
		}
	}
}
