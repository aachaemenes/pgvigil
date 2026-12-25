package web

import (
	"context"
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

// TestJobCommandReadsByPolicyOnAStore (PGVIGIL_REPO_DSN, migrated here; skipped without it): a pg_cron job's command
// stored under full (the job's and its run's) is read by the instance's statement-text policy NOW on every route that
// sends it - the jobs list and its runs (/api/jobs), the job report (/api/jobsreport?instance=), the fleet's problem jobs
// (/api/jobsreport), the Jobs grid (/api/jobs/history) and the job's drill page (/api/drill/job): under none no command,
// under normalized its shape (the function's name kept, the address and the number gone); under full as stored.
func TestJobCommandReadsByPolicyOnAStore(t *testing.T) {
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
	sfx := time.Now().UnixNano() % 1000000000
	plant := fmt.Sprintf("pgv-t-cmdread-%d@example.com", sfx)
	command := "SELECT purge_cmdread('" + plant + "', 4242)"
	name := fmt.Sprintf("pgv-t-cmdread-%d", sfx)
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
	      VALUES ($1, 'pg_cron', 7, now(), 'pgv-t-cmdjob', '*/30 * * * *', $2, 'postgres', true, now() - interval '1 day', true)`, id, command)
	exec(`INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, status, start_time, end_time, duration_secs, snapshot_at, command)
	      VALUES ($1, 'pg_cron', 7, 1, 'failed', now() - interval '1 hour', now() - interval '59 minutes', 60, now() - interval '59 minutes', $2)`, id, command)
	// a run still running at the newest read, its command stored under full: the running panel's route sends it
	exec(`INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, status, start_time, snapshot_at, command)
	      VALUES ($1, 'pg_cron', 7, 2, 'running', now() - interval '2 minutes', now() + interval '1 second', $2)`, id, command)
	window := url.Values{"from": {time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)}, "to": {time.Now().Add(time.Minute).UTC().Format(time.RFC3339)}}
	routes := map[string]string{
		"jobs":         "/api/jobs?instance=%d&",
		"jobsreport":   "/api/jobsreport?instance=%d&",
		"fleet":        "/api/jobsreport?",
		"jobs/history": "/api/jobs/history?instance=%d&",
		"drill/job":    "/api/drill/job?instance=%d&scheduler=pg_cron&job=7&",
		"jobs/running": "/api/jobs/running?instance=%d&",
	}
	for _, mode := range []string{"full", "none", "normalized"} {
		s := &Server{pool: pool, log: discardLog()}
		s.SetPlans(PlansConfig{QueryText: map[string]string{name: mode}, DefaultQueryText: "full"})
		for route, path := range routes {
			if strings.Contains(path, "%d") {
				path = fmt.Sprintf(path, id)
			}
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+window.Encode(), nil))
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.Contains(body, "pgv-t-cmdjob") {
				show := body
				if len(show) > 400 {
					show = show[:400] + " ..."
				}
				t.Fatalf("CMDREAD: %s under %s: reply %d holds no row of the job (no text read): %s", route, mode, rec.Code, show)
			}
			var bad string
			switch mode {
			case "full":
				if !strings.Contains(body, plant) {
					bad = "lost the command stored under full"
				}
			case "none":
				if strings.Contains(body, "purge_cmdread") {
					bad = "carries the command"
				}
			case "normalized":
				if strings.Contains(body, plant) || strings.Contains(body, "4242") || !strings.Contains(body, "purge_cmdread") {
					bad = "does not carry the command's shape alone"
				}
			}
			if bad != "" {
				t.Errorf("CMDREAD: red - %s under %s %s", route, mode, bad)
			}
		}
		plansConfigs.Delete(s.self())
	}
}
