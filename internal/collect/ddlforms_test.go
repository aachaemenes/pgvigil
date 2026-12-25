package collect

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestSchemaDDLReadMasksAPassword: the schema read takes public.pgvigil_ddl_log's statement through the password mask
// (maskSQL), as it takes every other statement text: a row an earlier capture kept whole (its rule lacked passfile and
// sslkey) reaches the repository with no password.
func TestSchemaDDLReadMasksAPassword(t *testing.T) {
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
	admin := cfg.Copy()
	admin.Database = "postgres"
	ac, err := pgx.ConnectConfig(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ac.Close(context.Background()) })
	dbID := pgx.Identifier{fmt.Sprintf("pgv_ddlread_%d", os.Getpid())}.Sanitize()
	_, _ = ac.Exec(ctx, `DROP DATABASE IF EXISTS `+dbID)
	if _, err := ac.Exec(ctx, `CREATE DATABASE `+dbID); err != nil {
		t.Fatalf("DDLREAD: the database: %v", err)
	}
	t.Cleanup(func() { _, _ = ac.Exec(context.Background(), `DROP DATABASE IF EXISTS `+dbID+` WITH (FORCE)`) })
	dc := cfg.Copy()
	dc.Database = strings.Trim(dbID, `"`)
	c, err := pgx.ConnectConfig(ctx, dc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	if _, err := c.Exec(ctx, strings.ReplaceAll(SchemaDDLLogSQL, "<login>", pgx.Identifier{cfg.User}.Sanitize())); err != nil {
		t.Fatalf("DDLREAD: the install: %v", err)
	}
	const kept = "CREATE VIEW app_link AS SELECT 'host=h passfile=/ddlread-hunter2 sslkey=/ddlread-hunter3 port=5432'::text AS c"
	if _, err := c.Exec(ctx, `INSERT INTO public.pgvigil_ddl_log (event, command_tag, statement) VALUES ('ddl_command_end', 'CREATE VIEW', $1)`, kept); err != nil {
		t.Fatal(err)
	}
	rows, _, _, note := schemaDDL(ctx, c, nil)
	n := 0
	for _, r := range rows {
		s, ok := r["statement"].(string)
		if !ok || !strings.HasPrefix(s, "CREATE VIEW app_link") {
			continue
		}
		n++
		if strings.Contains(s, "hunter") {
			t.Errorf("DDLREAD: red - the read keeps the password: %q", s)
		} else {
			t.Logf("DDLREAD: %q", s)
		}
	}
	if n != 1 {
		t.Errorf("DDLREAD: %d rows of the kept statement read (note %q), want 1", n, note)
	}
}

// TestDDLCaptureReadsThePick: the DDL capture keeps no statement beside any word of the password pass's pick, by the
// pick's own list (pwPickWordsSQL), never a narrower one of its own: each word of the pick is a word of the capture's
// rule, and the printed block sends the rule as an E'...' literal, read the same with standard_conforming_strings off.
func TestDDLCaptureReadsThePick(t *testing.T) {
	for _, w := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(pwPickWordsSQL, "("), ")"), "|") {
		if !strings.Contains(ddlCaptureWordsRE, w) {
			t.Errorf("DDLPICK: red - the pick's word %q is not in the capture's rule %q", w, ddlCaptureWordsRE)
		}
	}
	if !strings.Contains(SchemaDDLLogSQL, "OR q ~* "+sqlLit(ddlCaptureWordsRE)+" THEN") || strings.Contains(SchemaDDLLogSQL, "<words>") {
		t.Errorf("DDLPICK: red - the printed block does not send the capture's rule as an E'...' literal")
	}
}

// TestDDLCaptureForms: each form of the password pass's pick (IDENTIFIED, passfile, sslkey, and PASSWORD and sslkey
// with a look-alike letter), sent the way a site could send it - alone, and inside one multi-statement string beside a
// DDL that runs - leaves no password in public.pgvigil_ddl_log. Each send is printed 'landed withheld', 'not reachable'
// (the server refused the string before any DDL ran) or 'no row' (no DDL ran); 'landed unmasked' (the statement kept
// with the password) fails.
func TestDDLCaptureForms(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := cfg.Copy()
	admin.Database = "postgres"
	ac, err := pgx.ConnectConfig(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ac.Close(context.Background()) })
	db := fmt.Sprintf("pgv_ddlforms_%d", os.Getpid())
	role := fmt.Sprintf("pgv_ddlforms_r%d", os.Getpid())
	dbID, roleID := pgx.Identifier{db}.Sanitize(), pgx.Identifier{role}.Sanitize()
	_, _ = ac.Exec(ctx, `DROP DATABASE IF EXISTS `+dbID)
	if _, err := ac.Exec(ctx, `CREATE DATABASE `+dbID); err != nil {
		t.Fatalf("DDLFORMS: the database: %v", err)
	}
	t.Cleanup(func() { _, _ = ac.Exec(context.Background(), `DROP DATABASE IF EXISTS `+dbID+` WITH (FORCE)`) })
	if _, err := ac.Exec(ctx, `CREATE ROLE `+roleID); err != nil {
		t.Fatalf("DDLFORMS: the role: %v", err)
	}
	t.Cleanup(func() { _, _ = ac.Exec(context.Background(), `DROP ROLE IF EXISTS `+roleID) })
	dc := cfg.Copy()
	dc.Database = db
	c, err := pgx.ConnectConfig(ctx, dc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	if _, err := c.Exec(ctx, strings.ReplaceAll(SchemaDDLLogSQL, "<login>", pgx.Identifier{cfg.User}.Sanitize())); err != nil {
		t.Fatalf("DDLFORMS: the install: %v", err)
	}
	ls, kelvin := string(rune(0x017f)), string(rune(0x212a))
	pw := "PA" + ls + "SWORD"
	kk := "ssl" + kelvin + "ey"
	sends := []struct{ form, way, sql, secret string }{
		{"IDENTIFIED", "alone", "CREATE USER pgv_ddlforms_u1 IDENTIFIED BY 'f1-hunter2'", "f1-hunter2"},
		{"IDENTIFIED", "beside a DDL", "CREATE TABLE pgv_ddlforms_t1 (a int); CREATE USER pgv_ddlforms_u1 IDENTIFIED BY 'f1-hunter2'", "f1-hunter2"},
		{"IDENTIFIED", "beside a DDL, in a literal", "CREATE TABLE pgv_ddlforms_t1b (a int); SELECT 'CREATE USER u IDENTIFIED BY f1-hunter2'", "f1-hunter2"},
		{"passfile", "alone", "CREATE VIEW pgv_ddlforms_v2 AS SELECT 'host=h passfile=/f2-hunter2'::text AS conninfo", "f2-hunter2"},
		{"passfile", "beside a DDL", "CREATE TABLE pgv_ddlforms_t2 (a int); SELECT 'host=h passfile=/f2-hunter2'::text AS conninfo", "f2-hunter2"},
		{"sslkey", "alone", "CREATE VIEW pgv_ddlforms_v3 AS SELECT 'host=h sslkey=/f3-hunter2'::text AS conninfo", "f3-hunter2"},
		{"sslkey", "beside a DDL", "CREATE TABLE pgv_ddlforms_t3 (a int); SELECT 'host=h sslkey=/f3-hunter2'::text AS conninfo", "f3-hunter2"},
		{pw, "alone", "ALTER ROLE " + roleID + " " + pw + " 'f4-hunter2'", "f4-hunter2"},
		{pw, "beside a DDL", "CREATE TABLE pgv_ddlforms_t4 (a int); ALTER ROLE " + roleID + " " + pw + " 'f4-hunter2'", "f4-hunter2"},
		{pw, "beside a DDL, in a literal", "CREATE TABLE pgv_ddlforms_t4b (a int); SELECT 'ALTER ROLE r " + pw + " f4-hunter2'", "f4-hunter2"},
		{kk, "alone", "CREATE VIEW pgv_ddlforms_v5 AS SELECT 'host=h " + kk + "=/f5-hunter2'::text AS conninfo", "f5-hunter2"},
		{kk, "beside a DDL", "CREATE TABLE pgv_ddlforms_t5 (a int); SELECT 'host=h " + kk + "=/f5-hunter2'::text AS conninfo", "f5-hunter2"},
	}
	for _, s := range sends {
		var before int64
		if err := c.QueryRow(ctx, `SELECT coalesce(max(log_id), 0) FROM public.pgvigil_ddl_log`).Scan(&before); err != nil {
			t.Fatal(err)
		}
		_, sendErr := c.Exec(ctx, s.sql)
		rs, err := c.Query(ctx, `SELECT command_tag || ': ' || coalesce(statement, '<NULL>') FROM public.pgvigil_ddl_log WHERE log_id > $1 ORDER BY log_id`, before)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rs, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		verdict := "no row (no DDL ran)"
		switch {
		case sendErr != nil && len(got) == 0:
			verdict = "not reachable (the server refused the string before any DDL ran: " + sendErr.Error() + ")"
		case strings.Contains(strings.Join(got, "\n"), s.secret):
			verdict = "landed unmasked"
		case len(got) > 0:
			verdict = "landed withheld"
		}
		if verdict == "landed unmasked" {
			t.Errorf("DDLFORMS %s, %s: red - %s; %d row(s): %q", s.form, s.way, verdict, len(got), got)
			continue
		}
		t.Logf("DDLFORMS %s, %s: %s; %d row(s): %q", s.form, s.way, verdict, len(got), got)
	}
}
