// Package pgdsn parses a PostgreSQL connection string for pgvigil. Every such string the product parses goes
// through Parse or ParsePool, so a string pgvigil cannot use is refused in pgvigil's fixed words, never in the
// driver's message, which repeats the string's text (the part of a password after an unquoted space or an '&').
package pgdsn

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"
	"weak"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// Parse parses dsn as pgx.ParseConfig does; which names the string in the words of a refusal.
func Parse(dsn, which string) (*pgx.ConnConfig, error) {
	if w := before(dsn, which); w != "" {
		return nil, errors.New(w)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, refusal(err, which)
	}
	if w := after(&cfg.Config, which); w != "" {
		return nil, errors.New(w)
	}
	pieces := typedPieces(dsn, &cfg.Config)
	guard(&cfg.Config, pieces)
	remember(cfg, pieces)
	return cfg, nil
}

// ParsePool is Parse for a pool's configuration (pgxpool.ParseConfig).
func ParsePool(dsn, which string) (*pgxpool.Config, error) {
	if w := before(dsn, which); w != "" {
		return nil, errors.New(w)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, refusal(err, which)
	}
	if w := after(&cfg.ConnConfig.Config, which); w != "" {
		return nil, errors.New(w)
	}
	pieces := typedPieces(dsn, &cfg.ConnConfig.Config)
	guard(&cfg.ConnConfig.Config, pieces)
	remember(cfg.ConnConfig, pieces)
	return cfg, nil
}

// Connect is pgx.ConnectConfig with a server's words at the connect kept only as connectErr allows.
func Connect(ctx context.Context, cfg *pgx.ConnConfig) (*pgx.Conn, error) {
	conn, err := pgx.ConnectConfig(ctx, cfg)
	return conn, connectErr(err, cfg)
}

// NewPool is pgxpool.NewWithConfig and a first connect (Ping), the pool closed when either fails, the error through
// connectErr: a pool connects on its first use, so the ping is where a server first refuses the connection. A later
// connect of the pool (a connection's lifetime ended, an idle one closed, a failover to another host of the string)
// comes back from the call that met it (Acquire, Exec, Query): its server's error was judged before the driver
// wrapped it, by the hook Parse and ParsePool set (guard), so a server's words that are not kept are pgvigil's words
// with the SQLSTATE there too, inside the driver's opening.
func NewPool(ctx context.Context, cfg *pgxpool.Config) (*pgxpool.Pool, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, connectErr(err, cfg.ConnConfig)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, connectErr(err, cfg.ConnConfig)
	}
	rememberPool(pool, cfg.ConnConfig)
	return pool, nil
}

// Copy is cfg.Copy() for a config Parse or ParsePool made, its copy judged at its connect as cfg is: the same pieces,
// so a server's words that hold none of them are kept as cfg's own connect would keep them. A copy made by the
// config's own Copy is not known, and its connect keeps no server's words.
func Copy(cfg *pgx.ConnConfig) *pgx.ConnConfig {
	c := cfg.Copy()
	if pieces, ok := piecesOf(cfg); ok {
		remember(c, pieces)
	}
	return c
}

// PoolConfig is p.Config() - a copy of the configuration of a pool NewPool made - judged at its connects as the pool's
// own connects are: a connect or a pool made from it keeps a server's words exactly where the pool's would. A pool
// NewPool did not make gives a copy that is not known.
func PoolConfig(p *pgxpool.Pool) *pgxpool.Config {
	c := p.Config()
	if v, ok := pools.Load(weak.Make(p)); ok {
		remember(c.ConnConfig, v.([]string))
	}
	return c
}

// pools holds, for each pool NewPool made from a config Parse or ParsePool made, that config's pieces (PoolConfig's
// source: a pool hands out only copies of its configuration), keyed weakly as typed is.
var pools sync.Map

func rememberPool(p *pgxpool.Pool, cfg *pgx.ConnConfig) {
	pieces, ok := piecesOf(cfg)
	if !ok {
		return
	}
	k := weak.Make(p)
	pools.Store(k, pieces)
	runtime.AddCleanup(p, func(k weak.Pointer[pgxpool.Pool]) { pools.Delete(k) }, k)
}

// DriverReads is what the driver itself reads from dsn - its password, and the host, the user and the database it
// would sign in with and every fallback host - for a mask that hides them in pgvigil's own text (the support report);
// ok is false where the driver does not parse the string. It reads more strings than Parse takes (a string Parse
// refuses can still hold a password to hide) and returns no error text: the driver's message repeats the string.
func DriverReads(dsn string) (password string, idents []string, ok bool) {
	c, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return "", nil, false
	}
	idents = append(idents, c.Host, c.User, c.Database)
	for _, f := range c.Fallbacks {
		idents = append(idents, f.Host)
	}
	return c.Password, idents, true
}

// ConnectErr is connectErr for an error whose string is not known: a server's words at the connect are never kept.
func ConnectErr(err error) error { return connectErr(err, nil) }

// keptCodes are a server's answers at a connect whose words name only the string's user, database or the client's
// host, or the server's own state - read in PostgreSQL 13's and 18's source: 28P01 a wrong password, 28000 a refused
// sign-in or host rule or a role that does not exist, 3D000 a database that does not exist, 53300 too many
// connections, 57P03 a server starting up or shutting down. No setting's check in PostgreSQL's own tree, 13 to 18,
// raises one of them. Every other code's words can repeat a part of the string - in the keyword form a password's
// part after an unquoted space is sent as another setting, its name the text before the next '=' and its value the
// text after it, and a check may raise under any code it names.
var keptCodes = map[string]bool{"28P01": true, "28000": true, "3D000": true, "53300": true, "57P03": true}

// connectErr gives err, or, when err is a connect's failure (*pgconn.ConnectError) holding a server's error that is
// not kept, an error whose text is DSNConnectWords with that error's SQLSTATE. A server's error is kept only by
// keepsWords: its code is a kept one AND none of its fields holds a piece of the string pgvigil sent (typedPieces)
// or the password the config holds at the connect (withPassword: one set after the parse is a piece too),
// written exactly as the string gives it, in any case. A piece a server's code shortens, quotes or escapes before it
// writes it (a login event trigger's or an authentication module's own message under a kept code) is not found: the
// list of kept codes is what holds for PostgreSQL's own code. It fails closed: a config whose string is not known
// keeps nothing, and a short piece found by chance costs that message's words. Every server error the connect joins
// is read (a string of several hosts joins each host's error, and errors.As would stop at the first). The driver's
// error stays under it for errors.As and errors.Is; its text is never returned. An error outside a connect (a query's
// SET) is no ConnectError and keeps its words; a connect's failure with no server error (a dial, a TLS refusal, a
// lookup) keeps its own rules.
func connectErr(err error, cfg *pgx.ConnConfig) error {
	var ce *pgconn.ConnectError
	if err == nil || !errors.As(err, &ce) {
		return err
	}
	pieces, known := piecesOf(cfg)
	if known {
		pieces = withPassword(pieces, cfg.Password)
	}
	for _, pe := range serverErrors(err, nil) {
		if !known || !keepsWords(pe, pieces) {
			return &connectRefused{err: err, code: pe.Code}
		}
	}
	return err
}

// keepsWords reports whether a server's error at a connect keeps its words: a kept code, no piece in any field (its
// severities included), and not an error the hook already cleared (its message is DSNSettingWords).
func keepsWords(pe *pgconn.PgError, pieces []string) bool {
	return keptCodes[pe.Code] && !holdsPiece(pe, pieces) && pe.Message != config.DSNSettingWords()
}

// guard sets the config's OnPgError so that a server's error before a connection's first ReadyForQuery - at every
// connect made from the config or from a copy of it, a pool's later connects included (a pool copies its config for
// each new connection, and a copy keeps the handler) - is judged by keepsWords before the driver wraps it: an error
// that does not keep its words is cleared (scrub) in place. The driver calls the handler with the very error it then
// wraps in the connect's failure (pgconn's receiveMessage, pgx v5.12.0 pgconn.go L734-745 and L456-460), so the
// cleared text is all a pool's Acquire, Exec or Query can return. At the connect the handler ends the connection at
// any severity, as a server's error there always ends the connect, so the driver wraps the error it handed over and
// never builds a second copy (its path for a handler that keeps the connection, L587-589, would, uncleared); after
// the first ReadyForQuery the error goes to the handler it replaced, untouched - a query's error keeps its words. The
// OAuth sign-in reads a server's error without the handler; pgvigil sets no OAuthTokenProvider, so that path is never
// taken.
func guard(c *pgconn.Config, pieces []string) {
	prev := c.OnPgError
	// the connection string's own settings as the parse made them, copied here: pgvigil's code sets its own on the
	// config after this (ConnectInstance's search_path), a refusal's words tell the two apart, and no connect writes
	// this copy while a refusal is read
	own := maps.Clone(c.RuntimeParams)
	c.OnPgError = func(pc *pgconn.PgConn, pe *pgconn.PgError) bool {
		if pc.TxStatus() != 0 {
			if prev == nil {
				return !strings.EqualFold(pe.Severity, "FATAL")
			}
			return prev(pc, pe)
		}
		// a pooler's refusal of a startup parameter is read before the message is cleared; the mark keeps nothing of it
		m, marked := startupRefusalOf(pe, own)
		if !keepsWords(pe, withPassword(pieces, c.Password)) {
			scrub(pe)
		}
		if marked {
			markStartup(pe, m)
		}
		return false
	}
}

// withPassword is pieces with the config's password as it stands at the connect: a password set after Parse or
// ParsePool made the config - a login's password_secret, read from a secrets store - is a piece as the string's own
// password is, so a server's words that hold it are not kept.
func withPassword(pieces []string, password string) []string {
	p := strings.ToLower(strings.TrimSpace(password))
	if p == "" || slices.Contains(pieces, p) {
		return pieces
	}
	return append(slices.Clone(pieces), p)
}

// scrub clears every text field of a server's error and puts DSNSettingWords in its message, keeping its SQLSTATE
// ('not a SQLSTATE' where the field held anything else) and its severity only as one of the server's own words
// (severities): the localized severity when it is one, else the non-localized one when that is one, else
// notASeverity; the non-localized one when it is one, else notASeverity. Each is read before the error is replaced.
// The driver's text of the error prints the severity, so a severity a server (or anything in its place) wrote a
// piece of the string into would carry it into a pool's later connect's error.
func scrub(pe *pgconn.PgError) {
	code := pe.Code
	if !sqlstate(code) {
		code = "not a SQLSTATE"
	}
	unlo := notASeverity
	if severities[pe.SeverityUnlocalized] {
		unlo = pe.SeverityUnlocalized
	}
	sev := unlo
	if severities[pe.Severity] {
		sev = pe.Severity
	}
	*pe = pgconn.PgError{Severity: sev, SeverityUnlocalized: unlo, Code: code, Message: config.DSNSettingWords()}
}

// severities are the server's own severity words (elog.c's error_severity on PostgreSQL 13 and 18, REL_13_STABLE
// L3343-3384 and REL_18_STABLE L3701-3743; the non-localized field is always one of them, the localized one is its
// translation).
var severities = map[string]bool{
	"DEBUG": true, "LOG": true, "INFO": true, "NOTICE": true, "WARNING": true, "ERROR": true, "FATAL": true, "PANIC": true,
}

// serverErrors lists every server error in err's tree, through every Unwrap, the joined ones included.
func serverErrors(err error, out []*pgconn.PgError) []*pgconn.PgError {
	if pe, ok := err.(*pgconn.PgError); ok {
		out = append(out, pe)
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

// holdsPiece reports whether any text field of the server's error, its two severities among them, holds one of the
// pieces (lower case already).
func holdsPiece(pe *pgconn.PgError, pieces []string) bool {
	for _, f := range []string{pe.Severity, pe.SeverityUnlocalized, pe.Message, pe.Detail, pe.Hint, pe.Where,
		pe.SchemaName, pe.TableName, pe.ColumnName, pe.DataTypeName, pe.ConstraintName, pe.File, pe.Routine,
		pe.InternalQuery} {
		lf := strings.ToLower(f)
		for _, p := range pieces {
			if strings.Contains(lf, p) {
				return true
			}
		}
	}
	return false
}

// connectRefused is a connect's failure whose server words are not kept: its text is pgvigil's words and the
// SQLSTATE alone.
type connectRefused struct {
	err  error
	code string
}

func (e *connectRefused) Error() string {
	code := e.code
	if !sqlstate(code) {
		code = "not a SQLSTATE"
	}
	return config.DSNConnectWords(code)
}
func (e *connectRefused) Unwrap() error { return e.err }

// notASeverity is what a cleared error carries in place of a severity that is not one of the server's own words.
const notASeverity = "not a severity"

// sqlstate reports five characters of 0-9 and A-Z, the form of every SQLSTATE: anything else a server sent in the
// field is not shown.
func sqlstate(s string) bool {
	if len(s) != 5 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] < '0' || s[i] > '9') && (s[i] < 'A' || s[i] > 'Z') {
			return false
		}
	}
	return true
}

// typed holds, for each config Parse and ParsePool made, the pieces of the string it was made from (typedPieces),
// keyed weakly so a config the program drops takes its entry with it.
var typed sync.Map

func remember(cfg *pgx.ConnConfig, pieces []string) {
	k := weak.Make(cfg)
	typed.Store(k, pieces)
	runtime.AddCleanup(cfg, func(k weak.Pointer[pgx.ConnConfig]) { typed.Delete(k) }, k)
}

func piecesOf(cfg *pgx.ConnConfig) ([]string, bool) {
	if cfg == nil {
		return nil, false
	}
	v, ok := typed.Load(weak.Make(cfg))
	if !ok {
		return nil, false
	}
	return v.([]string), true
}

// standardKeys are libpq's own key names beside the driver's connection keys (connKeys): a name among them is no
// piece of a password; any other name a string gives is one.
var standardKeys = map[string]bool{
	"application_name": true, "fallback_application_name": true, "client_encoding": true, "options": true,
	"replication": true, "hostaddr": true, "keepalives": true, "keepalives_idle": true, "keepalives_interval": true,
	"keepalives_count": true, "tcp_user_timeout": true, "gssencmode": true, "sslcompression": true, "sslcrl": true,
	"sslcrldir": true, "requirepeer": true, "ssl_min_protocol_version": true, "ssl_max_protocol_version": true,
	"gsslib": true, "gssdelegation": true, "load_balance_hosts": true,
}

// typedPieces lists the pieces of dsn, in lower case, that a server's words at the connect may not hold: what the
// server is sent - the password, and every setting's name and value in the startup packet but the user's and the
// database's (a standard key's name is the driver's own word, never a password's part) - and the client key's
// passphrase, a secret the server is never sent; as the parsed config holds them (decoded) and as the string writes
// them. A connection-only key's value (connect_timeout, sslmode, target_session_attrs, a file's path) and the port
// are not sent and are not pieces: no server's text can repeat them, and a short one would cost a kept answer its
// words by chance ('connect_timeout=10' and a host rule naming 10.20.0.5).
func typedPieces(dsn string, c *pgconn.Config) []string {
	var p []string
	add := func(s string) {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			p = append(p, s)
		}
	}
	add(c.Password)
	for k, v := range c.RuntimeParams {
		add(v)
		if !connKeys[k] && !standardKeys[k] {
			add(k)
		}
	}
	pair := func(k, v string) {
		switch {
		case k == "password" || k == "sslpassword":
			add(v)
			return
		case connKeys[k], k == "host", k == "hostaddr", k == "user", k == "dbname", k == "database":
			return
		}
		add(v)
		if !standardKeys[k] {
			add(k)
		}
	}
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		if u, err := url.Parse(dsn); err == nil {
			for k, vs := range u.Query() {
				for _, v := range vs {
					pair(k, v)
				}
			}
		}
		return p
	}
	if pairs, ok := keywordPairs(dsn); ok {
		for _, kv := range pairs {
			pair(kv.key, kv.val)
		}
	}
	return p
}

// before gives the words for a string refused before the driver reads it, or "".
func before(dsn, which string) string {
	if schemeOff(dsn) {
		return config.DSNSchemeWords(which)
	}
	if strings.HasPrefix(strings.TrimLeftFunc(dsn, unicode.IsSpace), string(rune(0xFEFF))) {
		// a keyword string led by a byte-order mark: the driver would read the mark into the first key
		return config.DSNMarkWords(which)
	}
	if twice, key := keyTwice(dsn); twice {
		return config.DSNKeyTwiceWords(which, key)
	}
	return urlWords(dsn, which)
}

// connKeys are the driver's own connection keys (pgconn's config.go, its notRuntimeParams, with dbname, the libpq
// spelling of database): a key given twice is named in the words only when it is one of these, since another name
// can be a password's text.
var connKeys = map[string]bool{
	"host": true, "port": true, "database": true, "dbname": true, "user": true, "password": true, "passfile": true,
	"connect_timeout": true, "sslmode": true, "sslkey": true, "sslcert": true, "sslcertmode": true, "sslrootcert": true,
	"sslnegotiation": true, "sslpassword": true, "sslsni": true, "krbspn": true, "krbsrvname": true,
	"target_session_attrs": true, "service": true, "servicefile": true, "min_protocol_version": true,
	"max_protocol_version": true, "channel_binding": true, "require_auth": true,
}

// keySpace is the driver's space between keys and values (pgconn's asciiSpace).
const keySpace = " \t\n\r\v\f"

// keyTwice reports a keyword=value string that gives one key twice, read as the driver reads it (pgconn's
// parseKeywordValueSettings: a key up to its '=', a value up to an unescaped space or between single quotes, dbname
// the same key as database, an empty user not kept), with the key's name as written when it is a connection key
// (connKeys), else "". The driver keeps the later value, so in this form a password written with an unquoted space can
// end in text that overrides a key the string already gave. A URL is read by its own rules (urlKeyTwice); a string
// this reader cannot read to its end gives false and is refused by the driver's parse, in the parse words.
func keyTwice(dsn string) (bool, string) {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		return urlKeyTwice(dsn)
	}
	pairs, ok := keywordPairs(dsn)
	if !ok {
		return false, ""
	}
	seen := map[string]bool{}
	twice, named := false, ""
	for _, kv := range pairs {
		canon := kv.key
		if canon == "dbname" {
			canon = "database"
		}
		if canon == "user" && kv.val == "" {
			continue
		}
		if seen[canon] && !twice {
			twice = true
			if connKeys[kv.key] {
				named = kv.key
			}
		}
		seen[canon] = true
	}
	return twice, named
}

// urlKeyTwice is keyTwice for a URL, read as the driver reads it (pgconn's parse_url.go in pgx v5.12.0): the user
// part, when an '@' comes before any '/', gives the user when its name is not empty (L78-87) and the password when it
// holds one that is not empty (L88-94); the host part gives the
// host when it names one and the port when it holds a port - the all-empty port list a host list implies ('h1,h2')
// gives none (L102-172); the path up to its '?' gives the database when it is not empty (L174-189); the query's
// '&'-split pairs are copied over all of these (L191-205), the later of one key given twice in it kept (L231-283),
// dbname and database one key, and ssl and sslmode one key (a last ssl=true sets sslmode=require, L262-289; so a
// password's tail 'ssl=true' would replace the TLS mode the string gave, and an sslmode with an ssl=true is refused
// whatever their values: it fails closed). So a query password written with an '&' as it is ('password=Kx9&dbname=Tq4') can end
// in text that replaces the database, the user, the host or the port the URL gave, or another query key's value. A
// query key the URL already gave, or one key given twice in the query, is a key given twice; a key the URL did not
// give before is not (a socket folder in the query of a URL with no host part, a query user with no user part). A
// URL the driver refuses (a pair with no '=' or with two, a bad escape, an unclosed '[') gives false: the driver's
// parse refuses it, in the parse words.
func urlKeyTwice(dsn string) (bool, string) {
	// the URL's keys as the driver reads them: one reader for this refusal and the dial target's port
	// (config.PGURLRead)
	given, query, ok := config.PGURLRead(dsn)
	if !ok {
		return false, ""
	}
	seen := map[string]bool{}
	twice, named, ssl := false, "", false
	for _, key := range query {
		canon := key
		switch canon {
		case "dbname":
			canon = "database"
		case "ssl":
			canon, ssl = "sslmode", true
		}
		if (seen[canon] || given[canon]) && !twice {
			twice = true
			switch {
			case canon == "sslmode" && ssl:
				named = sslPair
			case connKeys[key]:
				named = key
			}
		}
		seen[canon] = true
	}
	return twice, named
}

// sslPair is the key a URL's ssl and sslmode name together, as the words name it: the driver reads a URL's ssl=true
// as sslmode=require, the later of the two kept (pgconn's parse_url.go, pgx v5.12.0 L262-289).
const sslPair = "sslmode (in a URL ssl=true is sslmode=require)"

// keyValue is one key and its value as the driver reads them, the value unescaped.
type keyValue struct{ key, val string }

// keywordPairs reads a keyword=value string as pgconn's parseKeywordValueSettings reads it: a key up to its '=', a
// value from the next character that is not a space up to an unescaped space, or between single quotes, each
// backslash dropped before the character it escapes (unescapeKeywordValue). ok is false for a string it cannot read to
// its end - the driver refuses it.
func keywordPairs(dsn string) (pairs []keyValue, ok bool) {
	s := strings.TrimLeft(dsn, keySpace)
	for len(s) > 0 {
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			return nil, false
		}
		key := strings.Trim(s[:eq], keySpace)
		if key == "" || strings.ContainsAny(key, keySpace) {
			return nil, false
		}
		s = strings.TrimLeft(s[eq+1:], keySpace)
		raw := ""
		switch {
		case len(s) == 0:
		case s[0] != '\'':
			end := 0
			for ; end < len(s); end++ {
				if strings.IndexByte(keySpace, s[end]) >= 0 {
					break
				}
				if s[end] == '\\' {
					end++
					if end == len(s) {
						break
					}
				}
			}
			raw = s[:end]
			s = strings.TrimLeft(s[end:], keySpace)
		default:
			s = s[1:]
			end := 0
			for ; end < len(s); end++ {
				if s[end] == '\'' {
					break
				}
				if s[end] == '\\' {
					end++
					if end == len(s) {
						return nil, false
					}
				}
			}
			if end == len(s) {
				return nil, false
			}
			raw = s[:end]
			s = strings.TrimLeft(s[end+1:], keySpace)
		}
		pairs = append(pairs, keyValue{key, unescape(raw)})
	}
	return pairs, true
}

// unescape drops each backslash and keeps the character after it, as pgconn's unescapeKeywordValue does (a trailing
// backslash is dropped).
func unescape(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			if i == len(s) {
				break
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// after gives the words for a parsed string refused before any connect, or "".
func after(c *pgconn.Config, which string) string {
	if !settingNames(c) {
		return config.DSNParseWords(which)
	}
	if atHost(c) {
		return config.DSNHostAtWords(which)
	}
	if keyTextHost(c) {
		return config.DSNHostKeyWords(which)
	}
	return ""
}

// keyTextHost reports whether a host the string names - the first or a fallback - holds '=', ';', a quote or any
// Unicode space, which no host name holds: the driver takes the next pair as the host after an empty host= value
// (pgconn config.go L804-L840: the spaces after '=' are skipped), takes 'host=password=<it>' whole, and splits a value
// on ASCII spaces alone, so a no-break space before the password runs the pair into the host. A connect error prints
// the host (a lookup error names it). A Unix-socket folder is a path, not a host name, and may hold such a byte.
func keyTextHost(c *pgconn.Config) bool {
	bad := func(h string, port uint16) bool {
		if !strings.ContainsFunc(h, func(r rune) bool {
			return r == '=' || r == ';' || r == '"' || r == '\'' || unicode.IsSpace(r)
		}) {
			return false
		}
		network, _ := pgconn.NetworkAddress(h, port)
		return network != "unix"
	}
	if bad(c.Host, c.Port) {
		return true
	}
	for _, f := range c.Fallbacks {
		if bad(f.Host, f.Port) {
			return true
		}
	}
	return false
}

// schemeOff reports a string that reads as a URL - after any spaces and byte-order marks it opens with a scheme
// (a letter, then letters, digits, '+', '-' or '.') and '://' - but does not open with exactly postgres:// or
// postgresql://, the two prefixes the driver reads as a URL (pgconn's config.go L368). The driver reads any other
// such string as keyword=value text: the text up to the first '=' (the password's part with it) becomes the name of
// a setting it sends to the server, whose error repeats that name. A keyword string never opens with a scheme and
// '://' (its first word ends at '='), so a '://' inside one of its values is not refused here.
func schemeOff(dsn string) bool {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		return false
	}
	s := strings.TrimLeftFunc(dsn, func(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF })
	i := strings.Index(s, "://")
	if i < 1 {
		return false
	}
	for j, r := range s[:i] {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case j > 0 && (r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.'):
		default:
			return false
		}
	}
	return true
}

// settingNames reports whether every setting the string sends to the server (the driver's RuntimeParams) has a
// name of the bytes PostgreSQL's setting names hold - letters, digits, '_', '.', '$' and any byte over 127, a
// custom setting's included (guc.c's rule for a custom name takes '$' after the first character and any byte over
// 127; the server judges the order of them). Any other name is the text of a string the driver could not read as
// meant (a URL it took for keyword=value text: a ':', a '/' or an '@' and a password's part in the name), and the
// server's error would repeat it.
func settingNames(c *pgconn.Config) bool {
	for k := range c.RuntimeParams {
		for i := 0; i < len(k); i++ {
			if !settingNameByte(k[i]) {
				return false
			}
		}
	}
	return true
}

// settingNameByte reports whether b is a letter, a digit, '_', '.', '$' or a byte over 127.
func settingNameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '.' || b == '$' || b >= 0x80
}

// urlWords gives the words for a URL whose raw text would have the driver take a part of a password for the host,
// the user or the database, or "" for every other string. It reads the text as the driver cuts it (pgconn's
// parse_url.go in pgx v5.12.0): after the scheme, the user and password end at the first '@' or '/' when that is
// an '@' (L78); the host runs to the first ':', '/', '?' or ',' (L120); the database is the path up to the '?'
// (L174-180); the query is '&'-split 'key=value' pairs (L231-258). A string passes when the text after the scheme
// holds no raw '@', or exactly one with no '/' and no '?' before it. Then the driver's user and password are the
// text before that '@', cut at its first ':' (a ':', ',' or '[' in the password stays in it), and its host, port,
// database and query come from the text after it; with no '@' it takes no user part, and a query 'password=' value
// is read whole to its '&'. Any raw '@', '/' or '?' written in a user name or a password breaks that: a second '@'
// (an '@' in the password, a database name or a query value), a '/' before the '@' (no user part is taken: the
// user's name is the host and the rest the database), or a '?' before it (the text after the '@' is the host). The
// keyword form is not read here: its values end at spaces and quotes.
func urlWords(dsn, which string) string {
	p, ok := strings.CutPrefix(dsn, "postgresql://")
	if !ok {
		p, ok = strings.CutPrefix(dsn, "postgres://")
	}
	if !ok {
		return ""
	}
	at := strings.IndexByte(p, '@')
	if at < 0 {
		return ""
	}
	if strings.Count(p, "@") > 1 || strings.IndexByte(p[:at], '/') >= 0 {
		return config.DSNAtWords(which)
	}
	if strings.IndexByte(p[:at], '?') >= 0 {
		return config.DSNQueryAtWords(which)
	}
	return ""
}

// atHost reports whether a host the string names - the first or a fallback - holds an '@': a keyword host= value
// with one, or a URL host written with %40, which the driver decodes. A connect error prints the host (a lookup or a
// dial error), and no host name holds an '@'. A Unix-socket folder (a host the driver dials as "unix") is a path,
// not a host name, and may hold one: it is not refused. Under urlWords' rule no byte of a URL's password reaches a
// host, so a socket folder's '@' is the folder's own.
func atHost(c *pgconn.Config) bool {
	hostAt := func(h string, port uint16) bool {
		if !strings.Contains(h, "@") {
			return false
		}
		network, _ := pgconn.NetworkAddress(h, port)
		return network != "unix"
	}
	if hostAt(c.Host, c.Port) {
		return true
	}
	for _, f := range c.Fallbacks {
		if hostAt(f.Host, f.Port) {
			return true
		}
	}
	return false
}

// refusal gives the words for a failed parse. A file the string names that cannot be read (the CA, the
// certificate or the key: a path error; the service file, or a service it does not hold: the driver's own words
// for those, which carry no path error) gets words of its own, since the string's quoting is not at fault there;
// every other failure gets DSNParseWords. The driver's error is read for its kind alone; its text is never
// returned.
func refusal(err error, which string) error {
	var pe *fs.PathError
	if errors.As(err, &pe) || serviceFault(err) {
		return errors.New(config.DSNFileWords(which))
	}
	return config.DSNParseError(which)
}

// serviceFault reports a parse that failed on the service file: the driver wraps its own fixed words ('failed to
// read service file: ', 'unable to find service: ') in its ParseConfigError, with no path error under them.
func serviceFault(err error) bool {
	var pce *pgconn.ParseConfigError
	if !errors.As(err, &pce) {
		return false
	}
	in := errors.Unwrap(pce)
	if in == nil {
		return false
	}
	s := in.Error()
	return strings.HasPrefix(s, "failed to read service file: ") || strings.HasPrefix(s, "unable to find service: ")
}
