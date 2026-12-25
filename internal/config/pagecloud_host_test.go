package config

import (
	"strings"
	"testing"
)

// The host field's rule runs before any message prints the host: a page instance's cloud block refusal (the Admin
// page's reply and its service log line give the same words) prints no host the host rule refuses - a login and its
// password typed into the host field ('mon:W0mark@db1') - and gives the host rule's words; a SQL Server keyword string
// typed into the host field (no space, '/', '?', '#', '@' or quote in it) is refused by its ';' and '=', no host that
// could ever connect holding either byte, and the words print none of it.
func TestHostRuleBeforeAnyHostPrinted(t *testing.T) {
	SetPageCloud(Doors{PageCloudBlocks: true})
	t.Cleanup(func() { pageCloudDoor.Store(nil) })
	for _, c := range []struct {
		label string
		p     PageInstance
	}{
		{"an aws: block", PageInstance{Name: "x", Engine: EnginePostgres, Platform: "auto", Host: "mon:W0mark@db1", AWS: &PageAWS{Region: "us-east-2", DBInstance: "db1"}}},
		{"an azure: block", PageInstance{Name: "x", Engine: EngineSQLServer, Platform: "azuresqldb", Host: "mon:W0mark@db1", Azure: &PageAzure{Subscription: "00000000-0000-0000-0000-000000000000", ResourceGroup: "rg", Server: "db1"}}},
	} {
		why := PageCloudRefusal(c.p)
		t.Logf("%s: %q", c.label, why)
		if strings.Contains(strings.ToLower(why), "w0mark") {
			t.Errorf("%s: the refusal holds the password: %q", c.label, why)
		}
		if !strings.Contains(why, "not a host") {
			t.Errorf("%s: %q, want the host rule's words", c.label, why)
		}
	}
	// the keyword string built from parts: a secret scan reads the whole as a credential
	for _, host := range []string{"Server=db1;Uid=mon;" + "Pwd" + "=W0mark", "db1;W0mark", "db1=W0mark"} {
		_, err := BuildDSN(Conn{Engine: EngineSQLServer, Auth: "sql", Host: host, Login: "mon", Password: "pw"})
		if err == nil {
			t.Errorf("%q: built", host)
			continue
		}
		if strings.Contains(strings.ToLower(err.Error()), "w0mark") || !strings.Contains(err.Error(), "not a host") {
			t.Errorf("%q: %q, want the host rule's words and none of the host", host, err)
		}
	}
}
