package collect

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// A collected log line keeps none of libpq's secret keywords' values: password and sslpassword, and from PostgreSQL 18
// oauth_client_secret ("the client password ... when contacting the OAuth authorization server"), scram_client_key and
// scram_server_key ("the base64-encoded SCRAM client key", "server key") - libpq's connection page lists each. A log
// line carries a connection string in a statement the server logged whole (dblink_connect, CREATE SUBSCRIPTION ...
// CONNECTION, ALTER SYSTEM SET primary_conninfo) or in a failing statement's STATEMENT line. The path is the log
// reader's: maskText, then the credential mask every collected row passes (applyTextPolicy -> maskRowCredentials).
// The values are plainly fake and each is named in words; a failure names the shape, never the value.
func TestLogLineKeepsNoSecretKeyword(t *testing.T) {
	for _, c := range []struct{ name, line, secret string }{
		{"scram_client_key, bare", "SELECT dblink_connect('host=h scram_client_key=FAKEclientkeyAA dbname=d')", "FAKEclientkeyAA"},
		{"scram_server_key, bare", "SELECT dblink_connect('host=h scram_server_key=FAKEserverkeyBB dbname=d')", "FAKEserverkeyBB"},
		{"oauth_client_secret, bare", "CREATE SUBSCRIPTION s CONNECTION 'host=h oauth_client_secret=FAKEoauthCC dbname=d' PUBLICATION p", "FAKEoauthCC"},
		{"scram_client_key, quoted with a blank", "SELECT dblink_connect('host=h scram_client_key=''FAKEkeyDD FAKEkeyEE'' dbname=d')", "FAKEkeyEE"},
		{"scram_server_key in primary_conninfo", "ALTER SYSTEM SET primary_conninfo = 'host=h scram_server_key=FAKEserverkeyFF'", "FAKEserverkeyFF"},
		// a user mapping's or a server's OPTIONS name the option with no '='
		{"scram_client_key, an option", "ALTER USER MAPPING FOR app SERVER s OPTIONS (ADD scram_client_key 'FAKEoptLL')", "FAKEoptLL"},
		{"scram_server_key, an option in double quotes", `CREATE USER MAPPING FOR app SERVER s OPTIONS (user 'u', "scram_server_key" 'FAKEoptMM')`, "FAKEoptMM"},
		{"oauth_client_secret, an option", "CREATE SERVER s FOREIGN DATA WRAPPER postgres_fdw OPTIONS (oauth_client_secret E'FAKEoptNN')", "FAKEoptNN"},
	} {
		r := Row{"kind": "event", "kind_of": "statement", "statement": maskText(c.line), "detail": maskText("STATEMENT: " + c.line)}
		applyTextPolicy([]Row{r}, "full")
		for _, k := range []string{"statement", "detail"} {
			if s, _ := r[k].(string); strings.Contains(s, c.secret) {
				t.Errorf("%s: the stored %s keeps its value", c.name, k)
			}
		}
	}
	// a key that holds no secret is kept as written
	r := Row{"kind": "event", "kind_of": "statement", "statement": maskText("SELECT dblink_connect('host=h oauth_client_id=pgvigil-app dbname=d')")}
	applyTextPolicy([]Row{r}, "full")
	if s, _ := r["statement"].(string); !strings.Contains(s, "oauth_client_id=pgvigil-app") {
		t.Errorf("oauth_client_id, no secret: stored %q - want it kept", s)
	}
}

// A key's value in a libpq URI ahead of a parameter an earlier rule masked (sslkey=, password=) is masked too: the
// "already masked" test reads only a value that starts with the mark, so 'K&sslkey=<masked>' is never kept as masked.
// Through the log reader's own path (logRows, then the credential mask every collected row passes), and through the
// job text's mask (a pg_cron command takes MaskJobText alone).
func TestLogLineURIKeyBeforeAMaskedParameter(t *testing.T) {
	at := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct{ name, stmt, secret string }{
		{"scram_client_key in a URI, before sslkey", "SELECT dblink_connect('postgresql://u@h/d?scram_client_key=FAKEuriGG&sslkey=/k.pem')", "FAKEuriGG"},
		{"scram_server_key in a URI, before password", "SELECT dblink_connect('postgresql://u@h/d?scram_server_key=FAKEuriHH&password=p')", "FAKEuriHH"},
	} {
		// a slow statement's line (log_min_duration_statement): a bare 'statement:' line (log_statement) is no event
		line := at.Format("2006-01-02 15:04:05") + " UTC:10.0.0.5(54321):app@shop:[1234]:LOG:  duration: 600.000 ms  statement: " + c.stmt
		rows := logRows([]cwEvent{{Stream: "a", Time: at, Message: line}}, "cloudwatch:/g", at.Add(-time.Minute), time.UTC, false)
		applyTextPolicy(rows, "full")
		seen := false
		for _, r := range rows {
			if r["kind"] != "event" {
				continue
			}
			seen = true
			for _, k := range []string{"statement", "detail", "message"} {
				if s, _ := r[k].(string); strings.Contains(s, c.secret) {
					t.Errorf("%s: the log reader's stored %s keeps its value", c.name, k)
				}
			}
		}
		if !seen {
			t.Errorf("%s: the log reader made no event of the line", c.name)
		}
	}
	if s := MaskJobText("SELECT dblink_exec('postgresql://u@h/d?scram_server_key=FAKEuriHH&password=p', 'SELECT 1')"); strings.Contains(s, "FAKEuriHH") {
		t.Error("a job's text: scram_server_key in a URI before password keeps its value")
	}
	// the later parameter masked before (a stored text read again)
	if s := MaskJobText("SELECT dblink_exec('postgresql://u@h/d?scram_client_key=FAKEuriPP&password=<masked>', 'SELECT 1')"); strings.Contains(s, "FAKEuriPP") {
		t.Error("a job's text: scram_client_key before a parameter masked already keeps its value")
	}
	// the option with no '=': a job's text keeps what follows the value
	if s, want := MaskJobText("ALTER USER MAPPING FOR u SERVER s OPTIONS (ADD scram_client_key 'FAKEoptQQ', ADD host 'h')"),
		"ALTER USER MAPPING FOR u SERVER s OPTIONS (ADD scram_client_key '<masked>', ADD host 'h')"; s != want {
		t.Errorf("a job's text: scram_client_key as an option is stored as %q, want %q", s, want)
	}
	// sp_addlogin's rule masks each argument by its place and writes the mark with no N
	for _, s := range []string{"EXEC sp_addlogin '<masked>', '<masked>'", "sqlcmd -S h -U u -P <masked> -Q x", "SET x = 1; password='<masked>'", `EXECUTE E'ALTER ROLE a PASSWORD \'<masked>\''`} {
		if m := MaskJobText(s); m != s {
			t.Errorf("a job's text masked already changed: %q, now %q", s, m)
		}
	}
}

// A pgAgent batch step's connection pair is masked to its closing quote (pgagentCodeSQL): a quoted value holds blanks.
// A box row: PGVIGIL_REPO_DSN, any server, read only.
func TestPgagentBatchMasksAQuotedPairWhole(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	for _, x := range []struct{ in, want string }{
		{`psql "host=h password='FAKE one' dbname=d" -c x`, `psql "host=h password=<masked> dbname=d" -c x`},
		{`PGPASSWORD="FAKE one" psql -h h`, `PGPASSWORD=<masked> psql -h h`},
		{`psql -c "SELECT dblink('password=''FAKE one'' host=h')"`, `psql -c "SELECT dblink('password=<masked> host=h')"`},
		{`psql "scram_client_key=FAKEone dbname=d"`, `psql "scram_client_key=<masked> dbname=d"`},
	} {
		var got string
		if err := c.QueryRow(ctx, "SELECT "+pgagentCodeSQL("'b'", "$1::text"), x.in).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != x.want {
			t.Errorf("a batch step %q is stored as %q, want %q", x.in, got, x.want)
		}
	}
}

// pgaudit's bound parameters (pgaudit.log_parameter, audit_text on) pass the credential mask as a statement does. The
// entry is one the reader keeps as a row (a ROLE entry; a FUNCTION or READ entry is only counted, with no text).
func TestAuditParametersKeepNoSecretKeyword(t *testing.T) {
	a := newAuditAgg(true, true)
	a.add("pgaudit", "", logparse.AuditEntry{At: time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC), Type: "SESSION", Class: logparse.AuditRole,
		Command: "ALTER ROLE", Statement: "SELECT set_link($1)", Parameters: "host=h scram_client_key=FAKEpgaKK", User: "app", Database: "shop", Rows: -1})
	rows := a.rows()
	applyTextPolicy(rows, "full")
	seen := false
	for _, r := range rows {
		if p, ok := r["parameters"].(string); ok {
			seen = true
			if strings.Contains(p, "FAKEpgaKK") {
				t.Error("a pgaudit event's stored parameters keep scram_client_key's value")
			}
		}
	}
	if !seen {
		t.Error("the audit rows hold no parameters: the row read nothing")
	}
}
