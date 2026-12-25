package dbadash

import (
	"context"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// A DBA Dash repository dsn whose password was written with a ';' as it is, its tail giving a key the string already
// gave or naming an authenticator the driver does not have, is refused at the read's parse, in words that hold no part
// of it - before any connect: the driver keeps a key's later value, so a port in the tail moves the dial (its error
// names the port), a protocol in the tail moves the connect to the dedicated admin port, a database or a user in the
// tail is repeated by the server, and an authenticator the driver lacks is answered with its name after the dial. A
// string that gives each key once reads on to its connect.
func TestReadRefusesTheTailsForms(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ form, dsn, words string }{
		{"a port after the server's own port", "server=127.0.0.1,1;user id=u;password=Ab3;port=49157", config.MSSQLDSNKeyTwiceWords(readWhich, "port")},
		{"the server's own port after a port", "port=49157;user id=u;password=Ab3;server=127.0.0.1,1", config.MSSQLDSNKeyTwiceWords(readWhich, "port")},
		{"a protocol after the server's own tcp: prefix", "server=tcp:127.0.0.1,1;user id=u;password=Ab3;protocol=admin", config.MSSQLDSNKeyTwiceWords(readWhich, "protocol")},
		{"a database in the password's tail", "server=127.0.0.1,1;user id=u;database=master;password=Ab3;database=W0mark", config.MSSQLDSNKeyTwiceWords(readWhich, "database")},
		{"uid after user id", "server=127.0.0.1,1;user id=u;password=Ab3;uid=W0mark", config.MSSQLDSNKeyTwiceWords(readWhich, "user id")},
		{"ODBC, a database in the password's tail", "odbc:server=127.0.0.1,1;user id=u;database=master;password=Ab3;database=W0mark", config.MSSQLDSNKeyTwiceWords(readWhich, "database")},
		{"an authenticator the driver lacks", "server=127.0.0.1,1;user id=u;password=Ab3;authenticator=W0mark", config.MSSQLDSNAuthenticatorWords(readWhich)},
		{"krb5, which this build does not register", "server=127.0.0.1,1;user id=u;password=Ab3;authenticator=krb5", config.MSSQLDSNAuthenticatorWords(readWhich)},
		{"URL, an authenticator the driver lacks", "sqlserver://u:Ab3@127.0.0.1:1?authenticator=W0mark", config.MSSQLDSNAuthenticatorWords(readWhich)},
		// the string's own app name, then a tail's: the server records the later one (a login's audit, its failed
		// sign-in), so a password's text after a ';' would stand there
		{"the app name, then a tail's", "server=127.0.0.1,1;app name=pgv;user id=u;password=Ab3;app name=W0mark", config.MSSQLDSNKeyTwiceWords(readWhich, "app name")},
		{"app, then a tail's", "server=127.0.0.1,1;app=pgv;user id=u;password=Ab3;app=W0mark", config.MSSQLDSNKeyTwiceWords(readWhich, "app name")},
		{"application name, then a tail's", "server=127.0.0.1,1;application name=pgv;user id=u;password=Ab3;application name=W0mark", config.MSSQLDSNKeyTwiceWords(readWhich, "app name")},
	} {
		_, err := Read(ctx, c.dsn)
		if err == nil {
			t.Errorf("%s: no error", c.form)
			continue
		}
		got := err.Error()
		t.Logf("%s: %q", c.form, got)
		for _, part := range []string{"W0mark", "Ab3", "49157"} {
			if strings.Contains(got, part) {
				t.Errorf("%s: the reason holds the password's part %q: %q", c.form, part, got)
			}
		}
		if !strings.Contains(got, c.words) {
			t.Errorf("%s: %q does not give the words %q", c.form, got, c.words)
		}
	}
	for _, dsn := range []string{
		"server=127.0.0.1,1;user id=u;password=Ab3",
		"server=tcp:127.0.0.1,1;user id=u;password=Ab3",
		"server=127.0.0.1,;port=1;user id=u;password=Ab3",
		`server=127.0.0.1,1;user id=u;password="Ab3;port=49157"`,
		"odbc:server=127.0.0.1,1;user id=u;password={Ab3;port=49157}",
		"server=127.0.0.1,1;user id=u;password=Ab3;authenticator=ntlm",
		// one app name, in each spelling: still read (the read adds its own name only to a string that writes none)
		"server=127.0.0.1,1;user id=u;password=Ab3;app name=pgv",
		"server=127.0.0.1,1;user id=u;password=Ab3;app=pgv",
		"server=127.0.0.1,1;user id=u;password=Ab3;application name=pgv",
	} {
		_, err := Read(ctx, dsn)
		if err != nil && (strings.Contains(err.Error(), " is refused: ") || strings.Contains(err.Error(), "does not parse")) {
			t.Errorf("%s: refused at the parse, want its connect: %v", dsn, err)
		}
	}
}
