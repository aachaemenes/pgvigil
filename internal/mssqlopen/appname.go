package mssqlopen

import (
	"net/url"
	"strings"

	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// WithAppName names the session app on the SQL Server side unless the string names an app name the way go-mssqldb
// v1.11.2 reads its keys (msdsn/conn_str.go), in the form the driver takes it for (getDsnType L367-375: 'sqlserver://'
// and 'odbc:' as written):
//   - key=value: a key that is 'app name' or one of its synonyms 'app' and 'application name' (L778-779), in any case
//     with the spaces around it trimmed (L810, L824), read part by part as the driver splits the string, so a value's
//     text is never read as a key;
//   - a URL: the query key 'app name' in any case, decoded (L921-933: a query key in lower case and no synonym, so
//     'app' or 'application name' there names none and one is added); a URL the driver cannot parse is left to its
//     parse;
//   - ODBC: left as it is (the readers add nothing to it).
//
// The opener refuses a string that gives the app name twice (keyTwice), so a reader adds one only where the string
// gives none.
func WithAppName(dsn, app string) string {
	switch {
	case strings.HasPrefix(dsn, "odbc:"):
		return dsn
	case strings.HasPrefix(dsn, "sqlserver://"):
		u, err := url.Parse(dsn)
		if err != nil {
			return dsn
		}
		for k := range u.Query() {
			if strings.ToLower(k) == msdsn.AppName {
				return dsn
			}
		}
		if strings.Contains(dsn, "?") {
			return dsn + "&app+name=" + app
		}
		return dsn + "?app+name=" + app
	}
	for _, part := range adoParts(dsn) {
		name, _, _ := strings.Cut(part, "=")
		if config.MSSQLKey(name) == msdsn.AppName {
			return dsn
		}
	}
	return strings.TrimRight(dsn, "; ") + ";app name=" + app
}
