package collect

import (
	"strings"
	"testing"
)

// plainLiteralsWithABackslash returns each plain '...' literal of sql that holds a backslash: a literal the server
// reads otherwise when standard_conforming_strings is off (the backslash an escape there). An E'...' literal (its
// backslashes escapes with the setting on or off), a dollar-quoted body, a quoted name and a comment are skipped.
func plainLiteralsWithABackslash(sql string) []string {
	ident := func(b byte) bool {
		return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
	}
	var out []string
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case strings.HasPrefix(sql[i:], "--"):
			j := strings.IndexByte(sql[i:], '\n')
			if j < 0 {
				return out
			}
			i += j + 1
		case strings.HasPrefix(sql[i:], "/*"):
			j := strings.Index(sql[i+2:], "*/")
			if j < 0 {
				return out
			}
			i += j + 4
		case c == '"':
			j := strings.IndexByte(sql[i+1:], '"')
			if j < 0 {
				return out
			}
			i += j + 2
		case c == '$' && (i == 0 || !ident(sql[i-1])):
			j := i + 1
			for j < len(sql) && ident(sql[j]) {
				j++
			}
			if j < len(sql) && sql[j] == '$' && (j == i+1 || sql[i+1] < '0' || sql[i+1] > '9') {
				tag := sql[i : j+1]
				k := strings.Index(sql[j+1:], tag)
				if k < 0 {
					return out
				}
				i = j + 1 + k + len(tag)
			} else {
				i++
			}
		case c == '\'':
			e := i > 0 && (sql[i-1] == 'E' || sql[i-1] == 'e') && (i < 2 || !ident(sql[i-2]))
			j := i + 1
			for j < len(sql) {
				if e && sql[j] == '\\' {
					j += 2
					continue
				}
				if sql[j] == '\'' {
					if j+1 < len(sql) && sql[j+1] == '\'' {
						j += 2
						continue
					}
					break
				}
				j++
			}
			end := j + 1
			if end > len(sql) {
				end = len(sql)
			}
			if lit := sql[i:end]; !e && strings.Contains(lit, `\`) {
				out = append(out, lit)
			}
			i = end
		default:
			i++
		}
	}
	return out
}

// TestPlainLiteralsWithABackslashReader: the reader's own rows.
func TestPlainLiteralsWithABackslashReader(t *testing.T) {
	for _, c := range []struct {
		sql  string
		want int
	}{
		{`SELECT 'a\b'`, 1},
		{`SELECT E'a\\b', e'c\'d'`, 0},
		{`SELECT 'it''s', $1, $f$ 'x\y' $f$, $$ 'p\q' $$`, 0},
		{`SELECT "a\b" -- 'c\d'`, 0},
		{`SELECT /* 'c\d' */ e'x\\', 'y\z', 'w'`, 1},
		{`SELECT CASE WHEN true THEN E'\\1' ELSE '\1' END`, 1},
	} {
		if got := plainLiteralsWithABackslash(c.sql); len(got) != c.want {
			t.Errorf("PLAINBS reader %q: %d literal(s) %q, want %d", c.sql, len(got), got, c.want)
		}
	}
}

// TestSQLSentHoldsNoBackslashInAPlainLiteral: no SQL text the collector sends to a monitored server holds a backslash
// inside a plain '...' literal - each such pattern is written E'...' with its backslashes doubled, which the server
// reads the same with standard_conforming_strings on or off (a site may set it off; the mask's patterns then read
// otherwise). It reads the texts listed below and nothing else, and a dollar-quoted body's literals are skipped (they
// are parsed under the session's setting when the body runs; no body the collector sends holds one today): a pattern
// added later in a text not on this list is not read here.
func TestSQLSentHoldsNoBackslashInAPlainLiteral(t *testing.T) {
	for _, s := range []struct{ name, sql string }{
		{"maskSQL", maskSQL("t.x")},
		{"cronMessageSQL", cronMessageSQL("t.c", "t.m")},
		{"cronMessageWithheld", cronMessageWithheld},
		{"pwPickSQL", pwPickSQL("t.x")},
		{"extensionsLibrariesSQL", extensionsLibrariesSQL},
		{"extensionsDBRoleSQL", extensionsDBRoleSQL},
		{"indexesUnusedSQL", indexesUnusedSQL},
		{"indexesRedundantSQL", indexesRedundantSQL},
		{"indexesInvalidSQL", indexesInvalidSQL},
		{"settingValueOff", settingValueOff},
		{"settingValueOn", settingValueOn},
		{"receiverSQL", receiverSQL},
		{"rolesHBASQL", rolesHBASQL},
		{"sessionSetsSQL", sessionSetsSQL},
		{"vacuumRunningSQL", vacuumRunningSQL},
		{"roleConfigCovered", roleConfigCovered("c")},
		{"roleConfigCoveredOff", roleConfigCoveredOff("c")},
		{"roleHistoryHit", roleHistoryHit("c", "r", "a", "i")},
		{"schemaDDLReadSQLFor(maskSQL)", schemaDDLReadSQLFor(maskSQL)},
	} {
		if lits := plainLiteralsWithABackslash(s.sql); len(lits) > 0 {
			t.Errorf("PLAINBS %s: red - %d plain literal(s) hold a backslash: %q", s.name, len(lits), lits)
		}
	}
}
