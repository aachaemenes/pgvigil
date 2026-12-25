package collect

import (
	"strings"
	"testing"
)

// TestHeadFormsTheServerReadsFailClosed: head forms the server reads that keep a value unless the head reader takes
// them. SET right before a double-quoted name; a name with a character from U+0080 up that is no letter or digit; the
// spaces around UESCAPE left out; a vertical tab as white space; a U&"..." function name before '('; a dollar quote
// whose tag holds letters above U+00FF; and a comment inside a head after a literal or a dollar-quoted body that holds a
// comment opener, read with and without a backslash escaping inside a plain literal (standard_conforming_strings off).
// Each wants no byte of its value after the mask, and a second pass that changes nothing.
func TestHeadFormsTheServerReadsFailClosed(t *testing.T) {
	for _, c := range headFormCases {
		got, _ := maskCoveredSettings(c.text)
		if strings.Contains(got, c.value) {
			t.Errorf("HEADFORMS %s: red - %q stands after the mask: %q", c.name, c.value, got)
			continue
		}
		if again, did := maskCoveredSettings(got); did || again != got {
			t.Errorf("HEADFORMS %s: red - a second pass changed the text: %q -> %q", c.name, got, again)
		}
	}
	// a text with no head is kept byte for byte, its literals and comments as written
	for _, plain := range headFormPlain {
		if got, did := maskCoveredSettings(plain); did || got != plain {
			t.Errorf("HEADFORMS plain: red - a text with no head changed: %q -> %q", plain, got)
		}
	}
}

// headFormPlain are texts with no head: the mask leaves each byte for byte.
var headFormPlain = []string{`SELECT '--', '/*', $$ /* $$; SELECT 1 -- x`, "SELECT 'a\\' /* ', 'b'", `SELECT "set"`,
	`ALTER TABLE accounts SET (fillfactor = 70)`}

// headFormCases are the head forms of TestHeadFormsTheServerReadsFailClosed. The last seven: a comment inside a head
// that stands inside a dollar-quoted body or a plain literal (a DO body, a dblink_exec string, a pg_cron command), which
// the comment readings that skip literals do not blank; a line comment the server ends at a bare carriage return; and an
// UPDATE that sets a covered column inside a column list or one element of a covered array column.
var headFormCases = []struct{ name, text, value string }{
	{"(a) SET right before a quoted name", `SET"app.api_token"='Hf1a'`, "Hf1a"},
	{"(a) SET LOCAL right before a quoted name", `SET LOCAL"app.api_token" = 'Hf1b'`, "Hf1b"},
	{"(a) SET SESSION right before a quoted name", `SET SESSION"app.api_token" TO 'Hf1c'`, "Hf1c"},
	{"(b) a name with a sign from U+0080 up", "SET app.api_token€ = 'Hf2a'", "Hf2a"},
	{"(b) a name with a combining mark", "SET café.x = 'Hf2b'", "Hf2b"},
	{"(b) a name with a symbol outside the BMP", "SET app.\U0001F511 = 'Hf2c'", "Hf2c"},
	{"(c) UESCAPE with no spaces", `SET U&"app.api_t!006Fken"UESCAPE'!' = 'Hf3'`, "Hf3"},
	{"(d) a vertical tab after SET", "SET\vapp.api_token = 'Hf4a'", "Hf4a"},
	{"(d) a vertical tab before set_config's parenthesis", "SELECT set_config\v('app.api_token', 'Hf4b', false)", "Hf4b"},
	{"(d) vertical tabs around =", "SET app.api_token\v=\v'Hf4c'", "Hf4c"},
	{"(e) a U&-escaped function name", `SELECT U&"set\005Fconfig"('app.api_token', 'Hf5', false)`, "Hf5"},
	// its value holds a '-', so no part of the text between two '$' reads as a tag of ASCII letters
	{"(f) a dollar tag with letters above U+00FF", "SELECT set_config($тег$app.api_token$тег$, $тег$Hf-6$тег$, false)", "Hf-6"},
	{"(g) a line comment opener in a literal", `SELECT '--'; SET /*c*/ app.api_token = 'Hf7a'`, "Hf7a"},
	{"(g) a block comment opener in a literal", `SELECT '/*'; SET /*c*/ app.api_token = 'Hf7b'`, "Hf7b"},
	{"(g) a backslash-quote literal before a commented head", `SELECT 'a\' /* ', 'b'; SET /*c*/ app.api_token = 'Hf7c'`, "Hf7c"},
	{"(g) a comment opener in a dollar-quoted body", `SELECT $$ /* $$; SET /*c*/ app.api_token = 'Hf7d'`, "Hf7d"},
	{"(h) a comment inside set_config's head in a DO body", `DO $$ BEGIN PERFORM set_config /* k */ ('app.api_token', 'Hf8a', false); END $$`, "Hf8a"},
	{"(h) a comment inside SET LOCAL's head in a DO body", `DO $$ BEGIN SET LOCAL /* k */ app.api_token = 'Hf8b'; END $$`, "Hf8b"},
	{"(h) a comment inside a head in a dblink_exec string", `SELECT dblink_exec('d', 'SET app.api_token /* k */ = ''Hf8c''')`, "Hf8c"},
	{"(h) a comment inside a head in a pg_cron command", `SELECT cron.schedule('j', '* * * * *', $$SET /* k */ app.api_token = 'Hf8d'$$)`, "Hf8d"},
	{"(i) a line comment ended by a bare carriage return", "SET -- c\rapp.api_token = 'Hf9a'", "Hf9a"},
	{"(j) an UPDATE that sets a covered column in a column list", `UPDATE cfg SET (note, api_key) = ('n', 'Hf9b')`, "Hf9b"},
	{"(j) an UPDATE that sets one element of a covered array column", `UPDATE cfg SET api_keys[1] = 'Hf9c'`, "Hf9c"},
	// a subscript the head's subscript pattern cannot read (an '=' or a ';' inside it) and a column list that holds a
	// parenthesis: a covered name followed by '[' is cut from that '[', and a SET '(' the list pattern cannot read is cut
	// from that '(' when a covered name stands after it
	{"(k) a jsonb subscript that holds '='", `UPDATE cfg SET secrets['a=b'] = '"Hf9d"'`, "Hf9d"},
	{"(k) a subscript that holds a CASE", `UPDATE cfg SET api_keys[CASE WHEN n = 1 THEN 1 END] = 'Hf9e'`, "Hf9e"},
	{"(k) a column list whose quoted name holds a parenthesis", `UPDATE cfg SET (note, "api(key") = ('n', 'Hf9f')`, "Hf9f"},
	{"(k) a column list whose entry holds a call in its subscript", `UPDATE cfg SET (note, api_keys[f(1)]) = ('n', 'Hf9g')`, "Hf9g"},
	// a line comment that holds a bare carriage return before its line feed (a reading that ends it at the line feed
	// alone reads the head after it), and a set_config whose first literal one reading cuts short and another reads whole
	{"(l) a line comment holding a bare carriage return, then a head", "SET -- c\rx\napp.api_token = 'Hf7a'", "Hf7a"},
	{"(l) set_config's name holding '--' after a comment", "SELECT set_config(/**/ 'app.x--token\n', 'Hf7b', false)", "Hf7b"},
}
