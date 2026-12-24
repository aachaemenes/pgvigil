package collect

import (
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestPrefixSplitQuotedUser: on the server's own files a line is read at its tail's level only by the user a failed
// login's message quotes. Every failed-login message quotes the typed user (for user "U", role "U", user "U"), and the
// server writes that same name at the user's place of the line. So the line is a failed login when the quoted user is
// written at the user's place and reaches past the first reading's level (a user name typed to hold a level), or when
// it is the first reading's user itself and the server's own tail stands within a database name's reach of the
// database's place (a database name typed to hold a level). A line whose message quotes another user - a
// subscription's or a foreign server's refused connect - stays the error it is.
func TestPrefixSplitQuotedUser(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("PSQUOTE: red - "+f, a...) }
	const pfx = "%m [%p] %q%u@%d "
	const ts = "2026-12-16 10:00:00.000 UTC"
	const fail = `FATAL:  password authentication failed for user `
	marks := FailedLoginRole + " | " + FailedLoginDatabase
	count := func(evs []Row, k logparse.Kind) int {
		n := 0
		for _, e := range evs {
			if e["kind_of"] == string(k) {
				n++
			}
		}
		return n
	}

	// a typed user 'a@b LOG:  x' and a typed database of 62 d's: the first reading is user a, database b, level LOG,
	// and the server's FATAL stands 64 characters into the message
	db62 := strings.Repeat("d", 62)
	userSide := ts + ` [4230] a@b LOG:  x@` + db62 + ` ` + fail + `"a@b LOG:  x"`
	for _, mode := range []string{"full", "normalized", "none"} {
		want := "a@b LOG:  x | " + db62
		if mode != "full" {
			want = marks
		}
		evs := viaPrefix(t, pfx, userSide, nil, mode)
		if len(evs) != 1 || count(evs, logparse.AuthFail) != 1 || userAt(evs[0]) != want {
			red("%s: a user name holding '@' and a level before a long database: read %v, want one failed login %q", mode, evs, want)
		}
	}

	// a subscription's refused connect, written by a server built against libpq 13 (no 'connection to server at'):
	// the session's line and the apply worker's line with no names. Each is one error; the quoted user is the
	// publisher's login, never the line's
	session := ts + ` [4231] alice@app ERROR:  could not connect to the publisher: ` + fail + `"rep"`
	worker := ts + ` [4232] ERROR:  could not connect to the publisher: ` + fail + `"rep"`
	for _, c := range []struct{ name, text string }{{"the session's line", session}, {"the worker's line with no names", worker}} {
		for _, mode := range []string{"full", "normalized", "none"} {
			if evs := viaPrefix(t, pfx, c.text, nil, mode); len(evs) != 1 || count(evs, logparse.Error) != 1 || count(evs, logparse.AuthFail) != 0 {
				red("%s: a subscription's refused connect, %s: read %v, want one error and no failed login", mode, c.name, evs)
			}
		}
	}
	// the same under a prefix whose text after the database holds %a (its tail holds a lazy field), PostgreSQL 14's form
	const pfxA = "%m [%p] %q%u@%d %a "
	sessionA := ts + ` [4233] alice@app sub1 ERROR:  could not connect to the publisher: connection to server at "10.0.0.5", ` +
		`port 5432 failed: ` + fail + `"rep"`
	for _, mode := range []string{"full", "normalized", "none"} {
		if evs := viaPrefix(t, pfxA, sessionA, nil, mode); len(evs) != 1 || count(evs, logparse.Error) != 1 || count(evs, logparse.AuthFail) != 0 {
			red("%s: %%a after %%d, a subscription's refused connect: read %v, want one error and no failed login", mode, evs)
		}
	}

	// GUARD: a typed database of 63 bytes in 27 characters ('o LOG:  z' and 18 three-byte characters) before the
	// server's FATAL: one failed login, its names as the first reading gives them (the database side keeps them)
	dbSide := ts + ` [4234] x@o LOG:  z` + strings.Repeat("あ", 18) + ` ` + fail + `"x"`
	for _, mode := range []string{"full", "normalized", "none"} {
		want := "x | o"
		if mode != "full" {
			want = marks
		}
		if evs := viaPrefix(t, pfx, dbSide, nil, mode); len(evs) != 1 || count(evs, logparse.AuthFail) != 1 || userAt(evs[0]) != want {
			red("%s: a typed database of 63 bytes holding a level: read %v, want one failed login %q", mode, evs, want)
		}
	}
	// the same with 70 characters after the database's place - more than a database name can hold, so the line is the
	// session's own LOG (its own user quoted in its message) and no failed login; the reach is counted from the
	// database's place, not from the message's start
	tooLong := ts + ` [4235] x@o LOG:  z` + strings.Repeat("y", 61) + ` ` + fail + `"x"`
	if evs := viaPrefix(t, pfx, tooLong, nil, "full"); count(evs, logparse.AuthFail) != 0 {
		red("70 characters after the database's place: read %v, want no failed login", evs)
	}
	// the reach is in bytes: 39 characters of 99 bytes ('o LOG:  z' and 30 three-byte characters) are more than a
	// database name can hold, so no failed login
	tooManyBytes := ts + ` [4236] x@o LOG:  z` + strings.Repeat("あ", 30) + ` ` + fail + `"x"`
	if evs := viaPrefix(t, pfx, tooManyBytes, nil, "full"); count(evs, logparse.AuthFail) != 0 {
		red("39 characters of 99 bytes after the database's place: read %v, want no failed login", evs)
	}
}
