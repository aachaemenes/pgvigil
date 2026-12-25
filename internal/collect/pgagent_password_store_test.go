package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/platform"
)

// pgagentStandIn is the part of pgAgent 4's schema the two reads use.
const pgagentStandIn = `CREATE SCHEMA pgagent;
CREATE TABLE pgagent.pga_job (jobid serial PRIMARY KEY, jobname text NOT NULL, jobdesc text NOT NULL DEFAULT '', jobhostagent text NOT NULL DEFAULT '', jobenabled bool NOT NULL DEFAULT true, jobnextrun timestamptz, joblastrun timestamptz);
CREATE TABLE pgagent.pga_schedule (jscid serial PRIMARY KEY, jscjobid int NOT NULL, jscname text NOT NULL, jscenabled bool NOT NULL DEFAULT true, jscstart timestamptz NOT NULL DEFAULT '2026-01-01', jscend timestamptz, jscminutes bool[60] NOT NULL, jschours bool[24] NOT NULL, jscweekdays bool[7] NOT NULL, jscmonthdays bool[32] NOT NULL, jscmonths bool[12] NOT NULL);
CREATE TABLE pgagent.pga_jobstep (jstid serial PRIMARY KEY, jstjobid int NOT NULL, jstname text NOT NULL, jstenabled bool NOT NULL DEFAULT true, jstkind char NOT NULL, jstcode text NOT NULL, jstconnstr text NOT NULL DEFAULT '', jstdbname name NOT NULL DEFAULT '', jstonerror char NOT NULL DEFAULT 'f');
CREATE TABLE pgagent.pga_joblog (jlgid serial PRIMARY KEY, jlgjobid int NOT NULL, jlgstatus char NOT NULL DEFAULT 'r', jlgstart timestamptz NOT NULL DEFAULT now(), jlgduration interval);
CREATE TABLE pgagent.pga_jobsteplog (jslid serial PRIMARY KEY, jsljlgid int NOT NULL, jsljstid int NOT NULL, jslstatus char NOT NULL DEFAULT 'r', jslresult int, jslstart timestamptz NOT NULL DEFAULT now(), jslduration interval, jsloutput text);`

// TestPgAgentTextTakesThePasswordMask (PGVIGIL_REPO_DSN: a superuser; it makes a database of its own and drops it): a
// pgAgent job's steps, runs and step outputs, read by the two collectors, hold no password: an SQL step the server
// refused, whose output quotes the password; a connection string's; a batch step's command line and a value with a
// blank. The batch step keeps its other lines, a plain step's failed output keeps its words, and the fallback read
// gives the constant.
func TestPgAgentTextTakesThePasswordMask(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	adm, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = adm.Close(context.Background()) }()
	db := fmt.Sprintf("pgv_agentpw_%d", os.Getpid())
	if _, err := adm.Exec(ctx, `CREATE DATABASE `+db); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = adm.Exec(context.Background(), `DROP DATABASE IF EXISTS `+db) }()
	own := cfg.Copy()
	own.Database = db
	c, err := pgx.ConnectConfig(ctx, own)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	if _, err := c.Exec(ctx, pgagentStandIn); err != nil {
		t.Fatal(err)
	}
	const batch = "echo start\r\nosql /S srv1 /U sa /P Pw18bat /Q \"SELECT 1\"\r\nmytool \"Server=h;PWD=Pw18 two words;Encrypt=yes\"\r\necho last line"
	steps := []struct{ name, kind, code, conn, output string }{
		{"refused", "s", "ALTER ROLE app PASSWORD Pw18bare", "host=h user=app password=Pw18conn", `ERROR:  syntax error at or near "Pw18bare"`},
		{"batch", "b", batch, "", "login failed: Server=h;User ID=sa;Password=Pw18 out;Encrypt=yes"},
		{"plain", "s", "SELECT app_refresh()", "", `ERROR:  relation "app_queue" does not exist`},
	}
	for i, s := range steps {
		n := i + 1
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO pgagent.pga_job (jobname) VALUES ($1)`, []any{s.name}},
			{`INSERT INTO pgagent.pga_jobstep (jstjobid, jstname, jstkind, jstcode, jstconnstr) VALUES ($1, $2, $3, $4, $5)`, []any{n, s.name, s.kind, s.code, s.conn}},
			{`INSERT INTO pgagent.pga_joblog (jlgjobid, jlgstatus, jlgduration) VALUES ($1, 'f', interval '1 second')`, []any{n}},
			{`INSERT INTO pgagent.pga_jobsteplog (jsljlgid, jsljstid, jslstatus, jslresult, jslduration, jsloutput) VALUES ($1, $1, 'f', 1, interval '1 second', $2)`, []any{n, s.output}},
		} {
			if _, err := c.Exec(ctx, q.sql, q.args...); err != nil {
				t.Fatalf("%s: %v", q.sql, err)
			}
		}
	}
	info := platform.Info{HasPgAgent: true}
	read := func() string {
		jobs, err := jobsCollector{}.Run(ctx, c, info)
		if err != nil {
			t.Fatalf("the jobs read: %v", err)
		}
		out, err := jobStepsCollector{}.Run(ctx, c, info)
		if err != nil {
			t.Fatalf("the step runs' read: %v", err)
		}
		if len(jobs) != 6 || len(out) != 3 {
			t.Fatalf("%d job rows and %d step runs, want 6 and 3", len(jobs), len(out))
		}
		var b strings.Builder
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		for _, r := range append(jobs, out...) {
			if err := e.Encode(r); err != nil {
				t.Fatal(err)
			}
		}
		return b.String()
	}
	got := read()
	for _, v := range []string{"Pw18", "two words", " out;"} {
		if strings.Contains(got, v) {
			t.Errorf("%q stands in the rows:\n%s", v, got)
		}
	}
	for _, v := range []string{"echo start", "echo last line", `/Q \"SELECT 1\"`, "Encrypt=yes", `relation \"app_queue\" does not exist`, "SELECT app_refresh()", "ALTER ROLE app PASSWORD"} {
		if !strings.Contains(got, v) {
			t.Errorf("%q went from the rows:\n%s", v, got)
		}
	}
	maskFailForTest = true
	defer func() { maskFailForTest = false }()
	if got = read(); strings.Contains(got, "Pw18") || !strings.Contains(got, pwNotRead) {
		t.Errorf("the fallback's rows:\n%s", got)
	}
}
