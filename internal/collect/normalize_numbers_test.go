package collect

import "testing"

// TestNormalizeNumericForms: PostgreSQL 16's numeric literals - hexadecimal, octal and binary integers and underscores
// between digits - are one literal each, cut whole to ? under normalized: no digit or prefix of their value is kept,
// and a second pass changes nothing.
func TestNormalizeNumericForms(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"SELECT 0x1F", "SELECT ?"},
		{"SELECT 0X1f_FF", "SELECT ?"},
		{"SELECT 1_000_000", "SELECT ?"},
		{"SELECT 0o17", "SELECT ?"},
		{"SELECT 0b101", "SELECT ?"},
		{"SELECT 1_000.5e3 FROM t", "SELECT ? FROM t"},
		{"SELECT a FROM t WHERE id = 0x2A AND n > 1_5", "SELECT a FROM t WHERE id = ? AND n > ?"},
		{"SELECT t1.c2 FROM t1", "SELECT t1.c2 FROM t1"}, // a name holding digits is no number
	} {
		got := normalizeSQL(c.in)
		if got != c.want {
			t.Errorf("NORMNUMERIC: red - %q normalized to %q, want %q", c.in, got, c.want)
		}
		if again := normalizeSQL(got); again != got {
			t.Errorf("NORMNUMERIC: red - %q normalized again to %q", got, again)
		}
	}
}
