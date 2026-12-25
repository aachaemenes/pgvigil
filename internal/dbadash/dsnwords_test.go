package dbadash

import (
	"context"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// A DBA Dash repository dsn that does not parse: the driver names a character of an ODBC string and its index,
// which can be the password's, into dbadash_repositories.reason and the door's log line. The words take its place.
// The URL case guards the words alone: the driver's own message for a bad escape is fixed and holds no byte of
// the string, so only the words' check can fail there.
func TestReadDSNWords(t *testing.T) {
	for _, c := range []struct{ form, dsn string }{
		{"ODBC, a character after the closing brace", "odbc:server=127.0.0.1,1;user id=u;password={Ab3}D0mark;database=x"},
		{"ODBC, an unclosed brace", "odbc:server=127.0.0.1,1;user id=u;password={Ab3D0mark;database=x"},
		{"URL, a bad escape (the words alone)", "sqlserver://u:Ab3%zzD0mark@127.0.0.1:1?database=x"},
	} {
		_, err := Read(context.Background(), c.dsn)
		if err == nil {
			t.Fatalf("%s: no error: the row read nothing", c.form)
		}
		got := err.Error()
		for _, part := range []string{"D0mark", "Ab3", "index", "zz", "character D"} {
			if strings.Contains(got, part) {
				t.Errorf("%s: the reason holds %q: %q", c.form, part, got)
			}
		}
		if !strings.Contains(got, config.MSSQLDSNParseWords("the DBA Dash repository's dsn")) {
			t.Errorf("%s: %q does not give the words %q", c.form, got, config.MSSQLDSNParseWords("the DBA Dash repository's dsn"))
		}
	}
}
