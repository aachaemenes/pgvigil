package dbadash

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// connectErr is the read's error for a failed open of dsn: it keeps no text of the driver's or the server's - in the
// key=value and ODBC forms a password written with a ';' as it is ends at that ';', its text after it is read as more
// keys (a port, a user, a database, a 'host name in certificate'), and such a text repeats their values. A server's own
// error gives its number alone (config.MSSQLServerRefusedWords); a network error (netShaped) the network words, which
// never name the port and name the host only where it cannot be a password's text (hostShown; config.MSSQLNetWords);
// a TLS handshake's error the TLS words, the host named the same way (config.MSSQLTLSWords); anything else fixed words
// (config.MSSQLOpenFailedWords). Where the string names a failover partner the driver dials the partner after any
// failure of the server's own connect and returns the partner's error alone (go-mssqldb v1.11.2 mssql.go
// Driver.connect), so a network or TLS error is the partner's and its words name neither host
// (config.MSSQLNetPartnerWords, config.MSSQLTLSPartnerWords). The read parsed dsn before its connect (dsnRefusal), so
// the parse here cannot fail; if it did, the parse words are given.
func connectErr(dsn string, err error) error {
	if n, ok := serverNumber(err); ok {
		return errors.New(config.MSSQLServerRefusedWords(n))
	}
	cfg, perr := msdsn.Parse(dsn)
	if perr != nil {
		return config.MSSQLDSNParseError(readWhich)
	}
	partner := cfg.FailOverPartner != ""
	var cv *tls.CertificateVerificationError
	switch {
	case netShaped(err, cfg.Port, cfg.FailOverPort):
		if partner {
			return errors.New(config.MSSQLNetPartnerWords(netReason(err)))
		}
		return errors.New(config.MSSQLNetWords(hostShown(dsn, cfg.Host), netReason(err)))
	case errors.As(err, &cv) || strings.Contains(err.Error(), "TLS Handshake"):
		// go-mssqldb v1.11.2 writes 'TLS Handshake failed: %v' (its type lost) and 'TLS Handshake flush failed: %w'
		if partner {
			return errors.New(config.MSSQLTLSPartnerWords())
		}
		return errors.New(config.MSSQLTLSWords(hostShown(dsn, cfg.Host)))
	}
	return errors.New(config.MSSQLOpenFailedWords())
}

// hostShown is host where it cannot be a password's text, else "" (the words then say "the server"). In the key=value
// and ODBC forms a password written with a ';' as it is ends at that ';', and a server key after it is that password's
// text, which the driver dials; a 'change password' value is a password too. So the host is named for a URL (its
// password and its host stand apart), for a string with no password or 'change password' key, and for one with no
// server key after the first of them - a string with no server key at
// all dials the driver's own default. The keys are read as the driver reads them (dsnKeys): in the key=value form a
// synonym is its key ('pwd' is 'password', 'data source', 'address', 'addr' and 'network address' are 'server'); the
// ODBC form folds none, so 'server' and 'password' alone are its keys. A string whose keys cannot be read names none.
// Before all of that, in every form: a host that holds '=', ';', a quote or a space is the string's other keys run
// together - with the ';' left out before the password, 'server=sql1 password=<it>' gives no password key and the host
// 'sql1 password=<it>' - and no server's name holds such a byte, so it is named in no form.
func hostShown(dsn, host string) string {
	if strings.ContainsFunc(host, func(r rune) bool {
		return r == '=' || r == ';' || r == '"' || r == '\'' || unicode.IsSpace(r)
	}) {
		return ""
	}
	if strings.HasPrefix(dsn, "sqlserver://") {
		return host
	}
	keys, ok := dsnKeys(dsn)
	if !ok {
		return ""
	}
	pw := slices.Index(keys, msdsn.Password)
	if cp := slices.Index(keys, msdsn.ChangePassword); cp >= 0 && (pw < 0 || cp < pw) {
		pw = cp // the new password a sign-in sets ends at a ';' as the password does (msdsn conn_str.go L64, L442)
	}
	if pw >= 0 && slices.Contains(keys[pw:], msdsn.Server) {
		return ""
	}
	return host
}

// serverNumber is the number of the SQL Server error in err's chain. The driver returns mssql.Error as a value: the
// LAST error of the login's reply, with every error of it in All (go-mssqldb v1.11.2 token.go getError). A database
// the login cannot open is the database's number where All holds it - 4060, which a server sends before its 18456, or
// 4063, which SQL Server 2017 and 2022 send alone to this driver's login (read on both: Number 4063, All
// [4063]; the login asks for its database without the fatal flag, tds.go L1087) - else the Number, never All's first,
// which a logon trigger's own error can be ahead of its 17892.
func serverNumber(err error) (int32, bool) {
	var se mssql.Error
	if errors.As(err, &se) {
		return errorNumber(se), true
	}
	var sp *mssql.Error
	if errors.As(err, &sp) && sp != nil {
		return errorNumber(*sp), true
	}
	return 0, false
}

func errorNumber(e mssql.Error) int32 {
	for _, a := range e.All {
		if a.Number == 4060 || a.Number == 4063 {
			return a.Number
		}
	}
	return e.Number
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

// netShaped reports a connect error as the network's: a net.OpError or a DNS error in its chain, the context's own
// deadline (a login read that ran out of time returns it bare: go-mssqldb v1.11.2 token.go nextToken), or a text that
// names a port the string gives - the server's or the failover partner's (0: none given). go-mssqldb v1.11.2 writes a
// TLS handshake's error with %v and a read's in the login with %s (tds.go), so their type is lost and only the text
// names the address: 'read tcp 10.0.0.1:51432->10.0.0.2:5555: ...'. With no port given the port the connect went to
// is the driver's default or the SQL Server Browser's answer, never a password's text, and such a text is left as it
// is.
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
