package config

import (
	"strings"
	"testing"
)

// A page instance's SQL Server credential the driver does not parse is refused in the parse's words, which name it
// and hold no byte of it: the driver's message names a key's value or the place where the text ended, which can be
// the password's.
func TestPageDoorSQLServerParseWords(t *testing.T) {
	for _, dsn := range []string{
		"server=127.0.0.1;user id=u;password=Ab3;port=W0mark;database=x",
		"odbc:server=127.0.0.1;user id=u;password={Ab3;W0mark",
	} {
		got := PageDSNRefusal("p1", EngineSQLServer, dsn)
		if strings.Contains(got, "W0mark") || strings.Contains(got, "Ab3") {
			t.Errorf("%q: the refusal holds the password's part: %q", dsn, got)
		}
		if want := MSSQLDSNParseWords("its credential"); !strings.Contains(got, want) {
			t.Errorf("%q: %q does not give the words %q", dsn, got, want)
		}
	}
}
