package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// upgradeHead opens every value the upgrade proof plants; each value is made of parts, so no literal here holds one.
const upgradeHead = "Uq7" + "pw"

func upgradeURL(scheme, user, pw, rest string) string {
	return scheme + "://" + user + ":" + pw + "@" + rest
}

// upgradeSpellings are the texts the upgrade proof plants with the value v: the two controls, the five forms of the
// password mask (form 5, a pg_cron run's message beside a command that names a password, is planted as job_runs' pair),
// a URL of any scheme and an E'...' literal with a backslash-escaped quote, and the shapes a pattern misses first:
// mixed case, a newline or a tab between PASSWORD and its value, the value at the
// text's very end, IDENTIFIED BY, the pairs, and a letter written as a rune Go's case folding matches to it; and the
// separator the server reads between the word and its value (none before a quote, a block comment, a nested one, a
// line comment), the quoted option name, and the pair with blanks around '=' or a doubled-quote value; and a
// key-taking call's literal key and a private key block.
func upgradeSpellings(v string) []string {
	return []string{
		"ALTER ROLE app PASSWORD '" + v + "'",
		"SELECT dblink_connect('host=h " + "pass" + "word=" + v + " dbname=d')",
		"SELECT dblink_exec('" + upgradeURL("postgresql", "app", v, "db.example/app") + "', 'SELECT 1')",
		"CREATE ROLE app LOGIN PASSWORD $$" + v + "$$",
		"CREATE ROLE app LOGIN PASSWORD U&'" + v + "'",
		"CREATE ROLE app LOGIN PASSWORD " + v,
		"SELECT http_get('" + upgradeURL("https", "app", v, "api.example/x") + "')",
		"ALTER ROLE app PASSWORD E'" + v + "\\'tail' VALID UNTIL 'x'",
		"alter role app PaSsWoRd '" + v + "'",
		"ALTER ROLE app PASSWORD\n'" + v + "'",
		"ALTER ROLE app PASSWORD\t'" + v + "'",
		"CREATE USER app IDENTIFIED BY '" + v + "'",
		"SELECT f('passfile=" + v + "'), f('PWD=" + v + "y')",
		"ALTER ROLE app PAſSWORD '" + v + "'",
		"SELECT f('sslKey=" + v + "')",
		// the separator, the quoted option name and the pair as libpq reads it
		"ALTER ROLE app PASSWORD'" + v + "'",
		"ALTER ROLE app PASSWORD/**/'" + v + "'",
		"ALTER ROLE app PASSWORD /* a /* b */ c */ $$" + v + "$$",
		"ALTER ROLE app PASSWORD -- c\n'" + v + "'",
		"CREATE USER app IDENTIFIED/**/BY '" + v + "'",
		"CREATE USER MAPPING FOR u SERVER s OPTIONS (user 'a', \"password\" '" + v + "')",
		"CREATE SUBSCRIPTION s CONNECTION 'host=h " + "pass" + "word = " + v + " dbname=d' PUBLICATION p",
		"SELECT dblink_connect('host=h " + "pass" + "word=''" + v + " w'' dbname=d')",
		// every other valued spelling of pwdForms' separator, quoted option name and pair rows
		"ALTER ROLE app PASSWORD/**/$$" + v + "$$",
		"ALTER ROLE app PASSWORD /* c */ U&'" + v + "'",
		"ALTER ROLE app PASSWORD/**/E'" + v + "\\'esc'",
		"CREATE USER app IDENTIFIED BY/**/'" + v + "'",
		"ALTER USER MAPPING FOR u SERVER s OPTIONS (SET \"Password\" '" + v + "')",
		"CREATE USER MAPPING FOR u SERVER s OPTIONS (\"password\" " + v + ")",
		"host=h " + "pass" + "word='" + v + " q w' dbname=d",
		"host=h " + "pass" + "word='" + v + "\\'bq' dbname=d",
		"host=h " + "pass" + "word='x dbname=d\nport=5432 " + v,
		"host=h " + "pass" + "word=" + v + "\\ bs dbname=d",
		// the quoted value written with backslash-escaped quotes and one that holds a line break; the continued literal
		"SELECT dblink_connect(E'host=h " + "pass" + "word=\\'x " + v + "\\' dbname=d')",
		"host=h " + "pass" + "word='x\n" + v + "' dbname=d",
		"ALTER ROLE app PASSWORD 'x'\n'" + v + "'",
		"ALTER ROLE app PASSWORD 'x'\n-- c\n'" + v + "'",
		// a doubled-quote value that holds a line break; a text that ends inside a literal or a URL's password
		"SELECT dblink_connect('host=h " + "pass" + "word=''w\n" + v + "'' dbname=d')",
		"ALTER ROLE app PASSWORD 'x" + v,
		"SELECT dblink_connect('postgresql://app:" + v,
		// nothing between the word and its value
		"ALTER ROLE app PASSWORD$$" + v + "$$",
		"ALTER ROLE app PASSWORD$t$" + v + "$t$",
		"ALTER ROLE app PASSWORDE'" + v + "'",
		"ALTER ROLE app PASSWORDU&'" + v + "'",
		// the backslash-escaped pair value that holds a line break, and a text that ends
		// inside an E'' literal, a U& literal or a continued literal's later piece
		"SELECT dblink_connect(E'host=h " + "pass" + "word=\\'w\n" + v + "\\' dbname=d')",
		"ALTER ROLE app PASSWORD E'x" + v,
		"ALTER ROLE app PASSWORD U&'x" + v,
		"ALTER ROLE app PASSWORD 'w'\n'x" + v,
		// the continued literal's and the pair's valued rows: a line comment on the first piece's line (whole, and the text ending inside the later
		// piece), an E'' literal's later piece with a backslash-escaped quote, a text that ends right after a backslash (the
		// pair's quoted value, an E'' literal's later piece), a bare pair value with a backslash-escaped line break (inside
		// it, opening it), a cut URL password with a doubled quote or an '@', and the word at an earlier literal's end
		"ALTER ROLE app PASSWORD 'x' -- note\n'" + v + "'",
		"ALTER ROLE app PASSWORD 'w' -- c\n'x" + v,
		"ALTER ROLE app PASSWORD E'x'\n'" + v + "\\'b'",
		"SELECT dblink_connect($$host=h " + "pass" + "word='" + v + "\\",
		"ALTER ROLE app PASSWORD E'w'\n'" + v + "\\",
		"host=h " + "pass" + "word=x\\\n" + v + " dbname=d",
		"host=h " + "pass" + "word=\\\n" + v + " dbname=d",
		"SELECT dblink_connect('postgresql://app:x''" + v,
		"SELECT dblink_connect('postgresql://app:x@" + v,
		"SELECT 'password' AS k; ALTER ROLE app PASSWORD '" + v + "'",
		// the token read: a statement inside a literal, a dollar-quoted body (untagged, tagged) or a comment; the
		// option name and IDENTIFIED BY at an earlier literal's end; a literal never closed in an uncut statement; a stray
		// quote before a literal the text ends inside; an E'' literal right after an identifier character
		"SELECT cron.schedule('rot', '0 0 * * *', 'ALTER ROLE app PASSWORD ''" + v + "''')",
		"SELECT cron.schedule('rot', '0 0 * * *', $$ALTER ROLE app PASSWORD '" + v + "'$$)",
		"DO $$ BEGIN CREATE ROLE a LOGIN PASSWORD '" + v + "'; END $$",
		"DO $fn$ BEGIN CREATE ROLE a LOGIN PASSWORD '" + v + "'; END $fn$",
		"SELECT 1; -- ALTER ROLE a PASSWORD '" + v + "'",
		"SELECT 1 /* ALTER ROLE a PASSWORD '" + v + "' */ FROM t",
		"SELECT 'opt \"password\"' AS k; ALTER ROLE app PASSWORD '" + v + "'",
		"SELECT 'identified by' AS k; CREATE USER u IDENTIFIED BY '" + v + "'",
		"ALTER ROLE app PASSWORD '" + v + "; SELECT 1",
		"-- it's\nALTER ROLE app PASSWORD '" + v,
		"SELECT E'it\\'s'; ALTER ROLE app PASSWORD '" + v,
		"SELECT \"it's\"; ALTER ROLE app PASSWORD '" + v,
		"SELECT typE'x\\' PASSWORD '" + v + "'",
		// a [b] token before a statement with its own password; each '=' form inside a token
		"SELECT 'the password is here' AS k; ALTER ROLE a PASSWORD '" + v + "'",
		"SELECT dblink_connect('" + "pass" + "word= dbname=" + v + " host=h')",
		"SELECT dblink_connect('host=h " + "pass" + "word=''" + v + " dbname=d')",
		"SELECT 1 -- host=h " + "pass" + "word='" + v + "\nFROM t",
		"SELECT dblink_connect('host=h " + "pass" + "word=$$" + v + "$$ dbname=d')",
		"SELECT dblink_connect('host=h " + "pass" + "word=\n" + v + " dbname=d')",
		"SELECT dblink_connect('host=h " + "pass" + "word==" + v + " dbname=d')",
		"SELECT 'OPTIONS (\"password\" = ''" + v + "'')' AS o",
		"SELECT 'identified=" + v + "' AS o",
		// a pgcrypto call's literal key and a private key block (jt-1's seed: a pg_cron job's command and a run's message
		// as a released build stored them), and a T-SQL call's certificate password
		"SELECT pgp_sym_decrypt(payload, '" + v + "') FROM vault.items",
		"NOTICE:  key loaded -----BEGIN PRIVATE KEY-----\nMIIE" + v + "\n-----END PRIVATE KEY-----",
		"SELECT DECRYPTBYCERT(256, enc, N'" + v + "') FROM t",
	}
}

// printedLiteral is text as the server prints a literal of it: its quotes doubled, and E” with its backslashes doubled where
// it holds one.
func printedLiteral(text string) string {
	lit := "'" + strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), "'", "''") + "'"
	if strings.Contains(text, `\`) {
		return "E" + lit
	}
	return lit
}

// upgradePlant plants the instance's stored text as v0.3.1 stored it, every spelling in every place the password pass
// reads: the statements' and the monitor's text, a vacuum's query, the schema read's definitions (a function's body)
// and changes and DDL log, Performance Insights' text, pg_cron's jobs and runs (each run's message quoting the value
// beside its command: form 5), the actions log, log events (a statement and a detail), plans (the query, a text plan and
// a JSON plan whose string holds the text), the activity text, and a custom check's kept rows (a cell of its JSON; and
// one result that kept none). It returns the texts planted.
func upgradePlant(ctx context.Context, t *testing.T, conn *pgx.Conn, id int) int {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Hour)
	for _, tb := range []string{"vacuum_sample", "log_events", "schema_changes", "schema_ddl_log", "activity_sample", "custom_results"} {
		if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition($1, $2)`, tb, now); err != nil {
			t.Fatalf("UPGRADE: the partition of %s: %v", tb, err)
		}
	}
	n := 0
	for i, s := range upgradeSpellings("") {
		_ = s
		v := fmt.Sprintf("%s%dz", upgradeHead, i)
		text := upgradeSpellings(v)[i]
		si := fmt.Sprint(i) // a key's part, sent as text
		// a definition as the schema read of v0.3.0 and v0.3.1 stored a function's: its arguments with their defaults, its
		// settings as proconfig prints them (no quotes) and its body as a hash alone; the spelling stands in a default, a
		// literal the server prints. A spelling a cut read alone makes - a URL that ends the text inside its password -
		// never stands in a definition, which is never cut, so it is planted in every other place
		lit := printedLiteral(text)
		def := "function (p text DEFAULT " + lit + "::text) returns void language sql volatile cost 100 set app.dsn=host=h " +
			"pass" + "word=" + v + " dbname=d body sha256:0123456789abcdef"
		idx := "CREATE INDEX i ON public.t USING btree (((note = " + lit + "::text)))"
		cutOnly := strings.Contains(text, "://app:") && strings.HasSuffix(text, v)
		plan := `{"Plan": {"Node Type": "Result", "Output": [` + jsonString(text) + `]}, "Query Text": ` + jsonString(text) + `}`
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO pgvigil.statement_text (instance_id, queryid, first_seen, last_seen, query) VALUES ($1, $2, $3, $3, $4)`, []any{id, i, at, text}},
			{`INSERT INTO pgvigil.statements_monitor_total (instance_id, dbid, userid, queryid, toplevel, first_bucket, query) VALUES ($1, 1, 10, $2, true, $3, $4)`, []any{id, i, at, text}},
			{`INSERT INTO pgvigil.vacuum_sample (instance_id, snapshot_at, kind, pid, query) VALUES ($1, $2, 'vacuum', $3, $4)`, []any{id, now, i, text}},
			{`INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key, statement, detail)
			   VALUES ($1, $2, 'slow', $3, 'serverlog:f', $6, $4, $5)`, []any{id, now.Add(-time.Duration(i+1) * time.Second), i, text,
				"connection: host=h " + "pass" + "word=" + v, fmt.Sprintf("uk%d", i)}},
			{`INSERT INTO pgvigil.plans (instance_id, plan_key, source, first_seen, captured_at, format, plan_text, query, datname, plan)
			   VALUES ($1, 'up:' || $2::text, 'auto_explain', $3, $3, 'text', $4, $5, 'app', $6::jsonb)`, []any{id, si, at, "Result\n  Output: " + text, text, plan}},
			{`INSERT INTO pgvigil.schema_objects (instance_id, dbid, kind, identity, hash, def_hash, first_seen, snapshot_at, definition)
			   VALUES ($1, 1, 'function', 'public.f' || $2::text || '()', 'h' || $2::text, 'd' || $2::text, $3, $3, $4)`, []any{id, si, at, def}},
			{`INSERT INTO pgvigil.index_inventory (instance_id, dbid, indexrelid, datname, columns, index_def, first_seen, snapshot_at)
			   VALUES ($1, 1, $2, 'app', $3::text, $3::text, $4, $4)`, []any{id, i, idx, at}},
			{`INSERT INTO pgvigil.index_state (instance_id, dbid, indexrelid, problem, datname, covered_by_def, index_def, undo_sql, first_seen, snapshot_at)
			   VALUES ($1, 1, $2, 'redundant', 'app', $3::text, $3::text, $3::text || ';', $4, $4)`, []any{id, i, idx, at}},
			{`INSERT INTO pgvigil.schema_changes (instance_id, snapshot_at, dbid, kind, identity, change, attribute, before, after)
			   VALUES ($1, $2, 1, 'function', 'public.f' || $3::text || '()', 'changed', 'definition', $4, $4)`, []any{id, now, si, def}},
			{`INSERT INTO pgvigil.schema_ddl_log (instance_id, snapshot_at, dbid, log_id, statement) VALUES ($1, $2, 1, $3, $4)`, []any{id, now, i, text}},
			{`INSERT INTO pgvigil.pi_sql (instance_id, tokenized_id, digest, full_text, first_seen, last_seen) VALUES ($1, 't' || $2::text, $3, $3, $4, $4)`, []any{id, si, text, at}},
			{`INSERT INTO pgvigil.jobs (instance_id, scheduler, job_id, snapshot_at, command, first_seen) VALUES ($1, 'pg_cron', $2, $3, $4, $3)`, []any{id, i, at, text}},
			{`INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, command, status, return_message, start_time, end_time, snapshot_at)
			   VALUES ($1, 'pg_cron', $2, $2, $3, 'failed', $4, $5, $5, $5)`, []any{id, i, text, "ERROR: the server rejected " + v, at}},
			// a failed attempt: its detail the server's message quoting the value (the pass reads actions_log.detail)
			{`INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, statement, detail)
			   VALUES ($1, 'x', $2, 'u', 'explain_analyze', 0, 'r', 'failed', $3, $4)`, []any{id, at, text, "ERROR: the server rejected " + v}},
			{`INSERT INTO pgvigil.query_text (query_hash, first_seen, last_seen, query) VALUES (hashtextextended($1, 0), $2, $2, $1)
			   ON CONFLICT (query_hash) DO NOTHING`, []any{text, at}},
			{`INSERT INTO pgvigil.activity_sample (instance_id, snapshot_at, pid, query_hash) VALUES ($1, $2, $3, hashtextextended($4, 0))`, []any{id, now, i, text}},
			{`INSERT INTO pgvigil.custom_results (instance_id, snapshot_at, check_name, status, row_count, columns, rows, rows_kept)
			   VALUES ($1, $2, 'up' || $3::text, 'ok', 1, '["n", "text"]', jsonb_build_array(jsonb_build_array($4::int, $5::text)), true)`, []any{id, now, si, i, text}},
		} {
			if cutOnly && (strings.Contains(q.sql, "schema_objects") || strings.Contains(q.sql, "schema_changes") || strings.Contains(q.sql, "index_")) {
				continue
			}
			if _, err := conn.Exec(ctx, q.sql, q.args...); err != nil {
				t.Fatalf("UPGRADE: the plant (%.70s): %v", q.sql, err)
			}
		}
		n++
	}
	// a run beside a plain command whose message holds a private key block (jt-1's second seed: the key in the message,
	// none in the command, so no pick word of the command withholds the message and its own mask must take the block)
	kv := fmt.Sprintf("%s%dz", upgradeHead, n)
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, command, status, return_message, start_time, end_time, snapshot_at)
	   VALUES ($1, 'pg_cron', $2, $2, 'SELECT app_refresh()', 'failed', $3, $4, $4, $4)`,
		id, n, "NOTICE:  key loaded -----BEGIN PRIVATE KEY-----\nMIIE"+kv+"\n-----END PRIVATE KEY-----", at); err != nil {
		t.Fatalf("UPGRADE: the plant (a key block in a plain command's run message): %v", err)
	}
	// a custom check's result that kept no rows (rows NULL): the oracle's pick reads it too
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.custom_results (instance_id, snapshot_at, check_name, status, row_count, rows_kept)
	   VALUES ($1, $2, 'up-norows', 'ok', 3, false)`, id, now); err != nil {
		t.Fatalf("UPGRADE: the plant (a result that kept no rows): %v", err)
	}
	// a failed EXPLAIN ANALYZE attempt as v0.3.1 stored it under query_text normalized - the statement
	// SELECT 'host=h password=' || '<value>'::int with every literal a '?', the server's message quoting the value:
	// neither column holds a pick word, and the pass masks the detail beside a statement that shows '?' placeholders
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, statement, detail)
	   VALUES ($1, 'x', $2, 'u', 'explain_analyze', 0, 'r-normalized', 'failed', 'SELECT ? || ?::int', $3)`,
		id, at, `invalid input syntax for type integer: "`+upgradeHead+`norm"`); err != nil {
		t.Fatalf("UPGRADE: the plant (a failed attempt stored under normalized): %v", err)
	}
	return n
}

// jsonString is s as a JSON string.
func jsonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// upgradeReadable is, for each column the password pass reads, how many stored rows still hold a planted value.
func upgradeReadable(ctx context.Context, t *testing.T, conn *pgx.Conn) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, c := range collect.PasswordPassColumns() {
		tb, col, _ := strings.Cut(c, ".")
		var n int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.`+tb+` WHERE strpos(`+col+`::text, $1) > 0`, upgradeHead).Scan(&n); err != nil {
			t.Fatalf("UPGRADE: reading %s: %v", c, err)
		}
		out[c] = n
	}
	return out
}

// upgradeHashes is one hash a place: each column the pass reads, and the keys it makes again, over every stored row.
func upgradeHashes(ctx context.Context, t *testing.T, conn *pgx.Conn) map[string]string {
	t.Helper()
	out := map[string]string{}
	cols := append(collect.PasswordPassColumns(), "log_events.event_key", "plans.plan_key", "schema_objects.hash", "schema_objects.def_hash",
		"activity_sample.query_hash")
	for _, c := range cols {
		tb, col, _ := strings.Cut(c, ".")
		var h string
		if err := conn.QueryRow(ctx, `SELECT md5(coalesce(string_agg(`+col+`::text, '|' ORDER BY `+col+`::text), '')) FROM pgvigil.`+tb).Scan(&h); err != nil {
			t.Fatalf("UPGRADE: hashing %s: %v", c, err)
		}
		out[c] = h
	}
	return out
}

// TestUpgradeFromV031 (PGVIGIL_UPGRADE_DSN: a database v0.3.1's own migrate made and nothing else wrote; skipped
// without): the upgrade from a v0.3.1 store, with an oracle leg that proves the pick misses nothing. One instance is
// planted with every spelling in every place
// the password pass reads, as v0.3.1 stored it; the database is copied whole (CREATE DATABASE ... TEMPLATE); this
// binary's migrate runs on the original with the pass's pick, and on the copy with a pick that reads every row (the
// oracle: maskPasswords over every row, no SQL pick). Then: no planted value readable in any place of either, no log
// event under its planted key, the record written saying the pass finished, and each place's hash the same in the two -
// a row the pick passed over is a place whose hash differs, named.
func TestUpgradeFromV031(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_UPGRADE_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_UPGRADE_DSN not set")
	}
	ctx := context.Background()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	const name = "upgrade-v031"
	var id int
	if err := conn.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', 'fixture', 160000, false, ARRAY['fixture'])`, name).Scan(&id); err != nil {
		t.Fatalf("UPGRADE: the instance on the v0.3.1 store: %v", err)
	}
	planted := upgradePlant(ctx, t, conn, id)
	before := upgradeReadable(ctx, t, conn)
	for c, n := range before {
		if n == 0 && c != "job_runs.return_message" {
			t.Errorf("UPGRADE %s: the plant holds no value there (want one a spelling)", c)
		}
	}
	_ = conn.Close(ctx)
	oracle := cfg.Database + "_oracle"
	admin := cfg.Copy()
	admin.Database = "postgres"
	ac, err := pgx.ConnectConfig(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ac.Close(context.Background()) }) // after the drop below: cleanups run last first
	if _, err := ac.Exec(ctx, `CREATE DATABASE `+pgx.Identifier{oracle}.Sanitize()+` TEMPLATE `+pgx.Identifier{cfg.Database}.Sanitize()); err != nil {
		t.Fatalf("UPGRADE: the oracle's copy: %v", err)
	}
	t.Cleanup(func() {
		_, _ = ac.Exec(context.Background(), `DROP DATABASE IF EXISTS `+pgx.Identifier{oracle}.Sanitize()+` WITH (FORCE)`)
	})
	ocfg := cfg.Copy()
	ocfg.Database = oracle
	file := &config.Config{QueryText: "full", MaskSettings: "off", Instances: named("full", "off", name)}
	migrate := func(c *pgx.ConnConfig, all bool) (string, *pgx.Conn) {
		d := c.ConnString()
		if c.Database == oracle {
			d = strings.Replace(dsn, "dbname="+cfg.Database, "dbname="+oracle, 1)
		}
		r, err := repo.Open(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Migrate(ctx); err != nil {
			t.Fatalf("UPGRADE: this binary's schema over v0.3.1's: %v", err)
		}
		r.Close()
		if all {
			saved := collect.PasswordPick
			collect.PasswordPick = func(string) string { return "true" }
			defer func() { collect.PasswordPick = saved }()
		}
		var out bytes.Buffer
		start := time.Now()
		if err := rewriteStored(ctx, &out, d, file); err != nil {
			t.Fatalf("UPGRADE: migrate's rewrite (oracle %v): %v; out %q", all, err, out.String())
		}
		t.Logf("UPGRADE: migrate's rewrite (oracle %v) in %s: %q", all, time.Since(start).Round(time.Millisecond), out.String())
		conn, err := pgx.Connect(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		return out.String(), conn
	}
	if !strings.Contains(dsn, "dbname="+cfg.Database) {
		t.Fatalf("UPGRADE: PGVIGIL_UPGRADE_DSN must name its database as dbname=%s", cfg.Database)
	}
	_, picked := migrate(cfg, false)
	_, all := migrate(ocfg, true)
	for leg, c := range map[string]*pgx.Conn{"picked": picked, "oracle": all} {
		for col, n := range upgradeReadable(ctx, t, c) {
			if n != 0 {
				t.Errorf("UPGRADE %s %s: red - %d planted values readable after this binary's migrate, want 0", leg, col, n)
			}
		}
		var oldKeys, rec int
		var masked bool
		if err := c.QueryRow(ctx, `SELECT count(*) FROM pgvigil.log_events WHERE event_key LIKE 'uk%'`).Scan(&oldKeys); err != nil {
			t.Fatal(err)
		}
		if oldKeys != 0 {
			t.Errorf("UPGRADE %s: red - %d log events keep their planted key, want 0 (each key made again)", leg, oldKeys)
		}
		if err := c.QueryRow(ctx, `SELECT count(*), coalesce(bool_and(passwords_masked), false) FROM pgvigil.instance_text_settings`).Scan(&rec, &masked); err != nil {
			t.Fatal(err)
		}
		if rec != 1 || !masked {
			t.Errorf("UPGRADE %s: red - the record: %d rows, passwords_masked %v; want 1 saying the pass finished", leg, rec, masked)
		}
	}
	hp, ho := upgradeHashes(ctx, t, picked), upgradeHashes(ctx, t, all)
	same := 0
	for c, h := range hp {
		if ho[c] != h {
			t.Errorf("ORACLE %s: red - the picked pass and the oracle (every row) end in different stored text", c)
		} else {
			same++
		}
	}
	t.Logf("UPGRADE: %d spellings planted in %d places; %d of %d place hashes the same under the pick and the oracle", planted, len(before), same, len(hp))
	// a second password pass over what the first left changes nothing
	again, err := collect.PasswordPass(ctx, picked, id, nil)
	if err != nil || again.Total() != 0 {
		t.Errorf("UPGRADE: red - a second password pass changed %d rows (err %v), want 0", again.Total(), err)
	}
	t.Logf("UPGRADE: a second password pass changed %d rows", again.Total())
}
