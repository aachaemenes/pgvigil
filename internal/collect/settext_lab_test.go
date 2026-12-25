package collect

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestSettingTextOnALabServer (PGVIGIL_LAB_PG_DSNS: one superuser DSN per lab server, separated by '|', each with
// pg_stat_statements in shared_preload_libraries; PGVIGIL_REPO_DSN the repository; skipped without either). On each
// server the forms that set a covered setting are run - SET often enough to rank, ALTER SYSTEM SET, ALTER ROLE ... SET,
// set_config() - and the text pg_stat_statements keeps for each is printed per version with whether the value stands in
// it; a session is left idle in a transaction after its SET, as pg_stat_activity shows it. The statements and activity
// collections then run through RunOnce for an instance under mask_settings on, whose stored text holds the value in no
// row, and for one under off, whose stored text holds it as v0.3.0 stored it.
func TestSettingTextOnALabServer(t *testing.T) {
	dsns, dsn := os.Getenv("PGVIGIL_LAB_PG_DSNS"), os.Getenv("PGVIGIL_REPO_DSN")
	if dsns == "" || dsn == "" {
		t.Skip("PGVIGIL_LAB_PG_DSNS or PGVIGIL_REPO_DSN not set")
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
	store, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close(ctx) }()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for i, lab := range strings.Split(dsns, "|") {
		mark := "pgvlab" + strconv.Itoa(i) + "m"
		mon, err := pgx.Connect(ctx, lab)
		if err != nil {
			t.Fatalf("SETLAB %d: %v", i, err)
		}
		var ver string
		_ = mon.QueryRow(ctx, `SELECT current_setting('server_version')`).Scan(&ver)
		if _, err := mon.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_stat_statements`); err != nil {
			t.Fatalf("SETLAB %s: pg_stat_statements: %v", ver, err)
		}
		_, _ = mon.Exec(ctx, `SELECT pg_stat_statements_reset()`)
		for n := 0; n < 40; n++ {
			if _, err := mon.Exec(ctx, `SET app.api_token = '`+mark+`1'`); err != nil {
				t.Fatal(err)
			}
		}
		for _, q := range []string{`ALTER SYSTEM SET app.lab_secret = '` + mark + `2'`, `ALTER SYSTEM RESET app.lab_secret`,
			`ALTER ROLE CURRENT_USER SET app.api_token = '` + mark + `3'`, `ALTER ROLE CURRENT_USER RESET app.api_token`,
			`SELECT set_config('app.api_token', '` + mark + `4', false)`} {
			if _, err := mon.Exec(ctx, q); err != nil {
				t.Logf("SETLAB %s: %q: %v", ver, q, err)
			}
		}
		rows, err := mon.Query(ctx, `SELECT query, calls FROM pg_stat_statements
		  WHERE query ~* '(app\.api_token|app\.lab_secret)' ORDER BY query`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var q string
			var calls int64
			_ = rows.Scan(&q, &calls)
			t.Logf("SETLAB %s: pg_stat_statements keeps %q (%d calls), the value in it: %v", ver, q, calls, strings.Contains(q, mark))
		}
		rows.Close()
		idle, err := pgx.Connect(ctx, lab)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := idle.Exec(ctx, `BEGIN`); err != nil {
			t.Fatal(err)
		}
		if _, err := idle.Exec(ctx, `SET LOCAL app.api_token = '`+mark+`5'`); err != nil {
			t.Fatal(err)
		}
		var act string
		_ = mon.QueryRow(ctx, `SELECT coalesce(string_agg(query, ' | '), '') FROM pg_stat_activity WHERE state = 'idle in transaction'`).Scan(&act)
		t.Logf("SETLAB %s: pg_stat_activity shows %q, the value in it: %v", ver, act, strings.Contains(act, mark))
		for _, ms := range []string{"on", "off"} {
			name := "setlab-" + ms + "-" + strconv.Itoa(i) + "-" + time.Now().UTC().Format("150405.000")
			in := config.Instance{Name: name, DSNRaw: lab, QueryText: "full", MaskSettings: ms}
			for _, c := range []string{"statements", "activity"} {
				if res := RunOnce(ctx, log, r, in, c); res.Err != nil {
					t.Errorf("SETLAB %s %s: %s failed: %v", ver, ms, c, res.Err)
				}
			}
			var id int
			_ = store.QueryRow(ctx, `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, name).Scan(&id)
			var n int64
			_ = store.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.statement_text WHERE instance_id = $1 AND strpos(query, $2) > 0)
			     + (SELECT count(*) FROM pgvigil.activity_sample a JOIN pgvigil.query_text q USING (query_hash) WHERE a.instance_id = $1 AND strpos(q.query, $2) > 0)`,
				id, mark).Scan(&n)
			t.Logf("SETLAB %s %s: %d stored rows hold the value", ver, ms, n)
			if ms == "on" && n != 0 {
				t.Errorf("SETLAB %s: red - under mask_settings on %d stored rows hold a covered setting's value", ver, n)
			}
			if ms == "off" && n == 0 {
				t.Errorf("SETLAB %s: under off no stored row holds the value: the row cannot show the mask's work", ver)
			}
			if id != 0 {
				for _, q := range []string{`DELETE FROM pgvigil.activity_sample WHERE instance_id = $1`, `DELETE FROM pgvigil.statement_text WHERE instance_id = $1`} {
					_, _ = store.Exec(ctx, q, id)
				}
				dropStored(ctx, store, id)
			}
		}
		_, _ = idle.Exec(ctx, `ROLLBACK`)
		_ = idle.Close(ctx)
		_ = mon.Close(ctx)
	}
}
