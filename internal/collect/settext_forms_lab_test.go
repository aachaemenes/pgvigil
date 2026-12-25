package collect

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// settingTextForms are the forms the gate's second read listed as keeping a covered setting's value, each with %s
// where the value stands.
var settingTextForms = []string{
	"SELECT set_config($$app.api_token$$, '%s', false)",
	"SELECT set_config(U&'app.api_token', '%s', false)",
	`SELECT set_config(E'app.api_t\x6fken', '%s', false)`,
	"SELECT set_config(CAST('app.api_token' AS text), '%s', false)",
	"SELECT set_config(text 'app.api_token', '%s', false)",
	"SELECT set_config(('app.api_token'), '%s', false)",
	"SELECT set_config('app.'\n'api_token', '%s', false)",
	`SET U&"app.api_token" = '%s'`,
	"SET /*t*/ app.api_token = '%s'",
	"SET app.api_token -- c\n= '%s'",
	`SELECT "set_config"('app.api_token', '%s', false)`,
	"SET café.api_token = '%s'",
	"SELECT pg_catalog.set_config('app.api_token', '%s', false)",
	// more head forms the server reads: SET right before a quoted name; a name with a character from U+0080 up
	// that is no letter or digit; UESCAPE with no spaces; a vertical tab as white space; a U&-escaped function name; a
	// dollar tag above U+00FF; a comment inside a head after a literal or a dollar-quoted body that holds a comment
	// opener, once with standard_conforming_strings off (a backslash escapes a quote inside a plain literal)
	`SET"app.api_token"='%s'`,
	`SET LOCAL"app.api_token" = '%s'`,
	`SET SESSION"app.api_token" TO '%s'`,
	"SET app.api_token€ = '%s'",
	"SET café.x = '%s'",
	"SET app.\U0001F511 = '%s'",
	`SET U&"app.api_t!006Fken"UESCAPE'!' = '%s'`,
	"SET\vapp.api_token = '%s'",
	"SELECT set_config\v('app.api_token', '%s', false)",
	"SET app.api_token\v=\v'%s'",
	`SELECT U&"set\005Fconfig"('app.api_token', '%s', false)`,
	"SELECT set_config($тег$app.api_token$тег$, $тег$%s$тег$, false)",
	`SELECT '--'; SET /*c*/ app.api_token = '%s'`,
	`SELECT '/*'; SET /*c*/ app.api_token = '%s'`,
	`SET standard_conforming_strings = off; SELECT 'a\' /* ', 'b'; SET /*c*/ app.api_token = '%s'`,
	`SELECT $$ /* $$; SET /*c*/ app.api_token = '%s'`,
	// a comment inside a head inside a DO body; a line comment ended by a bare carriage return; an UPDATE that sets a
	// covered column inside a column list, and one element of a covered array column (on a temporary table of its own)
	`DO $$ BEGIN PERFORM set_config /* k */ ('app.api_token', '%s', false); END $$`,
	`DO $$ BEGIN SET LOCAL /* k */ app.api_token = '%s'; END $$`,
	"SET -- c\rapp.api_token = '%s'",
	`CREATE TEMP TABLE pgv_cfg (note text, api_key text); UPDATE pgv_cfg SET (note, api_key) = ('n', '%s')`,
	`CREATE TEMP TABLE pgv_cfga (api_keys text[]); UPDATE pgv_cfga SET api_keys[1] = '%s'`,
	// a subscript the head's pattern cannot read: a jsonb key holding '=' (14 and later), and a CASE; a column list
	// whose quoted name holds a parenthesis
	`CREATE TEMP TABLE pgv_cfgj (secrets jsonb); UPDATE pgv_cfgj SET secrets['a=b'] = '"%s"'`,
	`CREATE TEMP TABLE pgv_cfgc (api_keys text[], n int); UPDATE pgv_cfgc SET api_keys[CASE WHEN n = 1 THEN 1 END] = '%s'`,
	`CREATE TEMP TABLE pgv_cfgp (note text, "api(key" text); UPDATE pgv_cfgp SET (note, "api(key") = ('n', '%s')`,
}

// TestSettingTextFormsOnALabServer (PGVIGIL_LAB_PG_DSNS: one superuser DSN per lab server, separated by '|';
// PGVIGIL_REPO_DSN the repository; skipped without either): each form of settingTextForms, its own value, is run on each
// server in a transaction of its own and left idle in it, accepted or refused by the server as printed. For each
// accepted one: the activity text stored through RunOnce under mask_settings on, the log event the reader builds from a
// line holding the form (logEventRow, then the rows' step), and the DDL log's row through the rows' step hold no byte of
// the value.
func TestSettingTextFormsOnALabServer(t *testing.T) {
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
		mon, err := pgx.Connect(ctx, lab)
		if err != nil {
			t.Fatalf("SETFORMS %d: %v", i, err)
		}
		var ver string
		_ = mon.QueryRow(ctx, `SELECT current_setting('server_version')`).Scan(&ver)
		var idle []*pgx.Conn
		accepted := 0
		for f, form := range settingTextForms {
			val := "pgvform" + strconv.Itoa(i) + "x" + strconv.Itoa(f)
			text := fmt.Sprintf(form, val)
			c, err := pgx.Connect(ctx, lab)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Exec(ctx, `BEGIN`); err != nil {
				t.Fatal(err)
			}
			// a form that needs standard_conforming_strings off sends that SET as a statement of its own first: the
			// server lexes a whole query string before any statement of it runs
			if rest, ok := strings.CutPrefix(text, "SET standard_conforming_strings = off; "); ok {
				if _, err := c.Exec(ctx, `SET standard_conforming_strings = off`); err != nil {
					t.Fatal(err)
				}
				text = rest
			}
			if _, err := c.Exec(ctx, text); err != nil {
				t.Logf("SETFORMS %s form %d %q: refused by the server: %v", ver, f, text, err)
				_ = c.Close(ctx)
				continue
			}
			accepted++
			idle = append(idle, c)
			t.Logf("SETFORMS %s form %d %q: accepted", ver, f, text)
			// the log event a reader builds from a slow line holding the form, and the DDL log's row, through the step
			line := time.Now().UTC().Format("2006-01-02 15:04:05") + " UTC:[local]:app@shop:[77]:LOG:  duration: 1.000 ms  statement: " + text + "\n"
			parsed, _ := logparse.ParseIn(strings.NewReader(line), time.UTC)
			rows := []Row{{"kind": "ddl", "statement": text}}
			for _, p := range parsed {
				rows = append(rows, logEventRow(p, "serverlog", "f"))
			}
			applySettingsMask(rows, "on")
			if b := fmt.Sprint(rows); strings.Contains(b, val) {
				t.Errorf("SETFORMS %s form %d: red - the log event or the DDL log keeps the value: %s", ver, f, b)
			}
		}
		name := "setforms-" + strconv.Itoa(i) + "-" + time.Now().UTC().Format("150405.000")
		in := config.Instance{Name: name, DSNRaw: lab, QueryText: "full", MaskSettings: "on"}
		if res := RunOnce(ctx, log, r, in, "activity"); res.Err != nil {
			t.Errorf("SETFORMS %s: activity failed: %v", ver, res.Err)
		}
		var id int
		_ = store.QueryRow(ctx, `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, name).Scan(&id)
		var held, sampled int64
		_ = store.QueryRow(ctx, `SELECT count(*) FILTER (WHERE strpos(q.query, 'pgvform') > 0), count(*)
		  FROM pgvigil.activity_sample a JOIN pgvigil.query_text q USING (query_hash) WHERE a.instance_id = $1`, id).Scan(&held, &sampled)
		t.Logf("SETFORMS %s: %d of %d forms accepted; %d activity rows stored, %d hold a value", ver, accepted, len(settingTextForms), sampled, held)
		if held != 0 {
			t.Errorf("SETFORMS %s: red - %d stored activity texts hold a covered setting's value", ver, held)
		}
		if accepted > 0 && sampled == 0 {
			t.Errorf("SETFORMS %s: no activity row stored: the row cannot show the mask's work", ver)
		}
		if id != 0 {
			_, _ = store.Exec(ctx, `DELETE FROM pgvigil.activity_sample WHERE instance_id = $1`, id)
			dropStored(ctx, store, id)
		}
		for _, c := range idle {
			_, _ = c.Exec(ctx, `ROLLBACK`)
			_ = c.Close(ctx)
		}
		_ = mon.Close(ctx)
	}
}
