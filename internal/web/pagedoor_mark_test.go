package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// A page instance whose credential carries a password's tail - a SQL Server password written with a ';' as it is, a
// PostgreSQL keyword password written with a space as it is - with a mark (W0mark) as a key, as a fedauth value and as
// a known key's value: its door's refusal reaches the custom reports' and Community tools' replies (the run's error),
// the service's log and, with PGVIGIL_REPO_TEST_DSN, the run's audit row (custom_report_log's detail, written through
// auditRun as the two pages write it); none holds the mark.
func TestPageDoorRefusalHoldsNoMark(t *testing.T) {
	file, c := fileSet()
	marked := []struct{ name, engine, dsn string }{
		{"ms-key", config.EngineSQLServer, "server=b;user id=r;password=Ab3;W0mark=1;database=d"},
		{"ms-krb", config.EngineSQLServer, "server=b;user id=r;password=Ab3;krb5-W0mark=1;database=d"},
		{"ms-fed", config.EngineSQLServer, "server=b;user id=r;password=Ab3;fedauth=W0mark;database=d"},
		{"ms-val", config.EngineSQLServer, "server=b;user id=r;password=Ab3;workstation id=W0mark;database=d"},
		{"pg-key", config.EnginePostgres, "host=b user=r password=Ab3 W0mark=1 dbname=d"},
		{"pg-val", config.EnginePostgres, "host=b user=r password=Ab3 application_name=W0mark dbname=d"},
	}
	var page []config.PageInstance
	for _, m := range marked {
		auth := "password"
		if m.engine == config.EngineSQLServer {
			auth = "sql"
		}
		page = append(page, config.PageInstance{Name: m.name, Engine: m.engine, DSNRef: credFile(t, m.dsn), Auth: auth})
	}
	ds := build(file, nil, c, page, 9)
	var logBuf bytes.Buffer
	s := &Server{log: slog.New(slog.NewTextHandler(&logBuf, nil))}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	noMark := func(label, got string) {
		t.Helper()
		if strings.Contains(strings.ToLower(got), "w0mark") || strings.Contains(got, "Ab3") {
			t.Errorf("%s: holds the password's part: %q", label, got)
		}
	}
	tools := map[string]*communityTool{config.EngineSQLServer: findTool("sp_Blitz"), config.EnginePostgres: findTool("pg_settings_changed")}
	user := fmt.Sprintf("u-mark-%d", time.Now().UnixNano()%1000000000)
	var rows []map[string]any
	for _, m := range marked {
		_, _, no := ds.readLogin(m.engine, m.name)
		t.Logf("%s: the door's refusal: %q", m.name, no.Why)
		if no.Why == "" {
			t.Errorf("%s: the door opened", m.name)
			continue
		}
		noMark(m.name+": the door's refusal", no.Why)
		// custom reports: the run on the instance, refused before anything is sent, as the page's reply carries it
		run := s.runOnInstance(ctx, ds, &reportDef{}, runTarget{name: m.name, engine: m.engine}, "SELECT 1", nil, time.Time{}, time.Time{}, time.Second)
		b, _ := json.Marshal(run)
		noMark(m.name+": the custom reports reply", string(b))
		if run.Outcome != "refused" {
			t.Errorf("%s: the report's run %q, want refused", m.name, run.Outcome)
		}
		rows = append(rows, run.audit(map[string]any{"op": "run", "ui_user": user, "client": "test", "report_name": "mark",
			"instance": run.Instance, "outcome": run.Outcome, "detail": run.Error, "rows": run.Rows, "duration_ms": run.DurationMS, "statement": run.Statement}))
		// Community tools: a tool of the instance's engine
		tool := tools[m.engine]
		if tool == nil {
			t.Fatalf("no community tool for %s", m.engine)
		}
		crun, _, refused := communityExec(ctx, tool, &communityBody{Tool: tool.ID, TimeoutSecs: 5}, m.name, "", no,
			instanceRun{Instance: m.name, Engine: m.engine, DoorGen: ds.Gen}, user, "test")
		if refused != nil {
			t.Errorf("%s: the community run was refused for its body (%v), not its door", m.name, refused.err)
			continue
		}
		b, _ = json.Marshal(crun)
		noMark(m.name+": the Community tools reply", string(b))
		rows = append(rows, crun.audit(map[string]any{"op": "community_run", "ui_user": user, "client": "test", "tool": tool.ID,
			"instance": m.name, "outcome": crun.Outcome, "detail": crun.Error, "rows": crun.Rows, "duration_ms": crun.DurationMS}))
	}
	noMark("the service's log", logBuf.String())

	dsn := os.Getenv("PGVIGIL_REPO_TEST_DSN")
	if dsn == "" {
		t.Log("PGVIGIL_REPO_TEST_DSN is not set: the audit rows are not written (the replies and the log are read)")
		return
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM pgvigil.custom_report_log WHERE ui_user = $1`, user)
	})
	s.actions = &Actions{audit: pool}
	for _, row := range rows {
		if err := s.auditRun(ctx, row); err != nil {
			t.Fatalf("the audit row of %v: %v", row["instance"], err)
		}
	}
	got, err := pool.Query(ctx, `SELECT instance, op, coalesce(detail, '') FROM pgvigil.custom_report_log WHERE ui_user = $1`, user)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for got.Next() {
		var inst, op, detail string
		if err := got.Scan(&inst, &op, &detail); err != nil {
			t.Fatal(err)
		}
		n++
		noMark(inst+": the stored "+op+" row's detail", detail)
		if detail == "" {
			t.Errorf("%s: the stored %s row has no detail", inst, op)
		}
	}
	if err := got.Err(); err != nil {
		t.Fatal(err)
	}
	if n != len(rows) {
		t.Errorf("custom_report_log holds %d rows of the run, want %d", n, len(rows))
	}
	noMark("the service's log", logBuf.String())
	t.Logf("%d audit rows read back from custom_report_log", n)
}
