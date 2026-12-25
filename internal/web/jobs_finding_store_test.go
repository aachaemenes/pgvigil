package web

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestFailedPgCronRunFindingWords (PGVIGIL_REPO_DSN): a failed pg_cron run stored with no message. The finding blames
// the instance's query_text only when the settings its stored text is in keep no message (normalized, none); under full
// it says the message was not stored without blaming full, and with no recorded settings it says they are not known.
func TestFailedPgCronRunFindingWords(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
	r, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var check string
	for _, c := range overviewChecks {
		if c.name == "jobs" {
			check = c.sql
		}
	}
	id, err := r.EnsureInstance(ctx, "jobs-finding-"+time.Now().UTC().Format("150405.000"), "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM pgvigil.job_runs WHERE instance_id = $1`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	}()
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, command, status, return_message,
	                                  start_time, end_time, snapshot_at)
	       VALUES ($1, 'pg_cron', 1, 1, 'SELECT 1', 'failed', NULL, now() - interval '1 hour', now() - interval '59 minutes', now())`, id); err != nil {
		t.Fatal(err)
	}
	detail := func() string {
		var d string
		rows, err := pool.Query(ctx, check)
		if err != nil {
			t.Fatalf("FAILEDRUN: the check: %v", err)
		}
		defer rows.Close()
		for rows.Next() {
			var inst int
			var sev, name, obj string
			var at time.Time
			var det *string
			if err := rows.Scan(&inst, &sev, &name, &obj, &at, &det); err != nil {
				t.Fatal(err)
			}
			if inst == id && det != nil {
				d = *det
			}
		}
		return d
	}
	setRow := func(qt string) {
		if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by)
		       VALUES ($1, $2, 'on', 'migrate') ON CONFLICT (instance_id) DO UPDATE SET query_text = EXCLUDED.query_text`, id, qt); err != nil {
			t.Fatal(err)
		}
	}
	if d := detail(); !strings.Contains(d, "not known") {
		t.Errorf("FAILEDRUN: red - with no recorded settings the finding reads %q, want the settings said not known", d)
	}
	setRow("full")
	if d := detail(); strings.Contains(d, "query_text") && !strings.Contains(d, "not known") {
		t.Errorf("FAILEDRUN: red - under full the finding blames query_text: %q", d)
	}
	setRow("normalized")
	if d := detail(); !strings.Contains(d, "normalized") {
		t.Errorf("FAILEDRUN: red - under normalized the finding does not name it: %q", d)
	}
}
