package collect

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

func eventRows(rows []Row) []Row {
	var out []Row
	for _, r := range rows {
		if r["kind"] == "event" {
			out = append(out, r)
		}
	}
	return out
}

// viaPrefix rewrites one line of a server's own file under prefix and hands it through splitRows.
func viaPrefix(t *testing.T, prefix, line string, held map[string]bool, mode string) []Row {
	t.Helper()
	lp, err := compilePrefix(prefix)
	if err != nil {
		t.Fatalf("%q: %v", prefix, err)
	}
	text, _ := lp.rewrite(line, fixedZone(time.UTC))
	rows, _ := splitRows(t, text, held, mode)
	return eventRows(rows)
}

// TestPrefixSplitEdges: a name holding a whole prefix anchor on the server's own files is read whole and no NUL
// reaches a stored column; padding around '%u@%d' keeps the split; a repeated %u keeps the '%u@%d' reading; a doubt
// line's empty halves stay empty; a message holding the prefix's own tail and a level is in doubt on the server's own
// files; and a store that does not answer for a span gives the marks under normalized and none.
func TestPrefixSplitEdges(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("PSEDGE: red - "+f, a...) }
	const pre = "2026-12-16 10:00:00 UTC:10.0.0.5(51000):"
	const fail = `FATAL:  password authentication failed for user `
	emailHeld := map[string]bool{"role/ann.lee@example.com": true, "database/orders": true}

	// a database name holding a whole anchor and an '@', on a prefix that delimits the two itself
	const anchorDB = `2026-12-16 10:00:00 UTC [4201]: user=app,db=d:[1]:FATAL:  e@f ` + fail + `"app"`
	evs := viaPrefix(t, "%t [%p]: user=%u,db=%d ", anchorDB, nil, "full")
	if len(evs) != 1 {
		red("a database holding an anchor: %d events, want 1", len(evs))
	} else {
		if got := userAt(evs[0]); got != "app | d:[1]:FATAL:  e@f" {
			red("a database holding an anchor read %q, want %q", got, "app | d:[1]:FATAL:  e@f")
		}
		if evs[0]["kind_of"] != string(logparse.AuthFail) || fmt.Sprint(evs[0]["pid"]) != "4201" {
			red("a database holding an anchor: kind %v pid %v, want auth_fail 4201", evs[0]["kind_of"], evs[0]["pid"])
		}
	}
	if b, err := json.Marshal(evs); err != nil || strings.Contains(string(b), `\u0000`) {
		red("the rows carry a NUL into the JSON the import casts to jsonb (err %v): %s", err, b)
	}

	// padding: after '@%' (the '%u@%d' span still handed on), on %u (the padding delimits the user), and a second %u
	for _, c := range []struct {
		prefix, line string
		held         map[string]bool
	}{
		{"%t:%r:%u@%-10d:[%p]:", pre + `ann.lee@example.com@orders    :[4205]:` + fail + `"ann.lee@example.com"`, emailHeld},
		{"%t:%r:%-25u@%d:[%p]:", pre + `ann.lee@example.com      @orders:[4204]:` + fail + `"ann.lee@example.com"`, nil},
		{"%t:%r:%25u@%d:[%p]:", pre + `      ann.lee@example.com@orders:[4211]:` + fail + `"ann.lee@example.com"`, nil},
		{"%t:%r:%u@%d:[%p]:%u:", pre + `ann.lee@example.com@orders:[4206]:ann.lee@example.com:` + fail + `"ann.lee@example.com"`, emailHeld},
	} {
		evs := viaPrefix(t, c.prefix, c.line, c.held, "full")
		if len(evs) != 1 {
			red("%q: %d events, want 1", c.prefix, len(evs))
			continue
		}
		if got := userAt(evs[0]); got != "ann.lee@example.com | orders" {
			red("%q: read %q, want %q", c.prefix, got, "ann.lee@example.com | orders")
		}
	}

	// the server pads %u in bytes (elog.c's "%*s", the name's strlen): a name with a two-byte letter fills the width
	// with one character fewer
	{
		const name = "józef@example.com" // 18 bytes, 17 characters
		evs := viaPrefix(t, "%t:%r:%-25u@%d:[%p]:", pre+name+"       @orders:[4212]:"+fail+`"`+name+`"`, nil, "full")
		if len(evs) != 1 {
			red("a two-byte letter under %%-25u: %d events, want 1 (the failed login)", len(evs))
		} else if got := userAt(evs[0]); evs[0]["kind_of"] != string(logparse.AuthFail) || got != name+" | orders" {
			red("a two-byte letter under %%-25u: %v %q, want auth_fail %q", evs[0]["kind_of"], got, name+" | orders")
		}
		held := map[string]bool{"role/jörg": true, "database/sales@eu": true}
		slow := pre + "                    jörg@sales@eu:[4213]:LOG:  duration: 600.000 ms  statement: SELECT 1"
		evs = viaPrefix(t, "%t:%r:%25u@%d:[%p]:", slow, held, "normalized")
		if len(evs) != 1 || userAt(evs[0]) != "jörg | sales@eu" {
			red("a two-byte letter under %%25u on a database holding '@': read %v, want jörg | sales@eu", evs)
		}
	}

	// a doubt line with no user and no database keeps both empty
	const bg = `2026-12-16 10:00:00 UTC::@:[77]:ERROR:  relation "t:[9]:ERROR:  x" does not exist` + "\n"
	for _, mode := range []string{"normalized", "none"} {
		rows, _ := splitRows(t, bg, nil, mode)
		if evs := eventRows(rows); len(evs) != 1 || userAt(evs[0]) != " | " {
			red("%s: a doubt line with no names read %v, want one event with empty halves", mode, evs)
		}
	}

	// the server's own files under a prefix that is not the RDS one: a message holding the prefix's tail and a level
	const dbFatal = `2026-12-16 10:00:00.000 UTC [4207] app@postgres FATAL:  e ` + fail + `"app"`
	const plainLine = `2026-12-16 10:00:00.000 UTC [4208] app@postgres ` + fail + `"app"`
	held := map[string]bool{"role/app": true, "database/postgres": true}
	for _, mode := range []string{"full", "normalized", "none"} {
		want := "app | postgres"
		if mode != "full" {
			want = FailedLoginRole + " | " + FailedLoginDatabase
		}
		if evs := viaPrefix(t, "%m [%p] %q%u@%d ", dbFatal, held, mode); len(evs) != 1 || userAt(evs[0]) != want {
			red("%s: a message holding the prefix's tail and a level read %v, want one event %q", mode, evs, want)
		}
		// GUARD: an ordinary line under the same prefix keeps its held names
		if evs := viaPrefix(t, "%m [%p] %q%u@%d ", plainLine, held, mode); len(evs) != 1 || userAt(evs[0]) != "app | postgres" {
			red("%s: an ordinary line read %v, want one event %q", mode, evs, "app | postgres")
		}
	}

	// a cut name leaves at most 63 bytes before the server's own tail: a statement holding ' ERROR: ' further on is no
	// doubt, and a foreign server's DETAIL quoting its FATAL stays its error's detail
	{
		const slow = `2026-12-16 10:00:00.000 UTC [4214] app@orders LOG:  duration: 600.000 ms  statement: ` +
			`INSERT INTO job_log VALUES ('nightly load ERROR: 3 rows rejected')`
		held := map[string]bool{"role/app": true, "database/orders": true}
		if evs := viaPrefix(t, "%m [%p] %q%u@%d ", slow, held, "normalized"); len(evs) != 1 || userAt(evs[0]) != "app | orders" {
			red("a statement holding ' ERROR: ' past 63 bytes read %v, want one event app | orders", evs)
		}
		const fdw = `2026-12-16 10:00:00.000 UTC [4215] app@orders ERROR:  could not connect to server "remote"` + "\n" +
			`2026-12-16 10:00:00.000 UTC [4215] app@orders DETAIL:  connection to server at "h" (10.0.0.1), port 5432 ` +
			`failed: FATAL:  password authentication failed for user "u"`
		evs := viaPrefix(t, "%m [%p] %q%u@%d ", fdw, nil, "full")
		if len(evs) != 1 || !strings.Contains(fmt.Sprint(evs[0]["detail"]), "connection to server at") {
			red("a foreign server's FATAL in an error's DETAIL read %v, want one error whose detail holds it", evs)
		}
	}

	// a padded %u's field longer than its width holds no padding, so its split is not known: the line written keeps
	// the span as the line holds it - the space after the role's first '@' is the name's own, not the padded %d's
	{
		role := "a@ " + strings.Repeat("b", 26)
		held := map[string]bool{"role/" + role: true, "database/orders": true}
		slow := `2026-12-16 10:00:00.000 UTC [4230] ` + role + `@orders              LOG:  duration: 600.000 ms  statement: SELECT 1`
		if evs := viaPrefix(t, "%m [%p] %q%-25u@%-20d ", slow, held, "normalized"); len(evs) != 1 || userAt(evs[0]) != role+" | orders" {
			red("normalized: a role past %%-25u's width holding '@ ' read %v, want one event %q", evs, role+" | orders")
		}
	}

	// the store does not answer for a span: the marks under normalized and none, the first '@' under full, the error said
	const twoWay = pre + `a@b@c:[4103]:` + fail + `"a@b"` + "\n"
	for _, mode := range []string{"full", "normalized", "none"} {
		pe, err := logparse.ParseIn(strings.NewReader(twoWay), time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		var rows []Row
		for _, e := range pe {
			rows = append(rows, LogEventRow(e, "logs", "s"))
		}
		h := &heldNames{err: errors.New("the store is down")}
		if err := FailedLoginNames(t.Context(), h, 1, rows, mode); err == nil {
			red("%s: a store that does not answer: no error returned", mode)
		}
		want := "a | b@c"
		if mode != "full" {
			want = FailedLoginRole + " | " + FailedLoginDatabase
		}
		if evs := eventRows(rows); len(evs) != 1 || userAt(evs[0]) != want {
			red("%s: a span with the store down read %v, want one event %q", mode, evs, want)
		}
	}
}

// TestPrefixSplitDoubtRows: a line whose names hold a whole prefix anchor is one entry, never a continuation of the
// entry before it, and a failed login is always a row - its names the marks under normalized and none.
func TestPrefixSplitDoubtRows(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("PSDOUBT: red - "+f, a...) }
	const pre = "2026-12-16 10:00:00 UTC:10.0.0.5(51000):"
	const fail = `FATAL:  password authentication failed for user `
	const (
		logLevel = pre + `app@x:[1]:LOG:  y:[4201]:` + fail + `"app"` + "\n"
		joinPrev = pre + `app@orders:[4108]:LOG:  duration: 2.0 ms  statement: SELECT 1` + "\n" +
			pre + `app@x:[4108]:DETAIL:  y:[4209]:` + fail + `"app"` + "\n"
		inUser = pre + `u:[1]:LOG:  v@orders:[4210]:` + fail + `"u:[1]:LOG:  v"` + "\n"
		quoted = pre + `app@orders:[4120]:LOG:  duration: 3.0 ms  statement: INSERT INTO t VALUES ('x:[9]:` + fail + `"z"')` + "\n"
		echoAt = pre + `a@b:[1]:LOG:  c@orders:[4211]:` + fail + `"a@b:[1]:LOG:  c"` + "\n"
		inMsg  = pre + `app@orders:[4107]:LOG:  duration: 2.0 ms  statement: INSERT INTO logs VALUES ('x:[9]:ERROR:  boom')` + "\n"
	)
	held := map[string]bool{"role/app": true, "database/x": true, "database/orders": true}
	for _, mode := range []string{"full", "normalized", "none"} {
		masked := mode != "full"
		marks := FailedLoginRole + " | " + FailedLoginDatabase
		check := func(what, text, wantFull string, wantKinds ...logparse.Kind) {
			t.Helper()
			rows, _ := splitRows(t, text, held, mode)
			evs := eventRows(rows)
			if len(evs) != len(wantKinds) {
				red("%s: %s: %d events, want %d", mode, what, len(evs), len(wantKinds))
				return
			}
			for i, k := range wantKinds {
				if evs[i]["kind_of"] != string(k) {
					red("%s: %s: event %d is %v, want %s", mode, what, i, evs[i]["kind_of"], k)
				}
			}
			last := evs[len(evs)-1]
			want := wantFull
			if masked {
				want = marks
			}
			if got := userAt(last); got != want {
				red("%s: %s: the failed login read %q, want %q", mode, what, got, want)
			}
		}
		check("a database holding an anchor of a level that classifies nothing", logLevel, "app | x", logparse.AuthFail)
		check("a database holding an anchor of the pid before it, at a continuation level", joinPrev, "app | x", logparse.Slow, logparse.AuthFail)
		check("a user holding an anchor before its '@'", inUser, "u:[1]:LOG:  v | orders", logparse.AuthFail)
		// a statement quoting a failed login's line in an anchor shape is read as a failed login (a false row on the
		// alert side, never a lost one)
		check("a statement quoting a failed login's line", quoted, "app | orders", logparse.AuthFail)
		// the server echoes the typed user, so an anchor inside the user stands in the message too: the reading at the
		// message's anchor must not hide the failed login (under full the first reading's names, as typed)
		check("a user holding '@' and an anchor, echoed in the message", echoAt, "a | b", logparse.AuthFail)
		// a slow statement whose text quotes a log line stays a slow statement with its own text
		rows, _ := splitRows(t, inMsg, held, mode)
		evs := eventRows(rows)
		if len(evs) != 1 || evs[0]["kind_of"] != string(logparse.Slow) {
			red("%s: a slow statement quoting a log line read %v, want one slow statement", mode, evs)
		} else if s, _ := evs[0]["statement"].(string); !strings.Contains(s, "INSERT INTO logs VALUES") {
			red("%s: the slow statement quoting a log line keeps %q, want its own text", mode, s)
		}
	}
}

// TestPrefixSplitRuneBound: the server cuts a typed name to 63 raw bytes, and a byte that is no UTF-8 reaches the
// reader as U+FFFD (3 bytes), so the reach of an anchor inside a name is counted in characters; on the server's own
// files a message that opens with a level after the prefix's own tail is read at that level too; a padded %u names the
// user exactly only where its field holds padding on the padding's own side; and the span is the line's own text.
func TestPrefixSplitRuneBound(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("PSRUNE: red - "+f, a...) }
	const pre = "2026-12-16 10:00:00 UTC:10.0.0.5(51000):"
	const fail = `FATAL:  password authentication failed for user `
	marks := FailedLoginRole + " | " + FailedLoginDatabase

	// a user and a database of 63 bytes each, their last byte cut from a two-byte letter: 127 characters, 131 bytes
	user1 := ":[1]:LOG:  " + strings.Repeat("a", 51) + "�"
	db1 := strings.Repeat("a", 62) + "�"
	cut := pre + user1 + "@" + db1 + ":[4301]:" + fail + `"` + user1 + `"` + "\n"
	// a database holding a continuation anchor of the pid before it, the real FATAL past 127 bytes, inside 127 characters
	db2 := "x:[4108]:DETAIL:  " + strings.Repeat("�", 40)
	joinPrev := pre + "app@orders:[4108]:LOG:  duration: 2.0 ms  statement: SELECT 1\n" +
		pre + "app@" + db2 + ":[4209]:" + fail + `"app"` + "\n"
	held := map[string]bool{"role/app": true, "database/x": true, "database/orders": true}
	for _, mode := range []string{"full", "normalized", "none"} {
		masked := mode != "full"
		rows, _ := splitRows(t, cut, nil, mode)
		evs := eventRows(rows)
		want := user1 + " | " + db1
		if masked {
			want = marks
		}
		if len(evs) != 1 || evs[0]["kind_of"] != string(logparse.AuthFail) || userAt(evs[0]) != want {
			red("%s: names cut to 63 bytes with a replaced byte: read %v, want one failed login %q", mode, evs, want)
		}
		rows, _ = splitRows(t, joinPrev, held, mode)
		evs = eventRows(rows)
		want = "app | x"
		if masked {
			want = marks
		}
		if len(evs) != 2 || evs[0]["kind_of"] != string(logparse.Slow) || evs[1]["kind_of"] != string(logparse.AuthFail) ||
			userAt(evs[1]) != want {
			red("%s: a continuation anchor padded with replaced bytes: read %v, want slow then a failed login %q", mode, evs, want)
		}
	}

	// the server's own files: a database typed 'o LOG:  z' puts the server's FATAL after a level of its own
	const tailed = `2026-12-16 10:00:00.000 UTC [4216] x@o LOG:  z ` + fail + `"x"`
	for _, mode := range []string{"full", "normalized", "none"} {
		want := "x | o"
		if mode != "full" {
			want = marks
		}
		evs := viaPrefix(t, "%m [%p] %q%u@%d ", tailed, nil, mode)
		if len(evs) != 1 || evs[0]["kind_of"] != string(logparse.AuthFail) || userAt(evs[0]) != want {
			red("%s: a database holding the prefix's tail and a level before the FATAL: read %v, want one failed login %q", mode, evs, want)
		}
	}

	// a name longer than the width holds no padding: a space before an '@' past the width is the name's own
	name4 := strings.Repeat("a", 26) + " @evil"
	held4 := map[string]bool{"role/" + name4: true, "database/orders": true}
	slow4 := pre + name4 + "@orders:[4217]:LOG:  duration: 600.000 ms  statement: SELECT 1"
	if evs := viaPrefix(t, "%t:%r:%-25u@%d:[%p]:", slow4, held4, "normalized"); len(evs) != 1 || userAt(evs[0]) != name4+" | orders" {
		red("a name past the width with a space before its '@', normalized: read %v, want %q", evs, name4+" | orders")
	}
	fail4 := pre + name4 + "@orders:[4219]:" + fail + `"` + name4 + `"`
	if evs := viaPrefix(t, "%t:%r:%-25u@%d:[%p]:", fail4, held4, "full"); len(evs) != 1 || userAt(evs[0]) != name4+" | orders" {
		red("a name past the width with a space before its '@', a failed login under full: read %v, want %q", evs, name4+" | orders")
	}
	// GUARD: a byte the server padded as one and the reader got as U+FFFD keeps its padding past the width
	fffd := pre + "ab�" + strings.Repeat(" ", 22) + "@orders:[4220]:" + fail + `"ab�"`
	if evs := viaPrefix(t, "%t:%r:%-25u@%d:[%p]:", fffd, nil, "full"); len(evs) != 1 || userAt(evs[0]) != "ab� | orders" {
		red("a replaced byte inside a padded user: read %v, want %q", evs, "ab� | orders")
	}

	// a padded %d's leading spaces stay in the span: a role 'a@ b' under %-25u@%-20d
	padDB := pre + "a@ b" + strings.Repeat(" ", 21) + "@orders" + strings.Repeat(" ", 14) + ":[4218]:" + fail + `"a@ b"`
	if evs := viaPrefix(t, "%t:%r:%-25u@%-20d:[%p]:", padDB, nil, "full"); len(evs) != 1 || userAt(evs[0]) != "a@ b | orders" {
		red("a role 'a@ b' under %%-25u@%%-20d: read %v, want %q", evs, "a@ b | orders")
	}
}
