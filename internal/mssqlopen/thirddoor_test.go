package mssqlopen

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// The third door of the one judge: a connect's error that holds no server's error and is not the network's is given in
// pgvigil's words, never as the driver gave it - a TLS handshake's in the TLS words with a reason only from the closed
// list, read from crypto/x509's own error type where the driver keeps it ('TLS Handshake failed: %w', go-mssqldb
// v1.11.2 tds.go L1162) and from crypto/x509's own fixed sentence where the driver writes it with %v (L1292); the
// Entra token step's in the token words with its AADSTS number (the response's error_codes, else the number in the
// text); anything else in the open words. A cancel and a deadline stay what they are (a caller's errors.Is reads
// them). Each text holds a mark, and none of it is in the words.
func TestJudgeThirdDoor(t *testing.T) {
	const host, port = "sql1", 5555
	cert := &x509.Certificate{DNSNames: []string{"sql1.corp"}}
	tlsName := config.MSSQLTLSReasons[0]
	tlsTime := config.MSSQLTLSReasons[1]
	tlsIssuer := config.MSSQLTLSReasons[2]
	body := `{"error":"invalid_client","error_description":"AADSTS7000215: Invalid client secret provided for W0tokmark.","error_codes":[7000215]}`
	resp := &http.Response{StatusCode: 401, Status: "401 Unauthorized", Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
	for _, c := range []struct {
		label string
		err   error
		want  string
	}{
		{"a TLS name the driver wrote with %v", errors.New("TLS Handshake failed: tls: failed to verify certificate: x509: certificate is valid for sql1.corp, not W0tlsmark"), config.MSSQLTLSWords(host, tlsName)},
		// a connect by an IP address to a certificate that names DNS names alone (go1.27.4 crypto/x509 verify.go L124)
		{"a TLS name for an IP host, written with %v", errors.New("TLS Handshake failed: tls: failed to verify certificate: x509: cannot validate certificate for 10.0.0.5 because it doesn't contain any IP SANs"), config.MSSQLTLSWords(host, tlsName)},
		{"a TLS name of no names, written with %v", errors.New("TLS Handshake failed: tls: failed to verify certificate: x509: certificate is not valid for any names, but wanted to match W0tlsmark"), config.MSSQLTLSWords(host, tlsName)},
		{"a TLS name the driver kept its type for", fmt.Errorf("TLS Handshake failed: %w", &tls.CertificateVerificationError{Err: x509.HostnameError{Certificate: cert, Host: "W0tlsmark"}}), config.MSSQLTLSWords(host, tlsName)},
		{"an expired certificate, written with %v", errors.New("TLS Handshake failed: tls: failed to verify certificate: x509: certificate has expired or is not yet valid: current time 2026-12-07T10:00:00Z is after 2026-01-01T00:00:00Z (W0tlsmark)"), config.MSSQLTLSWords(host, tlsTime)},
		{"an expired certificate, its type kept", fmt.Errorf("TLS Handshake failed: %w", x509.CertificateInvalidError{Cert: cert, Reason: x509.Expired, Detail: "W0tlsmark"}), config.MSSQLTLSWords(host, tlsTime)},
		{"an issuer the client does not trust, written with %v", errors.New("TLS Handshake failed: tls: failed to verify certificate: x509: certificate signed by unknown authority (W0tlsmark)"), config.MSSQLTLSWords(host, tlsIssuer)},
		{"an issuer the client does not trust, its type kept", fmt.Errorf("TLS Handshake failed: %w", x509.UnknownAuthorityError{Cert: cert}), config.MSSQLTLSWords(host, tlsIssuer)},
		{"a certificate the parser refuses", errors.New("TLS Handshake failed: tls: failed to parse certificate from server: x509: negative serial number W0tlsmark"), config.MSSQLTLSWords(host, "")},
		{"the token step, a response with its error codes", &tokenFailed{err: &azidentity.AuthenticationFailedError{RawResponse: resp}}, config.EntraTokenWords("the SQL Server connect", 7000215)},
		{"the token step, the number in the text alone", &tokenFailed{err: errors.New("ClientSecretCredential: AADSTS700016: Application with identifier 'W0tokmark' was not found in the directory")}, config.EntraTokenWords("the SQL Server connect", 700016)},
		{"the token step, no number", &tokenFailed{err: errors.New("ManagedIdentityCredential: no identity W0tokmark is assigned to this resource")}, config.EntraTokenWords("the SQL Server connect", 0)},
		{"the token step, wrapped by the driver", fmt.Errorf("login: %w", &tokenFailed{err: errors.New("AADSTS50034: The user account W0tokmark does not exist")}), config.EntraTokenWords("the SQL Server connect", 50034)},
		{"an error of no known class", errors.New("ntlm: the challenge for W0othmark was refused"), config.MSSQLOpenFailedWords()},
	} {
		got := judge(c.err, nil, host, port)
		if got == nil {
			t.Errorf("%s: no error", c.label)
			continue
		}
		g := got.Error()
		for _, m := range []string{"W0tlsmark", "W0tokmark", "W0othmark", "sql1.corp"} {
			if strings.Contains(g, m) {
				t.Errorf("%s: holds %s: %q", c.label, m, g)
			}
		}
		if g != c.want {
			t.Errorf("%s: %q, want %q", c.label, g, c.want)
		}
	}
	// a cancel and a deadline stay what they are
	for _, err := range []error{context.Canceled, fmt.Errorf("login: %w", context.Canceled)} {
		if got := judge(err, nil, host, port); !errors.Is(got, context.Canceled) {
			t.Errorf("%v: errors.Is(context.Canceled) false: %v", err, got)
		}
	}
	if got := judge(context.DeadlineExceeded, nil, host, port); !errors.Is(got, context.DeadlineExceeded) {
		t.Errorf("a deadline: errors.Is(context.DeadlineExceeded) false: %v", got)
	}
}
