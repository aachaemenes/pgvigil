package collect

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/platform"
)

// A connection string pgvigil refuses, with the words its refusal gives: its password holds a mark after an
// unquoted space (keyword form) or after an '&' (URL form), the two ways the driver's message repeats a password's
// tail, or after an '@' written as it is in a URL, which ends the password at that '@' and makes its tail the host
// (a connect error prints the host).
var dsnWordsForms = []struct {
	form, dsn string
	words     func(string) string
}{
	{"keyword", "host=127.0.0.1 port=1 user=u password=Ab3 W0mark dbname=x", config.DSNParseWords},
	{"URL", "postgres://u@127.0.0.1:1/x?password=Ab3&W0mark", config.DSNParseWords},
	{"URL, an '@' in the password", "postgres://u:Ab3@W0mark@127.0.0.1:1/x", config.DSNAtWords},
	{"URL, an '@' and then a '/' in the password", "postgres://u:Ab3@Wx/W0mark@127.0.0.1:1/x", config.DSNAtWords},
	{"URL, a '/' in the password", "postgres://u:/W0mark@127.0.0.1:1/x", config.DSNAtWords},
	{"URL with no path, an '@' in the query's password", "postgres://127.0.0.1:1?password=Ab3@W0mark", config.DSNQueryAtWords},
	{"URL, an '@' then a '?' in the password", "postgres://u:Ab3@Bx7mark?c=d@127.0.0.1:1/x", config.DSNAtWords},
	{"URL with no path, an '@' and a '/' in the query's password", "postgres://127.0.0.1:1?password=Ab3@Hy7mark/W0mark", config.DSNQueryAtWords},
	{"URL, a '/' then a '?' in the password", "postgres://u:/W0mark?c=d@127.0.0.1:1/x", config.DSNAtWords},
	// the password's pair read as the host (a lookup error prints the host): after an empty host= value, as the
	// host's own value, and after a space that is no ASCII space (the driver splits keyword values on ASCII spaces)
	{"keyword, an empty host value", "host= password=W0mark user=u dbname=x", config.DSNHostKeyWords},
	{"keyword, the password's pair as the host's value", "host=password=W0mark user=u dbname=x", config.DSNHostKeyWords},
	{"keyword, a no-break space before the password", "host=127.0.0.1\u00a0password=W0mark user=u dbname=x", config.DSNHostKeyWords},
	// one row for each thing the host check reads, the host holding that one and no '=' (each row fails with that
	// one dropped from the check), and one for the check of every fallback host
	{"keyword, a host that holds a ';' alone", "host=127.0.0.1;W0mark port=1 user=u dbname=x", config.DSNHostKeyWords},
	{"keyword, a host that holds a double quote alone", "host=W0mark\"x port=1 user=u dbname=x", config.DSNHostKeyWords},
	{"keyword, a host that holds a single quote alone", "host='W0mark\\'x' port=1 user=u dbname=x", config.DSNHostKeyWords},
	{"keyword, a host that holds a plain space alone", "host='127.0.0.1 W0mark' port=1 user=u dbname=x", config.DSNHostKeyWords},
	{"keyword, a host that holds a no-break space alone", "host=127.0.0.1\u00a0W0mark port=1 user=u dbname=x", config.DSNHostKeyWords},
	{"keyword, the password's pair as a fallback host", "host=127.0.0.1,password=W0mark port=1 user=u dbname=x", config.DSNHostKeyWords},
	// the '@' check of every fallback host: the first host is clean, the second holds an '@' and nothing the host
	// check above reads (pgdsn's forms hold the parse's row; this one walks the readers, the pooler and the connect)
	{"keyword, an '@' in a fallback host", "host=127.0.0.1,W0mark@x port=1 user=u dbname=x", config.DSNHostAtWords},
}

// wantDSNWords: an error, holding words(which) and nothing of the string's password.
func wantDSNWords(t *testing.T, label, which string, words func(string) string, got string, err error) {
	t.Helper()
	if err == nil && got == "" {
		t.Fatalf("%s: no error: the row read nothing", label)
	}
	if got == "" {
		got = err.Error()
	}
	if strings.Contains(got, "W0mark") || strings.Contains(got, "Ab3") {
		t.Errorf("%s: the text holds the password's part: %q", label, got)
	}
	if !strings.Contains(got, words(which)) {
		t.Errorf("%s: %q does not give the words %q", label, got, words(which))
	}
}

// The seven readers that read each database on a connection of their own parse the instance's dsn again; a dsn
// that changes to such a form while a collection runs (a file: or env: dsn) reaches them, not the first connect.
func TestReadOtherDSNWords(t *testing.T) {
	ctx := context.Background()
	which := "the instance's dsn, read again for database appdb"
	for _, f := range dsnWordsForms {
		in := config.Instance{Name: "t", DSNRaw: f.dsn}
		readers := []struct {
			name string
			run  func() error
		}{
			{"amcheckOther", func() error {
				_, err := amcheckOther(ctx, in, platform.Info{}, "appdb", time.Now().Add(time.Minute))
				return err
			}},
			{"extensionsReadOther", func() error { _, err := extensionsReadOther(ctx, in, "appdb"); return err }},
			{"indexesReadOther", func() error { _, err := indexesReadOther(ctx, in, "appdb"); return err }},
			{"rolesReadOther", func() error { _, err := rolesReadOther(ctx, in, "appdb"); return err }},
			{"schemaReadOther", func() error { _, err := schemaReadOther(ctx, in, "appdb", nil); return err }},
			{"tablesReadOther", func() error { _, err := tablesReadOther(ctx, in, "appdb", "", ""); return err }},
			{"vacuumTablesReadOther", func() error { _, err := vacuumTablesReadOther(ctx, in, "appdb", "", ""); return err }},
		}
		for _, r := range readers {
			wantDSNWords(t, r.name+" ("+f.form+")", which, f.words, "", r.run())
		}
	}
}

// The pooler's DSN: the collection's state row (the Pooler tab's reason) and its collector_error row.
func TestPgBouncerDSNWords(t *testing.T) {
	for _, f := range dsnWordsForms {
		in := config.Instance{Name: "t", DSNRaw: "host=127.0.0.1 port=1 user=u dbname=x", PgBouncerDSNRaw: f.dsn}
		rows, err := pgBouncerCollector{}.RunInstance(context.Background(), nil, platform.Info{}, in, nil)
		if err != nil {
			t.Fatalf("%s: RunInstance: %v", f.form, err)
		}
		n := 0
		for _, r := range rows {
			for _, k := range []string{"reason", "message"} {
				if v, ok := r[k].(string); ok {
					n++
					wantDSNWords(t, f.form+" row "+k, "the pgbouncer DSN", f.words, v, nil)
				}
			}
		}
		if n != 2 {
			t.Errorf("%s: %d reason / message cells, want the state row's reason and the collector_error's message", f.form, n)
		}
	}
}

// The instance's own connect: its error is what the scheduler logs each interval.
func TestConnectDSNWords(t *testing.T) {
	for _, f := range dsnWordsForms {
		conn, err := Connect(context.Background(), config.Instance{Name: "t", DSNRaw: f.dsn})
		if conn != nil {
			_ = conn.Close(context.Background())
		}
		wantDSNWords(t, "Connect ("+f.form+")", "the instance's dsn", f.words, "", err)
	}
}

// A string that parses and whose server does not answer keeps the driver's connect error (the server's own words:
// 'failed to connect', the address) - never the refusal's words, and never the password, which that error does not
// print.
func TestConnectFailureKeepsTheServersError(t *testing.T) {
	conn, err := Connect(context.Background(), config.Instance{Name: "t", DSNRaw: "host=127.0.0.1 port=1 user=u password=Ab3 dbname=x"})
	if conn != nil {
		_ = conn.Close(context.Background())
	}
	if err == nil {
		t.Fatal("no error: the row read nothing")
	}
	got := err.Error()
	if !strings.Contains(got, "failed to connect") {
		t.Errorf("%q: want the driver's connect error ('failed to connect')", got)
	}
	for _, w := range []string{"does not parse as a", " is refused: ", "names a file pgvigil cannot read", "Ab3"} {
		if strings.Contains(got, w) {
			t.Errorf("%q holds %q: a connect failure is not a refusal of the string", got, w)
		}
	}
}
