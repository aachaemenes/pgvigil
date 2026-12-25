package config

import (
	"strings"
	"testing"
)

// BuildDSN's refusal of a SQL Server row's driver options names a key only as the driver's lists spell it, never as
// the row writes it, and never passes on url.ParseQuery's own message, which quotes the text it could not read.
func TestBuildDSNNamesAnOptionOnlyFromTheList(t *testing.T) {
	base := Conn{Engine: EngineSQLServer, Host: "sql1", Auth: "sql", Login: "mon", Password: "Pw1x"}
	for _, c := range []struct{ label, extra, want, not string }{
		{"UID in upper case", "UID=W0mark", "(uid)", "UID"},
		{"FedAuth in mixed case", "FedAuth=ActiveDirectoryDefault", "(fedauth)", "FedAuth"},
		{"User Id with its spaces", " User Id =W0mark", "(user id)", "User Id"},
		{"a bad escape", "W0mark%zz=1", "do not read as name=value pairs", "%zz"},
	} {
		in := base
		in.Extra = c.extra
		_, err := BuildDSN(in)
		if err == nil {
			t.Errorf("%s: BuildDSN took %q", c.label, c.extra)
			continue
		}
		got := err.Error()
		t.Logf("%s: %q", c.label, got)
		if strings.Contains(strings.ToLower(got), "w0mark") {
			t.Errorf("%s: %q holds the row's own text", c.label, got)
		}
		if !strings.Contains(got, c.want) || strings.Contains(got, c.not) {
			t.Errorf("%s: %q, want %q and not %q", c.label, got, c.want, c.not)
		}
	}
}
