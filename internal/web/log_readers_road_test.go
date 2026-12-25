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

// readersBatch is a PostgreSQL 18 server's own lines, as the parser's recorded logs hold them (logparse/testdata,
// pganalyze-pg18.log L4-5 and aurora.log L10-16), each line's time set to at: a temporary file of 1 GiB at a path of
// the data directory with its statement, and a deadlock of two processes with its detail, hint and statement.
func readersBatch(at time.Time) string {
	ts := at.UTC().Format("2006-01-02 15:04:05") + " UTC"
	lines := []string{
		`10.0.0.5(40022):app@shop:[6103]:LOG:  temporary file: path "base/pgsql_tmp/pgsql_tmp6103.0", size 1073741824`,
		`10.0.0.5(40022):app@shop:[6103]:STATEMENT:  select * from orders where total > 100 order by placed_at`,
		`10.0.0.6(40000):app@shop:[2001]:ERROR:  deadlock detected`,
		`10.0.0.6(40000):app@shop:[2001]:DETAIL:  Process 2001 waits for ShareLock on transaction 777; blocked by process 2002.`,
		"\tProcess 2002 waits for ShareLock on transaction 778; blocked by process 2001.",
		"\tProcess 2001: update orders set x = 1 where id = 1",
		"\tProcess 2002: update orders set x = 2 where id = 2",
		`10.0.0.6(40000):app@shop:[2001]:HINT:  See server log for query details.`,
		`10.0.0.6(40000):app@shop:[2001]:STATEMENT:  update orders set x = 1 where id = 1`,
	}
	var b strings.Builder
	for _, l := range lines {
		if !strings.HasPrefix(l, "\t") {
			b.WriteString(ts + ":")
		}
		b.WriteString(l + "\n")
	}
	return b.String()
}

// TestLogReadersReadUnderEverySetting (PGVIGIL_REPO_DSN, migrated here; skipped without it): the two readers of the
// stored log events in this package read under normalized and none what they read under full, from the collector's own
// rows - the batch parsed with logparse.ParseIn, each event made a row by collect.LogEventRow, the text policy applied
// for the instance's setting, the payload's cursor row beside them, then the repository's import - each reader asked
// through its own route with the instance's setting:
//   - the Logs page's temporary files (GET /api/logs/groups, part temp_files): each file's size and path;
//   - the Deadlocks page (GET /api/pg/deadlocks): the number of processes, the lock modes and each process's pid, the
//     lock it waits for, its mode and the process that blocks it. The statements follow the statement-text setting
//     and are not compared.
//
// The payload's form row is the collector's alone; this tree's import does not read it.
func TestLogReadersReadUnderEverySetting(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	red := func(f string, a ...any) { t.Errorf("LOGREADERS: red - "+f, a...) }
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
	parsed, err := logparse.ParseIn(strings.NewReader(readersBatch(at)), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) < 2 {
		t.Fatalf("the batch parsed to %d events, want the temporary file and the deadlock", len(parsed))
	}
	modes := []string{"full", "normalized", "none"}
	stamp := time.Now().UnixNano() % 1000000000
	ids := map[string]int{}
	names := map[string]string{}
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
		name := fmt.Sprintf("pgv-t-logreaders-%s-%d", m, stamp)
		id, err := rp.EnsureInstance(ctx, name, "rds", "18.0", 180000, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids[m], names[m] = id, name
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
	qt := map[string]string{}
	for m, n := range names {
		qt[n] = m
	}
	s := &Server{pool: pool, log: discardLog()}
	s.SetPlans(PlansConfig{QueryText: qt, DefaultQueryText: "full"})
	defer plansConfigs.Delete(s.self())
	get := func(path string, id int) map[string]any {
		t.Helper()
		q := url.Values{"instance": {fmt.Sprint(id)}, "from": {at.Add(-time.Hour).Format(time.RFC3339)}, "to": {at.Add(time.Hour).Format(time.RFC3339)}}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?"+q.Encode(), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", path, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return out
	}

	// the temporary files: each file's size and path, in the reply's order
	tempFiles := func(id int) []string {
		part, _ := get("/api/logs/groups", id)["temp_files"].(map[string]any)
		cols, _ := part["columns"].([]any)
		size, path := -1, -1
		for i, c := range cols {
			switch c {
			case "size_bytes":
				size = i
			case "path":
				path = i
			}
		}
		if size < 0 || path < 0 {
			t.Fatalf("temp_files: no size_bytes or path column in %v", cols)
		}
		var out []string
		rs, _ := part["rows"].([]any)
		for _, r := range rs {
			v, _ := r.([]any)
			out = append(out, fmt.Sprintf("size %v path %v", v[size], v[path]))
		}
		return out
	}
	// the deadlocks: the number of processes, the lock modes and each process's lock graph, in the reply's order
	deadlocks := func(id int) []string {
		evs, _ := get("/api/pg/deadlocks", id)["deadlocks"].([]any)
		var out []string
		for _, e := range evs {
			ev, _ := e.(map[string]any)
			line := fmt.Sprintf("parsed %v processes %v modes %v:", ev["parsed"], ev["process_count"], ev["lock_modes"])
			procs, _ := ev["processes"].([]any)
			for _, p := range procs {
				pr, _ := p.(map[string]any)
				line += fmt.Sprintf(" [pid %v waits %v on %v blocked by %v]", pr["spid"], pr["waits_mode"], pr["waits_on"], pr["blocked_by"])
			}
			out = append(out, line)
		}
		return out
	}
	for _, rd := range []struct {
		name string
		read func(int) []string
	}{{"temporary files", tempFiles}, {"deadlocks", deadlocks}} {
		want := rd.read(ids["full"])
		if len(want) == 0 {
			t.Fatalf("%s: nothing read under full", rd.name)
		}
		for _, m := range modes[1:] {
			if got := rd.read(ids[m]); strings.Join(got, "\n") != strings.Join(want, "\n") {
				red("%s under %s read %q, under full %q", rd.name, m, got, want)
			}
		}
	}
}
