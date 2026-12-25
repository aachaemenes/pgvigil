package pgdsn

import (
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// A keyword=value string that gives one key twice is refused before any connect, as the driver reads its keys
// (dbname and database one key; an empty user not kept); the words name the key when it is one of the driver's own
// connection keys and hold neither value. Ab3 and W0mark are a password's parts, app the first value.
func TestParseRefusesAKeyGivenTwice(t *testing.T) {
	for _, c := range []struct{ name, dsn, key string }{
		{"dbname twice, the second after a password's space", "host=127.0.0.1 port=1 user=u dbname=app password=Ab3 dbname=W0mark", "dbname"},
		{"user twice", "host=127.0.0.1 port=1 user=app password=Ab3 user=W0mark", "user"},
		{"database, then dbname", "host=127.0.0.1 port=1 user=u database=app password=Ab3 dbname=W0mark", "dbname"},
		{"host twice, the second quoted", "host=127.0.0.1 port=1 user=u password=Ab3 host='W0mark'", "host"},
		{"a name that is no connection key, twice", "host=127.0.0.1 port=1 user=u password=Ab3 W0mark=1 W0mark=2", ""},
		// the driver starts a value at the next character that is not a space, so 'user= host=...' gives user the
		// value 'host=127.0.0.1', and the later user is a second one
		{"a user with nothing before a space, then a user", "user= host=127.0.0.1 port=1 user=u", "user"},
	} {
		for _, call := range []struct {
			fn  string
			err error
		}{{"Parse", func() error { _, err := Parse(c.dsn, which); return err }()}, {"ParsePool", func() error { _, err := ParsePool(c.dsn, which); return err }()}} {
			if call.err == nil {
				t.Errorf("%s (%s): parsed, want the refusal", call.fn, c.name)
				continue
			}
			got := call.err.Error()
			if want := config.DSNKeyTwiceWords(which, c.key); got != want {
				t.Errorf("%s (%s) = %q, want %q", call.fn, c.name, got, want)
			}
			for _, part := range []string{"Ab3", "W0mark", "app"} {
				if strings.Contains(got, part) {
					t.Errorf("%s (%s): the refusal holds %q: %q", call.fn, c.name, part, got)
				}
			}
		}
	}
	// what the driver does not read as a key given twice parses
	for _, c := range []struct{ name, dsn string }{
		{"a password with a space in quotes", "host=127.0.0.1 port=1 user=u password='Ab3 dbname=W0mark'"},
		{"an empty user in quotes, then a user (the driver keeps no empty user)", "user='' host=127.0.0.1 port=1 user=u"},
	} {
		if _, err := Parse(c.dsn, which); err != nil {
			t.Errorf("Parse (%s): %v, want it parsed", c.name, err)
		}
	}
	// a key given twice in a string the driver cannot read to its end (a part with no '=') is the driver's refusal: the
	// parse words
	if _, err := Parse("host=127.0.0.1 port=1 user=u password=Ab3 password=Rk3 W0mark", which); err == nil || err.Error() != config.DSNParseWords(which) {
		t.Errorf("a key twice before a part with no '=': %v, want the parse words %q", err, config.DSNParseWords(which))
	}
	cfg, err := Parse("host=127.0.0.1 port=1 user=u password='Ab3 dbname=W0mark'", which)
	if err == nil && cfg.Password != "Ab3 dbname=W0mark" {
		t.Errorf("the quoted password %q, want Ab3 dbname=W0mark", cfg.Password)
	}
}

// In the keyword form 'ssl' is no other name for sslmode (the driver's alias is a URL's alone): a keyword string that
// gives sslmode and then ssl=true parses, sends ssl=true to the server as a setting, and keeps the sslmode it gave -
// so it is no key given twice, and the TLS mode the string gave stands.
func TestKeywordSSLIsASettingNotSSLMode(t *testing.T) {
	dsn := "host=127.0.0.1 port=1 user=u dbname=d sslmode=verify-full password=Kx9 ssl=true"
	cfg, err := Parse(dsn, which)
	if err != nil {
		t.Fatalf("Parse: %v, want it parsed", err)
	}
	pcfg, err := ParsePool(dsn, which)
	if err != nil {
		t.Fatalf("ParsePool: %v, want it parsed", err)
	}
	for _, c := range []struct {
		fn     string
		params map[string]string
		tlsOn  bool
		verify bool
	}{
		{"Parse", cfg.RuntimeParams, cfg.TLSConfig != nil, cfg.TLSConfig != nil && !cfg.TLSConfig.InsecureSkipVerify && cfg.TLSConfig.ServerName == "127.0.0.1"},
		{"ParsePool", pcfg.ConnConfig.RuntimeParams, pcfg.ConnConfig.TLSConfig != nil, pcfg.ConnConfig.TLSConfig != nil && !pcfg.ConnConfig.TLSConfig.InsecureSkipVerify && pcfg.ConnConfig.TLSConfig.ServerName == "127.0.0.1"},
	} {
		if c.params["ssl"] != "true" {
			t.Errorf("%s: the settings sent to the server hold ssl=%q, want ssl=true passed on", c.fn, c.params["ssl"])
		}
		if !c.tlsOn || !c.verify {
			t.Errorf("%s: TLS on %v, the server's certificate and name checked %v - want sslmode=verify-full kept", c.fn, c.tlsOn, c.verify)
		}
	}
}

// A URL whose query gives a dbname, database, user, host or port that its path, user part or host part already gave,
// or gives one query key twice, is refused before any connect in the keyword form's words: the driver copies the query
// over what the URL gave and keeps the later of two query keys, so a query password written with an '&' as it is
// ('password=Kx9&dbname=Tq4mark') can end in text that replaces the database or the user, which the server's answer
// then names. The words name the key when it is one of the driver's own connection keys and hold no value.
func TestParseRefusesAURLKeyGivenTwice(t *testing.T) {
	for _, c := range []struct{ name, dsn, key string }{
		{"a query dbname after the path's, a password's tail", "postgres://mon@127.0.0.1:1/postgres?sslmode=disable&password=Kx9&dbname=Tq4mark", "dbname"},
		{"the same, the postgresql scheme", "postgresql://mon@127.0.0.1:1/postgres?sslmode=disable&password=Kx9&dbname=Tq4mark", "dbname"},
		{"a query database after the path's", "postgres://mon@127.0.0.1:1/postgres?password=Kx9&database=Tq4mark", "database"},
		{"a query user after the user part's", "postgres://mon@127.0.0.1:1/postgres?sslmode=disable&password=Kx9&user=Tq4mark", "user"},
		{"a query host after the host part's", "postgres://mon@127.0.0.1:1/postgres?password=Kx9&host=Tq4mark", "host"},
		{"a query port after the host part's", "postgres://mon@127.0.0.1:1/postgres?password=Kx9&port=5433", "port"},
		{"a query key twice", "postgres://mon@127.0.0.1:1/postgres?sslmode=disable&sslmode=require&password=Kx9", "sslmode"},
		{"a query dbname, then database", "postgres://127.0.0.1:1?dbname=app&password=Kx9&database=Tq4mark", "database"},
		{"a name that is no connection key, twice", "postgres://mon@127.0.0.1:1/x?application_name=app&password=Kx9&application_name=Tq4mark", ""},
		{"a query key written percent-encoded ('%64bname')", "postgres://mon@127.0.0.1:1/postgres?password=Kx9&%64bname=Tq4mark", "dbname"},
		// ssl=true is the URL's other name for sslmode=require (the driver's alias, URI-only), so ssl and sslmode are one
		// key: a password's tail 'ssl=true' would replace the TLS mode the string gave
		{"a query ssl=true after an sslmode, a password's tail", "postgres://mon@127.0.0.1:1/postgres?sslmode=verify-full&password=Kx9&ssl=true", sslPair},
		{"a query sslmode after an ssl=true, a password's tail", "postgres://mon@127.0.0.1:1/postgres?ssl=true&password=Kx9&sslmode=disable", sslPair},
		{"an sslmode and an ssl=true, nothing between", "postgres://u@127.0.0.1:1/app?sslmode=require&ssl=true", sslPair},
		// the user part gives the password when it holds one that is not empty, as the keyword form's password=
		{"a query password after the user part's", "postgres://mon:Pw7@127.0.0.1:1/postgres?password=Kx9", "password"},
	} {
		for _, call := range []struct {
			fn  string
			err error
		}{{"Parse", func() error { _, err := Parse(c.dsn, which); return err }()}, {"ParsePool", func() error { _, err := ParsePool(c.dsn, which); return err }()}} {
			if call.err == nil {
				t.Errorf("%s (%s): parsed, want the refusal", call.fn, c.name)
				continue
			}
			got := call.err.Error()
			if want := config.DSNKeyTwiceWords(which, c.key); got != want {
				t.Errorf("%s (%s) = %q, want %q", call.fn, c.name, got, want)
			}
			for _, part := range []string{"Kx9", "Tq4mark", "mon", "5433", "Pw7"} {
				if strings.Contains(got, part) {
					t.Errorf("%s (%s): the refusal holds %q: %q", call.fn, c.name, part, got)
				}
			}
		}
	}
	// the forms that keep working: a key the URL did not give before, a path or a user part that gave nothing, a
	// host list, a port list the host part implied empty
	for _, c := range []struct{ name, dsn string }{
		{"a socket folder in the query, the host part empty", "postgres:///app?host=/var/run/postgresql"},
		{"a host list in the host part", "postgres://u@127.0.0.1:1,127.0.0.1:2/app"},
		{"a query user, no user part", "postgres://127.0.0.1:1/app?user=u"},
		{"a user part with an empty name and a password, then a query user", "postgres://:Pw7@127.0.0.1:1/app?user=u"},
		{"an empty path, then a query dbname", "postgres://127.0.0.1:1/?dbname=app"},
		{"a host list with no ports, then a query port list", "postgres://127.0.0.1,127.0.0.1/app?port=1,2"},
		{"a query password with a user part", "postgres://u@127.0.0.1:1/app?password=Pw7&sslmode=disable"},
		{"an ssl=true alone", "postgres://u@127.0.0.1:1/app?ssl=true"},
		{"an empty password in the user part, then a query password (the driver takes none from the user part)", "postgres://mon:@127.0.0.1:1/postgres?password=Kx9"},
	} {
		if _, err := Parse(c.dsn, which); err != nil {
			t.Errorf("Parse (%s): %v, want it parsed", c.name, err)
		}
		if _, err := ParsePool(c.dsn, which); err != nil {
			t.Errorf("ParsePool (%s): %v, want it parsed", c.name, err)
		}
	}
}
