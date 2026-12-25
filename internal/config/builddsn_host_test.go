package config

import (
	"strings"
	"testing"
)

// BuildDSN's refusal of a host says in fixed words what the host holds and never prints the host: a login and its
// password pasted into the host field, or a whole URL or connection string, would print with it. Its callers pass
// the refusal to the Admin page's reply as it stands (the instance add, the connection Test, a source's CMS login, a
// source's proposal, a server moved from DBA Dash).
func TestBuildDSNHostRefusalHoldsNoValue(t *testing.T) {
	for _, e := range []Conn{
		{Engine: EngineSQLServer, Auth: "sql", Login: "mon", Password: "Pw1x"},
		{Engine: EnginePostgres, Auth: "password", Login: "mon", Password: "Pw1x"},
	} {
		for _, c := range []struct {
			label, host string
			want        []string
		}{
			{"a login and its password", "mon:W0mark@db1", []string{"an '@'"}},
			{"a URL", "sqlserver://mon:W0mark@db1", []string{"an '@'", "a '/'"}},
			{"a keyword string", "db1 password=W0mark", []string{"a space"}},
			{"a query", "db1?password=W0mark", []string{"a '?'"}},
			{"a fragment", "db1#W0mark", []string{"a '#'"}},
			{"a single quote", "db1'W0mark", []string{"a quote"}},
			{"a double quote", `db1"W0mark`, []string{"a quote"}},
			{"empty", "", []string{"the host is empty"}},
			{"spaces alone", "   ", []string{"the host is empty"}},
		} {
			in := e
			in.Host = c.host
			_, err := BuildDSN(in)
			if err == nil {
				t.Errorf("%s %s: BuildDSN took the host", e.Engine, c.label)
				continue
			}
			got := err.Error()
			t.Logf("%s %s: %q", e.Engine, c.label, got)
			if strings.Contains(strings.ToLower(got), "w0mark") {
				t.Errorf("%s %s: %q holds the host's own text", e.Engine, c.label, got)
			}
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("%s %s: %q does not give the words %q", e.Engine, c.label, got, w)
				}
			}
		}
		for _, host := range []string{"db1", "db1.example.com", "10.0.0.5", "[fe80::1]"} {
			in := e
			in.Host = host
			if _, err := BuildDSN(in); err != nil {
				t.Errorf("%s %s: a host refused: %v", e.Engine, host, err)
			}
		}
	}
}
