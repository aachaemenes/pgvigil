package mssqlopen

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// keptNumbers are the SQL Server errors at the connect whose message pgvigil keeps: each names only the string's user
// or its database, read on Microsoft's own pages (fetched 2026-12-07; the 18000-18999 and 4000-4999 lists hold the same
// row in each of their version tables, which name SQL Server 2017, 2019, 2022 and 2025):
//
//   - 18456: "Login failed for user '%.*ls'.%.*ls" (MSSQLSERVER_18456,
//     learn.microsoft.com/en-us/sql/relational-databases/errors-events/mssqlserver-18456-database-engine-error; the
//     18000-18999 list writes it "Login failed for user '%.*ls'.%.*ls%.*ls"). Its page: "To increase security, the
//     error message that is returned to the client deliberately hides the nature of the authentication error."
//   - 4060: "Cannot open database "%.*ls" requested by the login. The login failed."
//     (learn.microsoft.com/en-us/sql/relational-databases/errors-events/database-engine-events-and-errors-4000-to-4999,
//     as is 4063)
//   - 4063: "Cannot open database "%.*ls" that was requested by the login. Using the user default database "%.*ls"
//     instead." - the second name is the login's own default database, the server's setting; SQL Server 2017 and 2022
//     answer go-mssqldb's login for a database they do not hold with it, and the driver ends the connect on it (read
//     on SQL Server 2017 and 2022 containers)
//   - 18470: "Login failed for user '%.*ls'. Reason: The account is disabled.%.*ls"
//     (learn.microsoft.com/en-us/sql/relational-databases/errors-events/database-engine-events-and-errors-18000-to-18999,
//     as are the three below)
//   - 18486: "Login failed for user '%.*ls' because the account is currently locked out. The system administrator can
//     unlock it. %.*ls"
//   - 18487: "Login failed for user '%.*ls'. Reason: The password of the account has expired.%.*ls"
//   - 18488: "Login failed for user '%.*ls'. Reason: The password of the account must be changed.%.*ls"
//
// The server fills the first %.*ls with the login's name or the database's, and the last with text of its own. Every
// other number is not kept: a logon trigger's refusal (17892), and any error a server's own code raises at the login,
// under whatever number it names.
var keptNumbers = map[int32]bool{18456: true, 4060: true, 4063: true, 18470: true, 18486: true, 18487: true, 18488: true}

// guarded is the one connector wrapper: every connection a SQL Server reader makes is made by its Connect - a
// database/sql pool calls a connector's Connect for each new connection, so a pool's later connects too - and the
// connect's error is judged (judge) before any caller reads it.
type guarded struct {
	c      driver.Connector
	pieces []string
	at     netAt
}

func (g guarded) Connect(ctx context.Context) (driver.Conn, error) {
	ctx, h := withHold(ctx) // the connect's deadline on its connections (connectDialer, Open's)
	conn, err := g.c.Connect(ctx)
	if h != nil {
		h.lift()
	}
	if err != nil {
		// a TLS handshake's or the network's failure, with no server's error, once the connect's own deadline had
		// run out ran out of time: inside the handshake the driver writes the read's timeout with %v and its type is
		// lost (go-mssqldb v1.11.2 tds.go L1292), so it is judged as the deadline it is. Any other failure that comes
		// back after the deadline - a token provider's, the opener's own - keeps its own words and code.
		if h != nil && !time.Now().Before(h.until) && len(serverErrors(err, nil)) == 0 &&
			(tlsShaped(err) || netShaped(err, g.at.ports...)) {
			err = context.DeadlineExceeded
		}
		return nil, judgeAt(err, g.pieces, g.at)
	}
	return conn, nil
}

func (g guarded) Driver() driver.Driver { return g.c.Driver() }

// openGuarded is sql.OpenDB of c through the wrapper, judged with the pieces of cfg, the parsed string as c connects
// with it (a password set after the parse included), and with what the words may say of where it went (atFor dsn).
func openGuarded(c driver.Connector, cfg msdsn.Config, dsn string) *sql.DB {
	return sql.OpenDB(guarded{c: c, pieces: stringPieces(cfg), at: atFor(dsn, cfg)})
}

// netAt is what the network and TLS words may say of where a connect went: the host, only where it cannot be a
// password's text (hostShown); whether the string names a failover partner (the driver dials the partner after any
// failure of the server's own connect and returns the partner's error alone: go-mssqldb v1.11.2 mssql.go
// Driver.connect, so the words then name neither host and say the failure is the partner's); and the ports the string
// gives, the server's and the partner's (0: none), which a text whose type the driver lost can name.
type netAt struct {
	host    string
	partner bool
	ports   []uint64
}

// atFor is netAt for dsn, cfg its parse.
func atFor(dsn string, cfg msdsn.Config) netAt {
	return netAt{host: hostShown(dsn, cfg.Host), partner: cfg.FailOverPartner != "", ports: []uint64{cfg.Port, cfg.FailOverPort}}
}

// HostShown is the host a reader outside the opener may name for dsn (the collector's dial target): hostShown's rule, the judge's own, so the words and the stored target name the same host or none.
func HostShown(dsn, host string) string { return hostShown(dsn, host) }

// hostShown is host where it cannot be a password's text, else "" (the words then say "the server"). In the key=value
// and ODBC forms a password written with a ';' as it is ends at that ';', and a server key after it is that password's
// text, which the driver dials and its resolver looks up. So the host is named for a URL (its password and its host
// stand apart) unless an '@' stands past its authority, in its path, query or fragment - a
// password holding a '/', a '?' or a '#' written as it is cut the authority early, and its host is then the login's
// name or more of the user part; a login's own '@' in a query value ('user id=a@corp.com') is read the same way, so
// such a URL names no host either - for a string with no password key, and for one with
// no server key after its first password key - a string with no server key at all dials the driver's own default. The
// keys are read as the driver reads them: in the
// key=value form a synonym is its key (config.MSSQLKey: 'pwd' is 'password'; 'data source', 'address', 'addr' and
// 'network address' are 'server'); the ODBC form folds none (odbcKeys), so 'server' and 'password' alone are its keys.
// A string whose keys cannot be read names none. Before all of that, in every form: a host that holds '=', ';', a quote
// or a space (config.HostHoldsKeyText) is the string's other keys run together - with the ';' left out before the
// password, 'server=sql1 password=<it>' gives no password key and the host 'sql1 password=<it>' - and is named in none.
func hostShown(dsn, host string) string {
	if config.HostHoldsKeyText(host) {
		return ""
	}
	if strings.HasPrefix(dsn, "sqlserver://") {
		u, err := url.Parse(dsn)
		if err != nil || strings.Contains(u.Path, "@") || strings.Contains(u.RawQuery, "@") || strings.Contains(u.Fragment, "@") {
			return ""
		}
		return host
	}
	var keys []string
	if strings.HasPrefix(dsn, "odbc:") {
		k, ok := odbcKeys(dsn[len("odbc:"):])
		if !ok {
			return ""
		}
		keys = k
	} else {
		for _, part := range adoParts(dsn) {
			name, _, _ := strings.Cut(part, "=")
			n := strings.ToLower(strings.TrimSpace(name))
			if k := config.MSSQLKey(n); k != "" {
				n = k
			}
			keys = append(keys, n)
		}
	}
	pw := secretAt(keys)
	if pw >= 0 && slices.Contains(keys[pw:], msdsn.Server) {
		return ""
	}
	return host
}

// judge gives err, or, when err holds a server's error that is not kept, the driver's error type (mssql.Error, so a
// caller's errors.As still reads its number, state and class) with MSSQLConnectWords for its message: the driver's
// text of it writes the number after the words. A server's error is kept only when its number is a kept one AND none
// of its texts holds a piece of the string (stringPieces), in any case; every server error err holds is read - the
// driver's error lists each error the server sent in All, and the first that is not kept gives the number. The
// driver's own error is not kept under the new one: its text, a caller's wrapping of it and its retry mark (a
// RetryableError's) are dropped with it. An error with no server's error that is the network's (netShaped: a dial's, a
// lookup's, a read's or a write's of the pre-login, the TLS handshake or the login) is given in the network words
// (NetError): the driver's text names the address and the port the connect went to, and in the key=value and ODBC
// forms that port can be a password's text after a ';'. Any other error with no server's error (a TLS handshake's, an
// Entra token step's, a cancel, anything else) is given by thirdDoor: no text of the driver's in it either.
func judge(err error, pieces []string, host string, port uint64) error {
	return judgeAt(err, pieces, netAt{host: host, ports: []uint64{port}})
}

// judgeAt is judge with all of netAt: the host the words may name, a failover partner, the ports.
func judgeAt(err error, pieces []string, at netAt) error {
	if err == nil {
		return nil
	}
	se := serverErrors(err, nil)
	for _, e := range se {
		if !keptNumbers[e.Number] || holdsPiece(e, pieces) {
			return mssql.Error{Number: e.Number, State: e.State, Class: e.Class, Message: config.MSSQLConnectWords()}
		}
	}
	if len(se) == 0 {
		if netShaped(err, at.ports...) {
			return netError(at, err)
		}
		return thirdDoor(err, at)
	}
	return err
}

// serverErrors lists every server's error in err's tree - each error's All and the error itself - through every Unwrap
// (a ServerError's included).
func serverErrors(err error, out []mssql.Error) []mssql.Error {
	switch e := err.(type) {
	case mssql.Error:
		out = append(append(out, e.All...), e)
	case *mssql.Error:
		if e != nil {
			out = append(append(out, e.All...), *e)
		}
	}
	switch u := err.(type) {
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if e != nil {
				out = serverErrors(e, out)
			}
		}
	case interface{ Unwrap() error }:
		if e := u.Unwrap(); e != nil {
			out = serverErrors(e, out)
		}
	}
	return out
}

// holdsPiece reports whether a server's error's message, server name or procedure name holds one of the pieces (lower
// case already).
func holdsPiece(e mssql.Error, pieces []string) bool {
	for _, f := range []string{e.Message, e.ServerName, e.ProcName} {
		lf := strings.ToLower(f)
		for _, p := range pieces {
			if strings.Contains(lf, p) {
				return true
			}
		}
	}
	return false
}

// stringPieces lists the pieces, in lower case, a server's message at the connect may not hold: what the login sends
// the server of the string but its user, its database and its server (go-mssqldb v1.11.2 tds.go L1082-1095: the
// login's HostName, AppName, ChangePassword, and the password) - the password and a new one as the config holds them
// when it connects, the workstation id the string gave (not the host's own name, the driver's default) and the
// application name, but pgvigil's own (pgvigil, pgvigil-<reader>: the readers' names, never the string's). Every other
// key is not sent to the server and no server's message can repeat it.
func stringPieces(cfg msdsn.Config) []string {
	var p []string
	add := func(s string) {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" && !slices.Contains(p, s) {
			p = append(p, s)
		}
	}
	add(cfg.Password)
	add(cfg.ChangePassword)
	add(cfg.Parameters[msdsn.WorkstationID])
	if a := strings.ToLower(strings.TrimSpace(cfg.AppName)); a != "pgvigil" && !strings.HasPrefix(a, "pgvigil-") {
		add(a)
	}
	return p
}

// parse is the opener's parse of a string: one that gives a key twice is refused before the driver reads it
// (keyTwice), one the driver does not parse in the parse words, one whose authenticator the driver does not have in
// this build (authenticators) in the authenticator's words - never its value.
func parse(dsn string) (msdsn.Config, error) {
	if twice, key := keyTwice(dsn); twice {
		return msdsn.Config{}, errors.New(config.MSSQLDSNKeyTwiceWords(stringWhich, key))
	}
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		return msdsn.Config{}, config.MSSQLDSNParseError(stringWhich)
	}
	if a, named := cfg.Parameters["authenticator"]; named && !slices.Contains(authenticators(runtime.GOOS), a) {
		return msdsn.Config{}, errors.New(config.MSSQLDSNAuthenticatorWords(stringWhich))
	}
	return cfg, nil
}

// authenticators are the integrated-authentication providers this build registers, by the name the driver looks a
// string's authenticator up under - exactly, case included (go-mssqldb v1.11.2 integratedauth/auth.go L50-55: a map
// lookup, and a name it does not hold is answered at the connect, after the dial, the pre-login and TLS, as 'provider
// <name> not found'): ntlm on every system (auth_unix.go and auth_windows.go import its package), winsspi on Windows
// (auth_windows.go), krb5 on every system (this package imports it). TestAuthenticatorsAreTheBuildsOwn reads each one
// back through the driver's own lookup and the module's registrations.
func authenticators(goos string) []string {
	if goos == "windows" {
		return []string{"krb5", "ntlm", "winsspi"}
	}
	return []string{"krb5", "ntlm"}
}

// keyTwice reports a key=value or ODBC string that gives one key twice, read as the driver reads it (conn_str.go's
// splitConnectionString and splitConnectionStringOdbc): the later value is kept, so a password written with a ';' as
// it is can end in text that replaces a key the string already gave. The key=value form compares keys in lower case
// with go-mssqldb's synonyms as their key (user id, uid and user one key), and its server value gives a protocol and a
// port of its own (serverGives); the ODBC form compares them in lower case, as written, with no synonym and no part
// of the server value read as another key; the app name counts as every key does (a reader adds one only where the
// string gives none: WithAppName). The key is named (as the driver reads it)
// only when it is one of the driver's own (config.MSSQLPlainKey, the one list of go-mssqldb's keys), else "" - a name
// that is no such key can be the password's text. A URL is the driver's own to refuse: it refuses a query key
// given twice, and a query key its user part or host already gave (splitConnectionStringURL), in the parse words. An
// ODBC string this reader cannot read to its end gives false: the driver's parse refuses it.
func keyTwice(dsn string) (bool, string) {
	var keys []string
	switch {
	case strings.HasPrefix(dsn, "sqlserver://"):
		return false, ""
	case strings.HasPrefix(dsn, "odbc:"):
		k, ok := odbcKeys(dsn[len("odbc:"):])
		if !ok {
			return false, ""
		}
		keys = k
	default:
		for _, part := range adoParts(dsn) {
			name, value, _ := strings.Cut(part, "=")
			name = strings.ToLower(strings.TrimSpace(name))
			if name == "" {
				continue
			}
			if k := config.MSSQLKey(name); k != "" {
				name = k // a synonym is its key (msdsn's adoSynonyms)
			}
			if name == msdsn.Server {
				keys = append(keys, serverGives(value)...)
			}
			keys = append(keys, name)
		}
	}
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			// a key=value key is the driver's key already; an ODBC one is as written, so a synonym is no key there
			if config.MSSQLPlainKey(k) == k {
				return true, k
			}
			return true, ""
		}
		seen[k] = true
	}
	return false, ""
}

// serverGives is the keys a key=value string's server value gives of its own, as msdsn's splitter reads it
// (go-mssqldb v1.11.2 msdsn/conn_str.go L815-842): the value trimmed of its spaces and of a pair of double quotes around
// it (a '""' in it one '"'); then, for each protocol the build registers (msdsn.ProtocolParsers, in its order: tcp and
// admin - pgvigil imports no other protocol's package), a value that begins with '<protocol>:' gives the protocol and
// loses that prefix; then a value that splits at ',' into exactly two parts, the second not empty, gives the port. A
// later protocol= or port= the string gives - a password's tail after an unquoted ';' - then replaces it, and the
// connect goes to another port or another protocol than the server value names.
func serverGives(value string) []string {
	v := strings.TrimSpace(value)
	if len(v) >= 2 && strings.HasPrefix(v, `"`) && strings.HasSuffix(v, `"`) {
		v = strings.ReplaceAll(v[1:len(v)-1], `""`, `"`)
	}
	var out []string
	for _, p := range msdsn.ProtocolParsers {
		prefix := p.Protocol() + ":"
		if strings.HasPrefix(v, prefix) && !slices.Contains(out, msdsn.Protocol) {
			out = append(out, msdsn.Protocol)
		}
		v = strings.TrimPrefix(v, prefix)
	}
	if parts := strings.Split(v, ","); len(parts) == 2 && len(parts[1]) > 0 {
		out = append(out, msdsn.Port)
	}
	return out
}

// adoParts splits a key=value string at each ';' outside double quotes, as splitAdoConnectionStringParts does.
func adoParts(dsn string) []string {
	var parts []string
	var cur strings.Builder
	in := false
	rs := []rune(dsn)
	for i := 0; i < len(rs); i++ {
		switch c := rs[i]; {
		case c == '"' && in && i+1 < len(rs) && rs[i+1] == '"':
			cur.WriteString(`""`)
			i++
		case c == '"':
			in = !in
			cur.WriteRune(c)
		case c == ';' && !in:
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(c)
		}
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}

// odbcKeys lists an ODBC string's keys, each in lower case with the spaces after it dropped, as
// splitConnectionStringOdbc reads them: a key runs to its '=' (or to a ';', a key with no value); a value is bare to
// the next ';', or braced to its closing '}' (a '}}' inside it one '}'), after which only spaces may come before the
// ';'. ok is false where the driver refuses the string.
func odbcKeys(s string) (keys []string, ok bool) {
	const (
		beforeKey = iota
		inKey
		beginValue
		bareValue
		bracedValue
		bracedClose
		endValue
	)
	state := beforeKey
	var key strings.Builder
	flush := func() {
		keys = append(keys, strings.ToLower(strings.TrimRightFunc(key.String(), unicode.IsSpace)))
		key.Reset()
	}
	for _, c := range s {
		switch state {
		case beforeKey:
			switch {
			case c == '=':
				return nil, false
			case !unicode.IsSpace(c) && c != ';':
				state = inKey
				key.WriteRune(c)
			}
		case inKey:
			switch c {
			case '=':
				state = beginValue
			case ';':
				flush()
				state = beforeKey
			default:
				key.WriteRune(c)
			}
		case beginValue:
			switch {
			case c == '{':
				state = bracedValue
			case c == ';':
				flush()
				state = beforeKey
			case unicode.IsSpace(c):
			default:
				state = bareValue
			}
		case bareValue:
			if c == ';' {
				flush()
				state = beforeKey
			}
		case bracedValue:
			if c == '}' {
				state = bracedClose
			}
		case bracedClose:
			if c == '}' {
				state = bracedValue
				continue
			}
			flush()
			switch {
			case c == ';':
				state = beforeKey
			case unicode.IsSpace(c):
				state = endValue
			default:
				return nil, false
			}
		case endValue:
			switch {
			case c == ';':
				state = beforeKey
			case unicode.IsSpace(c):
			default:
				return nil, false
			}
		}
	}
	switch state {
	case inKey, beginValue, bareValue, bracedClose:
		flush()
	case bracedValue:
		return nil, false
	}
	return keys, true
}
