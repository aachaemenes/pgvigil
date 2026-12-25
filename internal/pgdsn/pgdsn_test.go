package pgdsn

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
)

const which = "the test's dsn"

// A form: a connection string and the words its refusal gives (nil: it parses). Ab3 and W0mark are a password's
// parts and pgvigil-dsn a file's path: none of them may be in a refusal.
type form struct {
	name, dsn string
	words     func(string) string
}

func forms(t *testing.T) []form {
	dir := t.TempDir()
	sf := filepath.Join(dir, "pgvigil-dsn-service.conf")
	if err := os.WriteFile(sf, []byte("[other]\nhost=127.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return []form{
		{"keyword, a value with an unquoted space", "host=127.0.0.1 port=1 user=u password=Ab3 W0mark dbname=x", config.DSNParseWords},
		{"URL, an '&' in the query's password", "postgres://u@127.0.0.1:1/x?password=Ab3&W0mark", config.DSNParseWords},
		// pgx (as libpq) ends the user and password at the first '@': the password's tail is the host
		{"URL, an '@' in the password", "postgres://u:Ab3@W0mark@127.0.0.1:1/x", config.DSNAtWords},
		// two raw '@': refused by their count before the driver reads the hosts (the driver would read the host list
		// 'W0,mark@127.0.0.1', the second host holding the '@')
		{"URL, an '@' in the password, the tail in a second host", "postgres://u:Ab3@W0,mark@127.0.0.1:1/x", config.DSNAtWords},
		{"keyword, a host holding an '@'", "host=W0mark@127.0.0.1 port=1 user=u password=Ab3 dbname=x", config.DSNHostAtWords},
		// the first host is clean, the second (a fallback) holds the '@'
		{"keyword, a fallback host holding an '@'", "host=127.0.0.1,W0@mark port=1 user=u password=Ab3 dbname=x", config.DSNHostAtWords},
		// a URL host's %40 is decoded to an '@'
		{"URL, a host written with %40", "postgres://u:Ab3@W0%40mark:1/x", config.DSNHostAtWords},
		// strings that read as URLs without the exact prefix: the driver would read each as keyword=value text and
		// send the text before the '=' (the password with it) to a server as a setting's name
		{"URL with an upper-case scheme", "Postgres://u:Ab3W0mark@127.0.0.1:1/x?sslmode=disable", config.DSNSchemeWords},
		{"URL with a space before it", " postgres://u:Ab3W0mark@127.0.0.1:1/x?sslmode=disable", config.DSNSchemeWords},
		{"URL with a byte-order mark before it", "\ufeffpostgres://u:Ab3W0mark@127.0.0.1:1/x?sslmode=disable", config.DSNSchemeWords},
		{"URL with another scheme", "postgresql+psycopg2://u:Ab3W0mark@127.0.0.1:1/x?sslmode=disable", config.DSNSchemeWords},
		// a setting's name the driver would send that holds a byte no setting's name holds: the net under the scheme's
		// rule for a form not listed there
		{"keyword, a setting's name holding a '/'", "host=127.0.0.1 port=1 user=u dbname=x Ab3/W0mark=1", config.DSNParseWords},
		{"keyword, a custom setting", "host=127.0.0.1 port=1 user=u dbname=x my_app.setting_1=on", nil},
		// PostgreSQL's custom names also take a '$' after the first character and any byte over 127
		{"keyword, a custom setting holding a '$'", "host=127.0.0.1 port=1 user=u dbname=x myapp.tenant$id=7", nil},
		{"keyword, a custom setting holding a byte over 127", "host=127.0.0.1 port=1 user=u dbname=x myapp.zoné=1", nil},
		// a byte-order mark (a file PowerShell 5.1 wrote) before a keyword string: the driver would read it into the
		// first key, so the words name the mark, for a string led by spaces too
		{"keyword with a byte-order mark before it", string(rune(0xFEFF)) + "host=127.0.0.1 port=1 user=u password=Ab3 dbname=x", config.DSNMarkWords},
		{"keyword with spaces and then a byte-order mark before it", " " + string(rune(0xFEFF)) + "host=127.0.0.1 port=1 user=u password=Ab3 dbname=x", config.DSNMarkWords},
		{"keyword, a '://' inside a quoted value", "host=127.0.0.1 port=1 user=u dbname=x application_name='a://b'", nil},
		// the longer prefix: the rule reads it as it reads postgres://
		{"URL in postgresql://, an '@' and then a '/' in the password", "postgresql://u:Ab3@Wx/W0mark@127.0.0.1:1/x", config.DSNAtWords},
		{"URL in postgresql://, the password's '@' written %40", "postgresql://u:Ab3%40W0mark@127.0.0.1:1/x", nil},
		{"URL, a '?' in the user name", "postgres://u?Ab3:W0mark@127.0.0.1:1/x", config.DSNQueryAtWords},
		{"a CA file that cannot be read", "host=127.0.0.1 port=1 user=u password=Ab3 dbname=x sslmode=verify-full sslrootcert=/nonexistent/pgvigil-dsn/ca.pem", config.DSNFileWords},
		{"a key and a certificate that cannot be read", "host=127.0.0.1 port=1 user=u password=Ab3 dbname=x sslmode=require sslcert=/nonexistent/pgvigil-dsn/c.pem sslkey=/nonexistent/pgvigil-dsn/k.pem", config.DSNFileWords},
		{"a service file that cannot be read", "service=pgvigil servicefile=/nonexistent/pgvigil-dsn/pg_service.conf user=u password=Ab3", config.DSNFileWords},
		{"a service the service file does not hold", "service=pgvigil servicefile=" + sf + " user=u password=Ab3", config.DSNFileWords},
		{"keyword, a string that parses", "host=127.0.0.1 port=1 user=u password=Ab3 dbname=x", nil},
		{"URL, the password's '@' written %40", "postgres://u:Ab3%40W0mark@127.0.0.1:1/x", nil},
		// the driver ends the user and password at the first '@' or '/': a password holding an '@' and after it a '/'
		// leaves a host with no '@' (Wx) and the rest in the database
		{"URL, an '@' and then a '/' in the password", "postgres://u:Ab3@Wx/W0mark@127.0.0.1:1/x", config.DSNAtWords},
		// a '/' before the '@' ends the search with no user part: the user's name is the host, the rest the database
		{"URL, a '/' in the password", "postgres://u:/W0mark@127.0.0.1:1/x", config.DSNAtWords},
		{"URL, a '/' in the user name", "postgres://u/Ab3:W0mark@127.0.0.1:1/x", config.DSNAtWords},
		{"URL, an '@' in the database name", "postgres://u:Ab3@127.0.0.1:1/W0@mark", config.DSNAtWords},
		{"URL, the database name's '@' written %40", "postgres://u:Ab3@127.0.0.1:1/W0%40mark", nil},
		// with no path, an '@' after the '?' ends the user part there: the host before the '?' is the user's name and
		// the query value's text after the '@' is the host
		{"URL with no path, an '@' in the query's password", "postgres://127.0.0.1:1?password=Ab3@W0mark", config.DSNQueryAtWords},
		{"URL with no path, a '?' in the password", "postgres://u:Ab3?W0mark@127.0.0.1:1", config.DSNQueryAtWords},
		{"URL with no path, the password's '?' written %3F", "postgres://u:Ab3%3FW0mark@127.0.0.1:1", nil},
		// a password holding '@', then '?' and '=': the host is the text between them, the rest a query value
		{"URL, an '@' then a '?' in the password", "postgres://u:Ab3@Bx7mark?c=d@127.0.0.1:1/x", config.DSNAtWords},
		// a query password holding an '@' and after it a '/', with no path before the '?': the host and the database
		// are the password's tail
		{"URL with no path, an '@' and a '/' in the query's password", "postgres://127.0.0.1:1?password=Ab3@Hy7mark/W0mark", config.DSNQueryAtWords},
		// a password holding a '/' and after it a '?': no user part is taken, the text between them is the database
		{"URL, a '/' then a '?' in the password", "postgres://u:/W0mark?c=d@127.0.0.1:1/x", config.DSNAtWords},
		// the shapes the rule cannot tell from those three, refused with them
		{"URL, an '@' in a query value after the user part", "postgres://u:Ab3@127.0.0.1:1/x?application_name=W0@mark", config.DSNAtWords},
		{"URL, a '?' in the password with a path", "postgres://u:Ab3?W0mark@127.0.0.1:1/x", config.DSNQueryAtWords},
		{"URL, an '@' in the query's password after a path", "postgres://127.0.0.1:1/x?password=Ab3@W0mark", config.DSNAtWords},
		// a raw ':', ',' or '[' in a password stays inside the user part: the driver cuts the user at the first ':'
		// and reads the host only after the '@'
		{"URL, a ':' in the password", "postgres://u:Ab3:W0mark@127.0.0.1:1/x", nil},
		{"URL, a ',' in the password", "postgres://u:Ab3,W0mark@127.0.0.1:1/x", nil},
		{"URL, a '[' in the password", "postgres://u:Ab3[W0mark@127.0.0.1:1/x", nil},
		// strings the rule passes that the driver refuses: its words, never its message (which names the text)
		{"URL, a '%' that is no escape in the password", "postgres://u:Ab3%W0mark@127.0.0.1:1/x", config.DSNParseWords},
		{"URL, a '%' that is no escape in the query's password", "postgres://u@127.0.0.1:1/x?password=Ab3%W0mark", config.DSNParseWords},
		{"URL, an '&' then two '=' in the query's password", "postgres://u@127.0.0.1:1/x?password=Ab3&W0=mark=x", config.DSNParseWords},
	}
}

// A raw ':', ',' or '[' in a password is the password the string meant.
func TestParseKeepsAPasswordsOtherCharacters(t *testing.T) {
	for _, c := range []struct{ dsn, password string }{
		{"postgres://u:Ab3:W0mark@127.0.0.1:1/x", "Ab3:W0mark"},
		{"postgres://u:Ab3,W0mark@127.0.0.1:1/x", "Ab3,W0mark"},
		{"postgres://u:Ab3[W0mark@127.0.0.1:1/x", "Ab3[W0mark"},
	} {
		cfg, err := Parse(c.dsn, which)
		if err != nil {
			t.Errorf("Parse: %v", err)
			continue
		}
		if cfg.Password != c.password || cfg.Host != "127.0.0.1" || cfg.User != "u" || cfg.Database != "x" {
			t.Errorf("password %q host %q user %q database %q: want %q, 127.0.0.1, u, x", cfg.Password, cfg.Host, cfg.User, cfg.Database, c.password)
		}
	}
}

// The cures the words give: a database name's '@' written %40 and a password's '?' written %3F parse to the text
// the string meant.
func TestParseTakesTheCures(t *testing.T) {
	cfg, err := Parse("postgres://u:Ab3@127.0.0.1:1/W0%40mark", which)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Database != "W0@mark" || cfg.Host != "127.0.0.1" || cfg.Password != "Ab3" {
		t.Errorf("database %q host %q password %q: want W0@mark, 127.0.0.1, Ab3", cfg.Database, cfg.Host, cfg.Password)
	}
	cfg, err = Parse("postgres://u:Ab3%3FW0mark@127.0.0.1:1", which)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Password != "Ab3?W0mark" || cfg.Host != "127.0.0.1" || cfg.User != "u" {
		t.Errorf("password %q host %q user %q: want Ab3?W0mark, 127.0.0.1, u", cfg.Password, cfg.Host, cfg.User)
	}
	cfg, err = Parse("postgres://u:Ab3@127.0.0.1:1/x?application_name=W0%40mark", which)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.RuntimeParams["application_name"] != "W0@mark" || cfg.Host != "127.0.0.1" {
		t.Errorf("application_name %q host %q: want W0@mark, 127.0.0.1", cfg.RuntimeParams["application_name"], cfg.Host)
	}
	cfg, err = Parse("postgres://127.0.0.1:1/x?password=Ab3%40W0mark", which)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Password != "Ab3@W0mark" || cfg.Host != "127.0.0.1" || cfg.Database != "x" {
		t.Errorf("password %q host %q database %q: want Ab3@W0mark, 127.0.0.1, x", cfg.Password, cfg.Host, cfg.Database)
	}
	cfg, err = Parse("postgres://u:Ab3%2FW0mark@127.0.0.1:1/x", which)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Password != "Ab3/W0mark" || cfg.Host != "127.0.0.1" || cfg.User != "u" || cfg.Database != "x" {
		t.Errorf("password %q host %q user %q database %q: want Ab3/W0mark, 127.0.0.1, u, x", cfg.Password, cfg.Host, cfg.User, cfg.Database)
	}
}

// A Unix-socket folder is a path, not a host name, and may hold an '@': the driver dials it as a socket, and no
// byte of a password can reach a host under the URL rule, so it is not refused - as the first host or a fallback.
func TestParseKeepsASocketFolderWithAnAt(t *testing.T) {
	for _, c := range []struct{ dsn, host, fallback string }{
		{"host=/srv/pg@15/run port=1 user=u password=Ab3 dbname=x", "/srv/pg@15/run", ""},
		{"host=127.0.0.1,/srv/pg@15/run port=1 user=u password=Ab3 dbname=x sslmode=disable", "127.0.0.1", "/srv/pg@15/run"},
		// a folder's space or '=' is the path's own: a host that holds one is refused only where it is no folder
		{"host='/srv/pg sock=a' port=1 user=u password=Ab3 dbname=x", "/srv/pg sock=a", ""},
	} {
		cfg, err := Parse(c.dsn, which)
		if err != nil {
			t.Errorf("Parse(%q): %v", c.dsn, err)
			continue
		}
		fb := false
		for _, f := range cfg.Fallbacks {
			fb = fb || f.Host == c.fallback
		}
		if cfg.Host != c.host || (c.fallback != "" && !fb) {
			t.Errorf("Parse(%q): host %q, %d fallbacks: want %q and a fallback %q", c.dsn, cfg.Host, len(cfg.Fallbacks), c.host, c.fallback)
		}
		if _, err := ParsePool(c.dsn, which); err != nil {
			t.Errorf("ParsePool(%q): %v", c.dsn, err)
		}
	}
}

func wantRefusal(t *testing.T, label string, f form, err error) {
	t.Helper()
	if f.words == nil {
		if err != nil {
			t.Errorf("%s: %q parses, got %v", label, f.dsn, err)
		}
		return
	}
	if err == nil {
		t.Errorf("%s: %q: no refusal, want %q", label, f.dsn, f.words(which))
		return
	}
	got := err.Error()
	if got != f.words(which) {
		t.Errorf("%s: %q, want %q", label, got, f.words(which))
	}
	for _, part := range []string{"Ab3", "W0mark", "pgvigil-dsn", "nonexistent"} {
		if strings.Contains(got, part) {
			t.Errorf("%s: the refusal holds %q: %q", label, part, got)
		}
	}
}

// Parse and ParsePool refuse each form in its own words and hand nothing of the string or of a file's path on.
func TestParseRefusesInTheWords(t *testing.T) {
	for _, f := range forms(t) {
		cfg, err := Parse(f.dsn, which)
		wantRefusal(t, "Parse ("+f.name+")", f, err)
		if err == nil && f.words == nil && (cfg.Host != "127.0.0.1" || cfg.Port != 1 || cfg.User != "u") {
			t.Errorf("Parse (%s): host %q port %d user %q, want 127.0.0.1, 1, u", f.name, cfg.Host, cfg.Port, cfg.User)
		}
		pcfg, err := ParsePool(f.dsn, which)
		wantRefusal(t, "ParsePool ("+f.name+")", f, err)
		if err == nil && f.words == nil && pcfg.ConnConfig.Host != "127.0.0.1" {
			t.Errorf("ParsePool (%s): host %q, want 127.0.0.1", f.name, pcfg.ConnConfig.Host)
		}
	}
}

// A password written %40 is the password with its '@': the refusal is for an '@' written as it is, never for one
// the string encodes.
func TestParseKeepsAnEncodedAt(t *testing.T) {
	cfg, err := Parse("postgres://u:Ab3%40W0mark@127.0.0.1:1/x", which)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Password != "Ab3@W0mark" || cfg.Database != "x" {
		t.Errorf("password %q, database %q: want Ab3@W0mark and x", cfg.Password, cfg.Database)
	}
}
