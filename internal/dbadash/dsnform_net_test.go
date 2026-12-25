package dbadash

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// A DBA Dash repository read whose connect failed on the network is given in pgvigil's words, which name the host the
// string's server value gives and never the port the connect went to: in the key=value and ODBC forms a password
// written with a ';' as it is can end in port= and its own text, and the driver's text names that port ('unable to
// open tcp connection with host '127.0.0.1:49157': dial tcp 127.0.0.1:49157: ...'). A real connect to a port nothing
// listens on, no SQL Server needed.
func TestReadNetWordsNameNoPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	words := config.MSSQLNetWords("127.0.0.1", "connection refused")
	for _, c := range []struct{ form, dsn string }{
		{"key=value, a port only the password's tail gives", "server=127.0.0.1;user id=u;password=Ab3;port=" + p},
		{"ODBC, a port only the password's tail gives", "odbc:server=127.0.0.1;uid=u;pwd=Ab3;port=" + p},
		{"key=value, the plain string's own port in its server value", "server=127.0.0.1," + p + ";user id=u;password=Ab3"},
		{"URL, the plain string's own port", "sqlserver://u:Ab3@127.0.0.1:" + p},
	} {
		_, err := Read(context.Background(), c.dsn)
		if err == nil {
			t.Errorf("%s: a read of a closed port answered", c.form)
			continue
		}
		got := err.Error()
		t.Logf("%s: %q", c.form, got)
		if strings.Contains(got, p) {
			t.Errorf("%s: the reason holds the port %s: %q", c.form, p, got)
		}
		if !strings.Contains(got, words) {
			t.Errorf("%s: %q does not give the words %q", c.form, got, words)
		}
	}
}

// The read's connect error: a network error (a net.OpError or a DNS error in its chain, or a text that names the
// string's own port, as the driver writes a TLS handshake's error and a read's in the login, their type lost) is given
// in the network words, a reason only from the fixed three; a TLS handshake's error, a server's error and any other
// error in fixed words of their own - no driver or server text of a failed open is kept.
func TestReadConnectErrWords(t *testing.T) {
	const dsn = "server=sql1;user id=u;password=Ab3;port=5555"
	addr := &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 5555}
	dial := func(err error) error {
		return fmt.Errorf("unable to open tcp connection with host 'sql1:5555': %w", &net.OpError{Op: "dial", Net: "tcp", Addr: addr, Err: err})
	}
	for _, c := range []struct {
		label  string
		err    error
		reason string
	}{
		{"a refused dial", dial(os.NewSyscallError("connect", syscall.ECONNREFUSED)), "connection refused"},
		{"a refused dial with Windows' own number", dial(os.NewSyscallError("connectex", syscall.Errno(10061))), "connection refused"},
		{"a dial that ran out of time", dial(os.ErrDeadlineExceeded), "timed out"},
		{"a host the resolver does not hold", &net.DNSError{Err: "no such host", Name: "sql1", IsNotFound: true}, "no such host"},
		{"a network the host cannot reach", dial(os.NewSyscallError("connect", syscall.ENETUNREACH)), ""},
		{"a TLS handshake's read, its type lost", errors.New("TLS Handshake failed: read tcp 10.0.0.1:51432->10.0.0.2:5555: read: connection reset by peer"), ""},
		{"a login's read, its type lost", errors.New("login error: read tcp 10.0.0.1:51432->10.0.0.2:5555: i/o timeout"), ""},
	} {
		got := connectErr(dsn, c.err).Error()
		if strings.Contains(got, "5555") || strings.Contains(got, "10.0.0.2") {
			t.Errorf("%s: holds the port or the address: %q", c.label, got)
		}
		if want := config.MSSQLNetWords("sql1", c.reason); got != want {
			t.Errorf("%s: %q, want %q", c.label, got, want)
		}
	}
	// no driver text of a failed open is kept: a TLS handshake's error (its text can name a host a 'host name in
	// certificate' key gave after a ';'), a server's own error by its number alone (its message repeats the login's and
	// the database's names), anything else in fixed words - each with a mark, and none of it in the words
	for _, c := range []struct {
		label string
		err   error
		want  string
	}{
		{"a TLS handshake's error naming the tail's certificate host", errors.New("TLS Handshake failed: x509: certificate is valid for sql1, not W0mark"), config.MSSQLTLSWords("sql1")},
		{"a TLS handshake's error that keeps its type", fmt.Errorf("TLS Handshake failed: %w", errors.New("x509: certificate is valid for sql1, not W0mark")), config.MSSQLTLSWords("sql1")},
		{"a TLS certificate the parser refuses", errors.New("TLS Handshake failed: tls: failed to parse certificate from server: x509: negative serial number"), config.MSSQLTLSWords("sql1")},
		{"a refused sign-in naming the tail's user", mssql.Error{Number: 18456, Message: "Login failed for user 'W0mark'."}, config.MSSQLServerRefusedWords(18456)},
		{"a database the tail named", mssql.Error{Number: 4060, Message: `Cannot open database "W0mark" requested by the login. The login failed.`}, config.MSSQLServerRefusedWords(4060)},
		{"a logon trigger's refusal", fmt.Errorf("login: %w", mssql.Error{Number: 17892, Message: "Logon failed for login 'u' due to trigger execution: W0mark"}), config.MSSQLServerRefusedWords(17892)},
		{"an error of no known class", errors.New("the driver failed: W0mark"), config.MSSQLOpenFailedWords()},
	} {
		got := connectErr(dsn, c.err).Error()
		if strings.Contains(got, "W0mark") {
			t.Errorf("%s: holds the mark: %q", c.label, got)
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.label, got, c.want)
		}
	}
	if w := config.MSSQLServerRefusedWords(18456); !strings.Contains(w, "refused the sign-in") {
		t.Errorf("a wrong password does not say it was the sign-in: %q", w)
	}
	// no port given: a TLS handshake's read with its type lost is a TLS failure, not the network's
	tlsRead := errors.New("TLS Handshake failed: read tcp 10.0.0.1:51432->10.0.0.2:1433: read: connection reset by peer")
	if got := connectErr("server=sql1;user id=u;password=Ab3", tlsRead).Error(); got != config.MSSQLTLSWords("sql1") {
		t.Errorf("no port given: %q", got)
	}
}

// The words name the host only where it cannot be a password's text. In the key=value and ODBC forms a password
// written with a ';' as it is ends at that ';', and a server key after it is that password's text, which the driver
// dials: 'user id=u;password=Ab3;server=W0hmark' is the password 'Ab3;server=W0hmark' of a string that relies on the
// driver's default host. So the network and the TLS words name the host for a URL, for a string with no password key,
// and for one whose server keys all stand before its first password key, read as the driver reads the keys (the
// key=value form folds a synonym to its key, the ODBC form folds none); otherwise they say "the server". A string that
// names a failover partner names neither host: the driver dials the partner after any failure of the server's own
// connect and returns the partner's error alone, which is not the server's network failure.
func TestReadConnectErrHostOnlyWhereNoTail(t *testing.T) {
	dnsErr := func(name string) error { return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true} }
	tlsErr := func(name string) error {
		return errors.New("TLS Handshake failed: tls: failed to verify certificate: x509: certificate is valid for " + name + ", not sql1")
	}
	check := func(label, dsn, mark string, err error, want string) {
		t.Helper()
		got := connectErr(dsn, err).Error()
		if mark != "" && strings.Contains(strings.ToLower(got), strings.ToLower(mark)) {
			t.Errorf("%s: holds the password's tail %s: %q", label, mark, got)
		}
		if got != want {
			t.Errorf("%s: %q, want %q", label, got, want)
		}
	}
	for _, c := range []struct{ label, dsn string }{
		{"key=value, server after the password", "user id=u;password=Ab3;server=W0hmark"},
		{"key=value, data source after the password", "user id=u;password=Ab3;data source=W0hmark"},
		{"key=value, address after the password", "user id=u;password=Ab3;address=W0hmark"},
		{"key=value, addr after the password", "user id=u;password=Ab3;addr=W0hmark"},
		{"key=value, network address after the password", "user id=u;password=Ab3;network address=W0hmark"},
		{"key=value, pwd and then Server", "uid=u;pwd=Ab3;Server=W0hmark"},
		{"key=value, a server before the password and another after it", "server=sql1;user id=u;password=Ab3;data source=W0hmark"},
		{"ODBC, server after the password", "odbc:user id=u;password=Ab3;server=W0hmark"},
	} {
		check(c.label+", the network", c.dsn, "W0hmark", dnsErr("W0hmark"), config.MSSQLNetWords("", "no such host"))
		check(c.label+", the TLS handshake", c.dsn, "W0hmark", tlsErr("W0hmark"), config.MSSQLTLSWords(""))
	}
	// the host is still named where it cannot be a password's text
	for _, c := range []struct{ label, dsn string }{
		{"key=value, the server before the password", "server=sql1;user id=u;password=Ab3"},
		{"key=value, Data Source before pwd", "Data Source=sql1;uid=u;pwd=Ab3"},
		{"key=value, no password key", "server=sql1;integrated security=sspi"},
		{"key=value, no server key (the driver's own default)", "user id=u;password=Ab3"},
		{"ODBC, the server before the password", "odbc:server=sql1;user id=u;password=Ab3"},
		// the ODBC form folds no synonym: a data source after the password is no key the driver dials
		{"ODBC, a data source after the password", "odbc:server=sql1;user id=u;password=Ab3;data source=W0hmark"},
		{"URL", "sqlserver://u:Ab3@sql1:1433"},
	} {
		cfg, err := msdsn.Parse(c.dsn)
		if err != nil || cfg.Host == "" || strings.Contains(cfg.Host, "W0hmark") {
			t.Errorf("%s: the driver's host %q (%v)", c.label, cfg.Host, err)
			continue
		}
		check(c.label+", the network", c.dsn, "W0hmark", dnsErr("x"), config.MSSQLNetWords(cfg.Host, "no such host"))
		check(c.label+", the TLS handshake", c.dsn, "W0hmark", tlsErr("x"), config.MSSQLTLSWords(cfg.Host))
	}
	// a failover partner: the error is the partner's, after the server's own connect failed
	for _, c := range []struct{ label, dsn string }{
		{"key=value, a partner after the password", "server=sql1;user id=u;password=Ab3;failover partner=W0fomark"},
		{"key=value, a partner the string names before the password", "server=sql1;failover partner=sql2;user id=u;password=Ab3"},
		{"ODBC, a partner after the password", "odbc:server=sql1;user id=u;password=Ab3;failoverpartner=W0fomark"},
	} {
		check(c.label+", the network", c.dsn, "W0fomark", dnsErr("W0fomark"), config.MSSQLNetPartnerWords("no such host"))
		check(c.label+", the TLS handshake", c.dsn, "W0fomark", tlsErr("W0fomark"), config.MSSQLTLSPartnerWords())
	}
	// the partner's login read with its type lost names the partner's own port
	check("a partner's login read naming its failover port", "server=sql1;user id=u;password=Ab3;failover partner=sql2;failoverport=6666", "",
		errors.New("login error: read tcp 10.0.0.1:51432->10.0.0.3:6666: i/o timeout"), config.MSSQLNetPartnerWords(""))
}

// A host that holds '=', ';', a quote or a space is never named, in any form: it is the string's other keys run
// together, never a name a server has. With the ';' left out before the password, 'server=sql1 password=W0hmark;user
// id=mon' gives the driver no password key and the host 'sql1 password=W0hmark' (the key=value form reads a value to
// its ';'), and the ODBC form's bare value does the same; a braced or quoted server value can hold a ';' and a password
// key. Each row first reads the driver's own host for its string, so the case is the driver's and not the row's, then
// wants the words to say "the server" and hold no part of the tail.
func TestReadConnectErrHostHoldsNoKeyText(t *testing.T) {
	dnsErr := &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}
	tlsErr := errors.New("TLS Handshake failed: tls: failed to verify certificate: x509: certificate is valid for sql9, not x")
	for _, c := range []struct{ label, dsn string }{
		{"key=value, the ';' left out before the password", "server=sql1 password=W0hmark;user id=mon;encrypt=disable"},
		{"ODBC, the ';' left out before the password", "odbc:server=sql1 password={W0hmark}"},
		{"ODBC, a braced server value that holds a password key", "odbc:server={sql1;password=W0hmark}"},
		{"key=value, a quoted server value that holds a password key", `server="sql1;password=W0hmark";user id=mon`},
		{"key=value, a '=' in the server value", "server=sql1=W0hmark;user id=mon"},
		{"key=value, a single quote in the server value", "server=sql1'W0hmark;user id=mon"},
		{"key=value, a double quote in the server value", `server=sql1"W0hmark;user id=mon`},
		{"key=value, a tab in the server value", "server=sql1\tW0hmark;user id=mon"},
		{"key=value, a no-break space in the server value", "server=sql1 W0hmark;user id=mon"},
		// the two forms mixed: a URL whose host is a key=value string's other keys (net/url takes ';' and '=' in a
		// host, and the driver takes u.Host whole when it names no port: msdsn conn_str.go L909-L911)
		{"URL, a host that holds the other form's keys", "sqlserver://sql1;database=DBADashDB;uid=mon;pwd=W0hmark"},
		// a ';' with no '=' beside it: the host is refused by its ';' alone
		{"URL, a host that holds a ';' and no '='", "sqlserver://sql1;W0hmark?database=DBADashDB"},
		{"ODBC, a braced server value that holds a ';' and no '='", "odbc:server={sql1;W0hmark};uid=mon"},
	} {
		cfg, err := msdsn.Parse(c.dsn)
		if err != nil || !strings.Contains(cfg.Host, "W0hmark") {
			t.Errorf("%s: the driver's host %q (%v): not the case the row is for", c.label, cfg.Host, err)
			continue
		}
		for _, e := range []struct {
			kind string
			err  error
			want string
		}{
			{"the network", dnsErr, config.MSSQLNetWords("", "no such host")},
			{"the TLS handshake", tlsErr, config.MSSQLTLSWords("")},
		} {
			got := connectErr(c.dsn, e.err).Error()
			if strings.Contains(strings.ToLower(got), "w0hmark") {
				t.Errorf("%s, %s: holds the password's tail: %q", c.label, e.kind, got)
			}
			if got != e.want {
				t.Errorf("%s, %s: %q, want %q", c.label, e.kind, got, e.want)
			}
		}
	}
	// the URL form takes the same rule: a host the URL gives is named only where it holds none of those bytes
	if got := hostShown("sqlserver://u:Ab3@sql1", "sql1 password=W0hmark"); got != "" {
		t.Errorf("a URL whose host holds a space: named %q, want none", got)
	}
	// a guard: a host of a real server's form is still named - letters, digits, '-', '.', with an instance after '\'
	const plain = `server=sql-1.corp.example\inst1;user id=u;password=Ab3`
	if got := connectErr(plain, dnsErr).Error(); got != config.MSSQLNetWords("sql-1.corp.example", "no such host") {
		t.Errorf("a plain host: %q", got)
	}
}

// The driver sends a 'change password' value as the new password (msdsn conn_str.go L64, L442), and one written with a
// ';' as it is ends at that ';' as the password does: a server key after it is its text. So the host is named only
// where no server key stands after the first password or 'change password' key. Each row reads the driver's own host
// first (the case is the driver's), then wants the words to say "the server" and hold no part of the tail.
func TestReadConnectErrHostAfterChangePassword(t *testing.T) {
	dnsErr := &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}
	tlsErr := errors.New("TLS Handshake failed: tls: failed to verify certificate: x509: certificate is valid for sql9, not x")
	for _, c := range []struct{ label, dsn string }{
		{"key=value, a server after 'change password' and before the password", "user id=mon;change password=Ab3;server=W0hmark;password=Old"},
		{"key=value, a server after 'change password' and no password key", "user id=mon;change password=Ab3;server=W0hmark"},
		{"ODBC, a server after 'change password'", "odbc:user id=mon;change password=Ab3;server=W0hmark"},
	} {
		cfg, err := msdsn.Parse(c.dsn)
		if err != nil || !strings.Contains(cfg.Host, "W0hmark") {
			t.Errorf("%s: the driver's host %q (%v): not the case the row is for", c.label, cfg.Host, err)
			continue
		}
		for _, e := range []struct {
			kind string
			err  error
			want string
		}{
			{"the network", dnsErr, config.MSSQLNetWords("", "no such host")},
			{"the TLS handshake", tlsErr, config.MSSQLTLSWords("")},
		} {
			got := connectErr(c.dsn, e.err).Error()
			if strings.Contains(strings.ToLower(got), "w0hmark") {
				t.Errorf("%s, %s: holds the tail: %q", c.label, e.kind, got)
			}
			if got != e.want {
				t.Errorf("%s, %s: %q, want %q", c.label, e.kind, got, e.want)
			}
		}
	}
}

// A database the login cannot open is sent by SQL Server as 4060 and then 18456, and the driver returns the login's
// LAST error with every error of it in All (go-mssqldb v1.11.2 token.go getError): its Number is 18456. The words are
// 4060's when All holds it, so the operator is sent to the database's name and not to the password; otherwise the
// Number's - never All's first, which a logon trigger's own error can be.
func TestReadServerNumberReadsAll(t *testing.T) {
	const dsn = "server=sql1;user id=u;password=Ab3"
	login := mssql.Error{Number: 18456, Message: "Login failed for user 'u'."}
	pair := mssql.Error{Number: 18456, Message: login.Message, All: []mssql.Error{
		{Number: 4060, Message: `Cannot open database "W0dbmark" requested by the login. The login failed.`}, login}}
	trigger := mssql.Error{Number: 17892, Message: "Logon failed for login 'u' due to trigger execution.", All: []mssql.Error{
		{Number: 50000, Message: "W0trmark"}, {Number: 17892, Message: "Logon failed for login 'u' due to trigger execution."}}}
	// a database that does not exist as SQL Server 2017 and 2022 answer this driver's login (read on both
	// servers: Number 4063, All [4063]): 4063 alone, the login asking for its database without the fatal flag
	missing := mssql.Error{Number: 4063, Message: `Cannot open database "W0dbmark" that was requested by the login. Using the user default database "master" instead.`}
	missing.All = []mssql.Error{missing}
	for _, c := range []struct {
		label string
		err   error
		want  int32
	}{
		{"a database the login cannot open, as the driver returns it", pair, 4060},
		{"the same, wrapped", fmt.Errorf("login: %w", pair), 4060},
		{"the same, by pointer", &pair, 4060},
		{"a database that does not exist, as SQL Server 2017 and 2022 answer this driver", missing, 4063},
		{"the same, wrapped", fmt.Errorf("login: %w", missing), 4063},
		{"a refused sign-in alone", mssql.Error{Number: 18456, Message: login.Message, All: []mssql.Error{login}}, 18456},
		{"a logon trigger's own error before its 17892", trigger, 17892},
	} {
		got := connectErr(dsn, c.err).Error()
		if strings.Contains(got, "W0dbmark") || strings.Contains(got, "W0trmark") {
			t.Errorf("%s: holds the mark: %q", c.label, got)
		}
		if want := config.MSSQLServerRefusedWords(c.want); got != want {
			t.Errorf("%s: %q, want %q", c.label, got, want)
		}
		// the database's words, so the operator is sent to the database's name and not to the password
		if (c.want == 4060 || c.want == 4063) && !strings.Contains(got, "could not open the database") {
			t.Errorf("%s: %q, want the database's words", c.label, got)
		}
	}
}

// A login that stalls past the read's time limit: the driver's login read returns the context's own error, bare
// (go-mssqldb v1.11.2 token.go nextToken), which is the network's, timed out. A cancel names no class.
func TestReadConnectErrDeadline(t *testing.T) {
	const dsn = "server=sql1;user id=u;password=Ab3"
	for _, err := range []error{context.DeadlineExceeded, fmt.Errorf("login: %w", context.DeadlineExceeded)} {
		if got, want := connectErr(dsn, err).Error(), config.MSSQLNetWords("sql1", "timed out"); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
	if got, want := connectErr(dsn, context.Canceled).Error(), config.MSSQLOpenFailedWords(); got != want {
		t.Errorf("a cancel: %q, want %q", got, want)
	}
}

// End to end: a server that takes the connection and never answers, the read's context ending after 5 s - the words
// are the network's, timed out, whichever error the driver returns at that point (its own read's timeout or the
// context's deadline). The row waits 30 s at most for the read to return.
func TestReadStalledLoginTimesOut(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	held := make(chan net.Conn, 8)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				close(held)
				return
			}
			held <- c
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		for c := range held {
			_ = c.Close()
		}
	})
	p := l.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Read(ctx, fmt.Sprintf("server=127.0.0.1,%d;encrypt=disable;user id=u;password=Ab3", p))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a server that never answers: the read answered")
		}
		got := err.Error()
		t.Logf("a stalled server: %q", got)
		if want := config.MSSQLNetWords("127.0.0.1", "timed out"); got != want {
			t.Errorf("a stalled server: %q, want %q", got, want)
		}
	case <-time.After(30 * time.Second):
		t.Error("a stalled server: the read did not return in 30 s")
	}
}
