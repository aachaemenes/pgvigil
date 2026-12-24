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

// TestLogReadersReadTheRowsWriter (PGVIGIL_REPO_DSN; skipped without it): one session's lines stored while the instance
// stood under full, read by each reader of the stored log events as the instance moved to normalized reads them:
//   - the Corruption tab: a damaged page's message and detail show the road's form of its first line, never its
//     CONTEXT; an application's RAISE EXCEPTION in a damaged page's words shows none of its words;
//   - the Logs groups page: an application's RAISE WARNING groups under the cut mark, never its words;
//   - the Logs page's events: a session's VACUUM (SKIP_LOCKED) WARNING shows its form, read with the row's writer;
//   - the IO page's checkpoint log: a session's RAISE LOG of a checkpoint start shows the server's flags only.
func TestLogReadersReadTheRowsWriter(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	red := func(f string, a ...any) { t.Helper(); t.Errorf("LOGROWS: red - "+f, a...) }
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
	ts := at.Format("2006-01-02 15:04:05") + " UTC:"
	const ck = "checkpoint complete: wrote 3 buffers (0.0%); 0 WAL file(s) added, 0 removed, 1 recycled; write=0.302 s, " +
		"sync=0.002 s, total=0.313 s; sync files=2, longest=0.001 s, average=0.001 s; distance=16384 kB, estimate=16384 kB"
	var b strings.Builder
	for _, l := range []string{
		`10.0.0.5(40022):app@shop:[6103]:ERROR:  invalid page in block 7 of relation base/16384/16385`,
		`10.0.0.5(40022):app@shop:[6103]:CONTEXT:  while scanning block 7 of relation "public.salaries"`,
		`10.0.0.5(40023):app@shop:[6104]:ERROR:  invalid page in block 1 of relation Jane Roe`,
		`10.0.0.5(40024):app@shop:[6105]:WARNING:  Customer Jane Roe closed her account`,
		`10.0.0.5(40025):app@shop:[6106]:WARNING:  skipping vacuum of "salaries_2026" --- lock not available`,
		`10.0.0.5(40026):app@shop:[6107]:LOG:  checkpoint starting: immediate Jane Roe`,
		`10.0.0.5(40026):app@shop:[6107]:LOG:  ` + ck,
	} {
		b.WriteString(ts + l + "\n")
	}
	parsed, err := logparse.ParseIn(strings.NewReader(b.String()), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	id, err := rp.EnsureInstance(ctx, fmt.Sprintf("pgv-t-logrows-%d", time.Now().UnixNano()%1000000000), "rds", "18.0", 180000, false, nil)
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
	from, to := at.Add(-time.Hour), at.Add(time.Hour)
	// words: the first of the words that any column of the row holds, else ""
	words := func(m map[string]any, ws ...string) string {
		for _, v := range m {
			for _, w := range ws {
				if v != nil && strings.Contains(fmt.Sprint(v), w) {
					return w
				}
			}
		}
		return ""
	}

	// the Corruption tab
	var damaged []string
	n := 0
	readRows(ctx, t, pool, sqlCorruptionEvents, []any{id}, func(m map[string]any) {
		n++
		if w := words(m, "Jane Roe", "salaries"); w != "" {
			red("the Corruption tab under normalized: a row carries %q: %v", w, m)
		}
		for k, v := range m {
			if strings.HasPrefix(k, "message") && v != nil {
				damaged = append(damaged, fmt.Sprint(v))
			}
		}
	}, "normalized", id)
	if n != 2 {
		red("the Corruption tab read %d rows, want the damaged page and the RAISE EXCEPTION", n)
	}
	if !strings.Contains(strings.Join(damaged, " | "), "invalid page in block 7 of relation base/16384/16385") {
		red("the Corruption tab under normalized: the damaged page's message %q lacks its form", damaged)
	}

	// the Logs groups page
	g := 0
	readRows(ctx, t, pool, sqlLogGroups, []any{id, from, to, logGroupMessageKinds, nil, false, []int32{}}, func(m map[string]any) {
		g++
		if w := words(m, "Jane Roe", "Customer"); w != "" {
			red("the Logs groups under normalized: a group carries %q: %v", w, m)
		}
	}, "normalized", id)
	if g == 0 {
		red("the Logs groups read no group")
	}

	// the Logs page's events: the read rule gives the columns their names back ("kind@logkind" is "kind", as the page
	// receives it), so the row reads them by those names
	skip := false
	readKinds := map[string]int{}
	readRows(ctx, t, pool, sqlLogEvents, []any{id, from, to, nil, false, []int32{}}, func(m map[string]any) {
		readKinds[fmt.Sprint(m["kind"])]++
		if m["kind"] == "vacuum_skipped" {
			skip = true
			if d := m["detail"]; d != `skipping vacuum of "<relation>" --- lock not available` {
				red("the Logs page under normalized: the session's skip reads %v, want its form", d)
			}
		}
	}, "normalized", id)
	if !skip {
		red("the Logs page read no skipped vacuum")
		// where the skip was lost: the parser's events, then the stored rows, then the page's read
		parsedKinds := map[string]int{}
		for _, p := range parsed {
			parsedKinds[string(p.Kind)]++
		}
		t.Logf("LOGROWS: parsed kinds %s", tally(parsedKinds))
		stored := map[string]int{}
		readRows(ctx, t, pool, `SELECT kind || '/' || coalesce(level, '-') || '/' || coalesce(pid::text, '-') AS k
  FROM pgvigil.log_events WHERE instance_id = $1`, []any{id}, func(m map[string]any) {
			stored[fmt.Sprint(m["k"])]++
		})
		t.Logf("LOGROWS: stored kind/level/pid %s", tally(stored))
		t.Logf("LOGROWS: the page read kinds %s", tally(readKinds))
	}

	// the IO page's checkpoint log: under full the stored flags, then under normalized the server's words only
	ckFull := ""
	readRows(ctx, t, pool, sqlIOCheckpointLog, []any{id, from, to}, func(m map[string]any) {
		for k, v := range m {
			if strings.HasPrefix(k, "flags") {
				ckFull = fmt.Sprint(v)
			}
		}
	}, "full", id)
	if !strings.Contains(ckFull, "Jane Roe") {
		red("the IO page under full: the checkpoint's flags %q, want the stored words (the row's premise)", ckFull)
	}
	readRows(ctx, t, pool, sqlIOCheckpointLog, []any{id, from, to}, func(m map[string]any) {
		if w := words(m, "Jane Roe"); w != "" {
			red("the IO page under normalized: the checkpoint carries %q: %v", w, m)
		}
	}, "normalized", id)
}
