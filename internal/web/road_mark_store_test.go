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

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestRoadMarkStoredAndRead (PGVIGIL_REPO_DSN, migrated here; skipped without it): an autovacuum worker's cancel - a
// sentence only a process with no client session writes - stored by the collector's own rows for two instances, one
// captured under normalized and one under full, each then read through the Logs page's route (GET /api/logs, part
// events, kind autovacuum_cancel) while its instance stands under normalized:
//   - the one captured under normalized is marked (log_events.road_stored, 0760) and its detail reads as the capture's
//     form, 'canceling autovacuum task';
//   - the one captured under full carries no mark, and read after its instance moved to normalized it is read with the
//     writer its row stored (its level, its pid, no session): an autovacuum worker writes that sentence, so it shows it -
//     never the table its CONTEXT line names;
//   - the same row with no level (stored before 0079) has no writer at hand: a doubt cuts, and it shows no detail.
func TestRoadMarkStoredAndRead(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	red := func(f string, a ...any) { t.Errorf("ROADMARKSTORE: red - "+f, a...) }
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
	ts := at.Format("2006-01-02 15:04:05") + " UTC"
	batch := ts + "::@:[7001]:ERROR:  canceling autovacuum task\n" +
		ts + "::@:[7001]:CONTEXT:  automatic vacuum of table \"payroll.public.salaries\"\n"
	parsed, err := logparse.ParseIn(strings.NewReader(batch), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || parsed[0].Kind != logparse.Kind("autovacuum_cancel") {
		t.Fatalf("the batch parsed to %d events (%v), want one autovacuum_cancel", len(parsed), parsed)
	}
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
	for _, m := range []string{"normalized", "full"} {
		name := fmt.Sprintf("pgv-t-roadmark-%s-%d", m, stamp)
		id, err := rp.EnsureInstance(ctx, name, "rds", "18.0", 180000, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids[m] = id
		qt[name] = "normalized" // the setting at the read: the 'full' instance has moved to normalized since
		rows := []collect.Row{collect.LogEventRow(parsed[0], "cloudwatch:/g", "pg18")}
		collect.ApplyTextPolicy(rows, m, config.EnginePostgres)
		rows = append(rows, collect.Row{"kind": "cursor", "source": "cloudwatch:/g", "read_from": at.Add(-time.Minute), "read_to": at.Add(time.Minute)})
		if err := rp.Import(ctx, id, "logs", time.Now(), rows); err != nil {
			t.Fatalf("%s: import_logs: %v", m, err)
		}
	}
	s := &Server{pool: pool, log: discardLog()}
	s.SetPlans(PlansConfig{QueryText: qt, DefaultQueryText: "full"})
	defer plansConfigs.Delete(s.self())
	detail := func(id int) []any {
		t.Helper()
		q := url.Values{"instance": {fmt.Sprint(id)}, "kind": {"autovacuum_cancel"},
			"from": {at.Add(-time.Hour).Format(time.RFC3339)}, "to": {at.Add(time.Hour).Format(time.RFC3339)}}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/logs?"+q.Encode(), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("/api/logs: status %d: %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		part, _ := out["events"].(map[string]any)
		cols, _ := part["columns"].([]any)
		di := -1
		for i, c := range cols {
			if c == "detail" {
				di = i
			}
			if c == "@logroad" || c == "logroad" {
				red("the reply carries the mark column %q", c)
			}
		}
		if di < 0 {
			t.Fatalf("events: no detail column in %v", cols)
		}
		var vals []any
		rs, _ := part["rows"].([]any)
		for _, r := range rs {
			v, _ := r.([]any)
			vals = append(vals, v[di])
		}
		return vals
	}
	if got := detail(ids["normalized"]); len(got) != 1 || got[0] != "canceling autovacuum task" {
		red("captured under normalized, read under normalized: detail %v, want the capture's form", got)
	}
	got := detail(ids["full"])
	if len(got) != 1 || got[0] != "canceling autovacuum task" {
		red("captured under full, read after the move to normalized: detail %v, want its writer's sentence", got)
	}
	for _, v := range got {
		if s, _ := v.(string); strings.Contains(s, "salaries") {
			red("captured under full, read under normalized: the table's name stands: %q", s)
		}
	}
	// the same row as a store before 0079 holds it: no level, so no writer at hand
	tag, err := pool.Exec(ctx, `UPDATE pgvigil.log_events SET level = NULL WHERE instance_id = $1`, ids["full"])
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("the level taken off %d rows, want 1", tag.RowsAffected())
	}
	if got := detail(ids["full"]); len(got) != 1 || got[0] != nil {
		red("captured under full with no level, read after the move to normalized: detail %v, want none", got)
	}
	// the mark as stored, read last (a store before 0760 has no such column)
	for m, want := range map[string]any{"normalized": true, "full": nil} {
		var got *bool
		if err := pool.QueryRow(ctx, `SELECT road_stored FROM pgvigil.log_events WHERE instance_id = $1`, ids[m]).Scan(&got); err != nil {
			t.Fatalf("%s: road_stored: %v", m, err)
		}
		if (want == nil) != (got == nil) || (got != nil && !*got) {
			red("captured under %s: road_stored %v, want %v", m, got, want)
		}
	}
}
