package logparse

import (
	"strings"
	"testing"
)

// TestAuthFailForms: the FATAL lines a server writes when it refuses a sign-in for who is signing in, besides a
// failed password, are failed sign-ins too - a pg_hba.conf reject of an ordinary and of a replication connection
// (libpq/auth.c) and a role that is not permitted to log in (utils/init/miscinit.c), written the same way at
// REL_13_STABLE to REL_18_STABLE. Each is an auth_fail event with the session's user, its message as its detail. A role
// over its own connection limit is refused for the server's capacity, not for who it is: it stays a connection limit
// event.
func TestAuthFailForms(t *testing.T) {
	const prefix = "2026-11-09 12:00:05 UTC:203.0.113.9(5555):"
	for _, c := range []struct {
		line, user string
		kind       Kind
	}{
		{prefix + `admin@postgres:[3001]:FATAL:  pg_hba.conf rejects connection for host "203.0.113.9", user "admin", database "postgres", no encryption`,
			"admin", AuthFail},
		{prefix + `repl@postgres:[3002]:FATAL:  pg_hba.conf rejects replication connection for host "203.0.113.9", user "repl", SSL encryption`,
			"repl", AuthFail},
		{prefix + `nologin_role@shop:[3003]:FATAL:  role "nologin_role" is not permitted to log in`, "nologin_role", AuthFail},
		{prefix + `lim@shop:[3004]:FATAL:  too many connections for role "lim"`, "lim", ConnectionLimit},
	} {
		evs, err := Parse(strings.NewReader(c.line + "\n"))
		if err != nil {
			t.Fatal(err)
		}
		msg := c.line[strings.Index(c.line, "FATAL:  ")+len("FATAL:  "):]
		if len(evs) != 1 {
			t.Errorf("AUTHFORMS: red - %q: %d events, want 1", msg, len(evs))
			continue
		}
		e := evs[0]
		if e.Kind != c.kind || e.User != c.user {
			t.Errorf("AUTHFORMS: red - %q: kind %s user %q, want %s %q", msg, e.Kind, e.User, c.kind, c.user)
		}
		if c.kind == AuthFail && e.Detail != msg {
			t.Errorf("AUTHFORMS: red - %q: detail %q, want the message", msg, e.Detail)
		}
	}
}
