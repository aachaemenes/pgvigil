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
)

// TestCronMessageRuleReadsThePick: a pg_cron run's message is withheld beside every command the password pass picks,
// by the pass's own words (pwPickWords) and never by a narrower list of the message rule's own: each word of the pick
// is a word of the run message's rule, and the collector's read (cronMessageSQL) and the stored rewrite
// (cronMessageWithheld) both read the pick's words. A word added to the pick later reaches the run's message with it.
func TestCronMessageRuleReadsThePick(t *testing.T) {
	// the rule may write a letter outside ASCII as the server's escape for it; read back, it holds every word of the pick
	rule := strings.NewReplacer(regexEscape(0x017f), string(rune(0x017f)), regexEscape(0x212a), string(rune(0x212a))).Replace(cronMessageWordRE)
	if e := regexEscape(0x017f); len(e) != 6 || e[0] != 0x5c || e[1:] != "u017f" {
		t.Errorf("CRONPICK: red - the long s's escape is %q, want a backslash, 'u' and 017f", e)
	}
	for _, w := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(pwPickWords, "("), ")"), "|") {
		if !strings.Contains(rule, w) {
			t.Errorf("CRONPICK: red - the pick's word %q is not in the run message's rule %q", w, cronMessageWordRE)
		}
	}
	if !strings.Contains(cronMessageSQL("c", "m"), sqlLit(cronMessageWordRE)) {
		t.Errorf("CRONPICK: red - the collector's read of a run's message does not read the run message's rule")
	}
	if !strings.Contains(cronMessageWithheld, sqlLit(cronMessageWordRE)) {
		t.Errorf("CRONPICK: red - the stored rewrite of a run's message does not read the run message's rule")
	}
}

// TestCronReadHoldsASCIIAlone, a guard: the statements the collector sends to read pg_cron, and the password pass's pick,
// hold ASCII bytes alone whatever the database's encoding (the pick's two letters outside ASCII go as escapes).
func TestCronReadHoldsASCIIAlone(t *testing.T) {
	for name, q := range map[string]string{"cron.job": cronJobsSQLFor(jobTextSQL), "cron.job_run_details": cronRunsSQLFor(maskSQL), "the password pass's pick": pwPickSQL("t")} {
		for i := 0; i < len(q); i++ {
			if q[i] > 0x7f {
				t.Errorf("CRONASCII %s: red - byte %d of the statement is 0x%x, outside ASCII", name, i, q[i])
				break
			}
		}
	}
}

// TestCronMessageSQLInALatin1Database (PGVIGIL_REPO_DSN, a login that may create a database; skipped without): the
// collector's read of a run's message, cronMessageSQL, runs in a LATIN1 database (a pg_cron database need not be
// UTF8) and withholds the message beside an ASCII pick word there; a fact line prints what the server does with the
// same expression written with the pick's raw letters (a LATIN1 database on PostgreSQL 16 took it with no error, by
// one box row's read - most likely read as other LATIN1 letters, since the driver names no client_encoding [inferred:
// the fact line prints the session's client_encoding]).
func TestCronMessageSQLInALatin1Database(t *testing.T) {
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
	defer func() { _ = ac.Close(context.Background()) }()
	db := fmt.Sprintf("pgv_cronlatin1_%d", os.Getpid())
	if _, err := ac.Exec(ctx, `CREATE DATABASE `+pgx.Identifier{db}.Sanitize()+` ENCODING 'LATIN1' LC_COLLATE 'C' LC_CTYPE 'C' TEMPLATE template0`); err != nil {
		t.Fatalf("CRONLATIN1: the database: %v", err)
	}
	defer func() {
		_, _ = ac.Exec(context.Background(), `DROP DATABASE IF EXISTS `+pgx.Identifier{db}.Sanitize()+` WITH (FORCE)`)
	}()
	lc := cfg.Copy()
	lc.Database = db
	conn, err := pgx.ConnectConfig(ctx, lc)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	const plain = `ERROR:  relation "app_queue" does not exist`
	for _, c := range cronPickForms() {
		if strings.ContainsAny(c.cmd, "ſK") {
			continue // a LATIN1 database holds no such letter
		}
		var got string
		if err := conn.QueryRow(ctx, `SELECT `+cronMessageSQL("$1::text", "$2::text"), c.cmd, c.msg).Scan(&got); err != nil {
			t.Errorf("CRONLATIN1 %s: red - the read fails in a LATIN1 database: %v", c.name, err)
		} else if got != c.want {
			t.Errorf("CRONLATIN1 %s: red - the message reads %q, want %q", c.name, got, c.want)
		}
	}
	raw := `SELECT CASE WHEN $1::text ~* '` + pwPickWords + `' THEN '<masked>' ELSE $2::text END`
	var got, enc string
	err = conn.QueryRow(ctx, raw, "SELECT app_refresh()", plain).Scan(&got)
	_ = conn.QueryRow(ctx, `SHOW client_encoding`).Scan(&enc)
	t.Logf("CRONLATIN1 FACT: the pick's raw letters in a LATIN1 database: err %v; the session's client_encoding %q", err, enc)
}

// cronPickForm is a pg_cron command, a server message its run could return, and the message stored beside it.
type cronPickForm struct{ name, cmd, msg, want string }

// cronPickForms are pg_cron commands whose only password spelling is one the password pass picks and a narrower
// message rule would miss, each with a message that quotes the value; then the over-mask the pick's '://' makes, and a
// command with no word of the pick, whose message stays as the server wrote it. No literal here holds a whole pair.
func cronPickForms() []cronPickForm {
	quote := func(v string) string { return `ERROR:  syntax error at or near "` + v + `"` }
	const plain = `ERROR:  relation "app_queue" does not exist`
	return []cronPickForm{
		{"a pwd= pair", "SELECT dblink_connect('Driver=x;Uid=app;" + "Pw" + "d=Cp1pwd')", quote("Cp1pwd"), "<masked>"},
		{"passfile= with PWD=", "SELECT f('pass" + "file=Cp2file'), f('PW" + "D=Cp2pwdy')", quote("Cp2pwdy"), "<masked>"},
		{"an sslkey= pair", "SELECT f('ssl" + "key=Cp3key')", quote("Cp3key"), "<masked>"},
		{"sslkey written with a Kelvin sign", "SELECT f('sslKey=Cp4kelvin')", quote("Cp4kelvin"), "<masked>"},
		{"PASSWORD written with a long s", "ALTER ROLE app PAſSWORD 'Cp5long'", quote("Cp5long"), "<masked>"},
		{"a URL with no password (the pick's '://')", "SELECT dblink_exec('postgresql://app" + "@" + "db/app', 'VACUUM')", plain, "<masked>"},
		{"a command with no word of the pick, a guard", "SELECT app_refresh()", plain, plain},
	}
}

// TestCronMessageBesideEveryPickWord (PGVIGIL_REPO_DSN; skipped without): both places that decide a pg_cron run's
// message - the collector's read (cronMessageSQL, run by the server) and the stored rewrite (RewriteStored under full)
// - store '<masked>' beside a command whose only password spelling the pass picks, and keep the message beside a
// command with no word of the pick; a second rewrite changes nothing.
func TestCronMessageBesideEveryPickWord(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "cronmsg-pick")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	forms := cronPickForms()
	for i, c := range forms {
		var got string
		if err := conn.QueryRow(ctx, `SELECT `+cronMessageSQL("$1::text", "$2::text"), c.cmd, c.msg).Scan(&got); err != nil {
			t.Errorf("CRONPICK read %s: %v", c.name, err)
		} else if got != c.want {
			t.Errorf("CRONPICK read %s: red - the message reads %q, want %q", c.name, got, c.want)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, command, status, return_message, start_time, end_time, snapshot_at)
		  VALUES ($1, 'pg_cron', $2, $2, $3, 'failed', $4, $5, $5, $5)`, id, i+1, c.cmd, c.msg, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "off"}); err != nil {
		t.Fatalf("CRONPICK stored: red - the rewrite failed: %v", err)
	}
	for i, c := range forms {
		var got string
		if err := conn.QueryRow(ctx, `SELECT return_message FROM pgvigil.job_runs WHERE instance_id = $1 AND scheduler = 'pg_cron' AND run_id = $2`,
			id, i+1).Scan(&got); err != nil {
			t.Errorf("CRONPICK stored %s: %v", c.name, err)
		} else if got != c.want {
			t.Errorf("CRONPICK stored %s: red - the stored message reads %q, want %q", c.name, got, c.want)
		}
	}
	again, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "off"})
	if err != nil || again.Jobs+again.Runs != 0 {
		t.Errorf("CRONPICK stored: red - the second call changed %d jobs and %d runs (err %v), want 0", again.Jobs, again.Runs, err)
	}
}
