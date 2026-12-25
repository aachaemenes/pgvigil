package alerts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestFailedLoginHeldBeforeTheMarks: a failed sign-ins finding held before this version kept its detail with the
// names as the log stored them (typed, under full; under every setting before the names were read by a policy). Such
// a held detail cannot be split back into its names with certainty (a typed user or database name may hold '; ', '@'
// or ' from '), so the upgrade's rewrite (pgvigil.held_failed_logins_to_marks) replaces it whole with the marks and
// keeps none of its lines - fail closed: the digest past the rule's window, when no hit is left to rebuild the lines
// from, sends the marks under every setting, full included. A held row of another rule kind is left as it is, and a
// held row of a rule that no longer exists is rewritten (its kind cannot be told), and so is a held row whose own value
// says failed sign-ins when its rule's kind was changed since.
func TestFailedLoginHeldBeforeTheMarks(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	red := func(f string, a ...any) { t.Helper(); t.Errorf("FAILEDHELD: red - "+f, a...) }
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

	suffix := time.Now().UnixNano() % 1000000000
	authRule, ddlRule := fmt.Sprintf("pgv-t-failedheld-%d", suffix), fmt.Sprintf("pgv-t-failedheld-ddl-%d", suffix)
	goneRule := fmt.Sprintf("pgv-t-failedheld-gone-%d", suffix)
	changedRule := fmt.Sprintf("pgv-t-failedheld-changed-%d", suffix)
	name := authRule
	channel := authRule + "-digest"
	// no failed login inside the rule's window: the rebuild finds no hit and the held detail is what is sent
	for _, r := range []struct{ name, what string }{{authRule, "AUTH_FAIL"}, {ddlRule, "DDL"}, {changedRule, "AUTH_FAIL"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.pgaudit_rules (name, what, min_count, window_minutes) VALUES ($1, $2, 1, 60)`,
			r.name, r.what); err != nil {
			t.Fatal(err)
		}
	}
	// a failed sign-ins rule whose kind was changed by SQL after its finding was held (docs/audit.md: rules are edited
	// in SQL): the held row is still a failed sign-ins finding by its own value
	if _, err := pool.Exec(ctx, `UPDATE pgvigil.pgaudit_rules SET what = 'DDL' WHERE name = $1`, changedRule); err != nil {
		t.Fatal(err)
	}
	id, err := rp.EnsureInstance(ctx, name, "rds", "18.0", 180000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, q := range []string{`DELETE FROM pgvigil.alert_held WHERE instance_id = $1`, `DELETE FROM pgvigil.instances WHERE instance_id = $1`} {
			if _, err := pool.Exec(c, q, id); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
		if _, err := pool.Exec(c, `DELETE FROM pgvigil.pgaudit_rules WHERE name = ANY($1)`, []string{authRule, ddlRule, changedRule}); err != nil {
			t.Logf("cleanup: %v", err)
		}
	}()

	// the details as the version before stored them: typed names in the line, a name that holds the line's own words
	ts := time.Now().UTC().Add(-3 * time.Hour).Format("2006-01-02 15:04:05")
	typed := "Newest first: " + ts + " UTC S3cret-typed-as-user@nosuch from 203.0.113.9; " +
		ts + " UTC x; " + ts + " UTC a@b from Hunt3r@d from S3cond ... and 7 more"
	ddl := "Newest first: " + ts + " UTC app@orders CREATE TABLE t1"
	held := time.Now().Add(-time.Minute)
	for _, h := range []struct{ channel, setting, value, detail string }{
		{channel, "audit rule: " + authRule, "x", typed},
		{channel + "-ddl", "audit rule: " + ddlRule, "DDL entries: 1", ddl},
		{channel + "-gone", "audit rule: " + goneRule, "x", typed},
		{channel + "-changed", "audit rule: " + changedRule, "failed sign-ins: 3", typed},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.alert_held (hold_kind, hold_id, channel, finding_key, instance_id, instance_name,
			severity, source, setting, value, detail, first_at, last_at)
			VALUES ('digest', 1, $1, md5($1), $2, $3, 'warning', 'pgvigil pgaudit', $4, $5, $6, $7, $7)`,
			h.channel, id, name, h.setting, h.value, h.detail, held); err != nil {
			t.Fatalf("the hold %s: %v", h.channel, err)
		}
	}

	// the upgrade's rewrite of this instance's held rows (0761 runs it over every row once)
	if _, err := pool.Exec(ctx, `SELECT pgvigil.held_failed_logins_to_marks($1)`, id); err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "42883" {
			t.Logf("FAILEDHELD: the rewrite is not in this store (%s): the held rows stand as the version before kept them", pe.Message)
		} else {
			t.Fatal(err)
		}
	}

	var ddlNow string
	if err := pool.QueryRow(ctx, `SELECT detail FROM pgvigil.alert_held WHERE channel = $1`, channel+"-ddl").Scan(&ddlNow); err != nil {
		t.Fatal(err)
	}
	if ddlNow != ddl {
		red("another rule kind's held detail changed: %q", ddlNow)
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	was := textPolicy.Load()
	defer textPolicy.Store(was)
	for _, policy := range []string{"normalized", "none", "full"} {
		p := policy
		SetTextPolicy(func(string) string { return p })
		for _, ch := range []string{channel, channel + "-gone", channel + "-changed"} {
			groups, err := digestItems(ctx, conn, ch, held.Add(-time.Minute), time.Now())
			if err != nil {
				red("under %s: %s: digest_items: %v", policy, ch, err)
				continue
			}
			if len(groups) != 1 {
				red("under %s: %s: %d groups, want 1", policy, ch, len(groups))
				continue
			}
			got := groups[0].Detail
			if !strings.Contains(got, "<role>@<database>") {
				red("under %s: %s: the digest's detail %q lacks the marks", policy, ch, got)
			}
			for _, w := range []string{"S3cret", "nosuch", "Hunt3r", "S3cond", "UTC x"} {
				if strings.Contains(got, w) {
					red("under %s: %s: the digest's detail %q carries %q", policy, ch, got, w)
				}
			}
		}
	}
}
