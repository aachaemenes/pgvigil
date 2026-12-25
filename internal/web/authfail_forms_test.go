package web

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

// TestAuthFailFormsReachTheReaders (PGVIGIL_REPO_DSN, migrated here; skipped without it): a sign-in the server refuses
// for a pg_hba.conf reject (an ordinary and a replication connection) or for a role that is not permitted to log in is
// counted where a wrong password is - the Audit page's failed sign-ins (sqlPgAuditSignins), the report's failed logins
// of the instance (sqlRepFailedServer) and the failed sign-ins rule (pgaudit_rule_hits, what AUTH_FAIL) - from the
// collector's own rows (collect.LogEventRow, the text policy, the import). A role over its connection limit is not
// counted by any of the three.
func TestAuthFailFormsReachTheReaders(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	red := func(f string, a ...any) { t.Errorf("AUTHREADERS: red - "+f, a...) }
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

	at := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	ts := at.Format("2006-01-02 15:04:05") + " UTC:203.0.113.9(5555):"
	batch := strings.Join([]string{
		ts + `app@shop:[3000]:FATAL:  password authentication failed for user "app"`,
		ts + `admin@postgres:[3001]:FATAL:  pg_hba.conf rejects connection for host "203.0.113.9", user "admin", database "postgres", no encryption`,
		ts + `repl@postgres:[3002]:FATAL:  pg_hba.conf rejects replication connection for host "203.0.113.9", user "repl", SSL encryption`,
		ts + `nologin_role@shop:[3003]:FATAL:  role "nologin_role" is not permitted to log in`,
		ts + `lim@shop:[3004]:FATAL:  too many connections for role "lim"`,
	}, "\n") + "\n"
	const want = 4 // the wrong password and the three forms; not the connection limit
	parsed, err := logparse.ParseIn(strings.NewReader(batch), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("pgv-t-authforms-%d", time.Now().UnixNano()%1000000000)
	id, err := rp.EnsureInstance(ctx, name, "rds", "18.0", 180000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, q := range []string{`DELETE FROM pgvigil.log_events WHERE instance_id = $1`, `DELETE FROM pgvigil.log_cursor WHERE instance_id = $1`,
			`DELETE FROM pgvigil.instances WHERE instance_id = $1`} {
			if _, err := pool.Exec(c, q, id); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
	}()
	var rows []collect.Row
	for _, p := range parsed {
		rows = append(rows, collect.LogEventRow(p, "cloudwatch:/g", "pg18"))
	}
	collect.ApplyTextPolicy(rows, "full", config.EnginePostgres)
	rows = append(rows, collect.Row{"kind": "cursor", "source": "cloudwatch:/g", "read_from": at.Add(-time.Minute), "read_to": at.Add(time.Minute)})
	if err := rp.Import(ctx, id, "logs", time.Now(), rows); err != nil {
		t.Fatalf("import_logs: %v", err)
	}

	var signins int
	rs, err := pool.Query(ctx, sqlPgAuditSignins, id, at.Add(-time.Hour), at.Add(time.Hour), true, []int32{}) // every instance full
	if err != nil {
		t.Fatal(err)
	}
	for rs.Next() {
		signins++
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	if signins != want {
		red("the Audit page's failed sign-ins list %d, want %d", signins, want)
	}

	report := -1
	rr, err := pool.Query(ctx, sqlRepFailedServer, []int{id}, 1, true, []int32{})
	if err != nil {
		t.Fatal(err)
	}
	for rr.Next() {
		vals, err := rr.Values()
		if err != nil {
			t.Fatal(err)
		}
		cols := rr.FieldDescriptions()
		var inst, n any
		for i, c := range cols {
			switch c.Name {
			case "instance_id":
				inst = vals[i]
			case "failed_logins":
				n = vals[i]
			}
		}
		if fmt.Sprint(inst) == fmt.Sprint(id) {
			_, _ = fmt.Sscan(fmt.Sprint(n), &report)
		}
	}
	rr.Close()
	if err := rr.Err(); err != nil {
		t.Fatal(err)
	}
	if report != want {
		red("the report's failed logins of the instance read %d, want %d", report, want)
	}

	var hits int
	// one rule's count: another package's test may hold a second AUTH_FAIL rule on the same store meanwhile
	if err := pool.QueryRow(ctx, `SELECT coalesce(max(hits), 0)::int FROM pgvigil.pgaudit_rule_hits WHERE instance_id = $1 AND what = 'AUTH_FAIL'`,
		id).Scan(&hits); err != nil {
		t.Fatal(err)
	}
	if hits != want {
		red("the failed sign-ins rule counts %d, want %d", hits, want)
	}
}
