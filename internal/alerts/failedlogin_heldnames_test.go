package alerts

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestFailedLoginDigestPastTheWindow (PGVIGIL_REPO_DSN; skipped without it): a failed sign-ins finding held by a
// digest window through the alert pass's own alert_mark, then the rule's window passes (no hit is left to rebuild the
// lines from). The digest is a send: under full it shows the names as they were typed, line by line as they were held;
// under normalized and none it shows the marks - never a name the instance does not hold. The Slack bot's reply to an
// anchor's thread (attachedNotices) shows the same finding held attached by the same rule.
func TestFailedLoginDigestPastTheWindow(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	red := func(f string, a ...any) { t.Helper(); t.Errorf("HELDNAMES: red - "+f, a...) }
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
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

	// three failed logins inside the rule's hour, stored under full: a role the instance holds, then a password typed
	// as the user name on a database the instance does not hold, then a second typed name
	at := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	var lines []string
	for i, u := range []string{"app@orders", "S3cret-typed-as-user@nosuch", "Hunt3r-typed@elsewhere"} {
		user := u[:strings.LastIndex(u, "@")]
		lines = append(lines, at.Add(time.Duration(i)*time.Second).Format("2006-01-02 15:04:05")+" UTC:203.0.113.9(5555):"+
			u+fmt.Sprintf(":[%d]:FATAL:  password authentication failed for user %q", 4100+i, user))
	}
	parsed, err := logparse.ParseIn(strings.NewReader(strings.Join(lines, "\n")+"\n"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	suffix := time.Now().UnixNano() % 1000000000
	rule := fmt.Sprintf("pgv-t-heldnames-%d", suffix)
	name, ch, bot, anch := rule, rule+"-digest", rule+"-bot", rule+"-anchorch"
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.pgaudit_rules (name, what, object_like, min_count, window_minutes) VALUES ($1, 'AUTH_FAIL', NULL, 1, 60)`,
		rule); err != nil {
		t.Fatal(err)
	}
	id, err := rp.EnsureInstance(ctx, name, "rds", "18.0", 180000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, d := range []struct {
			q   string
			arg any
		}{
			{`DELETE FROM pgvigil.alert_held WHERE channel = $1`, ch}, {`DELETE FROM pgvigil.alert_state WHERE channel = $1`, ch},
			{`DELETE FROM pgvigil.alert_held WHERE channel = $1`, bot}, {`DELETE FROM pgvigil.alert_threads WHERE channel = $1`, bot},
			{`DELETE FROM pgvigil.alert_held WHERE channel = $1`, anch}, {`DELETE FROM pgvigil.alert_state WHERE channel = $1`, anch},
			{`DELETE FROM pgvigil.alert_windows WHERE instance_name = $1`, name}, {`DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id},
			{`DELETE FROM pgvigil.log_cursor WHERE instance_id = $1`, id}, {`DELETE FROM pgvigil.role_attributes WHERE instance_id = $1`, id},
			{`DELETE FROM pgvigil.databases WHERE instance_id = $1`, id}, {`DELETE FROM pgvigil.instances WHERE instance_id = $1`, id},
			{`DELETE FROM pgvigil.pgaudit_rules WHERE name = $1`, rule},
		} {
			if _, err := pool.Exec(c, d.q, d.arg); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
	}()
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.role_attributes (instance_id, rolname, snapshot_at, super, inherit, createrole, createdb, canlogin, replication, bypassrls)
		VALUES ($1, 'app', now(), false, true, false, false, true, false, false)`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.databases (instance_id, dbid, datname, snapshot_at, first_seen)
		VALUES ($1, 16384, 'orders', now(), now())`, id); err != nil {
		t.Fatal(err)
	}
	var rows []collect.Row
	for _, p := range parsed {
		rows = append(rows, collect.LogEventRow(p, "cloudwatch:/g", "pg18"))
	}
	if err := collect.FailedLoginNames(ctx, rp, id, rows, "full"); err != nil {
		t.Fatal(err)
	}
	collect.ApplyTextPolicy(rows, "full", config.EnginePostgres)
	rows = append(rows, collect.Row{"kind": "cursor", "source": "cloudwatch:/g", "read_from": at.Add(-time.Minute), "read_to": at.Add(time.Minute)})
	if err := rp.Import(ctx, id, "logs", time.Now(), rows); err != nil {
		t.Fatalf("import_logs: %v", err)
	}

	// a digest window over this instance, open from an hour before now to an hour after it (UTC), and one pass of
	// alert_mark with a digest channel: the finding is held as the pass holds it
	now := time.Now().UTC()
	from, to := now.Add(-time.Hour).Format("15:04"), now.Add(time.Hour).Format("15:04")
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.alert_windows (action, scope, instance_name, weekdays, start_local, end_local, zone,
		severity_ceiling, created_by, created_at) VALUES ('digest', 'instance', $1, '{1,2,3,4,5,6,7}', $2::time, $3::time, 'UTC', 'warning', 'pgv-t', now())`,
		name, from, to); err != nil {
		t.Fatalf("the digest window: %v", err)
	}
	pay := fmt.Sprintf(`[{"name": %q, "min_severity": "info", "instances": [], "tags": [], "repeat_secs": 3600, "clear_after_secs": 600,
		"recovery": false, "repo_wide": false, "checks": [], "digest": true}]`, ch)
	if _, err := pool.Exec(ctx, `SELECT pgvigil.alert_mark($1, $2::jsonb)`, now, pay); err != nil {
		t.Fatalf("alert_mark: %v", err)
	}
	// the pass holds every finding of the instance the window covers (a check that is 'not judged' on a store with no
	// wait sampling too): the rule's own row is read by its source and setting
	setting := "audit rule: " + rule
	var stored string
	if err := pool.QueryRow(ctx, `SELECT coalesce(detail, '') FROM pgvigil.alert_held WHERE channel = $1 AND hold_kind = 'digest' AND instance_id = $2
		AND source = 'pgvigil pgaudit' AND setting = $3`, ch, id, setting).Scan(&stored); err != nil {
		t.Fatalf("premise - the pass held no digest row on %s: %v", ch, err)
	}
	if strings.Contains(stored, "S3cret") || strings.Contains(stored, "Hunt3r") || !strings.Contains(stored, "<role>@<database>") {
		red("the held detail %q is not the marked one", stored)
	}

	// the attached hold through alert_mark itself: an anchor channel with an open blocking chain alert on the same
	// instance sent five minutes ago (an anchor kind), and one more pass. The failed sign-ins finding is held attached
	// under it, its names carried through alert_mark's second statement (the jsonb round trip) - the same names, in the
	// same order, as the digest row the first pass wrote.
	anchorKey := rule + "-anchor"
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.alert_state (channel, finding_key, instance_id, instance_name, source, setting, value,
		severity, first_sent_at, last_sent_at) VALUES ($1, $2, $3, $4, 'mssql_running', 'a blocking chain', 'x', 'warning', $5, $5)`,
		anch, anchorKey, id, name, now.Add(-5*time.Minute)); err != nil {
		t.Fatalf("the anchor: %v", err)
	}
	apay := fmt.Sprintf(`[{"name": %q, "min_severity": "info", "instances": [], "tags": [], "repeat_secs": 3600, "clear_after_secs": 600,
		"recovery": false, "repo_wide": false, "checks": [], "digest": false}]`, anch)
	if _, err := pool.Exec(ctx, `SELECT pgvigil.alert_mark($1, $2::jsonb)`, now, apay); err != nil {
		t.Fatalf("alert_mark (the anchor channel): %v", err)
	}
	var digestUsers, attachedUsers, digestDbs, attachedDbs []string
	if err := pool.QueryRow(ctx, `SELECT held_users, held_dbs FROM pgvigil.alert_held WHERE channel = $1 AND hold_kind = 'digest' AND instance_id = $2
		AND source = 'pgvigil pgaudit' AND setting = $3`, ch, id, setting).Scan(&digestUsers, &digestDbs); err != nil {
		t.Fatalf("premise - the digest row's names: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT held_users, held_dbs FROM pgvigil.alert_held WHERE channel = $1 AND hold_kind = 'attached' AND instance_id = $2
		AND source = 'pgvigil pgaudit' AND setting = $3 AND anchor_key = $4`, anch, id, setting, anchorKey).Scan(&attachedUsers, &attachedDbs); err != nil {
		red("the pass held the failed sign-ins finding attached under no anchor on %s: %v", anch, err)
	} else if len(digestUsers) != 3 || strings.Join(attachedUsers, "|") != strings.Join(digestUsers, "|") ||
		strings.Join(attachedDbs, "|") != strings.Join(digestDbs, "|") {
		red("the attached row's names %v@%v are not the digest row's %v@%v (3 wanted)", attachedUsers, attachedDbs, digestUsers, digestDbs)
	}

	// a newer failed login lands, and a second pass on each channel holds the finding again: the held row is updated in
	// place (alert_mark's ON CONFLICT in each of its two statements), and its names follow the new detail - the rule's
	// sample as it reads now, never the first pass's names beside newer lines
	later := at.Add(90 * time.Second)
	newer, err := logparse.ParseIn(strings.NewReader(later.Format("2006-01-02 15:04:05")+
		" UTC:203.0.113.9(5556):Zz9-newer@later:[4200]:FATAL:  password authentication failed for user \"Zz9-newer\"\n"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	var rows2 []collect.Row
	for _, p := range newer {
		rows2 = append(rows2, collect.LogEventRow(p, "cloudwatch:/g", "pg18"))
	}
	if err := collect.FailedLoginNames(ctx, rp, id, rows2, "full"); err != nil {
		t.Fatal(err)
	}
	collect.ApplyTextPolicy(rows2, "full", config.EnginePostgres)
	rows2 = append(rows2, collect.Row{"kind": "cursor", "source": "cloudwatch:/g", "read_from": at.Add(time.Minute), "read_to": at.Add(2 * time.Minute)})
	if err := rp.Import(ctx, id, "logs", time.Now(), rows2); err != nil {
		t.Fatalf("import_logs (the newer failed login): %v", err)
	}
	var sampleUsers, sampleDbs, findingUsers, findingDbs []string
	if err := pool.QueryRow(ctx, `SELECT sample_users, sample_dbs FROM pgvigil.pgaudit_rule_hits WHERE instance_id = $1 AND name = $2`,
		id, rule).Scan(&sampleUsers, &sampleDbs); err != nil || len(sampleUsers) != 4 || sampleUsers[0] != "Zz9-newer" {
		t.Fatalf("premise - the rule's sample after the newer failed login is %v (%v), want 4 names, Zz9-newer first", sampleUsers, err)
	}
	if err := pool.QueryRow(ctx, `SELECT sample_users, sample_dbs FROM pgvigil.alert_findings WHERE instance_id = $1 AND source = 'pgvigil pgaudit' AND setting = $2`,
		id, setting).Scan(&findingUsers, &findingDbs); err != nil {
		red("alert_findings carries no sample names for %s: %v", setting, err)
	} else if strings.Join(findingUsers, "|") != strings.Join(sampleUsers, "|") || strings.Join(findingDbs, "|") != strings.Join(sampleDbs, "|") {
		red("alert_findings' names %v@%v are not the rule's sample %v@%v", findingUsers, findingDbs, sampleUsers, sampleDbs)
	}
	again := now.Add(2 * time.Second)
	if _, err := pool.Exec(ctx, `SELECT pgvigil.alert_mark($1, $2::jsonb)`, again, pay); err != nil {
		t.Fatalf("alert_mark (the digest channel, a second pass): %v", err)
	}
	if _, err := pool.Exec(ctx, `SELECT pgvigil.alert_mark($1, $2::jsonb)`, again, apay); err != nil {
		t.Fatalf("alert_mark (the anchor channel, a second pass): %v", err)
	}
	for _, c := range []struct{ label, q, ch string }{
		{"the digest row held again", `SELECT passes, held_users, held_dbs FROM pgvigil.alert_held WHERE channel = $1 AND hold_kind = 'digest'
			AND instance_id = $2 AND source = 'pgvigil pgaudit' AND setting = $3`, ch},
		{"the attached row held again", `SELECT passes, held_users, held_dbs FROM pgvigil.alert_held WHERE channel = $1 AND hold_kind = 'attached'
			AND instance_id = $2 AND source = 'pgvigil pgaudit' AND setting = $3`, anch},
	} {
		var passes int
		var u, d []string
		if err := pool.QueryRow(ctx, c.q, c.ch, id, setting).Scan(&passes, &u, &d); err != nil {
			red("%s: no row on %s: %v", c.label, c.ch, err)
			continue
		}
		if passes < 2 {
			red("%s: passes %d - the second pass wrote a new row, not the held one (want 2 or more)", c.label, passes)
		}
		if strings.Join(u, "|") != strings.Join(sampleUsers, "|") || strings.Join(d, "|") != strings.Join(sampleDbs, "|") {
			red("%s: its names %v@%v are not the rule's sample %v@%v after the newer failed login", c.label, u, d, sampleUsers, sampleDbs)
		}
	}

	// the rule's window passes: no hit is left to rebuild the lines from
	if _, err := pool.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	was := textPolicy.Load()
	defer textPolicy.Store(was)
	for _, c := range []struct {
		label, policy string
		in, out       []string
	}{
		// held newest first: the second typed name, the first, then the held role on its held database
		{"under full", "full", []string{"Hunt3r-typed@elsewhere from", "S3cret-typed-as-user@nosuch from", "app@orders from"}, []string{"<role>", "<database>"}},
		{"under normalized", "normalized", []string{"<role>@<database> from", "app@orders from"}, []string{"S3cret", "Hunt3r", "nosuch", "elsewhere", "Zz9", "later"}},
		{"under none", "none", []string{"<role>@<database> from", "app@orders from"}, []string{"S3cret", "Hunt3r", "nosuch", "elsewhere", "Zz9", "later"}},
	} {
		p := c.policy
		SetTextPolicy(func(string) string { return p })
		groups, err := digestItems(ctx, conn, ch, now.Add(-time.Minute), time.Now().Add(time.Minute))
		if err != nil {
			red("%s: digest_items: %v", c.label, err)
			continue
		}
		var got string
		var n int
		for _, g := range groups {
			if g.Check == "pgvigil pgaudit: "+setting {
				got, n = g.Detail, n+1
			}
		}
		if n != 1 {
			red("%s: %d groups of the rule's finding in %d, want 1", c.label, n, len(groups))
			continue
		}
		for _, w := range c.in {
			if !strings.Contains(got, w) {
				red("%s: the digest's detail %q lacks %q", c.label, got, w)
			}
		}
		for _, w := range c.out {
			if strings.Contains(got, w) {
				red("%s: the digest's detail %q carries %q", c.label, got, w)
			}
		}
		if c.policy == "full" && strings.Index(got, "Hunt3r") > strings.Index(got, "S3cret") {
			red("%s: the lines are not in the held order (newest first): %q", c.label, got)
		}
	}

	// the Slack bot's reply: the same finding held attached under an anchor whose thread is known (the held row as the
	// pass wrote it, names and all, copied under a bot channel). The reply is a send too: under full it shows the
	// names as they were typed; under normalized and none the marks.
	anchorAt := now.Add(-30 * time.Minute)
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.alert_held (hold_kind, hold_id, channel, finding_key, instance_id, instance_name,
		severity, source, setting, value, detail, first_at, last_at, anchor_key, anchor_first_sent_at, held_users, held_dbs)
		SELECT 'attached', hold_id, $2, finding_key, instance_id, instance_name, severity, source, setting, value, detail, first_at, $3,
		       'pgv-t-anchor', $4, held_users, held_dbs
		  FROM pgvigil.alert_held WHERE channel = $1 AND hold_kind = 'digest' AND instance_id = $5
		   AND source = 'pgvigil pgaudit' AND setting = $6`, ch, bot, now, anchorAt, id, setting); err != nil {
		t.Fatalf("the attached row: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.alert_threads (channel, finding_key, first_sent_at, slack_channel, ts, posted_at)
		VALUES ($1, 'pgv-t-anchor', $2, 'C-pgv-t', '1700000000.000100', now())`, bot, anchorAt); err != nil {
		t.Fatalf("the anchor's thread: %v", err)
	}
	var heldNames int
	if err := pool.QueryRow(ctx, `SELECT coalesce(cardinality(held_users), 0) FROM pgvigil.alert_held WHERE channel = $1 AND hold_kind = 'attached'`,
		bot).Scan(&heldNames); err != nil || heldNames != 4 {
		t.Fatalf("premise - the attached row holds %d names, want 4 (%v)", heldNames, err)
	}
	for _, c := range []struct {
		label, policy string
		in, out       []string
	}{
		{"reply under full", "full", []string{"Hunt3r-typed@elsewhere from", "S3cret-typed-as-user@nosuch from", "app@orders from"}, []string{"<role>", "<database>"}},
		{"reply under normalized", "normalized", []string{"<role>@<database> from", "app@orders from"}, []string{"S3cret", "Hunt3r", "nosuch", "elsewhere", "Zz9", "later"}},
		{"reply under none", "none", []string{"<role>@<database> from", "app@orders from"}, []string{"S3cret", "Hunt3r", "nosuch", "elsewhere", "Zz9", "later"}},
	} {
		p := c.policy
		SetTextPolicy(func(string) string { return p })
		if _, err := pool.Exec(ctx, `UPDATE pgvigil.alert_held SET noticed_at = NULL WHERE channel = $1`, bot); err != nil {
			t.Fatal(err)
		}
		th := &heldThread{}
		if err := (&Channel{Name: bot}).attachedNotices(ctx, conn, th, now, &Result{}); err != nil {
			red("%s: attachedNotices: %v", c.label, err)
			continue
		}
		if len(th.got) != 1 || len(th.got[0].Alerts) != 1 {
			red("%s: %d replies, want 1", c.label, len(th.got))
			continue
		}
		got := th.got[0].Alerts[0].Line() // the reply's text before slackText escapes it (slack.go slackText)
		for _, w := range c.in {
			if !strings.Contains(got, w) {
				red("%s: the reply's text %q lacks %q", c.label, got, w)
			}
		}
		for _, w := range c.out {
			if strings.Contains(got, w) {
				red("%s: the reply's text %q carries %q", c.label, got, w)
			}
		}
	}
}

// heldThread is a Slack bot channel's thread door that keeps the replies it is given.
type heldThread struct{ got []Message }

func (h *heldThread) slackChannel() string { return "C-pgv-t" }
func (h *heldThread) post(context.Context, Message) (string, error) {
	return "", fmt.Errorf("heldThread: no post expected")
}
func (h *heldThread) reply(_ context.Context, m Message, _ string, _ bool) error {
	h.got = append(h.got, m)
	return nil
}
