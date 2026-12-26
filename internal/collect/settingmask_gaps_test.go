package collect

import (
	"strings"
	"testing"
	"time"
)

// TestMaskGapsBeforeV040 is the forms a review of the setting mask found readable on main: a set_config whose name
// argument is an expression pgvigil must read past a quoted name's parenthesis or a comment's; a name joined of literals
// that hold comment marks; and an UPDATE's later entries - a second column list, an entry after a column list, one whose
// subscript holds an '=', a field after a subscript. Each wants no byte of its value, and a second pass that changes
// nothing.
func TestMaskGapsBeforeV040(t *testing.T) {
	for _, c := range maskGapCases {
		got, _ := maskCoveredSettings(c.text)
		if strings.Contains(got, c.value) {
			t.Errorf("MASKGAPS %s: red - %q stands after the mask: %q", c.name, c.value, got)
			continue
		}
		if again, did := maskCoveredSettings(got); did || again != got {
			t.Errorf("MASKGAPS %s: red - a second pass changed the text: %q -> %q", c.name, got, again)
		}
	}
	for _, plain := range maskGapPlain {
		if got, did := maskCoveredSettings(plain); did || got != plain {
			t.Errorf("MASKGAPS plain: red - a text that sets no covered name changed: %q -> %q", plain, got)
		}
	}
}

// TestMaskCostOnALongText: a megabyte of open brackets of each kind is read in time, and its value is masked.
func TestMaskCostOnALongText(t *testing.T) {
	const size = 1 << 20
	for name, unit := range map[string]string{"set_config(": "set_config(", "a list after SET": "SET a = 1, (b, ", "a subscript after SET": "SET a = 1, b[c, ",
		"a head's subscript": "SET a[", "a list the pattern cannot read": "SET ((a ", "a commented set_config": "set_config(/* c */ ", "closed lists": "SET a = 1, (b, c) = (1, 2) ",
		"chained subscripts": "SET x = 1,a[][", "a head's chained subscripts": "SET a[][", "closed subscripts": "SET x = 1,a[] ",
		"parameters in one call": "$1+", "calls with no constant": "SELECT set_config($1, $2, false); ", "a plain name each": "SELECT set_config('work_mem', $1, false); "} {
		text := map[bool]string{true: "SELECT set_config("}[unit == "$1+"] + strings.Repeat(unit, size/len(unit)) + ` SET app.api_token = 'Mg9v'`
		at := time.Now()
		got, _ := maskCoveredSettings(text)
		d := time.Since(at)
		if strings.Contains(got, "Mg9v") {
			t.Errorf("MASKCOST %s: red - the value stands", name)
		}
		if d > 8*time.Second {
			t.Errorf("MASKCOST %s: red - %s for 1 MB", name, d)
		}
		t.Logf("MASKCOST %s: %s", name, d)
	}
}

// maskGapPlain are texts near those forms that set no covered name: each is left byte for byte.
var maskGapPlain = []string{
	`SELECT set_config(/* why */ 'work_mem', '4MB', false)`,
	`DO $$ BEGIN PERFORM set_config(/* why */ 'work_mem', '4MB', false); END $$`,
	`SELECT set_config("a)b", $1, false)`,
	`/* set arr[1].key before calling */ SELECT id FROM orders`,
	`SELECT 'set item[0].token', id FROM orders`,
	`UPDATE t SET a = 1, (b, c) = (2, 3) WHERE id = 4`,
	`UPDATE t SET (a, b) = (1, 2), c = 3 WHERE id = 4`,
	`UPDATE t SET a = coalesce(b, (SELECT max(key) FROM u))`,
	`UPDATE t SET a[f(1)].b = 2, c = f(x, keys[1])`,
}

var maskGapCases = []struct{ name, text, value string }{
	{"(a) a quoted name holding a closing parenthesis", `SELECT set_config("a)b", 'Mg1a', false) FROM t`, "Mg1a"},
	{"(a) a quoted name holding a doubled quote and a parenthesis", `SELECT set_config("a"")b", 'Mg1b', false) FROM t`, "Mg1b"},
	{"(a) a comment holding a closing parenthesis", `SELECT set_config(n /* ) */, 'Mg1c', false) FROM t`, "Mg1c"},
	{"(b) a second column list", `UPDATE t SET col1 = 'x', (a, api_token) = ('y', 'Mg2a')`, "Mg2a"},
	{"(b) a column list after a column list", `UPDATE t SET (a, b) = (1, 2), (c, api_token) = ('y', 'Mg2b')`, "Mg2b"},
	{"(b) an entry after a column list", `UPDATE t SET (a, b) = (1, 2), api_token = 'Mg2c'`, "Mg2c"},
	{"(b) a second list whose quoted name holds a parenthesis", `UPDATE t SET a = 1, (b, "api(key") = ('y', 'Mg2d')`, "Mg2d"},
	{"(b) a list whose covered name ends in command, with a call in a subscript", `UPDATE t SET (run_command, a[f(1)]) = ('Mg2e', 1)`, "Mg2e"},
	{"(b) an entry whose subscript holds an '='", `UPDATE t SET a = 1, secrets['a=b'] = '"Mg2f"'`, "Mg2f"},
	{"(b) an entry after a head whose subscript holds an '='", `UPDATE t SET a['x=y'] = '1', api_token = 'Mg2g'`, "Mg2g"},
	{"(b) a field after a subscript", `UPDATE t SET a[1].api_token = 'Mg2h'`, "Mg2h"},
	{"(b) a later entry's field after a subscript", `UPDATE t SET b = 1, a[1].api_token = 'Mg2i'`, "Mg2i"},
	{"(c) a name joined of literals that hold comment marks", `SELECT set_config('x/*' || 'app.token*/', 'Mg3a', false)`, "Mg3a"},
	{"(b) a subscript, a field and a subscript of it", `UPDATE t SET a[1].api_token[2] = 'Mg4a'`, "Mg4a"},
	{"(b) the same in a later entry", `UPDATE t SET b = 1, a[1].api_token[2] = 'Mg4b'`, "Mg4b"},
	{"(b) an E'' subscript with an escaped quote and a bracket", `UPDATE t SET b[E'\']'].api_token = 'Mg4c'`, "Mg4c"},
	{"(b) the same in a later entry, an '=' in it", `UPDATE t SET a = 1, api_token[E'\']x=1'] = 'Mg4d'`, "Mg4d"},
	{"(b) the same in a column list", `UPDATE t SET a = 1, (b[E'\')x'], api_token) = ('y', 'Mg4e')`, "Mg4e"},
	{"(b) a plain subscript read with a backslash that escapes", `UPDATE t SET a = 1, (b['\')x'], api_token) = ('y', 'Mg4f')`, "Mg4f"},
	{"(d) a block comment opener in a DO body before a commented call", `DO $$ BEGIN PERFORM '/*'; PERFORM set_config(/* c */ 'app.api_token', 'Mg5a', false); END $$`, "Mg5a"},
	{"(d) a line comment opener before one", `DO $$ BEGIN PERFORM '--', set_config('app.api_token' /* c */, 'Mg5b', false); END $$`, "Mg5b"},
	{"(d) a name that holds a comment opener", `DO $$ BEGIN PERFORM set_config('app.api_token/*' /* c */, 'Mg5c', false); END $$`, "Mg5c"},
	{"(c) the same with line comment marks", "SELECT set_config('app.--' ||\n'token', 'Mg3b', false)", "Mg3b"},
}
