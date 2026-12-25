package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// doorDSNForms are connection strings pgvigil refuses, with the words the refusal gives: a password whose tail
// follows an unquoted space (keyword form) or an '&' (URL form) - the driver's parse message repeats that tail - and
// one with an '@' written as it is in a URL's password, which ends the password there and makes its tail the host.
var doorDSNForms = []struct {
	form, dsn string
	words     func(string) string
}{
	{"keyword", "host=127.0.0.1 port=1 user=u password=Ab3 W0mark dbname=x", config.DSNParseWords},
	{"URL", "postgres://u@127.0.0.1:1/x?password=Ab3&W0mark", config.DSNParseWords},
	{"URL, an '@' in the password", "postgres://u:Ab3@W0mark@127.0.0.1:1/x", config.DSNAtWords},
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// wantDoorWords: a text that gives words and holds nothing of the string's password.
func wantDoorWords(t *testing.T, label, got, words string) {
	t.Helper()
	if got == "" {
		t.Errorf("%s: no error: the door took the string", label)
		return
	}
	if strings.Contains(got, "W0mark") || strings.Contains(got, "Ab3") {
		t.Errorf("%s: the text holds the password's part: %q", label, got)
	}
	if !strings.Contains(got, words) {
		t.Errorf("%s: %q does not give the words %q", label, got, words)
	}
}

// serve's doors that take a SQL Server string - a file instance's check (its Test and its Rights) and the connection
// test - refuse a string the driver does not parse in the parse's words, never in the driver's message, which names a
// key's value or the place where the text ended (a password's tail after an unescaped ';', an unclosed brace).
func TestServeDoorsSQLServerDSNWords(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, f := range []struct{ form, dsn string }{
		{"key=value, a port in the password's tail", "server=127.0.0.1;user id=u;password=Ab3;port=W0mark;database=x"},
		{"ODBC, an unclosed brace in the password", "odbc:server=127.0.0.1;user id=u;password={Ab3;W0mark"},
	} {
		wantDoorWords(t, f.form+": a file instance's check", fileDSNError(config.EngineSQLServer, f.dsn), config.MSSQLDSNParseWords("the instance's dsn in pgvigil.yaml"))
		_, detail := testConnection(ctx, config.EngineSQLServer, f.dsn)
		wantDoorWords(t, f.form+": the connection test", detail, config.MSSQLDSNParseWords("the connection string"))
	}
}

// serve's doors that parse a PostgreSQL connection string - an instance's Rights read and its connection test (whose
// answer the page shows and Admin > Instances keeps), the UI pool's configuration, the request queue's pool and the
// demo door - refuse a string pgvigil cannot use in pgdsn's words, which name the string and hold no byte of it.
func TestServeDoorsDSNWords(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, f := range doorDSNForms {
		_, err := readRights(ctx, config.EnginePostgres, "", f.dsn, time.Now())
		wantDoorWords(t, f.form+": the Rights read", errText(err), f.words("the instance's dsn"))
		_, detail := testConnection(ctx, config.EnginePostgres, f.dsn)
		wantDoorWords(t, f.form+": the connection test", detail, f.words("the instance's dsn"))
		_, err = uiPoolConfig(f.dsn, Options{})
		wantDoorWords(t, f.form+": serve's pool", errText(err), f.words("the repository dsn"))
		err = (&Server{}).SetQueue(ctx, f.dsn)
		wantDoorWords(t, f.form+": the request queue's pool", errText(err), f.words("the repository dsn"))
		_, err = newDemoDoor(ctx, &Server{}, &DemoDoor{DSN: f.dsn, Prefix: "x"})
		wantDoorWords(t, f.form+": the demo door", errText(err), f.words("the demo door's dsn"))
	}
}
