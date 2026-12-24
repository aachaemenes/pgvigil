package collect

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// heldNames stands in for the store's membership function: held[type+"/"+name], the calls it took, and an error or a
// short answer when set.
type heldNames struct {
	held  map[string]bool
	calls [][2][]string
	err   error
	short bool
}

func (h *heldNames) NamesHeld(_ context.Context, _ int, types, names []string) ([]bool, error) {
	h.calls = append(h.calls, [2][]string{append([]string(nil), types...), append([]string(nil), names...)})
	if h.err != nil {
		return nil, h.err
	}
	out := make([]bool, len(names))
	for i := range names {
		out[i] = h.held[types[i]+"/"+names[i]]
	}
	if h.short {
		out = out[:len(out)-1]
	}
	return out, nil
}

func failedLoginBatch() []Row {
	ev := func(kind, user, db string) Row {
		return Row{"kind": "event", "kind_of": kind, "usename": user, "datname": db, "message": "m", "detail": "d"}
	}
	return []Row{
		ev("auth_fail", "app", "orders"),                     // a held role on a held database
		ev("auth_fail", "ann.lee@example.com", "orders"),     // an e-mail typed as a user name
		ev("auth_fail", "S3cret-typed-as-user", "nosuch"),    // a password typed as a user name, a database not held
		ev("auth_fail", "orders", "app"),                     // each name held only under the other type
		ev("auth_fail", "app", ""),                           // no database in the prefix
		ev("auth_fail", "", ""),                              // no session columns at all
		ev("error", "ann.lee@example.com", "orders"),         // another kind keeps its session's columns
		{"kind": "cursor", "usename": "ann.lee@example.com"}, // not an event
	}
}

// TestFailedLoginNames: under normalized and none a failed login's user and database keep a name the instance holds
// and store the mark otherwise; full is untouched; the store is asked once, each name once; when it does not answer,
// every failed login's name is the mark and the error comes back.
func TestFailedLoginNames(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("FAILEDLOGIN: red - "+f, a...) }
	cols := func(rows []Row) string {
		var b []string
		for _, r := range rows {
			b = append(b, fmt.Sprintf("%v@%v", r["usename"], r["datname"]))
		}
		return strings.Join(b, " ")
	}
	h := map[string]bool{"role/app": true, "database/orders": true}
	for _, mode := range []string{"normalized", "none"} {
		hn := &heldNames{held: h}
		rows := failedLoginBatch()
		if err := FailedLoginNames(context.Background(), hn, 7, rows, mode); err != nil {
			red("%s: an error %v", mode, err)
		}
		want := "app@orders <role>@orders <role>@<database> <role>@<database> app@ @ ann.lee@example.com@orders ann.lee@example.com@<nil>"
		if got := cols(rows); got != want {
			red("%s: the columns %q, want %q", mode, got, want)
		}
		if len(hn.calls) != 1 {
			red("%s: the store asked %d times, want once", mode, len(hn.calls))
		} else if got := fmt.Sprint(hn.calls[0]); got != "[[role database role role database role database] [app orders ann.lee@example.com S3cret-typed-as-user nosuch orders app]]" {
			red("%s: the store asked %s", mode, got)
		}
		for i, r := range rows {
			if r["message"] != nil && (r["message"] != "m" || r["detail"] != "d") {
				red("%s: row %d's message or detail moved", mode, i)
			}
		}
	}
	for _, mode := range []string{"full", ""} {
		hn := &heldNames{held: h}
		rows := failedLoginBatch()
		if err := FailedLoginNames(context.Background(), hn, 7, rows, mode); err != nil || len(hn.calls) != 0 {
			red("%q: err %v, %d calls, want none", mode, err, len(hn.calls))
		}
		if got, want := cols(rows), cols(failedLoginBatch()); got != want {
			red("%q: the columns %q, want them as read %q", mode, got, want)
		}
	}
	for _, hn := range []*heldNames{{held: h, err: errors.New("permission denied for function import_names_held")}, {held: h, short: true}} {
		rows := failedLoginBatch()
		if err := FailedLoginNames(context.Background(), hn, 7, rows, "none"); err == nil {
			red("no answer (err %v, short %v): no error came back", hn.err, hn.short)
		}
		want := "<role>@<database> <role>@<database> <role>@<database> <role>@<database> <role>@ @ ann.lee@example.com@orders ann.lee@example.com@<nil>"
		if got := cols(rows); got != want {
			red("no answer (err %v, short %v): the columns %q, want %q", hn.err, hn.short, got, want)
		}
	}
	hn := &heldNames{held: h}
	rows := []Row{{"kind": "event", "kind_of": "error", "usename": "x"}}
	if err := FailedLoginNames(context.Background(), hn, 7, rows, "none"); err != nil || len(hn.calls) != 0 {
		red("a read with no failed login: err %v, %d calls, want none", err, len(hn.calls))
	}
}
