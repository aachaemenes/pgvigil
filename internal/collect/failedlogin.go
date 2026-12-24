package collect

import (
	"context"
	"fmt"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// The marks a failed login's user and database store under the query-text settings normalized and none when the
// instance does not hold the name typed (FailedLoginNames).
const (
	FailedLoginRole     = "<role>"
	FailedLoginDatabase = "<database>"
)

// The two keys LogEventRow sets for the session-columns step and that step removes: the prefix's '%u@%d' text when it
// holds more than one '@' (logparse.Event.Span), and a doubt about where the prefix ends (logparse.Event.Doubt).
const (
	rowSpan  = "user_db_span"
	rowDoubt = "split_doubt"
)

// NameHolder answers, for one instance, whether each name is held under its type ("role", "database"): the store's
// membership function (repo.Repo.NamesHeld, pgvigil.import_names_held). It answers held or not for each name it is given,
// in order, and never hands back a list.
type NameHolder interface {
	NamesHeld(ctx context.Context, instanceID int, types, names []string) ([]bool, error)
}

// FailedLoginNames is the log readers' step for an event's session columns, before the text policy and before the
// plan rows are made from the same rows; one call to the store for a read, for both of its parts.
//
// THE SPLIT, on every kind of event: a log_line_prefix of '%u@%d' cannot tell a role from a database by bytes when
// either holds '@', so each '@' of the span is a candidate split, and the instance's names decide - the candidate whose
// user and database both are held, else the one whose user is held, else whose database, else the first '@'. Under
// full the chosen split is stored as typed. Under normalized and none a half is kept only when it is held in the chosen
// split and no other split holds a different name in its place; otherwise it is its mark - so two splits that both read
// held (a role 'a@b' on database 'c' and a role 'a' on database 'b@c') store both marks. A line whose message also
// holds a prefix anchor (logparse.Event.Doubt) stores both marks under normalized and none, as typed under full.
//
// THE MASK (D-NAME): under normalized and none, the user and the database of an event of the kind auth_fail keep the
// name the server's line prefix carries only when the instance holds it - a role its roles collection read, a database
// its databases collection read - and are stored as FailedLoginRole and FailedLoginDatabase otherwise; an empty
// column stays empty. The name at a refused sign-in is whatever the client sent, an e-mail or a password typed into the
// user field among them. Every failed login is still a row, so the counts do not move, and no event key holds these
// columns. Under full (and an empty setting) a row with no span is not touched. When the store does not answer, every
// such name of the read is its mark under normalized and none and the first '@' under full (the mask fails closed),
// and the error is returned for the collection's log.
func FailedLoginNames(ctx context.Context, h NameHolder, instanceID int, rows []Row, mode string) error {
	masked := mode != "" && mode != "full"
	var types, names []string
	at := map[[2]string]int{}
	ask := func(typ, v string) {
		if v == "" || v == FailedLoginRole || v == FailedLoginDatabase {
			return
		}
		if _, seen := at[[2]string{typ, v}]; !seen {
			at[[2]string{typ, v}] = len(names)
			types, names = append(types, typ), append(names, v)
		}
	}
	failed := func(r Row) bool { return r["kind_of"] == string(logparse.AuthFail) }
	for _, r := range rows {
		if r["kind"] != "event" {
			continue
		}
		span, _ := r[rowSpan].(string)
		if doubt, _ := r[rowDoubt].(bool); doubt && masked {
			continue // both marks: nothing to ask
		}
		if span != "" {
			for _, c := range spanSplits(span) {
				ask("role", c[0])
				ask("database", c[1])
			}
			continue
		}
		if masked && failed(r) {
			u, _ := r["usename"].(string)
			d, _ := r["datname"].(string)
			ask("role", u)
			ask("database", d)
		}
	}
	var held []bool
	var err error
	if len(names) > 0 {
		held, err = h.NamesHeld(ctx, instanceID, types, names)
		if err == nil && len(held) != len(names) {
			err = fmt.Errorf("the store answered %d of %d names", len(held), len(names))
		}
	}
	isHeld := func(typ, v string) bool {
		if err != nil || v == "" {
			return false
		}
		i, ok := at[[2]string{typ, v}]
		return ok && held[i]
	}
	mark := func(v, m string) string {
		if v == "" {
			return ""
		}
		return m
	}
	for _, r := range rows {
		if r["kind"] != "event" {
			continue
		}
		span, _ := r[rowSpan].(string)
		doubt, _ := r[rowDoubt].(bool)
		delete(r, rowSpan)
		delete(r, rowDoubt)
		switch {
		case doubt && masked: // an empty half stays empty (a background process's line names no one)
			u, _ := r["usename"].(string)
			d, _ := r["datname"].(string)
			r["usename"], r["datname"] = mark(u, FailedLoginRole), mark(d, FailedLoginDatabase)
		case span != "":
			r["usename"], r["datname"] = pickSplit(spanSplits(span), isHeld, masked)
		case masked && failed(r):
			if u, _ := r["usename"].(string); !isHeld("role", u) {
				r["usename"] = mark(u, FailedLoginRole)
			}
			if d, _ := r["datname"].(string); !isHeld("database", d) {
				r["datname"] = mark(d, FailedLoginDatabase)
			}
		}
	}
	return err
}

// spanSplits gives every split of a '%u@%d' span at one of its '@': (user, database), first '@' first.
func spanSplits(span string) [][2]string {
	var out [][2]string
	for i := 0; i < len(span); i++ {
		if span[i] == '@' {
			out = append(out, [2]string{span[:i], span[i+1:]})
		}
	}
	return out
}

// pickSplit chooses among a span's splits by the names the instance holds (FailedLoginNames' rule).
func pickSplit(splits [][2]string, isHeld func(typ, v string) bool, masked bool) (string, string) {
	if len(splits) == 0 {
		return "", ""
	}
	pick := -1
	for _, want := range []func(c [2]string) bool{
		func(c [2]string) bool { return isHeld("role", c[0]) && isHeld("database", c[1]) },
		func(c [2]string) bool { return isHeld("role", c[0]) },
		func(c [2]string) bool { return isHeld("database", c[1]) },
	} {
		for i, c := range splits {
			if want(c) {
				pick = i
				break
			}
		}
		if pick >= 0 {
			break
		}
	}
	if pick < 0 {
		pick = 0
	}
	u, d := splits[pick][0], splits[pick][1]
	if !masked {
		return u, d
	}
	keepU, keepD := isHeld("role", u), isHeld("database", d)
	for i, c := range splits {
		if i == pick {
			continue
		}
		if c[0] != u && isHeld("role", c[0]) {
			keepU = false
		}
		if c[1] != d && isHeld("database", c[1]) {
			keepD = false
		}
	}
	if !keepU && u != "" {
		u = FailedLoginRole
	}
	if !keepD && d != "" {
		d = FailedLoginDatabase
	}
	return u, d
}
