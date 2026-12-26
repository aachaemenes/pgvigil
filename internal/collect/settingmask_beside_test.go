package collect

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestServerWordsBesideASetting: the server's own words beside a statement that sets a covered setting keep no value
// of it - a log event's message and detail, its key, a pg_cron run's message, a pgAgent step's output, a pgaudit entry's
// parameters and key - and under mask_settings off every one is as read.
func TestServerWordsBesideASetting(t *testing.T) {
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	event := func(msg, stmt string, more ...string) Row {
		return LogEventRow(logparse.Event{Kind: logparse.Error, At: at, Level: "ERROR", Message: msg, Key: "12:00 ERROR " + msg,
			Statement: stmt, Detail: strings.Join(append([]string{msg}, more...), "\n")}, "f", "s")
	}
	const set = `SELECT set_config('app.api_token', 'Bs1v', false)::int`
	cases := []struct {
		name, value string
		row         func() Row
		keep        []string // words the masked row still shows
	}{
		{"a cast's message", "Bs1v", func() Row { return event(`invalid input syntax for type integer: "Bs1v"`, set) }, []string{"invalid input syntax for type integer"}},
		{"a syntax error at a word of the value", "Bs2v", func() Row { return event(`syntax error at or near "Bs2v"`, `SET app.api_token = 'x' Bs2v`) }, []string{"syntax error"}},
		{"a bound value, plain in shape", "bs3v", func() Row {
			return event(`invalid input syntax for type integer: "bs3v"`, `SELECT set_config($1, $2, false)::int`)
		}, []string{"type integer"}},
		{"a DETAIL that prints a row", "Bs4v", func() Row {
			return event(`null value in column "note" of relation "cfg" violates not-null constraint`, `UPDATE cfg SET api_key = 'Bs4v', note = NULL`, "DETAIL: Failing row contains (1, Bs4v, null).")
		}, []string{"violates not-null constraint"}},
		{"a value printed with no quotes", "Bs5v", func() Row {
			return event(`refused: Bs5v is too short`, `SELECT check_it(), set_config('app.api_token', 'Bs5v', false)`)
		}, []string{"is too short"}},
		{"a setting's name stays", "Bs6v", func() Row {
			return event(`permission denied to set parameter "app.api_token"`, `SET app.api_token = 'Bs6v'`)
		}, []string{`"app.api_token"`}},
		{"a pg_cron run's message", "Bs7v", func() Row {
			return Row{"kind": "run", "scheduler": "pg_cron", "command": strings.ReplaceAll(set, "Bs1v", "Bs7v"), "return_message": `ERROR:  invalid input syntax for type integer: "Bs7v"`}
		}, nil},
		{"a pgAgent run's message", "Bs8v", func() Row {
			return Row{"kind": "run", "scheduler": "pgagent", "step_code": strings.ReplaceAll(set, "Bs1v", "Bs8v"), "return_message": `ERROR:  invalid input syntax for type integer: "Bs8v"`}
		}, nil},
		{"a pgAgent step's output", "Bs9v", func() Row {
			return Row{"step_log_id": int64(1), "step_code": strings.ReplaceAll(set, "Bs1v", "Bs9v"), "output": `ERROR:  invalid input syntax for type integer: "Bs9v"`}
		}, nil},
		{"a pgaudit entry's parameters", "Bs10v", func() Row {
			a := newAuditAgg(true, true)
			a.add("src", "part", logparse.AuditEntry{At: at, Type: "SESSION", Class: "DDL", Command: "DO", Statement: "SELECT exec_sql($1)", Parameters: `'SET app.api_token = ''Bs10v'''`, Key: "k Bs10v", Rows: -1})
			if len(a.events) != 1 {
				t.Fatalf("BESIDE: %d audit rows", len(a.events))
			}
			return a.events[0]
		}, []string{"exec_sql"}},
		{"a value of a dollar quote, printed with no quotes", "Bs11v", func() Row {
			return event(`refused: Bs11v is too short`, `SELECT check_it(), set_config('app.api_token', $$Bs11v$$, false)`)
		}, []string{"is too short"}},
		{"a pgaudit entry whose parameter binds the call", "Bs12v", func() Row {
			a := newAuditAgg(true, true)
			a.add("src", "part", logparse.AuditEntry{At: at, Type: "SESSION", Class: "DDL", Command: "DO", Statement: "SELECT exec_sql($1)", Parameters: `'SELECT set_config($1, $2, false)', 'app.api_token', 'Bs12v'`, Key: "k Bs12v", Rows: -1})
			return a.events[0]
		}, []string{"exec_sql"}},
	}
	for _, c := range cases {
		on, off := c.row(), c.row()
		plain := c.row()
		applySettingsMask([]Row{on}, "on")
		applySettingsMask([]Row{off}, "off")
		got := fmt.Sprint(on)
		if strings.Contains(got, c.value) {
			t.Errorf("BESIDE %s: red - the row keeps %q: %s", c.name, c.value, got)
		}
		for _, k := range c.keep {
			if !strings.Contains(got, k) {
				t.Errorf("BESIDE %s: red - the row lost %q: %s", c.name, k, got)
			}
		}
		if _, has := on["event_key"]; has && on["event_key"] == off["event_key"] && !strings.Contains(c.name, "name stays") {
			t.Errorf("BESIDE %s: red - the key is the plain line's: %v", c.name, on["event_key"])
		}
		for _, k := range []string{"message", "detail", "return_message", "output", "parameters"} {
			if off[k] != plain[k] {
				t.Errorf("BESIDE %s: red - off changed %s: %q to %q", c.name, k, plain[k], off[k])
			}
		}
		for _, r := range []Row{on, off} {
			if _, has := r["step_code"]; has {
				t.Errorf("BESIDE %s: red - the step's code leaves the collector", c.name)
			}
		}
		again := Row{}
		for k, v := range on {
			again[k] = v
		}
		applySettingsMask([]Row{again}, "on")
		if fmt.Sprint(again) != got {
			t.Errorf("BESIDE %s: red - a second pass changed the row: %s -> %v", c.name, got, again)
		}
	}
	// a statement that sets nothing covered: its message and detail as read
	r := event(`null value in column "note"`, `UPDATE t SET a = 'x'`, "DETAIL: Failing row contains (1, x).")
	was := fmt.Sprint(r)
	applySettingsMask([]Row{r}, "on")
	if fmt.Sprint(r) != was {
		t.Errorf("BESIDE plain: red - an event beside no setting changed: %v", r)
	}
}

// TestDDLCaptureSetsAName: the DDL capture's rule, read by the server's own regular expressions, holds every text that
// sets a covered setting's name and none of the ordinary DDL that only holds a word of one.
func TestDDLCaptureSetsAName(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = "postgres"
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	texts := map[string]bool{
		`SET app.api_token = 'v'; CREATE TABLE t (a int)`:                                                                              true,
		`ALTER ROLE app SET app.signing_key TO 'v'`:                                                                                    true,
		`SET LOCAL "app"."Api Key" = 'v'; CREATE TABLE t (a int)`:                                                                      true,
		`SET"app.api_token"='v'; CREATE TABLE t (a int)`:                                                                               true,
		`SET /* why */ app.api_token = 'v'; CREATE TABLE t (a int)`:                                                                    true,
		"SET -- why\napp.api_token = 'v'; CREATE TABLE t (a int)":                                                                      true,
		`ALTER SYSTEM SET archive_command = 'curl -u u:v'`:                                                                             true,
		`UPDATE cfg SET a = 1, api_key = 'v'; CREATE TABLE t (a int)`:                                                                  true,
		`UPDATE cfg SET api_keys[1] = 'v'; CREATE TABLE t (a int)`:                                                                     true,
		`SET U&"app.api_t\006Fken" = 'v'; CREATE TABLE t (a int)`:                                                                      true,
		`SELECT set_config('app.api_token', 'v', false); CREATE TABLE t (a int)`:                                                       true,
		`SELECT set_config('app.' || 'x', 'v', false); CREATE TABLE t (a int)`:                                                         true,
		`SELECT set_config(n, 'v', false) FROM names; CREATE TABLE t (a int)`:                                                          true,
		"SET /* a * b */ app.api_token = 'v'; CREATE TABLE t (a int)":                                                                  true,
		"SET -- why\rapp.api_token = 'v'; CREATE TABLE t (a int)":                                                                      true,
		`UPDATE cfg SET (a, api_token) = ('x', 'v'); CREATE TABLE t (a int)`:                                                           true,
		`UPDATE cfg SET a = 1, (b, api_token) = ('x', 'v'); CREATE TABLE t (a int)`:                                                    true,
		`UPDATE cfg SET api_tokens['a=b'] = 'v'; CREATE TABLE t (a int)`:                                                               true,
		`UPDATE cfg SET a[1].api_token = 'v'; CREATE TABLE t (a int)`:                                                                  true,
		`SELECT U&"set_c\006Fnfig"('app.api_token', 'v', false); CREATE TABLE t (a int)`:                                               true,
		`SET app.U&"api_t\006Fken" = 'v'; CREATE TABLE t (a int)`:                                                                      true,
		`SET "a""api_token" = 'v'; CREATE TABLE t (a int)`:                                                                             true,
		`CREATE VIEW v AS SELECT * FROM t WHERE setting_key = 1`:                                                                       false,
		`ALTER TABLE t RENAME COLUMN set_key TO old_key`:                                                                               false,
		`CREATE TABLE asset_config (id int PRIMARY KEY)`:                                                                               false,
		`CREATE FUNCTION reset_config() RETURNS void LANGUAGE sql AS $$ SELECT 1 $$`:                                                   false,
		`GRANT EXECUTE ON FUNCTION pg_catalog.set_config(text, text, boolean) TO app`:                                                  false,
		`CREATE FUNCTION f(x int) RETURNS boolean LANGUAGE sql SET search_path = public AS $$ SELECT active, key_id = x FROM items $$`: false,
		`CREATE TABLE child (p int REFERENCES p ON DELETE SET NULL); GRANT reader, api_key_viewer TO app`:                              false,
		`CREATE FUNCTION f() RETURNS void LANGUAGE sql SET app.command_timeout = '5s' AS $$ SELECT 1 $$`:                               false,
		`CREATE TABLE t (id int PRIMARY KEY, token text)`:                                                                              false,
		`ALTER TABLE t ALTER c SET DEFAULT 'x', ADD PRIMARY KEY (id)`:                                                                  false,
		`SELECT set_config('search_path', '', false); CREATE TABLE t (id int PRIMARY KEY)`:                                             false,
		`CREATE FUNCTION f() RETURNS int LANGUAGE sql SET search_path = a, b AS $$SELECT key FROM t$$`:                                 false,
		`CREATE INDEX i ON t (token) WITH (fillfactor = 70)`:                                                                           false,
		`ALTER TABLE t ADD CONSTRAINT k FOREIGN KEY (a) REFERENCES u ON DELETE SET NULL`:                                               false,
	}
	for s, want := range texts {
		var got bool
		if err := c.QueryRow(ctx, `SELECT $1::text ~* `+sqlLit(ddlCaptureWordsRE), s).Scan(&got); err != nil {
			t.Fatalf("DDLSETS: %v", err)
		}
		if got != want {
			t.Errorf("DDLSETS: red - withheld %v, want %v: %q", got, want, s)
		}
	}
	// a long text costs no more than the capture may wait
	long := strings.Repeat("INSERT INTO t VALUES (1, 'set key'); ", 300)[:10000]
	at := time.Now()
	var got bool
	if err := c.QueryRow(ctx, `SELECT $1::text ~* `+sqlLit(ddlCaptureWordsRE), long).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(at); d > 500*time.Millisecond {
		t.Errorf("DDLSETS: red - the rule took %s over 10,000 characters", d)
	} else {
		t.Logf("DDLSETS: %s over 10,000 characters", d)
	}
}
