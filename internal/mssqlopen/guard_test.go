package mssqlopen

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// mssqlKeyTwiceForms are SQL Server strings that give one key twice - a synonym of go-mssqldb's counts as its key - as
// a password written with a ';' as it is gives them: the driver keeps the later value, so the text after the ';'
// (W0mark) would be the database, the user or the server the login names, and the server's refusal repeats it. key is
// the key the words name: the driver's own key, or none for a name that is no key of the driver's.
var mssqlKeyTwiceForms = []struct{ form, dsn, key string }{
	{"key=value, a database in the password's tail", "server=127.0.0.1;user id=u;Database=master;password=Ab3;database=W0mark", "database"},
	{"key=value, a user in the password's tail", "server=127.0.0.1;user id=u;password=Ab3;user id=W0mark", "user id"},
	{"key=value, initial catalog after database", "server=127.0.0.1;user id=u;database=master;password=Ab3;initial catalog=W0mark", "database"},
	{"key=value, uid after user id", "server=127.0.0.1;user id=u;password=Ab3;uid=W0mark", "user id"},
	{"key=value, data source after server", "server=127.0.0.1;user id=u;password=Ab3;data source=W0mark", "server"},
	{"key=value, a name that is no driver key, twice", "server=127.0.0.1;user id=u;password=Ab3;W0mark=1;W0mark=2", ""},
	{"ODBC, a database in the password's tail", "odbc:server=127.0.0.1;user id=u;database=master;password=Ab3;database=W0mark", "database"},
	// the server value gives a port (host,port) and a protocol (tcp: or admin:) of its own (msdsn's splitter,
	// conn_str.go L829-842): a later port= or protocol= in a password's tail would move the connect
	{"key=value, a port after the server's own port", "server=127.0.0.1,1433;user id=u;password=Ab3;port=5555", "port"},
	{"key=value, the server's own port after a port", "port=5555;user id=u;password=Ab3;server=127.0.0.1,1433", "port"},
	{"key=value, data source's own port, then a port", "data source=tcp:127.0.0.1,1433;user id=u;password=Ab3;port=5555", "port"},
	{"key=value, a quoted server value's own port", `server=" 127.0.0.1,1433 ";user id=u;password=Ab3;port=5555`, "port"},
	{"key=value, a protocol after the server's own tcp: prefix", "server=tcp:127.0.0.1;user id=u;password=Ab3;protocol=admin", "protocol"},
	{"key=value, a protocol after the server's own admin: prefix", "server=admin:127.0.0.1;user id=u;password=Ab3;protocol=tcp", "protocol"},
}

// mssqlOnceForms give each key once, the password's ';' written as each form writes it: they open.
var mssqlOnceForms = []struct{ form, dsn string }{
	{"key=value, the password in double quotes", `server=127.0.0.1;user id=u;database=master;password="Ab3;database=W0mark"`},
	{"ODBC, the password braced", "odbc:server=127.0.0.1;user id=u;database=master;password={Ab3;database=W0mark}"},
	{"URL", "sqlserver://u:Ab3@127.0.0.1?database=master"},
	// the server's own port or protocol and no other: no key twice
	{"key=value, the server's own port and no port key", "server=127.0.0.1,1433;user id=u;password=Ab3"},
	{"key=value, the server's own tcp: prefix and no protocol key", "server=tcp:127.0.0.1;user id=u;password=Ab3"},
	{"key=value, a ',' with nothing after it gives no port", "server=127.0.0.1,;user id=u;password=Ab3;port=1433"},
	{"key=value, two ',' give no port", "server=a,b,c;user id=u;password=Ab3;port=1433"},
}

func wantWords(t *testing.T, label string, err error, words string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error: the string was taken", label)
		return
	}
	got := err.Error()
	if strings.Contains(got, "W0mark") || strings.Contains(got, "Ab3") {
		t.Errorf("%s: the text holds the password's part: %q", label, got)
	}
	if !strings.Contains(got, words) {
		t.Errorf("%s: %q does not give the words %q", label, got, words)
	}
}

// A string that gives a key twice is refused at every parse of the opener, in words that name the key only when it is
// the driver's own; a string that gives each key once opens.
func TestOpenerKeyTwice(t *testing.T) {
	for _, f := range mssqlKeyTwiceForms {
		words := config.MSSQLDSNKeyTwiceWords(stringWhich, f.key)
		_, err := Open(f.dsn)
		wantWords(t, f.form+": Open", err, words)
		_, err = OpenDialer(f.dsn, nil)
		wantWords(t, f.form+": OpenDialer", err, words)
		_, err = OpenDialerCredentials(f.dsn, "u", "Zz9", nil)
		wantWords(t, f.form+": OpenDialerCredentials", err, words)
		// ARMToken's parse (its credential: no token is asked here)
		_, err = armCredential(f.dsn)
		wantWords(t, f.form+": ARMToken's credential", err, words)
	}
	for _, f := range mssqlOnceForms {
		db, err := Open(f.dsn)
		if err != nil {
			t.Errorf("%s: Open refused a string that gives each key once: %v", f.form, err)
			continue
		}
		_ = db.Close()
	}
}

// loginError is a refusal at the login as go-mssqldb v1.11.2 returns it (tds.go L1418-1422): the last error, its
// message led by 'login error: ', and every error the server sent in All.
func loginError(all ...mssql.Error) mssql.Error {
	e := all[len(all)-1]
	e.All = all
	e.Message = "login error: " + e.Message
	return e
}

func serverError(n int32, msg string) mssql.Error {
	return mssql.Error{Number: n, Class: 14, State: 1, Message: msg, ServerName: "srv"}
}

// A server's message at the connect is kept only under a listed number and when it holds no piece of the string; any
// other is pgvigil's words with the number, the driver's error type kept (errors.As reads its number). An error with
// no server's error that is no network error is the third door's (TestJudgeThirdDoor: a TLS certificate's, the
// parser's refusal among them, in the TLS words); a network error's is TestConnectNetWords.
func TestConnectKeepsListedWordsOnly(t *testing.T) {
	pieces := []string{"ab3", "w0app"}
	for _, c := range []struct {
		label string
		err   error
	}{
		{"18456, the user's name", loginError(serverError(18456, "Login failed for user 'u'."))},
		{"4060 and 18456, the database's name", loginError(serverError(4060, `Cannot open database "sales" requested by the login. The login failed.`), serverError(18456, "Login failed for user 'u'."))},
		{"4063, the database's name and the login's default", loginError(serverError(4063, `Cannot open database "sales" that was requested by the login. Using the user default database "master" instead.`))},
		{"18470", loginError(serverError(18470, "Login failed for user 'u'. Reason: The account is disabled."))},
		{"18486", loginError(serverError(18486, "Login failed for user 'u' because the account is currently locked out. The system administrator can unlock it. "))},
		{"18487", loginError(serverError(18487, "Login failed for user 'u'. Reason: The password of the account has expired."))},
		{"18488", loginError(serverError(18488, "Login failed for user 'u'. Reason: The password of the account must be changed."))},
	} {
		got := judge(c.err, pieces, "sql1", 5555)
		if got == nil || got.Error() != c.err.Error() {
			t.Errorf("%s: kept? got %v, want %q", c.label, got, c.err.Error())
		}
	}
	for _, c := range []struct {
		label  string
		err    error
		number int32
	}{
		{"17892, a logon trigger's refusal (not listed)", loginError(serverError(17892, "Logon failed for login 'u' due to trigger execution.")), 17892},
		{"18456 holding a piece (the app name)", loginError(serverError(18456, "Login failed for user 'W0app'.")), 18456},
		{"a listed one and one not", loginError(serverError(4060, `Cannot open database "sales" requested by the login. The login failed.`), serverError(50000, "W0mark said no")), 50000},
		{"wrapped by a caller", fmt.Errorf("connect: %w", loginError(serverError(2, "W0mark"))), 2},
	} {
		got := judge(c.err, pieces, "sql1", 5555)
		if got == nil {
			t.Errorf("%s: nil", c.label)
			continue
		}
		s := got.Error()
		for _, server := range []string{"W0mark", "W0app", "Logon failed", "Login failed", "Cannot open", "srv"} {
			if strings.Contains(s, server) {
				t.Errorf("%s: the text holds the server's %q: %q", c.label, server, s)
			}
		}
		if !strings.Contains(s, config.MSSQLConnectWords()) || !strings.Contains(s, fmt.Sprintf("(%d)", c.number)) {
			t.Errorf("%s: %q does not give the words with the number %d", c.label, s, c.number)
		}
		var me mssql.Error
		if !errors.As(got, &me) || me.Number != c.number || me.Message != config.MSSQLConnectWords() || len(me.All) != 0 || me.ServerName != "" {
			t.Errorf("%s: the driver's error type with the number and the words alone: %#v", c.label, me)
		}
	}
}

// The pieces a server's message at the connect may not hold are what the login sends of the string but its user, its
// database and its server: the password, a new password, the workstation's and the application's names (pgvigil's own
// application names are no piece).
func TestStringPieces(t *testing.T) {
	cfg, err := msdsn.Parse(`server=Hx\Ix;port=1433;user id=Ux;database=Dx;password=Pw1;change password=Cx;workstation id=Wx;app name=Ax;encrypt=true`)
	if err != nil {
		t.Fatal(err)
	}
	got := stringPieces(cfg)
	for _, want := range []string{"pw1", "cx", "wx", "ax"} {
		if !slices.Contains(got, want) {
			t.Errorf("pieces %q: %q missing", got, want)
		}
	}
	for _, not := range []string{"hx", "ix", "ux", "dx", "1433", "true"} {
		if slices.Contains(got, not) {
			t.Errorf("pieces %q: %q is no piece", got, not)
		}
	}
	own, err := msdsn.Parse("server=h;user id=u;password=Pw1;app name=pgvigil-admin-test")
	if err != nil {
		t.Fatal(err)
	}
	if got := stringPieces(own); slices.Contains(got, "pgvigil-admin-test") || !slices.Contains(got, "pw1") {
		t.Errorf("pieces %q: pgvigil's own application name is no piece, the password is", got)
	}
}

// openerEntries opens dsn through every way into the opener: Open, OpenDialer, OpenDialerCredentials and ARMToken's
// parse (its credential: no token is asked); each error by its entry's name.
func openerEntries(dsn string) map[string]error {
	out := map[string]error{}
	_, out["Open"] = Open(dsn)
	_, out["OpenDialer"] = OpenDialer(dsn, nil)
	_, out["OpenDialerCredentials"] = OpenDialerCredentials(dsn, "u", "Zz9", nil)
	_, out["ARMToken's credential"] = armCredential(dsn)
	return out
}

// An authenticator the driver does not have in this build is refused at the opener's parse, in words that never hold
// its value: go-mssqldb looks the name up exactly (integratedauth/auth.go L50-55) and answers 'provider <name> not
// found' at the connect, after the dial, the pre-login and TLS - a password written with a ';' as it is can end in
// authenticator= and its own text. The driver's lookup is exact, so a name in another case is not one it has.
func TestOpenerRefusesAnAuthenticatorTheDriverLacks(t *testing.T) {
	words := config.MSSQLDSNAuthenticatorWords(stringWhich)
	for _, f := range []struct{ form, dsn string }{
		{"key=value, the mark as the authenticator", "server=127.0.0.1;user id=u;password=Ab3;authenticator=W0mark"},
		{"key=value, krb5 in upper case", "server=127.0.0.1;user id=u;password=Ab3;authenticator=KRB5"},
		{"ODBC, the mark as the authenticator", "odbc:server=127.0.0.1;user id=u;password=Ab3;authenticator=W0mark"},
		{"URL, the mark as the authenticator", "sqlserver://u:Ab3@127.0.0.1?authenticator=W0mark"},
	} {
		for entry, err := range openerEntries(f.dsn) {
			wantWords(t, f.form+": "+entry, err, words)
		}
	}
}

// A fedauth value pgvigil does not open is refused with the driver's own spelling of a value it knows, and with fixed
// words for a value it does not know - never the string's text, which can be a password's tail after a ';'.
func TestOpenerFedauthNamesOnlyAKnownValue(t *testing.T) {
	for _, f := range []struct{ form, dsn string }{
		{"key=value, the mark as the fedauth value", "server=127.0.0.1;user id=u;password=Ab3;fedauth=W0mark"},
		{"URL, the mark as the fedauth value", "sqlserver://u:Ab3@127.0.0.1?fedauth=W0mark"},
	} {
		_, err := Open(f.dsn)
		wantWords(t, f.form+": Open", err, "not one pgvigil opens")
		_, err = OpenDialer(f.dsn, nil)
		wantWords(t, f.form+": OpenDialer", err, "not one pgvigil opens")
	}
	_, err := Open("sqlserver://h?fedauth=activedirectorydefault")
	if err == nil || !strings.Contains(err.Error(), "fedauth ActiveDirectoryDefault is not one pgvigil opens") || strings.Contains(err.Error(), "activedirectorydefault") {
		t.Errorf("a known fedauth value in another case: %v, want the driver's spelling ActiveDirectoryDefault", err)
	}
}

// laterConnector answers its first connect and refuses every later one with err.
type laterConnector struct {
	n   atomic.Int32
	err error
}

func (c *laterConnector) Connect(context.Context) (driver.Conn, error) {
	if c.n.Add(1) == 1 {
		return idleConn{}, nil
	}
	return nil, c.err
}

func (c *laterConnector) Driver() driver.Driver { return nil }

// idleConn is a connection that runs nothing.
type idleConn struct{}

func (idleConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("idleConn runs nothing") }
func (idleConn) Close() error                        { return nil }
func (idleConn) Begin() (driver.Tx, error)           { return nil, errors.New("idleConn runs nothing") }

// A pool's LATER connect is judged as its first: database/sql makes each new connection by the connector's Connect, so
// a second connection, asked while the first is held, gets the wrapper's words for a server's message that is not kept
// (a logon trigger's refusal holding the string's mark here), never the server's message.
func TestPoolLaterConnectIsJudged(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := msdsn.Parse("server=127.0.0.1;user id=u;password=Ab3")
	if err != nil {
		t.Fatal(err)
	}
	c := &laterConnector{err: loginError(serverError(17892, "Logon failed for login 'u' due to trigger execution: W0mark"))}
	db := openGuarded(c, cfg, "")
	defer func() { _ = db.Close() }()
	first, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("the first connect: %v", err)
	}
	defer func() { _ = first.Close() }()
	_, err = db.Conn(ctx)
	if c.n.Load() < 2 {
		t.Fatalf("the second connection was not made by the connector (%d connects)", c.n.Load())
	}
	if err == nil {
		t.Fatal("the later connect gave no error")
	}
	s := err.Error()
	t.Logf("the later connect: %q", s)
	if strings.Contains(s, "W0mark") || strings.Contains(s, "Logon failed") {
		t.Errorf("the later connect holds the server's message: %q", s)
	}
	if !strings.Contains(s, config.MSSQLConnectWords()) || !strings.Contains(s, "(17892)") {
		t.Errorf("the later connect: %q does not give the words with the number 17892", s)
	}
}
