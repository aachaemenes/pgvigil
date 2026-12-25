package mssqlopen

import (
	"net/url"
	"slices"
	"strings"

	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// PortShown says whether a SQL Server connection string's port may be named beside its host (the collector's dial
// target, which the store keeps for every reader): false where a port key stands after the password key in the
// key=value form (any spelling, a synonym its key: config.MSSQLKey) or the ODBC form (as written, in lower case) - a
// password written with a ';' as it is ends in text the driver reads as that key - and where an ODBC string does not
// read here; true for a port in the server value (host,port) before the password, a URL's host part's or a query port
// before a query password, a port key before the password, or none given (1433, or the SQL Server Browser's for an
// instance name). A key=value server value's ',port' is a port at the server key's own place (the driver splits it
// into the port key there: msdsn/conn_str.go L832-841, serverGives). A URL is read as the driver reads it
// (splitConnectionStringURL: net/url, the query's keys in lower case): its query keys in the string's order, and none
// of its ports where an '@' stands in its path, query or fragment - a password written with a '/', a '?' or a '#' as it
// is ended the user part early, so the host and the port are the password's text.
func PortShown(dsn string) bool {
	switch {
	case strings.HasPrefix(dsn, "sqlserver://"):
		return urlPortShown(dsn)
	case strings.HasPrefix(dsn, "odbc:"):
		keys, ok := odbcKeys(dsn[len("odbc:"):])
		if !ok {
			return false
		}
		po, pw := slices.Index(keys, msdsn.Port), secretAt(keys)
		return po < 0 || pw < 0 || po < pw
	}
	po, pw := -1, -1
	for i, part := range adoParts(dsn) {
		name, value, _ := strings.Cut(part, "=")
		switch config.MSSQLKey(name) {
		case msdsn.Port:
			if po < 0 {
				po = i
			}
		case msdsn.Server:
			if po < 0 && slices.Contains(serverGives(value), msdsn.Port) {
				po = i
			}
		case msdsn.Password, msdsn.ChangePassword:
			if pw < 0 {
				pw = i
			}
		}
	}
	return po < 0 || pw < 0 || po < pw
}

// urlPortShown is PortShown for a URL: false where an '@' stands in its path, query or fragment, or where its query
// gives a port after a password; the query's pairs read in the string's order as url.ParseQuery splits them (a pair
// holding a ';' is dropped there, so it is no key the driver reads), each key unescaped and in lower case.
func urlPortShown(dsn string) bool {
	u, err := url.Parse(dsn)
	if err != nil {
		return false
	}
	if strings.Contains(u.Path, "@") || strings.Contains(u.RawQuery, "@") || strings.Contains(u.Fragment, "@") {
		return false
	}
	po, pw := -1, -1
	for i, pair := range strings.Split(u.RawQuery, "&") {
		if strings.Contains(pair, ";") {
			continue
		}
		name, _, _ := strings.Cut(pair, "=")
		k, err := url.QueryUnescape(name)
		if err != nil {
			continue
		}
		switch strings.ToLower(k) {
		case msdsn.Port:
			if po < 0 {
				po = i
			}
		case msdsn.Password, msdsn.ChangePassword:
			if pw < 0 {
				pw = i
			}
		}
	}
	return po < 0 || pw < 0 || po < pw
}

// PartnerShown says whether a SQL Server connection string's failover partner, if it names one, cannot be a password's
// text: false where a failover partner key stands after the password key in the key=value form (any spelling, a
// synonym its key: config.MSSQLKey) or the ODBC form (as written, in lower case), or after a query password in a URL -
// a password written with a ';' (an '&' in a URL's query) as it is ends in text the driver reads as that key - and
// where an ODBC string or a URL does not read here; true otherwise. The driver dials the partner after any failure of
// the server's own connect (go-mssqldb v1.11.2 mssql.go Driver.connect), so the address a connection opened to can be
// the partner's.
func PartnerShown(dsn string) bool {
	var keys []string
	switch {
	case strings.HasPrefix(dsn, "sqlserver://"):
		u, err := url.Parse(dsn)
		if err != nil {
			return false
		}
		for _, pair := range strings.Split(u.RawQuery, "&") {
			if strings.Contains(pair, ";") {
				continue
			}
			name, _, _ := strings.Cut(pair, "=")
			k, err := url.QueryUnescape(name)
			if err != nil {
				continue
			}
			keys = append(keys, strings.ToLower(k))
		}
	case strings.HasPrefix(dsn, "odbc:"):
		k, ok := odbcKeys(dsn[len("odbc:"):])
		if !ok {
			return false
		}
		keys = k
	default:
		for _, part := range adoParts(dsn) {
			name, _, _ := strings.Cut(part, "=")
			keys = append(keys, config.MSSQLKey(name))
		}
	}
	pw := secretAt(keys)
	return pw < 0 || !slices.Contains(keys[pw:], msdsn.FailoverPartner)
}

// secretAt is the place of a SQL Server string's first secret among its keys (as the rules above read them), -1 for
// none: the password, or the new password a sign-in sets ('change password') - each written with a ';' as it is ends
// in text the driver reads as keys after it.
func secretAt(keys []string) int {
	at := -1
	for _, k := range []string{msdsn.Password, msdsn.ChangePassword} {
		if i := slices.Index(keys, k); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	return at
}
