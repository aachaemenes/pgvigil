package web

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestFailedLoginNamesReachTheReaders (PGVIGIL_REPO_DSN, migrated here; skipped without it): under normalized and none
// a failed login's user and database are stored as the instance holds them - a role its roles collection read, a
// database its databases collection read - and as '<role>' and '<database>' otherwise, so the name typed at a refused
// sign-in (an e-mail, a password) reaches no reader: the Audit page's failed sign-ins (sqlPgAuditSignins), the
// report's failed logins by login and by database (sqlRepFailedBy), the failed sign-ins rule's finding as an alert
// sends it (pgaudit_findings) and a rule's object_like match, which takes held roles only. Every failed login is still
// counted. Under full the names are stored as typed. The rows are the collector's own: collect.LogEventRow,
// collect.FailedLoginNames over the store's pgvigil.import_names_held, the text policy, the import.
func TestFailedLoginNamesReachTheReaders(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	rp, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer rp.Close()
	if _, err := rp.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// ten failed logins inside the rule's hour, one second apart: four by a role the instance holds on a database it
	// holds, then three by an e-mail typed as the user name, then three by a password typed as the user name on a
	// database it does not hold - so the finding's newest five are the typed names'
	at := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	var lines []string
	for i, u := range []string{"app@orders", "app@orders", "app@orders", "app@orders",
		"ann.lee@example.com@orders", "ann.lee@example.com@orders", "ann.lee@example.com@orders",
		"S3cret-typed-as-user@nosuch", "S3cret-typed-as-user@nosuch", "S3cret-typed-as-user@nosuch"} {
		user := u[:strings.LastIndex(u, "@")]
		lines = append(lines, at.Add(time.Duration(i)*time.Second).Format("2006-01-02 15:04:05")+" UTC:203.0.113.9(5555):"+
			u+fmt.Sprintf(":[%d]:FATAL:  password authentication failed for user %q", 4000+i, user))
	}
	parsed, err := logparse.ParseIn(strings.NewReader(strings.Join(lines, "\n")+"\n"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	suffix := time.Now().UnixNano() % 1000000000
	rule := fmt.Sprintf("pgv-t-failednames-%d", suffix)
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.pgaudit_rules (name, what, object_like, min_count, window_minutes) VALUES ($1, 'AUTH_FAIL', 'a%', 1, 60)`,
		rule); err != nil {
		t.Fatal(err)
	}
	// a pattern that matches the mark itself ('%role%' takes '<role>'): it must count no unheld sign-in
	markRule := rule + "-mark"
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.pgaudit_rules (name, what, object_like, min_count, window_minutes) VALUES ($1, 'AUTH_FAIL', '%role%', 1, 60)`,
		markRule); err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := pool.Exec(c, `DELETE FROM pgvigil.pgaudit_rules WHERE name IN ($1, $2)`, rule, markRule); err != nil {
			t.Logf("cleanup: %v", err)
		}
	}()

	for _, mode := range []string{"full", "normalized", "none"} {
		red := func(f string, a ...any) { t.Helper(); t.Errorf("FAILEDNAMES: red - "+mode+": "+f, a...) }
		id, err := rp.EnsureInstance(ctx, fmt.Sprintf("pgv-t-failednames-%s-%d", mode, suffix), "rds", "18.0", 180000, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			c, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			for _, q := range []string{`DELETE FROM pgvigil.log_events WHERE instance_id = $1`, `DELETE FROM pgvigil.log_cursor WHERE instance_id = $1`,
				`DELETE FROM pgvigil.role_attributes WHERE instance_id = $1`, `DELETE FROM pgvigil.databases WHERE instance_id = $1`,
				`DELETE FROM pgvigil.instances WHERE instance_id = $1`} {
				if _, err := pool.Exec(c, q, id); err != nil {
					t.Logf("cleanup: %v", err)
				}
			}
		}()
		// what the inventory read: the role app and the database orders (and the database postgres)
		if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.role_attributes (instance_id, rolname, snapshot_at, super, inherit, createrole, createdb, canlogin, replication, bypassrls)
			VALUES ($1, 'app', now(), false, true, false, false, true, false, false)`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.databases (instance_id, dbid, datname, snapshot_at, first_seen)
			VALUES ($1, 5, 'postgres', now(), now()), ($1, 16384, 'orders', now(), now())`, id); err != nil {
			t.Fatal(err)
		}
		var rows []collect.Row
		for _, p := range parsed {
			rows = append(rows, collect.LogEventRow(p, "cloudwatch:/g", "pg18"))
		}
		if err := collect.FailedLoginNames(ctx, rp, id, rows, mode); err != nil {
			red("the store's import_names_held: %v", err)
		}
		collect.ApplyTextPolicy(rows, mode, config.EnginePostgres)
		rows = append(rows, collect.Row{"kind": "cursor", "source": "cloudwatch:/g", "read_from": at.Add(-time.Minute), "read_to": at.Add(time.Minute)})
		if err := rp.Import(ctx, id, "logs", time.Now(), rows); err != nil {
			t.Fatalf("import_logs: %v", err)
		}
		typed := mode == "full"

		// The readers, each read with the instance's policy NOW (failedLoginArgs: every instance full, or none full). The
		// line prefix is '%u@%d', so the e-mail's span 'ann.lee@example.com@orders' splits at either '@'; the instance
		// holds the database 'orders', so the split is the user 'ann.lee@example.com' on 'orders' (collect's split: a
		// held database decides when no user is held) - the user is unheld and so its mark under normalized and none.
		// readNow is the readers' leg for one policy at read; under full the rows stored under full are read once more
		// as an instance moved to normalized would read them (D6: the read rule masks what the store kept typed).
		readNow := func(label, pol string, allFull, wantTyped bool) {
			fa := []any{allFull, []int32{}}
			// a column holds a typed name: every column of a row as the reply sends it (the read rule applied under pol)
			typedIn := func(m map[string]any, leak *string) {
				for _, v := range m {
					if s := fmt.Sprint(v); *leak == "" && (strings.Contains(s, "ann.lee") || strings.Contains(s, "S3cret")) {
						*leak = s
					}
				}
			}
			// the Audit page's failed sign-ins: each row's user and database, and no typed name in any column when masked
			users, dbs, leak := map[string]int{}, map[string]int{}, ""
			readRows(ctx, t, pool, sqlPgAuditSignins, append([]any{id, at.Add(-time.Hour), at.Add(time.Hour)}, fa...), func(m map[string]any) {
				users[fmt.Sprint(m["usename"])]++
				dbs[fmt.Sprint(m["datname"])]++
				typedIn(m, &leak)
			}, pol, id)
			wantU, wantD := "<role> 6, app 4", "<database> 3, orders 7"
			if wantTyped {
				wantU, wantD = "S3cret-typed-as-user 3, ann.lee@example.com 3, app 4", "nosuch 3, orders 7"
			}
			if got := tally(users); got != wantU {
				red("%s: the Audit page's failed sign-ins by user %q, want %q", label, got, wantU)
			}
			if got := tally(dbs); got != wantD {
				red("%s: the Audit page's failed sign-ins by database %q, want %q", label, got, wantD)
			}
			if !wantTyped && leak != "" {
				red("%s: the Audit page's failed sign-ins carry a typed name: %q", label, leak)
			}

			// the report's failed logins by login and by database: every unheld name one row
			for _, by := range []struct{ col, full, masked string }{
				{"login_name", "S3cret-typed-as-user 3, ann.lee@example.com 3, app 4", "<role> 6, app 4"},
				{"database_name", "nosuch 3, orders 7", "<database> 3, orders 7"},
			} {
				got := map[string]int{}
				readRows(ctx, t, pool, sqlRepFailedBy(by.col), append([]any{[]int{id}, 1}, fa...), func(m map[string]any) {
					var n int
					_, _ = fmt.Sscan(fmt.Sprint(m["failed_logins"]), &n)
					got[fmt.Sprint(m["value"])] += n
				}, pol, id)
				want := by.masked
				if wantTyped {
					want = by.full
				}
				if g := tally(got); g != want {
					red("%s: the report's failed logins by %s %q, want %q", label, by.col, g, want)
				}
			}

			// the Logs page: the event list and the grouped view's users and rows
			evU, leak := map[string]int{}, ""
			readRows(ctx, t, pool, sqlLogEvents, append([]any{id, at.Add(-time.Hour), at.Add(time.Hour), "auth_fail"}, fa...), func(m map[string]any) {
				evU[fmt.Sprint(m["usename"])]++
				typedIn(m, &leak)
			}, pol, id)
			if got := tally(evU); got != wantU {
				red("%s: the Logs page's events by user %q, want %q", label, got, wantU)
			}
			gargs := append([]any{id, at.Add(-time.Hour), at.Add(time.Hour), logGroupMessageKinds, nil}, fa...)
			readRows(ctx, t, pool, sqlLogGroups, gargs, func(m map[string]any) {
				if m["kind"] != "auth_fail" {
					return
				}
				typedIn(m, &leak)
				readRows(ctx, t, pool, sqlLogGroupRows, append(append([]any{}, gargs...), m["group_key"]), func(e map[string]any) {
					typedIn(e, &leak)
				}, pol, id)
			}, pol, id)
			if !wantTyped && leak != "" {
				red("%s: the Logs page carries a typed name: %q", label, leak)
			}
		}
		readNow("read "+mode, mode, typed, typed)
		if typed {
			readNow("stored under full, read under normalized", "normalized", false, false)
			readNow("stored under full, read under none", "none", false, false)
		}

		// the failed sign-ins rule: every failed login counted; its finding's detail as an alert sends it
		var hits int
		if err := pool.QueryRow(ctx, `SELECT coalesce(sum(hits), 0)::int FROM pgvigil.pgaudit_rule_hits WHERE instance_id = $1 AND name = 'failed sign-ins'`,
			id).Scan(&hits); err != nil {
			t.Fatal(err)
		}
		if hits != 10 {
			red("the failed sign-ins rule counts %d, want 10", hits)
		}
		// the finding's detail as the view stores it carries no name under any setting: its lines hold the marks and
		// a reader that does not apply the read rule shows them (fails closed)
		const setting = "audit rule: failed sign-ins"
		var detail string
		if err := pool.QueryRow(ctx, `SELECT coalesce(string_agg(detail, ' | '), '') FROM pgvigil.pgaudit_findings WHERE instance_id = $1 AND setting = $2`,
			id, setting).Scan(&detail); err != nil {
			t.Fatal(err)
		}
		for _, w := range []string{"UTC <role>@<database> from 203.0.113.9", " ... and 5 more"} {
			if !strings.Contains(detail, w) {
				red("the failed sign-ins finding's stored detail %q lacks %q", detail, w)
			}
		}
		for _, w := range []string{"ann.lee", "S3cret", "nosuch"} {
			if strings.Contains(detail, w) {
				red("the failed sign-ins finding's stored detail %q carries %q", detail, w)
			}
		}
		// alert_findings carries the rule's sample_users and sample_dbs with the finding (0761: ALERT_MARK COST (a))
		var hitUsers, hitDbs, findUsers, findDbs []string
		if err := pool.QueryRow(ctx, `SELECT sample_users, sample_dbs FROM pgvigil.pgaudit_rule_hits WHERE instance_id = $1 AND name = 'failed sign-ins'`,
			id).Scan(&hitUsers, &hitDbs); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT sample_users, sample_dbs FROM pgvigil.alert_findings WHERE instance_id = $1 AND source = 'pgvigil pgaudit' AND setting = $2`,
			id, setting).Scan(&findUsers, &findDbs); err != nil {
			red("alert_findings carries no sample names for %s: %v", setting, err)
		} else if len(findUsers) != 5 || strings.Join(findUsers, "|") != strings.Join(hitUsers, "|") ||
			strings.Join(findDbs, "|") != strings.Join(hitDbs, "|") {
			red("alert_findings' sample names %v@%v differ from pgaudit_rule_hits %v@%v", findUsers, findDbs, hitUsers, hitDbs)
		}
		// each reader of the finding shows the names by its own policy: the Audit page's findings tab, the Findings
		// page and the alert path (pgaudit_detail_shown, the same rule as failed_login_shown) - under full the names
		// as typed; stored under full and read under normalized or none, the marks for the unheld names. The newest
		// five are the password's three and two of the e-mail's: each an unheld user, the password's on an unheld
		// database, the e-mail's on the held 'orders'.
		shown := func(label string, allFull bool, wantTyped bool) {
			fa := []any{allFull, []int32{}}
			wantIn := []string{"UTC <role>@<database> from 203.0.113.9", "UTC <role>@orders from 203.0.113.9", " ... and 5 more"}
			wantOut := []string{"ann.lee", "S3cret", "nosuch"}
			if wantTyped {
				wantIn = []string{"UTC S3cret-typed-as-user@nosuch from 203.0.113.9", "UTC ann.lee@example.com@orders from 203.0.113.9", " ... and 5 more"}
				wantOut = []string{"<role>", "<database>"}
			}
			check := func(reader, got string) {
				for _, w := range wantIn {
					if !strings.Contains(got, w) {
						red("%s: %s's failed sign-ins detail %q lacks %q", label, reader, got, w)
					}
				}
				for _, w := range wantOut {
					if strings.Contains(got, w) {
						red("%s: %s's failed sign-ins detail %q carries %q", label, reader, got, w)
					}
				}
			}
			var audit, findings string
			readRows(ctx, t, pool, sqlPgAuditFindings, append([]any{id}, fa...), func(m map[string]any) {
				if m["setting"] == setting {
					audit = fmt.Sprint(m["detail"])
				}
			})
			check("the Audit page's findings tab", audit)
			readRows(ctx, t, pool, sqlFindings, append([]any{id}, fa...), func(m map[string]any) {
				if fmt.Sprint(m["setting@fcheck"]) == setting || fmt.Sprint(m["setting"]) == setting {
					findings = fmt.Sprint(m["detail@fdetail"]) + fmt.Sprint(m["detail"])
				}
			})
			check("the Findings page", findings)
			// the finding's own page (#/alert?k=), found by its key
			var key, card string
			if err := pool.QueryRow(ctx, `SELECT pgvigil.alert_key(instance_id, source, setting, value) FROM pgvigil.pgaudit_findings WHERE instance_id = $1 AND setting = $2`,
				id, setting).Scan(&key); err != nil {
				red("%s: the finding's key: %v", label, err)
			}
			readRows(ctx, t, pool, sqlAlertCard, append([]any{key}, fa...), func(m map[string]any) {
				card = fmt.Sprint(m["detail@fdetail"])
			})
			check("the finding's own page", card)
			var sent string
			if err := pool.QueryRow(ctx, `SELECT pgvigil.pgaudit_detail_shown($1, 'pgvigil pgaudit', $2, $3, $4, $5)`, id, setting, detail, allFull, []int32{}).Scan(&sent); err != nil {
				red("%s: the alert path's read rule: %v", label, err)
			}
			check("the alert path", sent)
			// a finding of another source that carries the same setting text is no failed sign-ins finding: its detail
			// is returned as stored, never rebuilt from the rule's hits
			var other string
			if err := pool.QueryRow(ctx, `SELECT pgvigil.pgaudit_detail_shown($1, 'pgvigil', $2, $3, $4, $5)`, id, setting, detail, allFull, []int32{}).Scan(&other); err != nil {
				red("%s: the read rule on another source: %v", label, err)
			} else if other != detail {
				red("%s: the read rule rebuilt another source's detail: %q, stored %q", label, other, detail)
			}
		}
		shown("read "+mode, typed, typed)
		if typed {
			shown("stored under full, read under normalized", false, false)
		}

		// a rule's object_like ('a%') matches held roles only, under every setting: app's four, never the e-mail's - a
		// name stored as typed under full is tested against the instance's held roles, not taken because it is stored
		var liked int
		if err := pool.QueryRow(ctx, `SELECT coalesce(sum(hits), 0)::int FROM pgvigil.pgaudit_rule_hits WHERE instance_id = $1 AND name = $2`,
			id, rule).Scan(&liked); err != nil {
			t.Fatal(err)
		}
		if liked != 4 {
			red("the object_like rule 'a%%' counts %d, want 4 (held roles only)", liked)
		}
		// a pattern that matches the mark ('%role%' takes '<role>') counts no unheld sign-in under any setting; no typed
		// name here holds 'role'
		var marked int
		if err := pool.QueryRow(ctx, `SELECT coalesce(sum(hits), 0)::int FROM pgvigil.pgaudit_rule_hits WHERE instance_id = $1 AND name = $2`,
			id, markRule).Scan(&marked); err != nil {
			t.Fatal(err)
		}
		if marked != 0 {
			red("the object_like rule '%%role%%' counts %d, want 0: the mark is no user name", marked)
		}
	}
}

// readRows runs a reader's statement and hands each row to f as column name -> value, as the reply sends it: the read
// rule of the tagged columns (textread.go) applied under policy for the one instance id ("" = as read, the tags kept).
func readRows(ctx context.Context, t *testing.T, pool *pgxpool.Pool, q string, args []any, f func(map[string]any), policyAt ...any) {
	t.Helper()
	rs, err := pool.Query(ctx, q, args...)
	if err != nil {
		t.Fatal(err)
	}
	tb := &table{}
	for _, c := range rs.FieldDescriptions() {
		tb.Columns = append(tb.Columns, c.Name)
	}
	for rs.Next() {
		vals, err := rs.Values()
		if err != nil {
			rs.Close()
			t.Fatal(err)
		}
		tb.Rows = append(tb.Rows, vals)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	if len(policyAt) == 2 {
		pol, _ := policyAt[0].(string)
		id, _ := policyAt[1].(int)
		tr := &textRule{byID: map[int]string{id: pol}, engineOf: map[int]string{id: config.EnginePostgres}, def: pol}
		tr.table(tb, id, true)
	}
	for _, r := range tb.Rows {
		m := map[string]any{}
		for i, c := range tb.Columns {
			m[c] = r[i]
		}
		f(m)
	}
}

// tally prints a count per value, by value: "a 2, b 1".
func tally(m map[string]int) string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		out = append(out, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(out, ", ")
}
