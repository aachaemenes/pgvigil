package mssqlopen

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// netWordsError is a SQL Server connect's network error in pgvigil's words (config.MSSQLNetWords). It is a net.Error,
// so a caller that tells a server that never answered from one that refused (collect.NoAnswer) reads it as before,
// and it unwraps to a cancel or a deadline alone - never to the driver's error, whose text names the port.
type netWordsError struct {
	msg     string
	timeout bool
	cause   error // context.Canceled, context.DeadlineExceeded, os.ErrDeadlineExceeded or nil
}

func (e *netWordsError) Error() string   { return e.msg }
func (e *netWordsError) Timeout() bool   { return e.timeout }
func (e *netWordsError) Temporary() bool { return false }
func (e *netWordsError) Unwrap() error   { return e.cause }

// NetError gives err, a network error of a connect to host, in pgvigil's words: host as the string's server value gives
// it, a reason only from config.MSSQLNetReasons, and no address or port of the driver's text. A cancel and a deadline
// are kept as what err is (errors.Is reads them); nothing else of err is.
func NetError(host string, err error) error {
	return netError(netAt{host: host}, err)
}

// NetErrorFor is NetError for a reader that adds a network error of its own to an open's (the collector's dialer):
// the words judge gives for dsn - the host only where it cannot be a password's text, the partner's words where dsn
// names a failover partner (netAt). A string that does not parse here (its open parsed it first, so none reaches
// this) gives the parse words, as every parse of a SQL Server string does.
func NetErrorFor(dsn string, err error) error {
	cfg, perr := msdsn.Parse(dsn)
	if perr != nil {
		return config.MSSQLDSNParseError(stringWhich)
	}
	return netError(atFor(dsn, cfg), err)
}

// netError is NetError with all of netAt.
func netError(at netAt, err error) error {
	reason := netReason(err)
	msg := config.MSSQLNetWords(at.host, reason)
	if at.partner {
		msg = config.MSSQLNetPartnerWords(reason)
	}
	e := &netWordsError{msg: msg, timeout: reason == "timed out"}
	for _, s := range []error{context.Canceled, context.DeadlineExceeded, os.ErrDeadlineExceeded} {
		if errors.Is(err, s) {
			e.cause = s
			break
		}
	}
	return e
}

// netReason is one of config.MSSQLNetReasons when err's own type says it, else "": a name the resolver does not hold,
// a refused connection (ECONNREFUSED; on Windows the socket's own WSAECONNREFUSED, 10061 - Go's syscall.ECONNREFUSED
// there is an invented value the dialer never returns), a connect that ran out of time. A cancel names no reason.
func netReason(err error) string {
	var dns *net.DNSError
	if errors.As(err, &dns) && dns.IsNotFound {
		return "no such host"
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.Errno(10061)) {
		return "connection refused"
	}
	if errors.Is(err, context.Canceled) {
		return ""
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
		return "timed out"
	}
	return ""
}

// netShaped reports a connect's error that holds no server's error as the network's: a net.OpError or a DNS error in
// its chain, the context's own deadline (a login read that ran out of time returns it bare: go-mssqldb v1.11.2
// token.go nextToken), or a text that names a port the string gives - the server's or the failover partner's (0: none
// given). go-mssqldb v1.11.2 writes a TLS handshake's error with %v and a read's in the login with %s (tds.go), so
// their type is lost and only the text names the address: 'read tcp 10.0.0.1:51432->10.0.0.2:5555: ...'. With no
// port given the port the connect went to is the driver's default or the SQL Server Browser's answer, never a
// password's text, and such a text is left to thirdDoor.
func netShaped(err error, ports ...uint64) bool {
	var op *net.OpError
	var dns *net.DNSError
	if errors.As(err, &op) || errors.As(err, &dns) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	for _, port := range ports {
		if port != 0 && holdsPort(err.Error(), port) {
			return true
		}
	}
	return false
}

// holdsPort reports whether s names the port after a ':' with no digit after it (':5555', not ':55551').
func holdsPort(s string, port uint64) bool {
	p := ":" + strconv.FormatUint(port, 10)
	for i := strings.Index(s, p); i >= 0; {
		end := i + len(p)
		if end == len(s) || s[end] < '0' || s[end] > '9' {
			return true
		}
		next := strings.Index(s[end:], p)
		if next < 0 {
			return false
		}
		i = end + next
	}
	return false
}
