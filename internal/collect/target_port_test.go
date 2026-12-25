package collect

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

// The dial target is sent on the beat and stored (collector_load.target) where every reader of the store sees it, so
// it names a port only where no password's text can have given it. A port given as a pair after the password (the
// keyword form, a URL's query) is left out, every host's: a password written with an unquoted space or an '&' as it is
// ends in text read as that key, so it is written as 0 (the shape the target's readers cut a host from). A port in a
// URL's host part, a pair before the password, and none at all are named
// as before. A URL's query keys are read in the string's order on every read (they come from a map). The last row
// shows what that gives up: two servers on one host whose ports stand only after their passwords join as one target.
func TestPgTargetPortOnlyBeforeThePassword(t *testing.T) {
	target := func(dsn string) string {
		t.Helper()
		cfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Fatalf("%s: %v", dsn, err)
		}
		return PgTarget(cfg, dsn, "pg1")
	}
	for _, c := range []struct{ dsn, want string }{
		{"host=db1 user=u password=Ab3 port=4417", "postgres:db1:0"},
		{"host=db1,db2 user=u password=Ab3 port=4417,4418", "postgres:db1:0,db2:0"},
		{"postgres://u@db1/app?password=Ab3&port=4417", "postgres:db1:0"},
		{"host=db1 port=4417 user=u password=Ab3", "postgres:db1:4417"},
		{"postgres://u:Ab3@db1:4417/app", "postgres:db1:4417"},
		{"postgres://u@db1/app?port=4417&password=Ab3", "postgres:db1:4417"},
		{"host=db1 port=4417 user=u", "postgres:db1:4417"},
		// pgx reads a URL with its own parser, where '#' and ';' are plain bytes: the query port after a password
		// holding one stands after the password as pgx reads it (net/url cut a fragment at '#' and dropped a ';' pair)
		{"postgres://u@db1/app?password=Ab#3&port=4417", "postgres:db1:0"},
		{"postgres://u@db1/app?password=Ab;3&port=4417", "postgres:db1:0"},
		// a port in the host part, as pgx reads it, is named: a '#' in the user part's password and an IPv6 host list
		// that net/url could not read
		{"postgres://u:Ab#3@db1:5433/app", "postgres:db1:5433"},
		{"postgres://u@[::1]:5432,[::2]:5433/app", "postgres:::1:5432,::2:5433"},
	} {
		for i := 0; i < 32; i++ {
			if got := target(c.dsn); got != c.want {
				t.Errorf("%s: PgTarget = %q, want %q (read %d)", c.dsn, got, c.want, i+1)
				break
			}
		}
	}
	if a, b := target("host=db1 user=u password=Ab3 port=4417"), target("host=db1 user=u password=Cd4 port=4418"); a != b {
		t.Errorf("two servers on db1 whose ports stand after their passwords: %q and %q, want one target (what this gives up: the two are counted as one server)", a, b)
	}
}
