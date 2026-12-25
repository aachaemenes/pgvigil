package dbadash

import (
	"errors"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// In the ODBC form the driver folds no key to another: go-mssqldb v1.11.2 reads an ODBC string with
// splitConnectionStringOdbc, which stores each key as normalizeOdbcKey leaves it (msdsn/conn_str.go L1091-1094:
//
//	func normalizeOdbcKey(s string) string {
//		return strings.ToLower(strings.TrimRightFunc(s, unicode.IsSpace))
//	}
//
// and L985-993: "key = normalizeOdbcKey(key)" at each '=' and ';'), and takes the password from the one key
// "password" alone (L441: "p.Password = params[Password]"); the synonyms 'pwd', 'uid' and 'data source'
// (adoSynonyms, L777-786) are read in the key=value form only (splitConnectionString, L824-827). So
// 'odbc:user id=u;pwd=Ab3;server=W0hmark' gives the driver no password and the host W0hmark: 'pwd=Ab3' is a key the
// driver does not read, the server key is the string's own and no password's text, and the read's words name that
// host (hostShown reads the ODBC keys as the driver does). This row is a guard on that reading: a driver that starts to
// read 'pwd' as the password in the ODBC form turns it red, and the words must then say "the server" for such a
// string, as they do for a server key after 'password='.
func TestReadODBCPwdIsNoPasswordKey(t *testing.T) {
	const dsn = "odbc:user id=u;pwd=Ab3;server=W0hmark"
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		t.Fatalf("the driver's parse of %q: %v", dsn, err)
	}
	if cfg.Password != "" {
		t.Errorf("the driver reads %q as a password in the ODBC form (%d characters): a server key after it is then that password's text", "pwd", len(cfg.Password))
	}
	if cfg.Host != "W0hmark" {
		t.Errorf("the driver's host %q, want %q (the string's own server key)", cfg.Host, "W0hmark")
	}
	if cfg.User != "u" {
		t.Errorf("the driver's user %q, want %q", cfg.User, "u")
	}
	keys, ok := dsnKeys(dsn)
	if !ok || slices.Contains(keys, msdsn.Password) || !slices.Contains(keys, "pwd") {
		t.Errorf("the read's keys %q (%v): want 'pwd' as the driver keeps it and no %q", keys, ok, msdsn.Password)
	}
	dns := &net.DNSError{Err: "no such host", Name: "W0hmark", IsNotFound: true}
	if got, want := connectErr(dsn, dns).Error(), config.MSSQLNetWords(cfg.Host, "no such host"); got != want {
		t.Errorf("the network words %q, want %q (the host the driver dials, which is no password's text)", got, want)
	}
	tls := errors.New("TLS Handshake failed: tls: failed to verify certificate: x509: certificate is valid for sql9, not W0hmark")
	if got, want := connectErr(dsn, tls).Error(), config.MSSQLTLSWords(cfg.Host); got != want {
		t.Errorf("the TLS words %q, want %q", got, want)
	}
	// the same string with the password key the ODBC form reads: the server after it is that password's text
	const tail = "odbc:user id=u;password=Ab3;server=W0hmark"
	if got := connectErr(tail, dns).Error(); strings.Contains(strings.ToLower(got), "w0hmark") {
		t.Errorf("password= then server: the words name the password's tail: %q", got)
	}
}
