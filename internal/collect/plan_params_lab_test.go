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
	"github.com/aachaemenes/pgvigil/internal/plans"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestPlanParametersOnALabServer (PGVIGIL_LAB_PG_DSNS: one superuser DSN a lab server whose logging_collector is on,
// separated by '|'; PGVIGIL_REPO_DSN the repository; skipped without either): auto_explain, loaded in the session,
// logs in its JSON format the plans of two set_config calls sent through the extended protocol with their name and
// value bound as parameters - set_config($1, $2, false) and set_config('app.api_token', $1, false). The row prints
// what the server's log holds for each - whether a "Query Parameters" member stands in it, and where - and what
// plans.Mask under normalized makes of it. Then the serverlog read stores them through RunOnce under mask_settings on
// and query_text full: no byte of either value stands in a stored plan or log event of the instance.
func TestPlanParametersOnALabServer(t *testing.T) {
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
		c, err := pgx.Connect(ctx, lab)
		if err != nil {
			t.Fatalf("PLANLAB %d: %v", i, err)
		}
		var ver string
		var major int
		_ = c.QueryRow(ctx, `SELECT current_setting('server_version'), current_setting('server_version_num')::int / 10000`).Scan(&ver, &major)
		setup := []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_format = 'json'`}
		if major >= 16 {
			setup = append(setup, `SET auto_explain.log_parameter_max_length = -1`)
		}
		for _, s := range setup {
			if _, err := c.Exec(ctx, s); err != nil {
				t.Fatalf("PLANLAB %s: %s: %v", ver, s, err)
			}
		}
		v1, v2 := "pgvplanlab"+strconv.Itoa(i)+"a", "pgvplanlab"+strconv.Itoa(i)+"b"
		var out string
		if err := c.QueryRow(ctx, `SELECT set_config($1, $2, false)`, "app.api_token", v1).Scan(&out); err != nil {
			t.Fatalf("PLANLAB %s: the first call: %v", ver, err)
		}
		if err := c.QueryRow(ctx, `SELECT set_config('app.api_token', $1, false)`, v2).Scan(&out); err != nil {
			t.Fatalf("PLANLAB %s: the second call: %v", ver, err)
		}
		_ = c.Close(ctx)
		time.Sleep(2 * time.Second) // the log line reaches its file
		// what the server's log holds for the two plans, read from its current file
		var logText string
		lc, err := pgx.Connect(ctx, lab)
		if err != nil {
			t.Fatal(err)
		}
		if err := lc.QueryRow(ctx, `SELECT pg_read_file(pg_current_logfile())`).Scan(&logText); err != nil {
			t.Logf("PLANLAB %s: the server's log could not be read: %v", ver, err)
		}
		_ = lc.Close(ctx)
		for _, v := range []string{v1, v2} {
			at := strings.Index(logText, v)
			if at < 0 {
				t.Logf("PLANLAB %s: the server's log holds no %q (no parameter member printed)", ver, v)
				continue
			}
			from := strings.LastIndex(logText[:at], "\n")
			to := strings.Index(logText[at:], "\n")
			if to < 0 {
				to = len(logText) - at
			}
			t.Logf("PLANLAB %s: the server's log line that holds %q: %.240q", ver, v, logText[from+1:at+to])
			if p, ok := plans.FromLogMessage(time.Now(), "postgres", "postgres", "duration: 1.000 ms  plan:\n"+planJSONAround(logText, at)); ok {
				plans.Mask(&p, "normalized", normalizeSQL)
				t.Logf("PLANLAB %s: plans.Mask under normalized keeps %q: %v", ver, v, strings.Contains(p.PlanText+string(p.Plan), v))
			}
		}
		name := "planlab-" + strconv.Itoa(i) + "-" + time.Now().UTC().Format("150405.000")
		in := config.Instance{Name: name, DSNRaw: lab, QueryText: "full", MaskSettings: "on"}
		if res := RunOnce(ctx, log, r, in, "serverlog"); res.Err != nil {
			t.Errorf("PLANLAB %s: serverlog failed: %v", ver, res.Err)
		}
		var id int
		_ = store.QueryRow(ctx, `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, name).Scan(&id)
		var plansN, plansHeld, eventsN, eventsHeld int64
		_ = store.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE strpos(row_to_json(p)::text, 'pgvplanlab') > 0)
		  FROM pgvigil.plans p WHERE p.instance_id = $1`, id).Scan(&plansN, &plansHeld)
		_ = store.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE strpos(row_to_json(e)::text, 'pgvplanlab') > 0)
		  FROM pgvigil.log_events e WHERE e.instance_id = $1`, id).Scan(&eventsN, &eventsHeld)
		t.Logf("PLANLAB %s: %d plans and %d log events stored; %d and %d hold a value", ver, plansN, eventsN, plansHeld, eventsHeld)
		if plansHeld != 0 || eventsHeld != 0 {
			t.Errorf("PLANLAB %s: red - a stored plan or log event holds a bound value", ver)
		}
		if plansN == 0 {
			t.Errorf("PLANLAB %s: no plan stored: the row cannot show the mask's work", ver)
		}
		if id != 0 {
			_, _ = store.Exec(ctx, `DELETE FROM pgvigil.plans WHERE instance_id = $1`, id)
			_, _ = store.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id)
			dropStored(ctx, store, id)
		}
	}
}

// planJSONAround is the JSON document of the auto_explain line around offset at in a server log: from the line's
// first '{' to the matching '}' (no string in the document holds a brace that is not its own: a probe's reading).
func planJSONAround(logText string, at int) string {
	start := strings.LastIndex(logText[:at], "plan:")
	if start < 0 {
		return ""
	}
	open := strings.Index(logText[start:], "{")
	if open < 0 {
		return ""
	}
	depth := 0
	for i := start + open; i < len(logText); i++ {
		switch logText[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return logText[start+open : i+1]
			}
		}
	}
	return logText[start+open:]
}
