package collect

import (
	"strings"
	"testing"
)

// A collected log line keeps none of libpq's secret keywords' values: password and sslpassword, and from PostgreSQL 18
// oauth_client_secret ("the client password ... when contacting the OAuth authorization server"), scram_client_key and
// scram_server_key ("the base64-encoded SCRAM client key", "server key") - libpq's connection page lists each. A log
// line carries a connection string in a statement the server logged whole (dblink_connect, CREATE SUBSCRIPTION ...
// CONNECTION, ALTER SYSTEM SET primary_conninfo) or in a failing statement's STATEMENT line. The path is the log
// reader's: maskText, then the credential mask every collected row passes (applyTextPolicy -> maskRowCredentials).
// The values are plainly fake and each is named in words; a failure names the shape, never the value.
func TestLogLineKeepsNoSecretKeyword(t *testing.T) {
	for _, c := range []struct{ name, line, secret string }{
		{"scram_client_key, bare", "SELECT dblink_connect('host=h scram_client_key=FAKEclientkeyAA dbname=d')", "FAKEclientkeyAA"},
		{"scram_server_key, bare", "SELECT dblink_connect('host=h scram_server_key=FAKEserverkeyBB dbname=d')", "FAKEserverkeyBB"},
		{"oauth_client_secret, bare", "CREATE SUBSCRIPTION s CONNECTION 'host=h oauth_client_secret=FAKEoauthCC dbname=d' PUBLICATION p", "FAKEoauthCC"},
		{"scram_client_key, quoted with a blank", "SELECT dblink_connect('host=h scram_client_key=''FAKEkeyDD FAKEkeyEE'' dbname=d')", "FAKEkeyEE"},
		{"scram_server_key in primary_conninfo", "ALTER SYSTEM SET primary_conninfo = 'host=h scram_server_key=FAKEserverkeyFF'", "FAKEserverkeyFF"},
	} {
		r := Row{"kind": "event", "kind_of": "statement", "statement": maskText(c.line), "detail": maskText("STATEMENT: " + c.line)}
		applyTextPolicy([]Row{r}, "full")
		for _, k := range []string{"statement", "detail"} {
			if s, _ := r[k].(string); strings.Contains(s, c.secret) {
				t.Errorf("%s: the stored %s keeps its value", c.name, k)
			}
		}
	}
	// a key that holds no secret is kept as written
	r := Row{"kind": "event", "kind_of": "statement", "statement": maskText("SELECT dblink_connect('host=h oauth_client_id=pgvigil-app dbname=d')")}
	applyTextPolicy([]Row{r}, "full")
	if s, _ := r["statement"].(string); !strings.Contains(s, "oauth_client_id=pgvigil-app") {
		t.Errorf("oauth_client_id, no secret: stored %q - want it kept", s)
	}
}
