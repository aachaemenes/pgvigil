package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// splitRows parses log text written in the RDS prefix and hands its events through the rows the collector makes and
// its session-columns step, under mode, with held standing in for the store's membership function.
func splitRows(t *testing.T, text string, held map[string]bool, mode string) ([]Row, *heldNames) {
	t.Helper()
	evs, err := logparse.ParseIn(strings.NewReader(text), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	var rows []Row
	for _, e := range evs {
		rows = append(rows, LogEventRow(e, "logs", "s"))
	}
	h := &heldNames{held: held}
	if err := FailedLoginNames(t.Context(), h, 1, rows, mode); err != nil {
		t.Fatal(err)
	}
	return rows, h
}

func userAt(r Row) string {
	return r["usename"].(string) + " | " + r["datname"].(string)
}

// TestLogUserSplit: a log_line_prefix of '%u@%d' cannot tell a role from a database by bytes when either holds '@',
// and a name holding ':' must not end the prefix. Each '@' of the session span is a candidate split; the store's
// membership answer decides (both halves held, then the user, then the database, then the first '@'); under
// normalized and none a half is kept only when held in the chosen split and in no other split a different way, else
// its mark. A line whose message holds a second prefix anchor is in doubt: under normalized and none both marks.
func TestLogUserSplit(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("USERSPLIT: red - "+f, a...) }
	const (
		pre    = "2026-12-16 10:00:00 UTC:10.0.0.5(51000):"
		email  = pre + `ann.lee@example.com@orders:[4101]:FATAL:  password authentication failed for user "ann.lee@example.com"` + "\n"
		twoWay = pre + `a@b@c:[4103]:FATAL:  password authentication failed for user "a@b"` + "\n"
		slow   = pre + `ann.lee@example.com@orders:[4104]:LOG:  duration: 1500.0 ms  statement: SELECT 1` + "\n"
		colon  = pre + `app:x@orders:[4105]:FATAL:  password authentication failed for user "app:x"` + "\n"
		dbBrk  = pre + `app@q3:[2024]:report:[4106]:FATAL:  password authentication failed for user "app"` + "\n"
		inMsg  = pre + `app@orders:[4107]:LOG:  duration: 2.0 ms  statement: INSERT INTO logs VALUES ('x:[9]:ERROR:  boom')` + "\n"
	)
	emailHeld := map[string]bool{"role/ann.lee@example.com": true, "database/orders": true}
	one := func(rows []Row, what string) Row {
		t.Helper()
		var evs []Row
		for _, r := range rows {
			if r["kind"] == "event" {
				evs = append(evs, r)
			}
		}
		if len(evs) != 1 {
			red("%s: %d events, want 1 (a line whose name holds '@' or ':' is one entry)", what, len(evs))
			return Row{"usename": "", "datname": ""}
		}
		return evs[0]
	}
	for _, mode := range []string{"full", "normalized", "none"} {
		masked := mode != "full"
		// (1) an e-mail role held, on a held database: the split is right under every setting
		if got := userAt(one(func() []Row { r, _ := splitRows(t, email, emailHeld, mode); return r }(), "email held")); got != "ann.lee@example.com | orders" {
			red("%s: an e-mail role held on a held database read %q, want %q", mode, got, "ann.lee@example.com | orders")
		}
		// (2) the same, nothing held (GUARD: today's first-'@' split under full, the marks under normalized and none)
		want := "ann.lee | example.com@orders"
		if masked {
			want = FailedLoginRole + " | " + FailedLoginDatabase
		}
		if got := userAt(one(func() []Row { r, _ := splitRows(t, email, nil, mode); return r }(), "email unheld")); got != want {
			red("%s: an e-mail role not held read %q, want %q", mode, got, want)
		}
		// (3) the two-way doubt: role 'a@b' on database 'c' and role 'a' on database 'b@c' are both held
		ab := map[string]bool{"role/a": true, "role/a@b": true, "database/c": true, "database/b@c": true}
		want = "a | b@c"
		if masked {
			want = FailedLoginRole + " | " + FailedLoginDatabase
		}
		if got := userAt(one(func() []Row { r, _ := splitRows(t, twoWay, ab, mode); return r }(), "two-way")); got != want {
			red("%s: the two-way split read %q, want %q", mode, got, want)
		}
		// (4) a slow statement by an e-mail role: its user is right on every kind, not the failed logins alone
		if got := userAt(one(func() []Row { r, _ := splitRows(t, slow, emailHeld, mode); return r }(), "slow")); got != "ann.lee@example.com | orders" {
			red("%s: a slow statement by an e-mail role read %q, want %q", mode, got, "ann.lee@example.com | orders")
		}
		// (5) a user holding ':' is one entry with its name, never a line dropped
		if got := userAt(one(func() []Row {
			r, _ := splitRows(t, colon, map[string]bool{"role/app:x": true, "database/orders": true}, mode)
			return r
		}(), "colon")); got != "app:x | orders" {
			red("%s: a user holding ':' read %q, want %q", mode, got, "app:x | orders")
		}
		// (6) a database holding ':[' and digits reads whole: ':[2024]:report' is no prefix anchor (no level follows)
		if got := userAt(one(func() []Row {
			r, _ := splitRows(t, dbBrk, map[string]bool{"role/app": true, "database/q3:[2024]:report": true}, mode)
			return r
		}(), "database with :[n]")); got != "app | q3:[2024]:report" {
			red("%s: a database holding ':[2024]' read %q, want %q", mode, got, "app | q3:[2024]:report")
		}
		// (7) a message holding a second anchor cannot be told apart from a name holding one: one entry, and under
		// normalized and none both marks (under full the first anchor's names, as typed)
		want = "app | orders"
		if masked {
			want = FailedLoginRole + " | " + FailedLoginDatabase
		}
		if got := userAt(one(func() []Row {
			r, _ := splitRows(t, inMsg, map[string]bool{"role/app": true, "database/orders": true}, mode)
			return r
		}(), "anchor in the message")); got != want {
			red("%s: a line whose message holds a prefix anchor read %q, want %q", mode, got, want)
		}
	}
	// the store is asked once for a read, every candidate's halves in that one call
	rows, h := splitRows(t, email+slow+colon, map[string]bool{"role/ann.lee@example.com": true, "database/orders": true, "role/app:x": true}, "normalized")
	if len(h.calls) != 1 {
		red("the read asked the store %d times, want once", len(h.calls))
	} else if !strings.Contains(strings.Join(h.calls[0][1], "\x00"), "ann.lee@example.com") {
		red("the one call did not ask for the e-mail role's candidate: %q", h.calls[0][1])
	}
	for _, r := range rows {
		if _, ok := r["user_db_span"]; ok {
			red("a row leaves the step with its session span: %v", r)
		}
		if _, ok := r["split_doubt"]; ok {
			red("a row leaves the step with its doubt mark: %v", r)
		}
	}
}

// TestServerlogUserSplit: the reader of the server's own files rewrites each line into the RDS prefix. A prefix that
// delimits the user and the database by something other than '@' knows the split exactly, so a name holding '@' or ':'
// comes through as read, with no store answer needed; a prefix of '%u@%d' hands the whole span on for the split above.
func TestServerlogUserSplit(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("USERSPLIT: red - "+f, a...) }
	for _, c := range []struct {
		prefix, line, want string
		held               map[string]bool
	}{
		{"%t [%p]: user=%u,db=%d ", `2026-12-16 10:00:00 UTC [4201]: user=ann.lee@example.com,db=orders FATAL:  password authentication failed for user "ann.lee@example.com"`,
			"ann.lee@example.com | orders", nil},
		{"%t [%p]: user=%u,db=%d ", `2026-12-16 10:00:00 UTC [4202]: user=app:x,db=sales:eu FATAL:  password authentication failed for user "app:x"`,
			"app:x | sales:eu", nil},
		{"%t:%r:%u@%d:[%p]:", `2026-12-16 10:00:00 UTC:10.0.0.5(51000):ann.lee@example.com@orders:[4203]:FATAL:  password authentication failed for user "ann.lee@example.com"`,
			"ann.lee@example.com | orders", map[string]bool{"role/ann.lee@example.com": true, "database/orders": true}},
	} {
		lp, err := compilePrefix(c.prefix)
		if err != nil {
			t.Fatalf("%q: %v", c.prefix, err)
		}
		text, _ := lp.rewrite(c.line, fixedZone(time.UTC))
		rows, _ := splitRows(t, text, c.held, "full")
		if len(rows) != 1 {
			red("%q: %d events from %q, want 1", c.prefix, len(rows), text)
			continue
		}
		if got := userAt(rows[0]); got != c.want {
			red("%q: read %q, want %q", c.prefix, got, c.want)
		}
	}
}
