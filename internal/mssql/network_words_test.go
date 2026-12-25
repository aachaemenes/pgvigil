package mssql

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
)

// The connect's own network error, which the dialer notes and withNetwork joins to a driver error that dropped it (a
// TLS handshake's), is joined in pgvigil's words: the driver's text of it names the address and the port the connect
// went to ('read tcp 10.0.0.1:51432->10.0.0.2:5555: ...'), and in the key=value and ODBC forms that port can be a
// password's text after a ';'. The host the words name is the opener's for the string: named only where it cannot be
// a password's text, and the partner's words where the string names a failover partner. The joined error still reads
// as a server that never answered.
func TestWithNetworkJoinsTheWords(t *testing.T) {
	for _, c := range []struct{ label, dsn, words string }{
		{"the server before the password", "server=sql1;user id=u;password=Ab3", config.MSSQLNetWords("sql1", "")},
		{"a server only the password's tail gives", "user id=u;password=Ab3;server=W0hmark", config.MSSQLNetWords("", "")},
		{"a failover partner only the password's tail gives", "server=sql1;user id=u;password=Ab3;failover partner=W0fomark", config.MSSQLNetPartnerWords("")},
	} {
		d := &deadlineDialer{dsn: c.dsn}
		d.note(&net.OpError{Op: "read", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 5555},
			Err: os.NewSyscallError("read", syscall.ECONNRESET)})
		drv := errors.New("TLS Handshake failed: remote error: tls: handshake failure")
		got := d.withNetwork(context.Background(), drv)
		s := got.Error()
		t.Logf("%s, joined: %q", c.label, s)
		for _, m := range []string{"5555", "10.0.0.2", "W0hmark", "W0fomark"} {
			if strings.Contains(s, m) {
				t.Errorf("%s: the joined error holds %s: %q", c.label, m, s)
			}
		}
		if !strings.Contains(s, drv.Error()) || !strings.Contains(s, c.words) {
			t.Errorf("%s: %q does not give the driver's error and the words %q", c.label, s, c.words)
		}
		if !collect.NoAnswer(got) {
			t.Errorf("%s: the joined error is not read as no answer: %q", c.label, s)
		}
	}
}
