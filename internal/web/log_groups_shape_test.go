package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// lockWaitsBatch is two lock waits of two processes, the line form of the parser's recorded aurora.log L6-7, each
// line's time set to at: the same server sentence with another pid, transaction and wait time.
func lockWaitsBatch(at time.Time) string {
	ts := at.UTC().Format("2006-01-02 15:04:05") + " UTC"
	lines := []string{
		`10.0.0.6(40000):app@shop:[2001]:LOG:  process 2001 still waiting for ShareLock on transaction 777 after 1000.071 ms`,
		`10.0.0.6(40000):app@shop:[2001]:DETAIL:  Process holding the lock: 2002. Wait queue: 2001.`,
		`10.0.0.7(40100):app@shop:[3005]:LOG:  process 3005 still waiting for ShareLock on transaction 912 after 1004.512 ms`,
		`10.0.0.7(40100):app@shop:[3005]:DETAIL:  Process holding the lock: 3006. Wait queue: 3005.`,
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(ts + ":" + l + "\n")
	}
	return b.String()
}

// TestLogGroupsGroupByShapeUnderEverySetting (PGVIGIL_REPO_DSN, migrated here; skipped without it): the Logs page's
// grouped view (GET /api/logs/groups, part groups) makes ONE group of two lock waits of two processes under full,
// normalized and none - the collector's own rows (logparse.ParseIn, collect.LogEventRow, the text policy, the import),
// the route asked with the instance's setting. Under normalized and none the stored message keeps the sentence's
// numbers; the group is made over its shape.
func TestLogGroupsGroupByShapeUnderEverySetting(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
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

	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	parsed, err := logparse.ParseIn(strings.NewReader(lockWaitsBatch(at)), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	waits := 0
	for _, p := range parsed {
		if p.Kind == logparse.LockWait {
			waits++
		}
	}
	if waits != 2 {
		t.Fatalf("the batch parsed to %d lock waits, want 2: %v", waits, parsed)
	}
	modes := []string{"full", "normalized", "none"}
	stamp := time.Now().UnixNano() % 1000000000
	ids := map[string]int{}
	qt := map[string]string{}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, id := range ids {
			for _, q := range []string{`DELETE FROM pgvigil.log_events WHERE instance_id = $1`, `DELETE FROM pgvigil.log_cursor WHERE instance_id = $1`,
				`DELETE FROM pgvigil.instances WHERE instance_id = $1`} {
				if _, err := pool.Exec(c, q, id); err != nil {
					t.Logf("cleanup: %v", err)
				}
			}
		}
	}()
	for _, m := range modes {
		name := fmt.Sprintf("pgv-t-loggroups-%s-%d", m, stamp)
		id, err := rp.EnsureInstance(ctx, name, "rds", "18.0", 180000, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids[m], qt[name] = id, m
		var rows []collect.Row
		for _, p := range parsed {
			rows = append(rows, collect.LogEventRow(p, "cloudwatch:/g", "pg18"))
		}
		collect.ApplyTextPolicy(rows, m, config.EnginePostgres)
		rows = append(rows, collect.Row{"kind": "cursor", "source": "cloudwatch:/g", "read_from": at.Add(-time.Minute), "read_to": at.Add(time.Minute)})
		if err := rp.Import(ctx, id, "logs", time.Now(), rows); err != nil {
			t.Fatalf("%s: import_logs: %v", m, err)
		}
	}
	s := &Server{pool: pool, log: discardLog()}
	s.SetPlans(PlansConfig{QueryText: qt, DefaultQueryText: "full"})
	defer plansConfigs.Delete(s.self())
	for _, m := range modes {
		q := url.Values{"instance": {fmt.Sprint(ids[m])}, "from": {at.Add(-time.Hour).Format(time.RFC3339)}, "to": {at.Add(time.Hour).Format(time.RFC3339)}}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/logs/groups?"+q.Encode(), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", m, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		part, _ := out["groups"].(map[string]any)
		cols, _ := part["columns"].([]any)
		kind, events := -1, -1
		for i, c := range cols {
			switch c {
			case "kind":
				kind = i
			case "events":
				events = i
			}
		}
		if kind < 0 || events < 0 {
			t.Fatalf("%s: no kind or events column in %v", m, cols)
		}
		var got []string
		rs, _ := part["rows"].([]any)
		for _, r := range rs {
			v, _ := r.([]any)
			if v[kind] == string(logparse.LockWait) {
				got = append(got, fmt.Sprint(v[events]))
			}
		}
		if strings.Join(got, ",") != "2" {
			t.Errorf("LOGGROUPS: red - two lock waits under %s make the groups %v (events each), want one group of 2", m, got)
		}
	}
}

// TestLogMessageShapeIsIdempotentOnRecordedMessages (PGVIGIL_REPO_DSN, migrated here; skipped without it): the
// grouped view groups on pgvigil.log_message_shape(message), and a message stored under full is already a shape, so
// the view's groups under full rest on the shape being idempotent: for every message the collector stores under full
// from each recorded log of internal/logparse/testdata, log_message_shape(log_message_shape(m)) = log_message_shape(m).
// How many stored messages the shape changes at all is printed (a change merges two groups under full; no red).
func TestLogMessageShapeIsIdempotentOnRecordedMessages(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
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
	files, err := filepath.Glob(filepath.Join("..", "logparse", "testdata", "*.log"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no recorded logs: %v", err)
	}
	seen := map[string]bool{}
	read, moved := 0, 0
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := logparse.ParseIn(fh, time.UTC)
		_ = fh.Close()
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		var rows []collect.Row
		for _, p := range parsed {
			rows = append(rows, collect.LogEventRow(p, "cloudwatch:/g", "rec"))
		}
		collect.ApplyTextPolicy(rows, "full", config.EnginePostgres)
		for _, row := range rows {
			m, _ := row["message"].(string)
			if m == "" || seen[m] {
				continue
			}
			seen[m] = true
			read++
			var once, twice string
			if err := pool.QueryRow(ctx, `SELECT pgvigil.log_message_shape($1), pgvigil.log_message_shape(pgvigil.log_message_shape($1))`, m).Scan(&once, &twice); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			if once != m {
				moved++
			}
			if twice != once {
				t.Errorf("LOGSHAPE: red - %s: the shape is not idempotent on %q: once %q, twice %q", filepath.Base(f), m, once, twice)
			}
		}
	}
	if read == 0 {
		t.Fatal("no stored message read from the recorded logs")
	}
	t.Logf("LOGSHAPE: %d distinct stored messages read from %d recorded logs; the shape changes %d of them", read, len(files), moved)
}
