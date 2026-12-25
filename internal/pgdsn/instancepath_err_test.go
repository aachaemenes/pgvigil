package pgdsn

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// startupRefusingServer answers every startup with an ErrorResponse of severity FATAL, SQLSTATE 08P01 and msg, then
// closes the connection: PgBouncer's answer to a client it turns away before any server connection is linked
// (pgbouncer_1_26_1 proto.c L256-270: 08P01 is the code of every error it sends without one of its own).
func startupRefusingServer(t *testing.T, msg string) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				hdr := make([]byte, 4)
				if _, err := io.ReadFull(c, hdr); err != nil {
					return
				}
				n := int(hdr[0])<<24 | int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])
				if _, err := io.ReadFull(c, make([]byte, n-4)); err != nil {
					return
				}
				body := []byte("SFATAL\x00VFATAL\x00C08P01\x00M" + msg + "\x00\x00")
				m := uint32(len(body) + 4)
				_, _ = c.Write(append([]byte{'E', byte(m >> 24), byte(m >> 16), byte(m >> 8), byte(m)}, body...))
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// closedPort is a port of 127.0.0.1 no one listens on: a host of the string that does not answer (its dial is refused).
func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return p
}

// connectInstanceTo is ConnectInstance on a config Parse made from dsn, the connection closed if it opened.
func connectInstanceTo(t *testing.T, dsn string) error {
	t.Helper()
	cfg, err := Parse(dsn, "the test's connection string")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := ConnectInstance(ctx, cfg)
	if err == nil {
		_ = conn.Close(ctx)
		t.Fatal("ConnectInstance opened a session on a server that refuses every startup")
	}
	return err
}

// TestStartupRefusalIsMarked: an 08P01 at the instance connect is pgvigil's refusal (a Refusal: the server answered,
// the connect streak ends) only when its message opens one of PgBouncer's two refusals of a startup parameter
// ('unsupported startup parameter: <key>', 'unsupported startup parameter in options: <key>'; pgbouncer_1_26_1
// client.c L1059 and L939) and the key it names is one this connect sent - in its startup packet, or in its options.
// Its words name the setting only from pgvigil's own list and say whether the server behind the pooler is up is not
// known; a setting the connection string sends itself is not named (a part of the string can be sent as a setting's
// name). Every other 08P01 - PgBouncer's answers while the server behind it is down, a key this connect did not send,
// PostgreSQL's own protocol faults - is a failed connect, and its words give the code and point to the pooler's or the
// server's log, never to a pooler in front of the server.
//
// Each case runs with sslmode disable, unset (pgx's prefer: a TLS attempt, then a plain one) and allow (a plain attempt,
// then a TLS one): the test server answers pgx's TLS request with its 'E' error, not PgBouncer's 'N' (client.c
// L1289-1294), and pgx reads any answer but 'S' as 'server refused TLS connection' (pgx v5.12.0 pgconn.go L608-609,
// under the 'tls error' of L373-374) - the one attempt of the host that ended at the TLS step, with no mark, beside its
// marked one: the host is still the pooler's refusal. A pgx whose words for it change makes these red.
func TestStartupRefusalIsMarked(t *testing.T) {
	for _, c := range []struct {
		name    string
		extra   string // more of the connection string
		msg     string
		refused bool
		words   []string
		notWord []string
	}{
		{"pgvigil's search_path", "", "unsupported startup parameter: search_path", true,
			[]string{"SQLSTATE 08P01", "search_path", "unsupported startup parameter", "whether the server behind it is up is not known"},
			[]string{"take the setting out of the connection string"}},
		{"a setting of the list the string sends", "statement_timeout=1000", "unsupported startup parameter: statement_timeout", true,
			[]string{"statement_timeout", "whether the server behind it is up is not known", "take the setting out of the connection string"}, nil},
		{"a setting of the list in the string's options", "options='-c work_mem=64MB'", "unsupported startup parameter in options: work_mem", true,
			[]string{"the setting work_mem", "in its options parameter", "take the setting out of the connection string"}, nil},
		{"the string's own setting in its options", "options='-c secretpiece=1'", "unsupported startup parameter in options: secretpiece", true,
			[]string{"the connection string itself sends", "whether the server behind it is up is not known"}, []string{"secretpiece"}},
		{"the string's own key in its startup packet", "extra_float_digits=2", "unsupported startup parameter: extra_float_digits", true,
			[]string{"the connection string itself sends", "in its startup packet", "whether the server behind it is up is not known"}, []string{"extra_float_digits"}},
		{"a key neither listed nor sent", "", "unsupported startup parameter: geqo_effort", false,
			[]string{"SQLSTATE 08P01", "protocol violation"}, []string{"geqo_effort", "pooler in front"}},
		{"a key this connect did not send", "", "unsupported startup parameter: work_mem", false,
			[]string{"SQLSTATE 08P01", "protocol violation", "the pooler's or the server's log"}, []string{"work_mem", "pooler in front"}},
		{"a key in options this connect did not send there", "", "unsupported startup parameter in options: search_path", false,
			[]string{"SQLSTATE 08P01", "protocol violation"}, []string{"pooler in front"}},
		{"the server behind the pooler down (fast fail)", "", "server login has been failing, cached error: connect failed (server_login_retry)", false,
			[]string{"SQLSTATE 08P01", "protocol violation", "the pooler's or the server's log"}, []string{"pooler in front", "server_login_retry"}},
		{"the server behind the pooler down (login timeout)", "", "client_login_timeout (server down)", false,
			[]string{"SQLSTATE 08P01", "protocol violation"}, []string{"pooler in front"}},
		{"PostgreSQL's own protocol fault", "", "received unencrypted data after SSL request", false,
			[]string{"SQLSTATE 08P01", "protocol violation"}, []string{"pooler in front"}},
	} {
		for _, mode := range sslModes {
			t.Run(mode.name+"/"+c.name, func(t *testing.T) {
				dsn := fmt.Sprintf("host=127.0.0.1 port=%d user=x dbname=x%s %s", startupRefusingServer(t, c.msg), mode.dsn, c.extra)
				err := connectInstanceTo(t, dsn)
				if got, _ := Refused(err); got != c.refused {
					t.Errorf("Refused = %v, want %v: %v", got, c.refused, err)
				}
				for _, w := range c.words {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("the words %q do not hold %q", err, w)
					}
				}
				for _, w := range c.notWord {
					if strings.Contains(err.Error(), w) {
						t.Errorf("the words %q hold %q", err, w)
					}
				}
			})
		}
	}
}

// sslModes are the connection string's three forms a row runs under: sslmode=disable (one plain attempt per host),
// no sslmode (pgx's prefer: TLS, then plain) and sslmode=allow (plain, then TLS).
var sslModes = []struct{ name, dsn string }{{"disable", " sslmode=disable"}, {"unset", ""}, {"allow", " sslmode=allow"}}

// TestStartupRefusalEveryHost: a connect over several hosts tries each in turn past an 08P01 and joins every host's
// error (pgx v5.12.0 pgconn.go L157-171 and connectPreferred L255-322: only 28P01, 3D000, 42501 or an sslcertmode
// error stop it), so it is pgvigil's refusal only when every host's error is a marked refusal: one host that did not
// answer makes the whole connect a failed one, whichever host comes first. The rule is per host, each host's attempts
// read together (grouped by the address pgx names each attempt's error with): a host is the pooler's refusal when one of
// its attempts is marked and each other one ended at the TLS step. A host whose attempts all ended there - its TLS
// request refused, its plain attempt answered 'SSL required' - holds no mark, so beside a refusing host the connect is a
// failed one (the row that holds the grouping: read as one, the attempts would carry a mark and nothing else). Each
// case runs under the three sslmode forms of TestStartupRefusalIsMarked.
func TestStartupRefusalEveryHost(t *testing.T) {
	ref := func() int { return startupRefusingServer(t, "unsupported startup parameter: search_path") }
	for _, c := range []struct {
		name    string
		ports   func() [2]int
		refused bool
	}{
		{"the refusing host first, then a host that does not answer", func() [2]int { return [2]int{ref(), closedPort(t)} }, false},
		{"a host that does not answer first, then the refusing host", func() [2]int { return [2]int{closedPort(t), ref()} }, false},
		{"two refusing hosts", func() [2]int { return [2]int{ref(), ref()} }, true},
		{"a refusing host, then one that answers 'SSL required' alone", func() [2]int { return [2]int{ref(), startupRefusingServer(t, "SSL required")} }, false},
	} {
		for _, mode := range sslModes {
			t.Run(mode.name+"/"+c.name, func(t *testing.T) {
				p := c.ports()
				dsn := fmt.Sprintf("host=127.0.0.1,127.0.0.1 port=%d,%d user=x dbname=x%s", p[0], p[1], mode.dsn)
				err := connectInstanceTo(t, dsn)
				if got, _ := Refused(err); got != c.refused {
					t.Errorf("Refused = %v, want %v: %v", got, c.refused, err)
				}
			})
		}
	}
}

// tlsRefusingServer is PgBouncer with client_tls_sslmode=require: it takes the TLS request ('S', then a handshake with a
// certificate made here) and refuses the startup that follows with msg; a startup with no TLS request first it refuses
// with 08P01 'SSL required' (pgbouncer_1_26_1 client.c L1310-1311).
func tlsRefusingServer(t *testing.T, msg string) int {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	refuse := func(c net.Conn, text string) {
		body := []byte("SFATAL\x00VFATAL\x00C08P01\x00M" + text + "\x00\x00")
		m := uint32(len(body) + 4)
		_, _ = c.Write(append([]byte{'E', byte(m >> 24), byte(m >> 16), byte(m >> 8), byte(m)}, body...))
	}
	read := func(c net.Conn) ([]byte, bool) {
		hdr := make([]byte, 4)
		if _, err := io.ReadFull(c, hdr); err != nil {
			return nil, false
		}
		n := int(hdr[0])<<24 | int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])
		b := make([]byte, n-4)
		if _, err := io.ReadFull(c, b); err != nil {
			return nil, false
		}
		return b, true
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				b, ok := read(c)
				if !ok {
					return
				}
				// the SSLRequest: length 8, code 80877103
				if len(b) == 4 && b[0] == 0x04 && b[1] == 0xd2 && b[2] == 0x16 && b[3] == 0x2f {
					if _, err := c.Write([]byte{'S'}); err != nil {
						return
					}
					tc := tls.Server(c, cfg)
					defer func() { _ = tc.Close() }()
					if _, ok := read(tc); ok {
						refuse(tc, msg)
					}
					return
				}
				refuse(c, "SSL required")
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// TestStartupRefusalTLSRequired: a pooler that requires TLS refuses the TLS attempt's startup parameter (marked) and
// answers the plain attempt 'SSL required' - with pgx's prefer (sslmode unset) the host is the pooler's refusal; with
// sslmode=require, its one attempt marked, the same.
func TestStartupRefusalTLSRequired(t *testing.T) {
	for _, mode := range []struct{ name, dsn string }{{"unset", ""}, {"require", " sslmode=require"}} {
		t.Run(mode.name, func(t *testing.T) {
			dsn := fmt.Sprintf("host=127.0.0.1 port=%d user=x dbname=x%s", tlsRefusingServer(t, "unsupported startup parameter: search_path"), mode.dsn)
			err := connectInstanceTo(t, dsn)
			if got, _ := Refused(err); !got {
				t.Errorf("Refused = false, want true: %v", err)
			}
			if !strings.Contains(err.Error(), "search_path") {
				t.Errorf("the words %q do not name search_path", err)
			}
		})
	}
}

// TestInstanceConnectErrPassThrough: a connect's failure that is neither the pooler's refusal nor an 08P01 is returned
// as Connect gave it - a 28P01 and a dial error, each the very error.
func TestInstanceConnectErrPassThrough(t *testing.T) {
	auth := fmt.Errorf("connect: %w", &connectRefused{err: &pgconn.PgError{Code: "28P01"}, code: "28P01"})
	if got := instanceConnectErr(auth); got != auth {
		t.Errorf("a connect refused with 28P01 reads %v, want it as Connect gave it", got)
	}
	dial := fmt.Errorf("connect: %w", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")})
	if got := instanceConnectErr(dial); got != dial {
		t.Errorf("a connect with a dial error reads %v, want it as Connect gave it", got)
	}
}
