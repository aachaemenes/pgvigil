package mssql

import (
	"strings"
	"testing"

	"github.com/microsoft/go-mssqldb/msdsn"
)

// The dial target is sent on the beat and stored (collector_load.target) where every reader of the store sees it, so
// it names a port only where no password's text can have given it. A port key after the password key (the key=value
// form, any spelling of either, and the ODBC form) is left out: a password written with a ';' as it is ends in text
// the driver reads as that key, so it is written as 0 (the shape the target's readers cut a host from). A port in the
// server value, a URL's, a port key before the password, and none at all are named as before. What that gives up, shown by the last row: two servers on one host whose ports stand only
// after their passwords join as one target.
func TestMsTargetPortOnlyBeforeThePassword(t *testing.T) {
	target := func(dsn string) string {
		t.Helper()
		p, err := msdsn.Parse(dsn)
		if err != nil {
			t.Fatalf("%s: %v", dsn, err)
		}
		return msTarget(p, dsn, "ms1")
	}
	for _, c := range []struct{ dsn, want string }{
		{`server=sql1;user id=u;password=Ab3;port=4417`, `mssql:sql1:0`},
		{`server=sql1;user id=u;pwd=Ab3;Port=4417`, `mssql:sql1:0`},
		{`server=sql1\A;user id=u;password=Ab3;port=4417`, `mssql:sql1\a:0`},
		{`odbc:server=sql1;user id=u;password=Ab3;port=4417`, `mssql:sql1:0`},
		{`server=sql1;port=4417;user id=u;password=Ab3`, `mssql:sql1:4417`},
		{`server=sql1,4417;user id=u;password=Ab3`, `mssql:sql1:4417`},
		{`sqlserver://u:Ab3@sql1:4417?database=x`, `mssql:sql1:4417`},
		{`server=sql1;port=4417;user id=u`, `mssql:sql1:4417`},
		{`server=sql1;user id=u;password=Ab3`, `mssql:sql1:1433`},
	} {
		if got := target(c.dsn); got != c.want {
			t.Errorf("%s: msTarget = %q, want %q", c.dsn, got, c.want)
		}
	}
	// a port the password's text can give, in the forms a second reading missed: a URL's query port after its query
	// password (the driver reads the query's keys), a URL whose password holds a '#' written as it is (net/url cuts the
	// fragment first, so the password's head is the port and the login the host), and a server value's ',port' after
	// the password (the driver splits it into the port key at its own place). No 4417 in any target; the host's form
	// for a string whose host can be the password's text is the host rule's.
	for _, dsn := range []string{
		`sqlserver://u@sql1?password=Ab3&port=4417`,
		`sqlserver://sa:4417#Winter@sql1`,
		`user id=u;password=Ab3;server=sql1,4417`,
	} {
		if got := target(dsn); strings.Contains(got, "4417") {
			t.Errorf("%s: msTarget = %q names the password's text as the port", dsn, got)
		}
	}
	if a, b := target(`server=sql1;user id=u;password=Ab3;port=4417`), target(`server=sql1;user id=u;password=Cd4;port=4418`); a != b {
		t.Errorf("two servers on sql1 whose ports stand after their passwords: %q and %q, want one target (what this gives up: the two are counted as one server)", a, b)
	}
}
