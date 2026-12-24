package collect

import (
	"fmt"
	"strings"
	"testing"
)

// TestPrefixSplitContinuationJoin: on the server's own files a doubt line at a continuation level (a DETAIL, HINT,
// CONTEXT ...) whose message holds the prefix's tail and a failed login stays its entry's continuation only where a
// server continuation always stands and a crafted name cannot: the line right before it (tab-led lines aside) is an
// ERROR or a WARNING entry of the same process, with the same user, database and time text. So a foreign server's
// failed connect in an error's DETAIL stays that error's detail, while a failed login whose typed name reads first as
// a continuation is still one failed login after a backend's WARNING written before its startup packet (no names), after
// an entry of an earlier process that had the same pid, and after a log_connections line.
func TestPrefixSplitContinuationJoin(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("PSJOIN: red - "+f, a...) }
	const pfx = "%m [%p] %q%u@%d "
	const ts = "2026-12-16 10:00:00.000 UTC"
	// a typed user name that reads first as 'a' at database 'b' at the level DETAIL
	const crafted = ` a@b DETAIL:  x@orders FATAL:  password authentication failed for user "a@b DETAIL:  x"`
	authFails := func(evs []Row) int {
		n := 0
		for _, e := range evs {
			if e["kind_of"] == "auth_fail" {
				n++
			}
		}
		return n
	}

	// the foreign server's failed connect in its error's DETAIL: one error, its detail holding the remote FATAL
	fdw := ts + ` [4215] app@orders ERROR:  could not connect to server "remote"` + "\n" +
		ts + ` [4215] app@orders DETAIL:  connection to server at "h" (10.0.0.1), port 5432 failed: FATAL:  ` +
		`password authentication failed for user "u"`
	if evs := viaPrefix(t, pfx, fdw, nil, "full"); len(evs) != 1 || authFails(evs) != 0 ||
		!strings.Contains(fmt.Sprint(evs[0]["detail"]), "connection to server at") {
		red("the foreign server's DETAIL read %v, want one error whose detail holds it", evs)
	}
	// its HINT after the DETAIL stays in the same error too
	if evs := viaPrefix(t, pfx, fdw+"\n"+ts+` [4215] app@orders HINT:  see "x" FATAL:  password authentication failed for user "u"`, nil, "full"); len(evs) != 1 || authFails(evs) != 0 {
		red("the foreign server's DETAIL and a HINT read %v, want one error", evs)
	}

	// under %t each line carries its own second (elog.c's 't' calls time() per line): a genuine pair whose DETAIL is
	// written a second after its ERROR stays one error; two seconds after, it is no continuation, and still no failed
	// login: the user its FATAL quotes ('u', the foreign server's login) is not written at the line's user's place
	const pfxT = "%t [%p] %q%u@%d "
	fdwT := func(detailAt string) string {
		return `2026-12-16 10:00:00 UTC [4221] app@orders ERROR:  could not connect to server "remote"` + "\n" +
			detailAt + ` UTC [4221] app@orders DETAIL:  connection to server at "h" (10.0.0.1), port 5432 failed: FATAL:  ` +
			`password authentication failed for user "u"`
	}
	if evs := viaPrefix(t, pfxT, fdwT("2026-12-16 10:00:01"), nil, "full"); len(evs) != 1 || authFails(evs) != 0 {
		red("%%t: the foreign server's DETAIL one second after its ERROR read %v, want one error", evs)
	}
	for _, mode := range []string{"full", "normalized", "none"} {
		if evs := viaPrefix(t, pfxT, fdwT("2026-12-16 10:00:02"), nil, mode); authFails(evs) != 0 {
			red("%%t %s: a DETAIL two seconds after the ERROR, its FATAL quoting another user, read %v, want no failed login", mode, evs)
		}
	}

	// under %n the time is the message's saved one, formatted on each line (elog.c's 'n' case at 13 and 18, as 'm'):
	// a genuine pair holds the same text; a crafted failed login one second after an ERROR of its pid and names is
	// still one failed login
	const pfxN = "%n [%p] %q%u@%d "
	fdwN := `1797415200.000 [4222] app@orders ERROR:  could not connect to server "remote"` + "\n" +
		`1797415200.000 [4222] app@orders DETAIL:  connection to server at "h" (10.0.0.1), port 5432 failed: FATAL:  ` +
		`password authentication failed for user "u"`
	if evs := viaPrefix(t, pfxN, fdwN, nil, "full"); len(evs) != 1 || authFails(evs) != 0 {
		red("%%n: the foreign server's DETAIL read %v, want one error", evs)
	}
	for _, mode := range []string{"full", "normalized", "none"} {
		txt := "1797415200.000 [4223] a@b ERROR:  boom\n1797415201.000 [4223]" + crafted
		if evs := viaPrefix(t, pfxN, txt, nil, mode); authFails(evs) != 1 {
			red("%%n %s: a crafted failed login one second after an ERROR of its pid and names read %v, want one failed login", mode, evs)
		}
	}

	// under %t and %n together the %n text is the message's one saved time and the %t text is each line's own: a
	// genuine pair whose %t crosses a second's edge holds the same %n and stays one error
	const pfxTN = "%t %n [%p] %q%u@%d "
	fdwTN := `2026-12-16 10:00:00 UTC 1797415200.000 [4224] app@orders ERROR:  could not connect to server "remote"` + "\n" +
		`2026-12-16 10:00:01 UTC 1797415200.000 [4224] app@orders DETAIL:  connection to server at "h" (10.0.0.1), port 5432 failed: FATAL:  ` +
		`password authentication failed for user "u"`
	if evs := viaPrefix(t, pfxTN, fdwTN, nil, "full"); len(evs) != 1 || authFails(evs) != 0 {
		red("%%t %%n: the foreign server's DETAIL a %%t second after its ERROR, the same %%n, read %v, want one error", evs)
	}

	// a typed user name that reads first as the server's own '[unknown]@[unknown]' at the level DETAIL: the names a
	// backend writes before its startup packet names anyone (elog.c's %u and %d of an empty name)
	const craftedUnknown = ` [unknown]@[unknown] DETAIL:  x@orders FATAL:  password authentication failed for user ` +
		`"[unknown]@[unknown] DETAIL:  x"`
	cases := []struct{ name, text string }{
		// a backend's WARNING before its startup packet: the server writes its names as '[unknown]'
		{"after a WARNING of its pid written before the startup packet", ts + ` [4216] [unknown]@[unknown] WARNING:  pg_getnameinfo_all() failed: x` + "\n" + ts + ` [4216]` + crafted},
		// an earlier process of the same pid erred, another process wrote between, then the pid came again
		{"after an earlier process's ERROR of the same pid and names, a line between", ts + ` [4217] a@b ERROR:  boom` + "\n" +
			ts + ` [9999] app@orders LOG:  checkpoint starting: time` + "\n" + ts + ` [4217]` + crafted},
		// the same, with no line between and other names
		{"right after an earlier process's ERROR of the same pid with other names", ts + ` [4218] app@orders ERROR:  boom` + "\n" +
			ts + ` [4218]` + crafted},
		// the same pid and names a second apart (another message's time)
		{"right after an ERROR of the same names at another time", "2026-12-16 09:59:59.000 UTC [4219] a@b ERROR:  boom\n" +
			ts + ` [4219]` + crafted},
		// log_connections: the session's first line, its names the server's '[unknown]', and a typed user that reads
		// first as the same names, pid and time - a LOG starts no entry, so the level alone keeps it a failed login
		{"after a log_connections line of the same names", ts + ` [4220] [unknown]@[unknown] LOG:  connection received: host=10.0.0.9 port=5000` + "\n" + ts + ` [4220]` + craftedUnknown},
	}
	for _, c := range cases {
		for _, mode := range []string{"full", "normalized", "none"} {
			if evs := viaPrefix(t, pfx, c.text, nil, mode); authFails(evs) != 1 {
				red("%s: %s read %v, want one failed login", mode, c.name, evs)
			}
		}
	}
}
