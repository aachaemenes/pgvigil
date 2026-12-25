package dbadash

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// dsnRefusal is why the read does not connect with a DBA Dash repository's string, nil when it may: a key=value or
// ODBC string that gives one key twice (keyTwice), or one whose authenticator the driver does not have in this build
// (authenticators). In both forms a password written with a ';' as it is ends at that ';', and its text after it is
// read as keys: the driver keeps a key's later value, so a port there moves the dial (its error names the port), a
// protocol there moves the connect to the dedicated admin port, a database or a user there is repeated by the server,
// and an authenticator the driver lacks is named back after the dial ('provider <name> not found'). The words name a
// key only when it is the driver's own and never a value. A string the driver does not parse is the parse words'.
func dsnRefusal(dsn string) error {
	if twice, key := keyTwice(dsn); twice {
		return errors.New(config.MSSQLDSNKeyTwiceWords(readWhich, key))
	}
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		return config.MSSQLDSNParseError(readWhich)
	}
	if a, named := cfg.Parameters["authenticator"]; named && !slices.Contains(authenticators(runtime.GOOS), a) {
		return errors.New(config.MSSQLDSNAuthenticatorWords(readWhich))
	}
	return nil
}

// readWhich names the DBA Dash repository's string in a refusal's words.
const readWhich = "the DBA Dash repository's dsn"

// authenticators are the integrated-authentication providers this build registers, by the name the driver looks a
// string's authenticator up under - exactly, case included (go-mssqldb v1.11.2 integratedauth/auth.go L50-55: a map
// lookup): ntlm on every system (the driver's auth_unix.go and auth_windows.go import its package) and winsspi on
// Windows (auth_windows.go). This build imports no other provider's package.
func authenticators(goos string) []string {
	if goos == "windows" {
		return []string{"ntlm", "winsspi"}
	}
	return []string{"ntlm"}
}

// mssqlSynonyms are go-mssqldb v1.11.2's adoSynonyms (msdsn/conn_str.go L777-800): the key=value form's other names,
// each to its key. Only that form folds them; the ODBC form reads no synonym.
var mssqlSynonyms = map[string]string{
	"app": "app name", "application name": "app name", "data source": "server", "address": "server",
	"network address": "server", "addr": "server", "user": "user id", "uid": "user id", "pwd": "password",
	"initial catalog": "database", "connect timeout": "connection timeout", "timeout": "connection timeout",
	"failover partner": "failoverpartner", "failover partner spn": "failoverpartnerspn",
	"application intent": "applicationintent", "trust server certificate": "trustservercertificate",
	"multi subnet failover": "multisubnetfailover", "host name in certificate": "hostnameincertificate",
	"server spn": "serverspn", "server certificate": "servercertificate", "wsid": "workstation id",
	"column encryption setting": "columnencryption",
}

// namedKey says whether a key may be named in the words: one of the driver's own keys a synonym stands for, or the
// server value's own port and protocol - each a key of go-mssqldb's, never a name the string made up.
func namedKey(k string) bool {
	if k == msdsn.Port || k == msdsn.Protocol {
		return true
	}
	for _, v := range mssqlSynonyms {
		if v == k {
			return true
		}
	}
	return false
}

// keyTwice reports a key=value or ODBC string that gives one key twice, read as the driver reads it (msdsn's
// splitConnectionString and splitConnectionStringOdbc): the key=value form compares keys in lower case with the spaces
// around them dropped and a synonym as its key, and its server value gives a protocol and a port of its own
// (serverGives); the ODBC form compares them in lower case with their closing spaces dropped, with no synonym and no
// part of the server value read as another key. The app name counts as every key does: keyTwice reads the string as
// written, before the read adds its own name to a string that writes none. key is the key's name when namedKey allows
// it, else "". A URL is the driver's own to refuse: it
// refuses a query key given twice and a query key its user part or host already gave, in the parse words. An ODBC
// string this reader cannot read to its end gives false: the driver's parse refuses it.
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
			name = adoKey(name)
			if name == "" {
				continue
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
			if namedKey(k) {
				return true, k
			}
			return true, ""
		}
		seen[k] = true
	}
	return false, ""
}

// adoKey is a key=value string's key name as msdsn's splitter reads it (go-mssqldb v1.11.2 msdsn/conn_str.go L810 and
// L824): in lower case with the spaces around it trimmed, a synonym its key.
func adoKey(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if k, ok := mssqlSynonyms[name]; ok {
		return k
	}
	return name
}

// dsnKeys lists a key=value or ODBC string's keys in their order as the driver reads them: the key=value form's by
// adoKey, the ODBC form's by odbcKeys (no synonym). ok is false for a URL and for an ODBC string this reader cannot
// read to its end.
func dsnKeys(dsn string) (keys []string, ok bool) {
	switch {
	case strings.HasPrefix(dsn, "sqlserver://"):
		return nil, false
	case strings.HasPrefix(dsn, "odbc:"):
		return odbcKeys(dsn[len("odbc:"):])
	}
	for _, part := range adoParts(dsn) {
		name, _, _ := strings.Cut(part, "=")
		if k := adoKey(name); k != "" {
			keys = append(keys, k)
		}
	}
	return keys, true
}

// serverGives is the keys a key=value string's server value gives of its own, as msdsn's splitter reads it
// (go-mssqldb v1.11.2 msdsn/conn_str.go L815-842): the value trimmed of its spaces and of a pair of double quotes around
// it (a '""' in it one '"'); then, for each protocol the build registers (msdsn.ProtocolParsers, in its order: tcp and
// admin), a value that begins with '<protocol>:' gives the protocol and loses that prefix; then a value that splits at
// ',' into exactly two parts, the second not empty, gives the port.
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

// adoParts splits a key=value string at each ';' outside double quotes, as msdsn's splitAdoConnectionStringParts does.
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

// odbcKeys lists an ODBC string's keys, each in lower case with the spaces after it dropped, as msdsn's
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
