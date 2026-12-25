package mssql

import (
	"testing"

	"github.com/aachaemenes/pgvigil/internal/mssqlopen"
)

// appNameCases are strings an adder meets, with what it must give ("" = the string as it is): it names the session
// only where the string names no app name in a spelling go-mssqldb reads as one - in the key=value form 'app name',
// 'app' and 'application name' in any case, the spaces around a key trimmed (msdsn/conn_str.go L778-779, L810, L824;
// TestOpenerRefusesAnAppNameTwice reads the spellings from the module), never a value's text; in a URL the query key
// 'app name' alone, any case, decoded (L929: no synonym there, so a URL's 'app' or 'application name' is no app name);
// an ODBC string is left as it is.
func appNameCases(app string) []struct{ in, want string } {
	kv := "server=127.0.0.1,1;user id=u;password=Ab3"
	u := "sqlserver://u:Ab3@127.0.0.1:1"
	return []struct{ in, want string }{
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
	}
}

// The collector's and the actions' adders give each string its one app name, and what they give opens.
func TestAppNameAddersReadTheDriversSpellings(t *testing.T) {
	for _, a := range []struct {
		name, app string
		add       func(string) string
	}{
		{"withAppName", "pgvigil", withAppName},
		{"withApp", "pgvigil-actions", func(d string) string { return withApp(d, "pgvigil-actions") }},
	} {
		for _, c := range appNameCases(a.app) {
			want := c.want
			if want == "" {
				want = c.in
			}
			got := a.add(c.in)
			if got != want {
				t.Errorf("%s(%q) = %q, want %q", a.name, c.in, got, want)
			}
			if _, err := mssqlopen.Open(got); err != nil {
				t.Errorf("%s(%q) = %q: refused: %v", a.name, c.in, got, err)
			}
		}
	}
}
