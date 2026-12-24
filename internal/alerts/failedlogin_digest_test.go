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

// TestFailedLoginDigestShowsNames: a failed sign-ins rule's finding held by a digest window keeps the stored detail
// (its marks); the digest is a send, so it shows the names as the alert's own message would - typed when the
// instance is under full now, the marks when it is not, and the marks when the pass holds no policy. An attached hold
// (its check carries the attached words) reads the same way. So does the pass's own send of the finding, owed on a
// channel alert_mark marked (owedRead, the names put back inside alert_due's statement).
func TestFailedLoginDigestShowsNames(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	red := func(f string, a ...any) { t.Helper(); t.Errorf("FAILEDDIGEST: red - "+f, a...) }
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

	// six failed logins inside the rule's hour: one by a role the instance holds, then the rest by a password typed as
	// the user name on a database the instance does not hold - all stored under full
	at := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	var lines []string
	for i, u := range []string{"app@orders", "S3cret-typed-as-user@nosuch", "S3cret-typed-as-user@nosuch",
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
	rule := fmt.Sprintf("pgv-t-faileddigest-%d", suffix)
	name := rule
	chDigest, chAttached, chDue := rule+"-digest", rule+"-attached", rule+"-due"
	// no object_like: every failed login counts (a pattern takes held roles only, under every setting: 0761)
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
		for _, q := range []string{`DELETE FROM pgvigil.alert_held WHERE instance_id = $1`, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`,
			`DELETE FROM pgvigil.log_cursor WHERE instance_id = $1`, `DELETE FROM pgvigil.role_attributes WHERE instance_id = $1`,
			`DELETE FROM pgvigil.databases WHERE instance_id = $1`, `DELETE FROM pgvigil.instances WHERE instance_id = $1`} {
			if _, err := pool.Exec(c, q, id); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
		if _, err := pool.Exec(c, `DELETE FROM pgvigil.pgaudit_rules WHERE name = $1`, rule); err != nil {
			t.Logf("cleanup: %v", err)
		}
		if _, err := pool.Exec(c, `DELETE FROM pgvigil.alert_state WHERE channel = $1`, chDue); err != nil {
			t.Logf("cleanup: %v", err)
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

	// the finding as the store holds it, held once by a digest window and once under a standing alert
	setting := "audit rule: " + rule
	var key, stored string
	if err := pool.QueryRow(ctx, `SELECT pgvigil.alert_key(instance_id, source, setting, value), detail FROM pgvigil.pgaudit_findings
		WHERE instance_id = $1 AND setting = $2`, id, setting).Scan(&key, &stored); err != nil {
		t.Fatalf("the finding: %v", err)
	}
	if !strings.Contains(stored, "UTC <role>@<database> from 203.0.113.9") || strings.Contains(stored, "S3cret") {
		red("the stored detail %q is not the marked one", stored)
	}
	held := time.Now().Add(-time.Minute)
	for _, h := range []struct{ kind, channel string }{{"digest", chDigest}, {"attached", chAttached}} {
		// the names apart, as alert_mark writes them beside the detail (taken from alert_findings, 0761)
		if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.alert_held (hold_kind, hold_id, channel, finding_key, instance_id, instance_name,
			severity, source, setting, value, detail, first_at, last_at, held_users, held_dbs)
			SELECT $1, 1, $2, $3, $4, $5, 'warning', 'pgvigil pgaudit', $6, 'failed sign-ins', $7, $8, $8, f.sample_users, f.sample_dbs
			  FROM pgvigil.alert_findings f WHERE f.instance_id = $4 AND f.source = 'pgvigil pgaudit' AND f.setting = $6`,
			h.kind, h.channel, key, id, name, setting, stored, held); err != nil {
			t.Fatalf("the %s hold: %v", h.kind, err)
		}
	}

	// a channel that takes this instance alone, marked once by the pass's own alert_mark: the finding is owed on it
	markAt := time.Now().UTC()
	payDue := fmt.Sprintf(`[{"name": %q, "min_severity": "info", "instances": [%q], "tags": [], "repeat_secs": 3600,
		"clear_after_secs": 600, "recovery": false, "repo_wide": false, "checks": [], "digest": false}]`, chDue, name)
	if _, err := pool.Exec(ctx, `SELECT pgvigil.alert_mark($1, $2::jsonb)`, markAt, payDue); err != nil {
		t.Fatalf("alert_mark: %v", err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	was := textPolicy.Load()
	defer textPolicy.Store(was)
	typedIn := []string{"UTC S3cret-typed-as-user@nosuch from 203.0.113.9", " ... and 1 more"}
	marksIn := []string{"UTC <role>@<database> from 203.0.113.9", " ... and 1 more"}
	for _, c := range []struct {
		label  string
		policy string // "" = the pass holds no policy
		in     []string
		out    []string
	}{
		{"under full now", "full", typedIn, []string{"<role>", "<database>"}},
		{"under normalized now", "normalized", marksIn, []string{"S3cret", "nosuch"}},
		{"under none now", "none", marksIn, []string{"S3cret", "nosuch"}},
		{"with no policy held", "", marksIn, []string{"S3cret", "nosuch"}},
	} {
		if c.policy == "" {
			textPolicy.Store(nil)
		} else {
			p := c.policy
			SetTextPolicy(func(string) string { return p })
		}
		for _, ch := range []string{chDigest, chAttached} {
			groups, err := digestItems(ctx, conn, ch, held.Add(-time.Minute), time.Now())
			if err != nil {
				red("%s: %s: digest_items: %v", c.label, ch, err)
				continue
			}
			if len(groups) != 1 {
				red("%s: %s: %d groups, want 1", c.label, ch, len(groups))
				continue
			}
			got := groups[0].Detail
			for _, w := range c.in {
				if !strings.Contains(got, w) {
					red("%s: %s: the digest's newest detail %q lacks %q", c.label, ch, got, w)
				}
			}
			for _, w := range c.out {
				if strings.Contains(got, w) {
					red("%s: %s: the digest's newest detail %q carries %q", c.label, ch, got, w)
				}
			}
		}
		// the alert pass's own send of the same finding (owedRead: alert_due with the names put back in its statement):
		// the names by the policy now, as the digest shows them
		owed, _, err := owedRead(ctx, conn, markAt, payDue)
		if err != nil {
			red("%s: the pass's send: %v", c.label, err)
			continue
		}
		var got string
		var n int
		for _, a := range owed[chDue] {
			if a.Source == "pgvigil pgaudit" && a.Setting == setting {
				got, n = a.Detail, n+1
			}
		}
		if n != 1 {
			red("%s: the pass's send: %d of the rule's finding owed in %d, want 1", c.label, n, len(owed[chDue]))
			continue
		}
		for _, w := range c.in {
			if !strings.Contains(got, w) {
				red("%s: the pass's send %q lacks %q", c.label, got, w)
			}
		}
		for _, w := range c.out {
			if strings.Contains(got, w) {
				red("%s: the pass's send %q carries %q", c.label, got, w)
			}
		}
	}
}
