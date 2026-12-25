package config

import (
	"errors"
	"slices"
	"strconv"
)

// DSNParseWords is what pgvigil stores, shows and logs when a PostgreSQL connection string does not parse. The
// driver's own message is never used there: it repeats the string's text after the fault, which can be the
// password's tail (a keyword value with an unquoted space, an '&' in a URL's password). which names the string
// ("the pgbouncer DSN", "the instance's dsn"); nothing of the string itself is in the words.
func DSNParseWords(which string) string {
	return which + " does not parse as a PostgreSQL connection string; its text is not shown because it can hold the password (in the keyword form a value with a space is single-quoted; in a URL the password is percent-encoded)"
}

// DSNParseError is DSNParseWords as the error a parse failure returns in place of the driver's.
func DSNParseError(which string) error { return errors.New(DSNParseWords(which)) }

// DSNAtWords is what pgvigil gives for a URL with an '@' or a '/' written as it is where it moves the string's parts.
// In a URL the user and password end at the first '@' or '/', so a password holding either leaves its tail in the
// host or the database, and a connect error prints both. pgvigil refuses such a string before any connect.
func DSNAtWords(which string) string {
	return which + " is refused: an '@' or a '/' in it is written as it is where a URL's driver would take a part of the password for the host or the database (write an '@' as %40 in a user name, a password, a database name or a query value, and a '/' as %2F and a '?' as %3F in a user name or a password); its text is not shown because it can hold the password"
}

// DSNHostAtWords is what pgvigil gives for a connection string whose host - the first or a fallback - holds an '@',
// which no host name holds: a keyword host= value with an '@', or a URL host written with %40 (the driver decodes it).
// A connect error prints the host. A Unix-socket folder is not a host name and may hold one.
func DSNHostAtWords(which string) string {
	return which + " is refused: a host it names holds an '@', which no host name holds (a host= value is the host itself, and a URL's %40 in a host is decoded to an '@'); its text is not shown because it can hold the password"
}

// DSNHostKeyWords is what pgvigil gives for a connection string whose host - the first or a fallback - holds '=', ';',
// a quote or a space, which no host name holds: the next key ran into the host (an empty 'host=' value takes the next
// pair as the host, and a space that is no ASCII space ends no value). A connect error prints the host. A Unix-socket
// folder is not a host name and may hold one.
func DSNHostKeyWords(which string) string {
	return which + " is refused: a host it names holds '=', ';', a quote or a space, which no host name holds (a key written after an empty host= value, or after a space that is no plain space, is read as the host); its text is not shown because it can hold the password"
}

// DSNSchemeWords is what pgvigil gives for a string that reads as a URL but does not open with postgres:// or
// postgresql:// written so: an upper-case scheme, a space or a byte-order mark before it, or another scheme
// (postgresql+psycopg2://). The driver reads such a string as keyword=value text: the text up to the first '='
// becomes the name of a setting it sends to a server, and a server's error repeats that name, a password's part in it.
func DSNSchemeWords(which string) string {
	return which + " is refused: it reads as a URL but does not open with postgres:// or postgresql:// in lower case with nothing before it (no space, no byte-order mark, no other scheme), so the driver would read it as keyword=value text and send a part of it to a server as a setting's name (write it as postgres://... and save a file without a byte-order mark); its text is not shown because it can hold the password"
}

// DSNQueryAtWords is what pgvigil gives for a URL with a '?' before its '@': the user and password still end at
// that '@', so a password's '?' cannot be told from a query whose value holds the '@', and in the second case the
// text after the '@' (the value's tail) is taken as the host and a connect error prints it.
func DSNQueryAtWords(which string) string {
	return which + " is refused: a '?' stands before its '@', which in a URL ends the user name and password at that '@' and takes the text after it for the host (write a '?' in a user name or a password as %3F, and an '@' in a query value as %40); its text is not shown because it can hold the password"
}

// DSNFileWords is what pgvigil gives when a PostgreSQL connection string names a file the driver cannot read (a
// CA, a certificate, a key or a service file) or a service its service file does not hold: the string's quoting is
// not at fault there. Neither the string nor the file's path is in the words.
func DSNFileWords(which string) string {
	return which + " names a file pgvigil cannot read (sslrootcert, sslcert, sslkey or a service file) or a service that file does not hold; the file's path and the string's text are not shown because the string can hold the password"
}

// DSNMarkWords is what pgvigil gives for a PostgreSQL connection string in the keyword form that opens with a
// byte-order mark (a file saved by PowerShell 5.1, say): the driver would read the mark into the first key.
func DSNMarkWords(which string) string {
	return which + " is refused: it opens with a byte-order mark, which the driver would read as a part of its first key (save the file without a byte-order mark); its text is not shown because it can hold the password"
}

// DSNKeyTwiceWords is what pgvigil gives for a PostgreSQL connection string that gives one key twice: the driver keeps
// the later one, and a password can end in text the driver reads as such a key - in the keyword form after an unquoted
// space ('password=Ab3 dbname=...'), in a URL after an '&' written as it is in a query value ('password=Kx9&dbname=...',
// or a key the URL's path, user part or host part gave) - whose value the server then repeats. key is the key's name
// when it is one of the driver's own connection keys, else "" - a name that is no such key is not shown, since it can
// be the password's text. Neither value is in the words.
func DSNKeyTwiceWords(which, key string) string {
	named := "a key"
	if key != "" {
		named = "the key " + key
	}
	return which + " is refused: it gives " + named + " twice and the driver would keep the later one (keep the one that is meant; in the keyword form a value that holds a space is written in single quotes, password='...', and in a URL an '&' in a value is written %26); its text is not shown because it can hold the password"
}

// DSNSettingWords is the part of DSNConnectWords that names no code: what pgvigil gives, at the connect, in place
// of a server's words it does not keep. In the keyword form a password's part after an unquoted space is read as
// another setting, its name the text before the next '=' and its value the text after it, and a server's refusal can
// repeat either; neither is in the words.
func DSNSettingWords() string {
	return "the server refused the sign-in, the connection or a setting the connection string named, at the connect; its words are not kept, because a server's words at the connect can repeat a part of the connection string - in the keyword form a password's part after an unquoted space is sent as another setting (quote a value with a space in single quotes); the server's own log holds its line"
}

// DSNConnectWords is what pgvigil gives for a server's refusal at the connect whose words it does not keep: every
// code but a wrong password, a refused sign-in or host rule, a database that does not exist, too many connections and
// a server starting up or shutting down, and any of those whose text holds a piece of the connection string other
// than its user, database and host. code is the server's SQLSTATE (or 'not a SQLSTATE' where the field held anything
// else); the message is not in the words.
func DSNConnectWords(code string) string {
	return DSNSettingWords() + " (SQLSTATE " + code + ")"
}

// MSSQLDSNParseError is MSSQLDSNParseWords as an error.
func MSSQLDSNParseError(which string) error { return errors.New(MSSQLDSNParseWords(which)) }

// MSSQLDSNParseWords is DSNParseWords for a SQL Server connection string (the DBA Dash door's): the driver's
// message names a character of the string and its place, which can be the password's.
func MSSQLDSNParseWords(which string) string {
	return which + " does not parse as a SQL Server connection string; its text is not shown because it can hold the password (in the ODBC form a value with ';', '{' or '}' is braced, a '}' in it doubled; in a URL the password is percent-encoded)"
}

// MSSQLDSNKeyTwiceWords is what pgvigil gives for a SQL Server connection string that gives one key twice, which the
// driver reads as the later value: in the key=value and ODBC forms a password written with a ';' as it is ends at
// that ';', and its text after it can be a key the string already gave, whose value the server then repeats or the
// connect then follows. In the key=value form one of go-mssqldb's synonyms counts as its key (user id, uid and user;
// database and initial catalog; server, data source, address, addr and network address; password and pwd), and the
// server value gives a port (server=host,port) and a protocol (server=tcp:host, admin:host) of its own; the ODBC form
// reads neither. key is the key's name when it is one of the driver's own keys, else "" - a name that is no such key
// is not shown, since it can be the password's text.
func MSSQLDSNKeyTwiceWords(which, key string) string {
	named := "a key"
	if key != "" {
		named = "the key " + key
	}
	return which + " is refused: it gives " + named + " twice and the driver would keep the later one (keep the one that is meant; in the key=value form a value that holds a ';' is written in double quotes, a '\"' in it doubled, and in the ODBC form it is braced, a '}' in it doubled); its text is not shown because it can hold the password"
}

// MSSQLDSNAuthenticatorWords is what pgvigil gives for a SQL Server connection string whose authenticator is not one
// the driver has in this build: go-mssqldb looks the name up exactly, case included, among the providers the build
// registers, and answers a name it does not have at the connect, after the dial, with the name in its message - in the
// key=value and ODBC forms a password written with a ';' as it is can end in authenticator= and its own text. The value
// is not in the words.
func MSSQLDSNAuthenticatorWords(which string) string {
	return which + " is refused: its authenticator is not one the driver has in this build (krb5 and ntlm, and winsspi on Windows, each written in lower case); its value is not shown because it can be a part of the password (in the key=value form a value that holds a ';' is written in double quotes, a '\"' in it doubled, and in the ODBC form it is braced, a '}' in it doubled)"
}

// MSSQLConnectWords is what pgvigil gives, at the connect, in place of a SQL Server's message it does not keep; the
// driver's error text writes the server's error number after it. In the key=value and ODBC forms a password's part
// after an unquoted ';' is read as another key, and a server's message can repeat its value; neither is in the words.
func MSSQLConnectWords() string {
	return "the server refused the sign-in or the connection at the connect; its message is not kept, because a server's message at the connect can repeat a part of the connection string - in the key=value form a password's part after a ';' is read as another key (write a value that holds a ';' in double quotes); the server's own error log holds its line"
}

// MSSQLNetReasons are the only reasons MSSQLNetWords names: an address that refused the connection, a connect that
// ran out of time, and a host name the resolver does not hold. Any other network error is named by no reason.
var MSSQLNetReasons = []string{"connection refused", "timed out", "no such host"}

// MSSQLNetWords is what pgvigil gives for a SQL Server connect that failed on the network - its dial, or a read or a
// write of its pre-login, TLS handshake or login - in place of the driver's text, which names the address and the
// port the connect went to: in the key=value and ODBC forms a password written with a ';' as it is can end in port=
// and its own text, so that port can be the password's text. host is the host the string's server value gives ("" =
// the server's own default); reason is one of MSSQLNetReasons or "". The port is never in the words.
func MSSQLNetWords(host, reason string) string {
	at := "the server"
	if host != "" {
		at = host
	}
	w := "the connect to " + at + " failed on the network"
	if slices.Contains(MSSQLNetReasons, reason) {
		w += " (" + reason + ")"
	}
	return w + "; the port is not shown, because in the key=value and ODBC forms a password written with a ';' as it is can end in port= and its own text (the connection string names the port; a value that holds a ';' is written in double quotes, or braced in the ODBC form)"
}

// MSSQLTLSReasons are the only reasons MSSQLTLSWords names: crypto/x509's three verification failures a site can act
// on (a name the certificate does not hold, a validity period the clock is outside, an issuer the client does not
// trust). Any other TLS failure is named by no reason.
var MSSQLTLSReasons = []string{"the certificate does not name the server", "the certificate has expired or is not yet valid", "the certificate's issuer is not trusted"}

// MSSQLTLSWords is what pgvigil gives for a SQL Server connect that failed at its TLS handshake, in place of the
// handshake's message: it can name a host from the certificate or one a 'host name in certificate' key gave, and in the
// key=value and ODBC forms a password written with a ';' as it is can end in such a key and its own text. host is as
// MSSQLNetWords' host; reason is one of MSSQLTLSReasons or "".
func MSSQLTLSWords(host, reason string) string {
	at := "the server"
	if host != "" {
		at = host
	}
	w := "the connect to " + at + " failed at its TLS handshake"
	if slices.Contains(MSSQLTLSReasons, reason) {
		w += " (" + reason + ")"
	}
	return w + "; its message is not shown, because it can name a host from the certificate or one a 'host name in certificate' key gave, and in the key=value and ODBC forms a password written with a ';' as it is can end in such a key and its own text (a value that holds a ';' is written in double quotes, or braced in the ODBC form)"
}

// mssqlPartnerNotShown is why the failover partner words below name no host: a partner key written after a password
// that holds a ';' as it is is that password's text.
const mssqlPartnerNotShown = "no host is named, because in the key=value and ODBC forms a password written with a ';' as it is can end in failover partner= and its own text (the connection string names both hosts; a value that holds a ';' is written in double quotes, or braced in the ODBC form)"

// MSSQLNetPartnerWords is what pgvigil gives for a SQL Server connect that failed on the network where the string names
// a failover partner: the driver dials the partner after any failure of the server's own connect and returns the
// partner's error alone (go-mssqldb v1.11.2 mssql.go Driver.connect), so the network failure is the partner's, and the
// server's own failure is not known. reason is one of MSSQLNetReasons or "". Neither host nor the port is in the words.
func MSSQLNetPartnerWords(reason string) string {
	w := "the connect to the failover partner the connection string names failed on the network"
	if slices.Contains(MSSQLNetReasons, reason) {
		w += " (" + reason + ")"
	}
	return w + ", after the server's own connect failed; the port is not shown either; " + mssqlPartnerNotShown
}

// MSSQLTLSPartnerWords is MSSQLTLSWords where the string names a failover partner (MSSQLNetPartnerWords): the handshake
// that failed is the partner's. reason is one of MSSQLTLSReasons or "".
func MSSQLTLSPartnerWords(reason string) string {
	w := "the connect to the failover partner the connection string names failed at its TLS handshake"
	if slices.Contains(MSSQLTLSReasons, reason) {
		w += " (" + reason + ")"
	}
	return w + ", after the server's own connect failed; " + mssqlPartnerNotShown + "; its message is not shown either"
}

// EntraTokenWords is what pgvigil gives where an Entra ID sign-in gave no token, in place of the token step's message:
// it can repeat the application id, the tenant, a resource id or a part of the connection string. resource names what
// the token was for ("the SQL Server connect", "Azure Resource Manager"); code is the sign-in's AADSTS error number,
// Entra ID's own code for the cause (0: none was read).
func EntraTokenWords(resource string, code int) string {
	w := "the Entra ID sign-in gave no token for " + resource
	if code > 0 {
		w += " (AADSTS" + strconv.Itoa(code) + ")"
	}
	return w + "; its message is not shown, because it can repeat the application id, the tenant, a resource id or a part of the connection string; the AADSTS number, where one is given, is Entra ID's own error code for the cause"
}

// MSSQLOpenFailedWords is what pgvigil gives for a SQL Server connect that failed for a reason none of the words above
// names (no server's error, not the network's, not the TLS handshake's, not the Entra token's), in place of the
// driver's message.
func MSSQLOpenFailedWords() string {
	return "the connect failed; its message is not shown, because in the key=value and ODBC forms a password written with a ';' as it is can end in keys whose values the driver's message repeats (a value that holds a ';' is written in double quotes, or braced in the ODBC form)"
}
