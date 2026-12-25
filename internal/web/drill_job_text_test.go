package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/repo"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestDrillJobWithholdsTheMessagesOnAStore (PGVIGIL_REPO_DSN, migrated here; skipped without it): a PostgreSQL
// job's drill page (GET /api/drill/job) sends its report row's last message and its runs' messages by the instance's
// statement-text policy now, as the other job pages do: one pg_cron job with one failed run on an instance set to none,
// and neither the job part nor the runs part of the reply carries the run's message; both parts hold their row.
func TestDrillJobWithholdsTheMessagesOnAStore(t *testing.T) {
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	const marker = "pgv_t_drill_marker"
	name := fmt.Sprintf("pgv-t-drill-%d", time.Now().UnixNano()%1000000000)
	var id int
	if err := pool.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', '17.0', 170000, false, '{}'::text[], 'postgres')`,
		name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, q := range []string{`DELETE FROM pgvigil.job_runs WHERE instance_id = $1`, `DELETE FROM pgvigil.jobs WHERE instance_id = $1`,
			`DELETE FROM pgvigil.instances WHERE instance_id = $1`} {
			if _, err := pool.Exec(c, q, id); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
	}()
	exec(`INSERT INTO pgvigil.jobs (instance_id, scheduler, job_id, snapshot_at, job_name, schedule, command, datname, active, first_seen, is_present)
	      VALUES ($1, 'pg_cron', 7, now(), 'pgv-t-drilljob', '*/30 * * * *', 'SELECT 1', 'postgres', true, now() - interval '1 day', true)`, id)
	exec(`INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, status, start_time, end_time, duration_secs, snapshot_at, return_message)
	      VALUES ($1, 'pg_cron', 7, 1, 'failed', now() - interval '1 hour', now() - interval '59 minutes', 60, now() - interval '59 minutes',
	              'ERROR: pgv_t_drill_marker failed for ann.lee@example.com')`, id)
	s := &Server{pool: pool, log: discardLog()}
	s.SetPlans(PlansConfig{QueryText: map[string]string{name: "none"}, DefaultQueryText: "full"})
	defer plansConfigs.Delete(s.self())
	q := url.Values{"instance": {fmt.Sprint(id)}, "scheduler": {"pg_cron"}, "job": {"7"},
		"from": {time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)}, "to": {time.Now().Add(time.Minute).UTC().Format(time.RFC3339)}}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/drill/job?"+q.Encode(), nil))
	body := rec.Body.String()
	show := body
	if len(show) > 600 {
		show = show[:600] + " ..."
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("DRILLJOB: the drill's reply %d (no text read): %s", rec.Code, show)
	}
	var parts map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &parts); err != nil {
		t.Fatalf("DRILLJOB: the drill's reply is no object of parts (no text read): %v: %s", err, show)
	}
	for part, holds := range map[string]string{"job": "pgv-t-drilljob", "runs": "failed"} {
		raw := string(parts[part])
		if !strings.Contains(raw, holds) {
			t.Fatalf("DRILLJOB: the drill's %s part holds no row (no text read): %s", part, show)
		}
		if strings.Contains(raw, marker) {
			t.Errorf("DRILLJOB: red - the drill's %s part under none carries the run's message: %s", part, raw)
		}
	}
}
