package config

import (
	"strings"
	"testing"
)

// The page door's own-socket refusal names a PostgreSQL credential's host only where it cannot be a password's text:
// in the keyword form a password written with a space as it is ends at that space, and its text after it can be
// host= and a value - so a host the string gives after its password is not shown. A host given before the password
// (pgvigil's own BuildDSN writes it first) is named as before.
func TestPageDoorSocketHostOnlyBeforeThePassword(t *testing.T) {
	for _, dsn := range []string{
		"user=u password=Ab3 host=/tmp/W0mark",
		"user=u password=Ab3 host=@W0mark",
		"user=u password=Ab3 host=h,/tmp/W0mark",
		"password=Ab3 user=u host=/tmp/W0mark",
	} {
		why := PageDSNRefusal("i1", EnginePostgres, dsn)
		if !strings.Contains(why, "this server's own socket") {
			t.Errorf("%q: %q is not the own-socket refusal", dsn, why)
		}
		if strings.Contains(why, "W0mark") || strings.Contains(why, "/tmp") {
			t.Errorf("%q: the refusal shows a host the password's text can give: %q", dsn, why)
		}
	}
	for _, c := range []struct{ dsn, host string }{
		{"host=/var/run/postgresql user=u password=p", "/var/run/postgresql"},
		{"user=u host=@pg password=p", "@pg"},
		{"host=h, user=u password=p", "h,"},
		{"user=u password=p dbname=erp", ""}, // no host given: none of the string's text to show
	} {
		why := PageDSNRefusal("i1", EnginePostgres, c.dsn)
		if !strings.Contains(why, "this server's own socket (host '"+c.host+"')") {
			t.Errorf("%q: %q does not name the host %q given before the password", c.dsn, why, c.host)
		}
	}
}
