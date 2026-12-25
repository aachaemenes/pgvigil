package collect

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestRunOnceKeepsPgCronTextToItsPolicy goes through RunOnce itself, the path every collection takes: a server with
// pg_cron (PGVIGIL_LAB_PGCRON_DSN, a superuser on a server whose shared_preload_libraries holds pg_cron) schedules one
// job whose command carries a marker, and the jobs collection of an instance under query_text normalized stores the
// normalized command, never the marker (RunOnce's call of the job text policy deleted = red). PGVIGIL_REPO_DSN is the
// repository; skipped without either.
func TestRunOnceKeepsPgCronTextToItsPolicy(t *testing.T) {
	lab, dsn := os.Getenv("PGVIGIL_LAB_PGCRON_DSN"), os.Getenv("PGVIGIL_REPO_DSN")
	if lab == "" || dsn == "" {
		t.Skip("PGVIGIL_LAB_PGCRON_DSN or PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
	mon, err := pgx.Connect(ctx, lab)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mon.Close(ctx) }()
	const mark = "pgvrunonce7"
	cmd := "SELECT app_notify('" + mark + "@example.com')"
	if _, err := mon.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_cron`); err != nil {
		t.Fatalf("RUNONCE: pg_cron on the lab server: %v", err)
	}
	var jobID int64
	if err := mon.QueryRow(ctx, `SELECT cron.schedule('pgv-runonce', '0 3 * * *', $1)`, cmd).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = mon.Exec(ctx, `SELECT cron.unschedule($1)`, jobID) }()
	r, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	name := "runonce-pgcron-" + time.Now().UTC().Format("150405.000")
	in := config.Instance{Name: name, DSNRaw: lab, QueryText: "normalized", MaskSettings: "on"}
	res := RunOnce(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), r, in, "jobs")
	var id int
	_ = conn.QueryRow(ctx, `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, name).Scan(&id)
	if id != 0 {
		defer dropStored(ctx, conn, id)
	}
	if res.Err != nil {
		t.Fatalf("RUNONCE: the jobs collection failed: %v", res.Err)
	}
	var stored []string
	rows, err := conn.Query(ctx, `SELECT coalesce(command, '<NULL>') FROM pgvigil.jobs WHERE instance_id = $1 AND scheduler = 'pg_cron'`, id)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var c string
		_ = rows.Scan(&c)
		stored = append(stored, c)
	}
	rows.Close()
	t.Logf("RUNONCE: %d rows collected; the stored pg_cron commands %q", res.Rows, stored)
	found := false
	for _, c := range stored {
		if strings.Contains(c, mark) {
			t.Errorf("RUNONCE: red - a stored pg_cron command keeps the marker under normalized: %q", c)
		}
		if c == normalizeSQL(cmd) {
			found = true
		}
	}
	if !found {
		t.Errorf("RUNONCE: red - no stored pg_cron command is the normalized form %q", normalizeSQL(cmd))
	}
}
