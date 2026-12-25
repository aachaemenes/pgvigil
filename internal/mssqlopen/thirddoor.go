package mssqlopen

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// tokenFailed marks an error of the Entra token step (the token provider's, or ARMToken's): judge tells it apart from
// the other errors a connect can end on by this type, never by its text.
type tokenFailed struct{ err error }

func (e *tokenFailed) Error() string { return e.err.Error() }
func (e *tokenFailed) Unwrap() error { return e.err }

// ownWords is an error pgvigil wrote whole in its own words, with no text of the connection string's (the token
// provider's refusal of a resource the server named): thirdDoor passes it on as it is.
type ownWords struct{ msg string }

func (e *ownWords) Error() string { return e.msg }

// thirdDoor is judge's answer for a connect's error that holds no server's error and is not the network's - no text of
// the driver's, which can repeat a key a password's tail gave after a ';' in the key=value and ODBC forms: a cancel or
// a deadline as the context's own error alone (a caller's errors.Is reads it); the Entra token step's in the token words
// with its AADSTS number; a TLS handshake's in the TLS words with a reason from the closed list (tlsReason); anything
// else in the open words. at is the network words' (netAt): the TLS words name its host, or are the partner's.
func thirdDoor(err error, at netAt) error {
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	}
	var ow *ownWords
	if errors.As(err, &ow) {
		return ow
	}
	var tf *tokenFailed
	if errors.As(err, &tf) {
		return errors.New(config.EntraTokenWords("the SQL Server connect", tokenCode(tf.err)))
	}
	if tlsShaped(err) {
		if at.partner {
			return errors.New(config.MSSQLTLSPartnerWords(tlsReason(err)))
		}
		return errors.New(config.MSSQLTLSWords(at.host, tlsReason(err)))
	}
	return errors.New(config.MSSQLOpenFailedWords())
}

// tlsShaped reports a TLS handshake's error: crypto/tls's or crypto/x509's own type in its chain, or the driver's own
// prefix where it wrote the handshake's error with %v and its type is lost (go-mssqldb v1.11.2 tds.go L1292: 'TLS
// Handshake failed: %v'; L1162 and L1298 keep it with %w).
func tlsShaped(err error) bool {
	var cv *tls.CertificateVerificationError
	var he x509.HostnameError
	var ce x509.CertificateInvalidError
	var ue x509.UnknownAuthorityError
	return errors.As(err, &cv) || errors.As(err, &he) || errors.As(err, &ce) || errors.As(err, &ue) ||
		strings.Contains(err.Error(), "TLS Handshake")
}

// tlsReason is one of config.MSSQLTLSReasons, or "": read from crypto/x509's own error type where the chain holds it;
// where the driver wrote the handshake's error with %v (tds.go L1292), from the fixed opening of crypto/x509's own
// sentence for that type (go1.27.4 src/crypto/x509/verify.go: HostnameError L117, L124, L127, L137, L143, L145;
// CertificateInvalidError's Expired L80; UnknownAuthorityError L160) - the only form left of it there.
func tlsReason(err error) string {
	var he x509.HostnameError
	var ce x509.CertificateInvalidError
	var ue x509.UnknownAuthorityError
	switch {
	case errors.As(err, &he):
		return config.MSSQLTLSReasons[0]
	case errors.As(err, &ce):
		if ce.Reason == x509.Expired {
			return config.MSSQLTLSReasons[1]
		}
		return ""
	case errors.As(err, &ue):
		return config.MSSQLTLSReasons[2]
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "x509: certificate is valid for "), strings.Contains(s, "x509: certificate is not valid for any names"),
		strings.Contains(s, "x509: certificate relies on legacy Common Name field"),
		strings.Contains(s, "x509: cannot validate certificate for "):
		return config.MSSQLTLSReasons[0]
	case strings.Contains(s, "x509: certificate has expired or is not yet valid"):
		return config.MSSQLTLSReasons[1]
	case strings.Contains(s, "x509: certificate signed by unknown authority"):
		return config.MSSQLTLSReasons[2]
	}
	return ""
}

// aadsts is an AADSTS error number in a text: digits alone are taken from it.
var aadsts = regexp.MustCompile(`AADSTS([0-9]{1,9})\b`)

// tokenCode is the Entra sign-in's AADSTS error number, 0 where none is read: the first of the token response's
// error_codes (azidentity's AuthenticationFailedError keeps the response), else the number after 'AADSTS' in the error's
// text. Only the number is taken; nothing else of the response or the text.
func tokenCode(err error) int {
	var afe *azidentity.AuthenticationFailedError
	if errors.As(err, &afe) && afe.RawResponse != nil {
		if body, rerr := runtime.Payload(afe.RawResponse); rerr == nil {
			var r struct {
				ErrorCodes []int `json:"error_codes"`
			}
			if json.Unmarshal(body, &r) == nil && len(r.ErrorCodes) > 0 && r.ErrorCodes[0] > 0 {
				return r.ErrorCodes[0]
			}
		}
	}
	if m := aadsts.FindStringSubmatch(err.Error()); m != nil {
		if n, cerr := strconv.Atoi(m[1]); cerr == nil {
			return n
		}
	}
	return 0
}
