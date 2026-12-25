package web

import (
	"testing"

	"github.com/aachaemenes/pgvigil/internal/mssqlopen"
)

// The custom reports' adder gives each string its one app name, and what it gives opens: it names the session only
// where the string names no app name in a spelling go-mssqldb reads as one - in the key=value form 'app name', 'app'
// and 'application name' in any case, the spaces around a key trimmed (msdsn/conn_str.go L778-779, L810, L824;
// mssqlopen's TestOpenerRefusesAnAppNameTwice reads the spellings from the module), never a value's text; in a URL the
// query key 'app name' alone, any case, decoded (L929: no synonym there); an ODBC string is left as it is.
func TestCustomReportsAppNameReadsTheDriversSpellings(t *testing.T) {
	app := "pgvigil-reports"
	kv := "server=127.0.0.1,1;user id=u;password=Ab3"
	u := "sqlserver://u:Ab3@127.0.0.1:1"
	for _, c := range []struct{ in, want string }{
		{kv + ";app name=pgv", ""},
		{kv + ";app=pgv", ""},
		{kv + ";application name=pgv", ""},
		{kv + ";APP=pgv", ""},
		{kv + "; Application Name =pgv", ""},
		{kv, kv + ";app name=" + app},
		{`server=127.0.0.1,1;user id=u;password="Ab3;app name=x"`, `server=127.0.0.1,1;user id=u;password="Ab3;app name=x";app name=` + app},
		{u + "?App+Name=pgv", ""},
		{u + "?app%20name=pgv", ""},
		{u + "?database=d&app+name=pgv", ""},
		{u + "?app=pgv", u + "?app=pgv&app+name=" + app},
		{u + "?application+name=pgv", u + "?application+name=pgv&app+name=" + app},
		{u, u + "?app+name=" + app},
		{"odbc:server=127.0.0.1,1;user id=u;password=Ab3", ""},
	} {
		want := c.want
		if want == "" {
			want = c.in
		}
		got := mssqlApp(c.in, app)
		if got != want {
			t.Errorf("mssqlApp(%q) = %q, want %q", c.in, got, want)
		}
		if _, err := mssqlopen.Open(got); err != nil {
			t.Errorf("mssqlApp(%q) = %q: refused: %v", c.in, got, err)
		}
	}
}
