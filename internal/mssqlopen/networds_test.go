package mssqlopen

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
)

// A SQL Server connect that failed on the network is given in pgvigil's words, which name the host the string's server
// value gives and never the port the connect went to: in the key=value and ODBC forms a password written with a ';' as
// it is can end in port= and its own text, and the driver's text names that port ('unable to open tcp connection
// with host 'sql1:5555': dial tcp 10.0.0.2:5555: ...'). The words stay a network error (collect.NoAnswer reads a server
// that never answered as before), a cancel stays a cancel, and a reason is named only from a fixed few.
func TestConnectNetWords(t *testing.T) {
	const host, port = "sql1", 5555
	addr := &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: port}
	dial := func(err error) *net.OpError { return &net.OpError{Op: "dial", Net: "tcp", Addr: addr, Err: err} }
	wrapped := func(err error) error {
		// go-mssqldb v1.11.2 protocol_go113.go L12-14 (wrapConnErr)
		return fmt.Errorf("unable to open tcp connection with host '%v:%v': %w", host, port, err)
	}
	refused := dial(os.NewSyscallError("connect", syscall.ECONNREFUSED))
	for _, c := range []struct {
		label     string
		err       error
		reason    string
		timeout   bool
		cancelled bool
	}{
		{"a refused dial, as the driver wraps it", wrapped(refused), "connection refused", false, false},
		{"a refused dial through a host dialer, as it comes", refused, "connection refused", false, false},
		{"a refused dial with Windows' own number (WSAECONNREFUSED)", wrapped(dial(os.NewSyscallError("connectex", syscall.Errno(10061)))), "connection refused", false, false},
		{"a dial that ran out of time", wrapped(dial(os.ErrDeadlineExceeded)), "timed out", true, false},
		{"a dial past the connect's deadline", wrapped(dial(context.DeadlineExceeded)), "timed out", true, false},
		{"a host the resolver does not hold", &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}, "no such host", false, false},
		{"a network the host cannot reach: no reason named", wrapped(dial(os.NewSyscallError("connect", syscall.ENETUNREACH))), "", false, false},
		{"a cancelled dial: no reason, and still a cancel", wrapped(dial(context.Canceled)), "", false, true},
		// the driver writes a TLS handshake's error with %v and a read's in the login with %s (tds.go): the type is
		// lost and only the text names the port
		{"a TLS handshake's read, its type lost", errors.New("TLS Handshake failed: read tcp 10.0.0.1:51432->10.0.0.2:5555: read: connection reset by peer"), "", false, false},
		{"a login's read, its type lost", errors.New("login error: read tcp 10.0.0.1:51432->10.0.0.2:5555: i/o timeout"), "", false, false},
		{"a read's error that keeps its type", fmt.Errorf("TLS Handshake flush failed: %w", &net.OpError{Op: "write", Net: "tcp", Addr: addr, Err: syscall.EPIPE}), "", false, false},
	} {
		got := judge(c.err, nil, host, port)
		if got == nil {
			t.Errorf("%s: nil", c.label)
			continue
		}
		s := got.Error()
		if strings.Contains(s, strconv.Itoa(port)) || strings.Contains(s, "10.0.0.2") {
			t.Errorf("%s: holds the port or the address the connect went to: %q", c.label, s)
		}
		if want := config.MSSQLNetWords(host, c.reason); s != want {
			t.Errorf("%s: %q does not give the words %q", c.label, s, want)
		}
		var ne net.Error
		if !errors.As(got, &ne) {
			t.Errorf("%s: %T is not a net.Error (a server that never answered must read so)", c.label, got)
		} else if ne.Timeout() != c.timeout {
			t.Errorf("%s: Timeout() %v, want %v", c.label, ne.Timeout(), c.timeout)
		}
		if errors.Is(got, context.Canceled) != c.cancelled {
			t.Errorf("%s: errors.Is(context.Canceled) %v, want %v", c.label, !c.cancelled, c.cancelled)
		}
		if want := !c.cancelled; collect.NoAnswer(got) != want {
			t.Errorf("%s: collect.NoAnswer %v, want %v", c.label, !want, want)
		}
	}
	// no network error and no port in the text: the TLS handshake's, in the TLS words (the third door)
	for _, c := range []struct {
		err    error
		reason string
	}{
		{errors.New("TLS Handshake failed: tls: failed to parse certificate from server: x509: negative serial number"), ""},
		{errors.New("TLS Handshake failed: x509: certificate is valid for sql1, not sql2"), config.MSSQLTLSReasons[0]},
	} {
		if got, want := judge(c.err, nil, host, port), config.MSSQLTLSWords(host, c.reason); got == nil || got.Error() != want {
			t.Errorf("%q: %v, want %q", c.err.Error(), got, want)
		}
	}
	// no port given (0): a text is judged by its type alone - not the network's, the TLS handshake's
	tlsRead := errors.New("TLS Handshake failed: read tcp 10.0.0.1:51432->10.0.0.2:1433: read: connection reset by peer")
	if got, want := judge(tlsRead, nil, host, 0), config.MSSQLTLSWords(host, ""); got == nil || got.Error() != want {
		t.Errorf("no port given: %v, want %q", got, want)
	}
	// a port that only begins the text's: ':55551' is not ':5555' - not the network's, the TLS handshake's
	other := errors.New("TLS Handshake failed: read tcp 10.0.0.1:51432->10.0.0.2:55551: read: connection reset by peer")
	if got, want := judge(other, nil, host, port), config.MSSQLTLSWords(host, ""); got == nil || got.Error() != want {
		t.Errorf("another port: %v, want %q", got, want)
	}
	// the words name no reason outside the list
	if w := config.MSSQLNetWords(host, "network is unreachable"); strings.Contains(w, "unreachable") || w != config.MSSQLNetWords(host, "") {
		t.Errorf("a reason outside the list is named: %q", w)
	}
	if w := config.MSSQLNetWords("", "timed out"); !strings.HasPrefix(w, "the connect to the server failed on the network (timed out)") {
		t.Errorf("no host: %q", w)
	}
}

// closedPort is a TCP port on 127.0.0.1 that nothing listens on: a dial to it is refused at once.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// A real connect to a port nothing listens on, through every opener entry: a port that only a password's tail gives
// (key=value and ODBC) and a plain string's own port in its server value are both left out of the error, which names
// the server value's host and the refusal. No SQL Server is needed: the dial is refused on 127.0.0.1.
func TestOpenerNetWordsDial(t *testing.T) {
	p := closedPort(t)
	ps := strconv.Itoa(p)
	words := config.MSSQLNetWords("127.0.0.1", "connection refused")
	for _, f := range []struct{ form, dsn string }{
		{"key=value, a port only the password's tail gives", "server=127.0.0.1;user id=u;password=Ab3;port=" + ps},
		{"ODBC, a port only the password's tail gives", "odbc:server=127.0.0.1;uid=u;pwd=Ab3;port=" + ps},
		{"key=value, the plain string's own port in its server value", "server=127.0.0.1," + ps + ";user id=u;password=Ab3"},
		{"URL, the plain string's own port", "sqlserver://u:Ab3@127.0.0.1:" + ps},
	} {
		for _, e := range []struct {
			entry string
			open  func() (*sql.DB, error)
		}{
			{"Open", func() (*sql.DB, error) { return Open(f.dsn) }},
			{"OpenDialer", func() (*sql.DB, error) { return OpenDialer(f.dsn, &net.Dialer{}) }},
			{"OpenDialerCredentials", func() (*sql.DB, error) { return OpenDialerCredentials(f.dsn, "u", "Zz9", &net.Dialer{}) }},
		} {
			label := f.form + ": " + e.entry
			db, err := e.open()
			if err != nil {
				t.Errorf("%s: the opener refused it: %v", label, err)
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			err = db.PingContext(ctx)
			cancel()
			_ = db.Close()
			if err == nil {
				t.Errorf("%s: a connect to a closed port answered", label)
				continue
			}
			s := err.Error()
			t.Logf("%s: %q", label, s)
			if strings.Contains(s, ps) {
				t.Errorf("%s: holds the port %s: %q", label, ps, s)
			}
			if !strings.Contains(s, words) {
				t.Errorf("%s: %q does not give the words %q", label, s, words)
			}
		}
	}
}
