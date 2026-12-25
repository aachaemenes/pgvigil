package collect

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/platform"
)

// roadSpelling is one password spelling in a statement; '%s' stands where its value goes (none: a spelling sent only to
// read whether the server takes it).
type roadSpelling struct{ name, sql string }

// roadSCSOff is the spelling sent with standard_conforming_strings off: the SET in an Exec of its own before it (one
// query string is lexed whole before any SET in it runs, so a SET in the same string would not reach the literal), the
// RESET after the session's last statement is read.
const roadSCSOff = "a plain literal whose escaped quote is not its first backslash, standard_conforming_strings off for it"

// roadSCSOffUescape is the second spelling sent with standard_conforming_strings off: UESCAPE's '\\', one backslash there.
const roadSCSOffUescape = "UESCAPE, a doubled backslash, standard_conforming_strings off for it"

// roadSCSOffFor: the spelling is sent with standard_conforming_strings off.
func roadSCSOffFor(name string) bool { return name == roadSCSOff || name == roadSCSOffUescape }

// roadSpellings are the separator the server's lexer reads, the quoted option name and the pair as libpq reads it,
// each in a statement a server takes where one exists - ALTER ROLE, a user mapping's OPTIONS, a subscription's
// CONNECTION (connect = false), ALTER SYSTEM's primary_conninfo - and the spellings no server is expected to take:
// IDENTIFIED BY, a bare word after a quoted option name, and the word followed with nothing between by a dollar quote,
// an E'...' or U&'...' literal or a $n (whether the lexer still reads the keyword there is what the run says).
func roadSpellings() []roadSpelling {
	return []roadSpelling{
		{"the separator: none before a plain quote", `ALTER ROLE pgv_app PASSWORD'%s'`},
		{"the separator: a block comment before a quoted value", `ALTER ROLE pgv_app PASSWORD/**/'%s' VALID UNTIL 'infinity'`},
		{"the separator: a block comment before a dollar quote", `ALTER ROLE pgv_app PASSWORD/**/$$%s$$`},
		{"the separator: a comment before a U& literal", `ALTER ROLE pgv_app PASSWORD /* c */ U&'%s'`},
		{"the separator: a comment before an E'' literal", `ALTER ROLE pgv_app PASSWORD/**/E'%s\'x'`},
		{"the separator: a nested block comment", `ALTER ROLE pgv_app PASSWORD /* a /* b */ c */ '%s' VALID UNTIL 'infinity'`},
		{"the separator: a line comment", "ALTER ROLE pgv_app PASSWORD -- c\n'%s'"},
		{"the separator: a comment between IDENTIFIED and BY", `CREATE USER pgv_iu IDENTIFIED/**/BY '%s'`},
		{"the separator: a comment after IDENTIFIED BY", `CREATE USER pgv_iu IDENTIFIED BY/**/'%s'`},
		{"the quoted option name", `CREATE USER MAPPING FOR pgv_u1 SERVER pgv_s OPTIONS (user 'a', "password" '%s')`},
		{"the quoted option name in another case", `ALTER USER MAPPING FOR pgv_u1 SERVER pgv_s OPTIONS (ADD "Password" '%s')`},
		{"the quoted option name before a bare word", `CREATE USER MAPPING FOR pgv_u2 SERVER pgv_s OPTIONS ("password" %s)`},
		{"the quoted option name as a U& identifier", `ALTER USER MAPPING FOR pgv_u1 SERVER pgv_s OPTIONS (SET U&"password" '%s')`},
		{"the quoted option name as a U& identifier with UESCAPE", `ALTER USER MAPPING FOR pgv_u1 SERVER pgv_s OPTIONS (SET U&"password" UESCAPE '!' '%s')`},
		{"the quoted option name, UESCAPE with an E'' literal, no role head", `ALTER SERVER pgv_s OPTIONS (ADD U&"password" UESCAPE E'!' '%s')`},
		{"the quoted option name, UESCAPE with a dollar-quoted literal", `ALTER USER MAPPING FOR pgv_u1 SERVER pgv_s OPTIONS (SET U&"password" UESCAPE $$!$$ '%s')`},
		{"the quoted option name, a comment after UESCAPE", `ALTER USER MAPPING FOR pgv_u1 SERVER pgv_s OPTIONS (SET U&"password" UESCAPE /* c */ '!' '%s')`},
		// UESCAPE's escape in the spellings the read once took no part of, each
		// with no role head (ALTER SERVER; the E'' row above added the option): a dollar tag with a digit or a byte from
		// 0x80 up, E'' escapes, a doubled backslash with standard_conforming_strings off, the escape literal continued on
		// the next line
		{"UESCAPE, a dollar quote whose tag holds a digit", `ALTER SERVER pgv_s OPTIONS (SET U&"password" UESCAPE $q1$!$q1$ '%s')`},
		{"UESCAPE, a dollar quote whose tag holds a byte from 0x80 up", `ALTER SERVER pgv_s OPTIONS (SET U&"password" UESCAPE $é$!$é$ '%s')`},
		{"UESCAPE, an E'' octal escape", `ALTER SERVER pgv_s OPTIONS (SET U&"password" UESCAPE E'\041' '%s')`},
		{"UESCAPE, an E'' hex escape", `ALTER SERVER pgv_s OPTIONS (SET U&"password" UESCAPE E'\x21' '%s')`},
		{"UESCAPE, an E'' Unicode escape", `ALTER SERVER pgv_s OPTIONS (SET U&"password" UESCAPE E'\u0021' '%s')`},
		{"UESCAPE, an E'' doubled backslash", `ALTER SERVER pgv_s OPTIONS (SET U&"password" UESCAPE E'\\' '%s')`},
		{roadSCSOffUescape, `ALTER SERVER pgv_s OPTIONS (SET U&"password" UESCAPE '\\' '%s')`},
		{"UESCAPE, the escape literal continued on the next line", "ALTER SERVER pgv_s OPTIONS (SET U&\"password\" UESCAPE '!'\n'' '%s')"},
		{roadSCSOff, `ALTER ROLE pgv_app PASSWORD 'a\\b\'%s'`},
		{"the pair: spaces around '='", `CREATE SUBSCRIPTION pgv_sub1 CONNECTION 'host=127.0.0.1 password = %s dbname=d' PUBLICATION p WITH (connect = false)`},
		{"the pair: a quoted value in a statement's literal", `CREATE SUBSCRIPTION pgv_sub2 CONNECTION 'host=127.0.0.1 password=''%s w'' dbname=d' PUBLICATION p WITH (connect = false)`},
		{"the pair: a quoted value with a backslash-escaped quote", `ALTER SYSTEM SET primary_conninfo = 'host=h password=''%s\''bq'' dbname=d'`},
		{"the pair: a quoted value never closed", `ALTER SYSTEM SET primary_conninfo = 'host=h password=''%s dbname=d'`},
		{"the pair: a bare value with a backslash-escaped space", `ALTER SYSTEM SET primary_conninfo = 'host=h password=%s\ bs dbname=d'`},
		// each value where today's mask leaves it: after the escaped quote's blank, on the line after the break, in the
		// second piece
		{"the pair: backslash-escaped quotes in an E'' literal", `CREATE SUBSCRIPTION pgv_sub3 CONNECTION E'host=127.0.0.1 password=\'w %s\' dbname=d' PUBLICATION p WITH (connect = false)`},
		{"the pair: a quoted value that holds a line break", "CREATE SUBSCRIPTION pgv_sub4 CONNECTION 'host=127.0.0.1 password=''w\n%s'' dbname=d' PUBLICATION p WITH (connect = false)"},
		{"the continued literal", "ALTER ROLE pgv_app PASSWORD 'w'\n'%s'"},
		{"the continued literal with a line comment between", "ALTER ROLE pgv_app PASSWORD 'w'\n-- c\n'%s'"},
		// a line comment on the first piece's own line still joins the pieces (scan.l's whitespace_with_newline:
		// 'first' -- c <newline> 'second' is firstsecond on 13 and 18)
		{"the continued literal with a line comment on the first piece's line", "ALTER ROLE pgv_app PASSWORD 'w' -- c\n'%s'"},
		// the word at the end of an earlier literal, before a later statement's password (one query string, two statements)
		{"the word at an earlier literal's end", "SELECT 'password' AS k; ALTER ROLE pgv_app PASSWORD '%s'"},
		// the token read: a statement inside a literal, a dollar-quoted body
		// (untagged and tagged) or a comment; the server without pg_cron refuses cron.schedule, the text still travels
		{"pg_cron's command in a literal, its quotes doubled", "SELECT cron.schedule('pgv_rot', '0 0 * * *', 'ALTER ROLE pgv_app PASSWORD ''%s''')"},
		{"pg_cron's command as a dollar-quoted body", "SELECT cron.schedule('pgv_rot', '0 0 * * *', $$ALTER ROLE pgv_app PASSWORD '%s'$$)"},
		{"a DO block's body", "DO $$ BEGIN ALTER ROLE pgv_app PASSWORD '%s'; END $$"},
		{"a DO block's tagged body", "DO $fn$ BEGIN ALTER ROLE pgv_app PASSWORD '%s'; END $fn$"},
		{"a line comment that holds the statement", "SELECT 1; -- ALTER ROLE pgv_app PASSWORD '%s'"},
		{"a block comment that holds the statement", "SELECT 1 /* ALTER ROLE pgv_app PASSWORD '%s' */"},
		{"the quoted option name at an earlier literal's end", `SELECT 'opt "password"' AS k; ALTER ROLE pgv_app PASSWORD '%s'`},
		{"IDENTIFIED BY at an earlier literal's end", "SELECT 'identified by' AS k; ALTER ROLE pgv_app PASSWORD '%s'"},
		{"nothing before a dollar quote", `ALTER ROLE pgv_app PASSWORD$$%s$$`},
		{"nothing before a tagged dollar quote", `ALTER ROLE pgv_app PASSWORD$t$%s$t$`},
		{"nothing before an E'' literal", `ALTER ROLE pgv_app PASSWORDE'%s'`},
		{"nothing before a U& literal", `ALTER ROLE pgv_app PASSWORDU&'%s'`},
		{"nothing before a $n", `ALTER ROLE pgv_app PASSWORD$1`},
		// T-SQL statements sent to PostgreSQL (refused at parse; a session's last statement and the log's STATEMENT line
		// keep them): PASSWORD = in a double quote and as N'...', each value after a blank, and in a pg_cron command's
		// literal; the forms cut from their word to the end
		{"T-SQL: a double-quoted password", `CREATE LOGIN pgv_app WITH PASSWORD = "w %s"`},
		{"T-SQL: an N'' password", `CREATE LOGIN pgv_app WITH PASSWORD = N'w %s', CHECK_POLICY = OFF`},
		{"T-SQL: a double-quoted password in pg_cron's command", `SELECT cron.schedule('pgv_j', '0 0 * * *', 'CREATE LOGIN a WITH PASSWORD = "w %s"')`},
		{"T-SQL: a credential's SECRET", `CREATE CREDENTIAL pgv_c WITH IDENTITY = 'u', SECRET = 'w %s'`},
		{"T-SQL: sp_addlogin's password", `EXEC sp_addlogin 'pgv_app', 'w %s'`},
		{"T-SQL: sp_password's new password", `EXEC sp_password 'w', '%s', 'pgv_app'`},
		{"T-SQL: OPENROWSET's positional password", `SELECT * FROM OPENROWSET('SQLNCLI', 'srv'; 'sa'; '%s', 'SELECT 1')`},
		{"T-SQL: OPENDATASOURCE's password with a blank", `SELECT * FROM OPENDATASOURCE('SQLNCLI', 'Data Source=srv;User ID=sa;Password=w %s').db.dbo.t`},
		{"T-SQL: a plain-quoted password with a doubled quote", `CREATE LOGIN pgv_app WITH PASSWORD = 'w''q %s'`},
		{"T-SQL: sp_addlinkedsrvlogin's positional password", `EXEC sp_addlinkedsrvlogin 'srv', 'false', NULL, 'rl', '%s'`},
		{"T-SQL: sp_addapprole's positional password", `EXEC sp_addapprole 'pgv_ar', '%s'`},
		{"T-SQL: sp_setapprole's positional password", `EXEC sp_setapprole 'pgv_ar', '%s'`},
		{"T-SQL: sp_approlepassword's password", `EXEC sp_approlepassword 'pgv_ar', '%s'`},
		{"T-SQL: ENCRYPTBYPASSPHRASE's passphrase", `SELECT ENCRYPTBYPASSPHRASE('%s', 'data')`},
		// a connection pair's value joined to a later literal with || (a statement the server accepts)
		{"the pair: a value joined from two literals with ||", `SELECT 'host=h user=u password=' || '%s' AS pgv_c`},
		// a call that takes a key as a literal (refused where pgcrypto is not installed, the text still travels) and a
		// private key block in a literal (a statement the server takes)
		{"a key-taking call: pgp_sym_encrypt's literal key", `SELECT pgp_sym_encrypt('data', '%s') AS c`},
		{"T-SQL, a key-taking call: DECRYPTBYCERT's password", `SELECT DECRYPTBYCERT(256, enc, N'%s') FROM pgv_t`},
		{"a private key block in a literal", "SELECT '-----BEGIN PRIVATE KEY-----\nMIIE%s\n-----END PRIVATE KEY-----' AS k"},
		// a dollar-quoted body right after an operator (a guard)
		{"a body right after '@'", `SELECT 1 WHERE 1 @$$ALTER ROLE pgv_app PASSWORD '%s'$$ IS NULL`},
	}
}

// TestPasswordSpellingsRoads (PGVIGIL_ROADS_DSNS: one DSN a lab server, separated by '|', each a superuser's on a fresh
// database of a server started with pg_stat_statements preloaded, logging_collector on, log_destination stderr and
// log_min_duration_statement 0; skipped without): each spelling sent through its statement on a connection of its own
// ('accepted', or the server's error printed), then what each road the collector reads holds of its value after the
// collector's own mask - the session's last statement (pg_stat_activity.query through maskSQL, the sessions read),
// pg_stat_statements (its query through the statements read's maskSQL), a pg_cron command (maskSQL over the text, as
// cron.job's command is read; pg_cron is not in the lab image), the DDL capture (the block installed, its rows through
// the capture read's maskSQL) and the server log (the serverlog collector's own read of the files, every string of
// every row). The reader's own session neither logs nor tracks its statements, so no read of it is read back. A road
// that keeps a value after the mask is red; 'raw' says whether the road held the value before it.
func TestPasswordSpellingsRoads(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_ROADS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_ROADS_DSNS is not set")
	}
	for _, dsn := range strings.Split(dsns, "|") {
		roadsOnServer(t, dsn)
	}
}

func roadsOnServer(t *testing.T, dsn string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	b, err := pgx.ConnectConfig(ctx, cfg) // the reader: its parameters go apart from its text
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close(context.Background()) }()
	var ver string
	if err := b.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&ver); err != nil {
		t.Fatal(err)
	}
	ver = ver[:2]
	// the reader runs with the server's JIT off, as each masked read's own transaction does (readMasked): with it on, a
	// read that sends maskSQL pays the compile of its expression, seconds a statement, and the row's 5 minutes run out
	for _, s := range []string{
		`SELECT set_config('jit', 'off', false) WHERE current_setting('jit', true) IS NOT NULL`,
		`SET log_min_duration_statement = -1`, `SET log_statement = 'none'`, `SET log_min_error_statement = 'panic'`,
		`SET pg_stat_statements.track = 'none'`,
		`CREATE EXTENSION IF NOT EXISTS pg_stat_statements`,
		`CREATE ROLE pgv_app LOGIN`, `CREATE ROLE pgv_u1`, `CREATE ROLE pgv_u2`,
		`CREATE FOREIGN DATA WRAPPER pgv_w`, `CREATE SERVER pgv_s FOREIGN DATA WRAPPER pgv_w`,
		strings.ReplaceAll(SchemaDDLLogSQL, "<login>", "pgv_app"),
	} {
		if _, err := b.Exec(ctx, s); err != nil {
			t.Fatalf("ROADS %s: the setup (%.60s): %v", ver, s, err)
		}
	}
	wcfg := cfg.Copy() // the writer: each statement's text reaches the server as written
	wcfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	// a value in any case: the server's own error writes a word it took for an identifier in lower case
	// ('unrecognized role option "password$$<value>$$"')
	held := func(s, v string) int {
		if strings.Contains(strings.ToLower(s), strings.ToLower(v)) {
			return 1
		}
		return 0
	}
	type spelt struct{ name, value string }
	var sent []spelt
	accepted := 0
	for i, sp := range roadSpellings() {
		v, text := "", sp.sql
		if strings.Contains(sp.sql, "%s") {
			v = fmt.Sprintf("Rq%02d", i) + "xv"
			text = fmt.Sprintf(sp.sql, v)
		}
		a, err := pgx.ConnectConfig(ctx, wcfg)
		if err != nil {
			t.Fatal(err)
		}
		var pid int32
		var last int64
		if err := a.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		if err := b.QueryRow(ctx, `SELECT coalesce(max(log_id), 0) FROM public.pgvigil_ddl_log`).Scan(&last); err != nil {
			t.Fatal(err)
		}
		out := "accepted"
		if roadSCSOffFor(sp.name) {
			if _, err := a.Exec(ctx, `SET standard_conforming_strings = off`); err != nil {
				t.Fatalf("ROADS %s %s: the setting's own Exec: %v", ver, sp.name, err)
			}
		}
		if _, err := a.Exec(ctx, text); err != nil {
			out = "not accepted: " + err.Error()
			if v != "" {
				out = strings.NewReplacer(v, "<value>", strings.ToLower(v), "<value>").Replace(out)
			}
		} else {
			accepted++
		}
		if v == "" {
			t.Logf("ROADS %s %s: %s", ver, sp.name, out)
			_ = a.Close(ctx)
			continue
		}
		var aRaw, aMasked string
		if err := b.QueryRow(ctx, `SELECT a.query, `+maskSQL("a.query")+` FROM pg_stat_activity a WHERE a.pid = $1`, pid).Scan(&aRaw, &aMasked); err != nil {
			t.Errorf("ROADS %s %s: the session's last statement: %v", ver, sp.name, err)
		}
		if roadSCSOffFor(sp.name) {
			_, _ = a.Exec(ctx, `RESET standard_conforming_strings`)
		}
		_ = a.Close(ctx)
		var pRaw, pKept int
		rows, err := b.Query(ctx, `SELECT s.query, `+maskSQL(fmt.Sprintf("left(s.query, %d)", statementsTextMax))+` FROM pg_stat_statements s`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var q, m string
			if err := rows.Scan(&q, &m); err != nil {
				t.Fatal(err)
			}
			pRaw, pKept = pRaw+held(q, v), pKept+held(m, v)
		}
		rows.Close()
		var cMasked string
		if err := b.QueryRow(ctx, `SELECT `+maskSQL("$1::text"), text).Scan(&cMasked); err != nil {
			t.Fatal(err)
		}
		var dRows, dRaw, dKept int
		rows, err = b.Query(ctx, `SELECT statement, `+maskSQL("statement::text")+` FROM public.pgvigil_ddl_log WHERE log_id > $1`, last)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var q, m *string
			if err := rows.Scan(&q, &m); err != nil {
				t.Fatal(err)
			}
			dRows++
			if q != nil {
				dRaw += held(*q, v)
			}
			if m != nil {
				dKept += held(*m, v)
			}
		}
		rows.Close()
		t.Logf("ROADS %s %s: %s; activity raw=%d kept=%d; statements raw=%d kept=%d; cron kept=%d; ddl rows=%d raw=%d kept=%d",
			ver, sp.name, out, held(aRaw, v), held(aMasked, v), pRaw, pKept, held(cMasked, v), dRows, dRaw, dKept)
		for road, kept := range map[string]int{"session's last statement": held(aMasked, v), "pg_stat_statements": pKept, "pg_cron command": held(cMasked, v), "DDL capture": dKept} {
			if kept > 0 {
				t.Errorf("ROADS %s %s: red - the %s road keeps the value after the mask", ver, sp.name, road)
			}
		}
		sent = append(sent, spelt{sp.name, v})
	}
	time.Sleep(2 * time.Second) // the logging collector writes behind the backends
	var logText string
	if err := b.QueryRow(ctx, `SELECT coalesce(string_agg(pg_read_file(current_setting('log_directory') || '/' || name), '' ORDER BY name), '') FROM pg_ls_logdir()`).Scan(&logText); err != nil {
		t.Fatalf("ROADS %s: the log files: %v", ver, err)
	}
	none := func(context.Context, string) (time.Time, bool, error) { return time.Time{}, false, nil }
	lrows, err := serverlogCollector{}.RunInstance(ctx, b, platform.Info{}, config.Instance{}, none)
	if err != nil {
		t.Fatalf("ROADS %s: the serverlog read: %v", ver, err)
	}
	for _, s := range sent {
		kept := 0
		for _, r := range lrows {
			for _, x := range r {
				switch y := x.(type) {
				case string:
					kept += held(y, s.value)
				case *string:
					if y != nil {
						kept += held(*y, s.value)
					}
				}
			}
		}
		t.Logf("ROADS %s %s: log raw=%d kept=%d", ver, s.name, held(logText, s.value), kept)
		if kept > 0 {
			t.Errorf("ROADS %s %s: red - the server log road keeps the value after the mask", ver, s.name)
		}
	}
	t.Logf("ROADS %s: %d of %d spellings accepted; the serverlog read returned %d rows", ver, accepted, len(roadSpellings()), len(lrows))
}
