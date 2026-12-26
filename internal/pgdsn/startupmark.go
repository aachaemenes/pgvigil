package pgdsn

import (
	"runtime"
	"strings"
	"sync"
	"weak"

	"github.com/jackc/pgx/v5/pgconn"
)

// The two refusals PgBouncer gives a client whose startup packet holds a parameter it does not pass, each with SQLSTATE
// 08P01: pgbouncer_1_26_1 client.c L1059 'unsupported startup parameter: %s' with the key, and L939 'unsupported
// startup parameter in options: %s' with a key it read from the options parameter ('-c' and optional spaces, or '--',
// then an escaped 'key=value', client.c L894-922). Each is cut at 128 bytes (objects.c L1449); the keys pgvigil names
// fit.
const (
	startupParamWords   = "unsupported startup parameter: "
	startupOptionsWords = "unsupported startup parameter in options: "
	// tlsRequiredWords is PgBouncer's answer, with 08P01, to a startup with no TLS request first where its
	// client_tls_sslmode requires TLS (client.c L1310-1311): an attempt that ended at the TLS step, no refusal.
	tlsRequiredWords = "SSL required"
)

// pgvigilSettings are the startup parameters pgvigil's own code sets on a connection's config (ConnectInstance's
// search_path and standard_conforming_strings, a connect's application_name, the advisor's and the doors' limits, the export's TimeZone on its
// repository sessions; TestPgvigilSettingsListed holds the list to the code): a refusal names one of these alone, in
// this list's spelling.
var pgvigilSettings = []string{"application_name", "default_transaction_read_only", "idle_in_transaction_session_timeout",
	"jit", "lock_timeout", "max_parallel_workers_per_gather", "plan_cache_mode", "search_path", "standard_conforming_strings",
	"statement_timeout",
	"TimeZone", "work_mem"}

// startupMark is what the guard keeps of a pooler's refusal of a startup parameter at a connect: the setting's name
// when it is one of pgvigilSettings (the list's spelling, never the server's text), or own when the key is one the
// connection string itself sends (no name kept: in the keyword form a part of a password after an unquoted space is
// sent as a setting's name), and whether the pooler read it from the options parameter; alsoOwn when a setting of
// pgvigilSettings is one the connection string sends as well (its advice then says to take it out of the string).
// tlsRequired marks PgBouncer's 'SSL required' instead - no refusal, an attempt that ended at the TLS step.
type startupMark struct {
	setting     string
	own         bool
	alsoOwn     bool
	inOptions   bool
	tlsRequired bool
}

// startupMarks holds the mark of each server error the guard marked, keyed weakly by the error: the driver wraps the
// very error the guard was handed in the connect's failure, where ConnectInstance finds it again.
var startupMarks sync.Map

func markStartup(pe *pgconn.PgError, m startupMark) {
	k := weak.Make(pe)
	startupMarks.Store(k, m)
	runtime.AddCleanup(pe, func(k weak.Pointer[pgconn.PgError]) { startupMarks.Delete(k) }, k)
}

func startupMarkOf(pe *pgconn.PgError) (startupMark, bool) {
	v, ok := startupMarks.Load(weak.Make(pe))
	if !ok {
		return startupMark{}, false
	}
	return v.(startupMark), true
}

// startupRefusalOf reads a server error at a connect before the guard clears it: an 08P01 whose message opens one of
// PgBouncer's two refusals of a startup parameter is marked when the key it names is one of pgvigilSettings, or a key
// rp sends (for the second form, a key of rp's options). A key of pgvigilSettings is marked whatever rp holds and is
// checked against what the connect sent when it failed (sentMark): the config the guard was given at the parse is not
// always the one a connect sends, since a copy keeps the handler. An 08P01 'SSL required' is marked as tlsRequired, no
// refusal. Anything else is not marked, and no text of the message is kept.
func startupRefusalOf(pe *pgconn.PgError, rp map[string]string) (startupMark, bool) {
	if pe.Code != "08P01" {
		return startupMark{}, false
	}
	if pe.Message == tlsRequiredWords {
		return startupMark{tlsRequired: true}, true
	}
	var key string
	var m startupMark
	switch {
	case strings.HasPrefix(pe.Message, startupOptionsWords):
		key, m.inOptions = pe.Message[len(startupOptionsWords):], true
	case strings.HasPrefix(pe.Message, startupParamWords):
		key = pe.Message[len(startupParamWords):]
	default:
		return startupMark{}, false
	}
	// whether the connection string sends the key itself: in options for the options form, else in the startup packet
	sentByString := false
	if m.inOptions {
		for _, k := range optionKeys(rp["options"]) {
			if k == key {
				sentByString = true
			}
		}
	} else {
		for k := range rp {
			if strings.EqualFold(k, key) {
				sentByString = true
			}
		}
	}
	if s := pgvigilSetting(key); s != "" {
		m.setting, m.alsoOwn = s, sentByString
		return m, true
	}
	if sentByString {
		m.own = true
		return m, true
	}
	return startupMark{}, false
}

// sentMark reports whether a mark names a setting the connect sent: cfg is the config of the connect that failed
// (pgconn's ConnectError.Config). A setting of the string's own was read as sent when it was marked.
func sentMark(m startupMark, cfg *pgconn.Config) bool {
	if m.own {
		return true
	}
	if cfg == nil {
		return false
	}
	var keys []string
	if m.inOptions {
		keys = optionKeys(cfg.RuntimeParams["options"])
	} else {
		for k := range cfg.RuntimeParams {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		if strings.EqualFold(k, m.setting) {
			return true
		}
	}
	return false
}

// pgvigilSetting is the entry of pgvigilSettings key names, in the list's spelling, or "".
func pgvigilSetting(key string) string {
	for _, s := range pgvigilSettings {
		if strings.EqualFold(key, s) {
			return s
		}
	}
	return ""
}

// optionKeys are the keys an options parameter sets, read as PgBouncer reads it (client.c L894-922): bytes, tokens
// split on unescaped C isspace bytes alone (space, tab, newline, vertical tab, form feed, carriage return: client.c
// L829, L895-898), a backslash taking the next byte as it is; '-c' then the next token, '-c<token>' or '--<token>',
// each 'key=value', the key before the first '='.
func optionKeys(opts string) []string {
	var toks []string
	var b strings.Builder
	esc, in := false, false
	for i := 0; i < len(opts); i++ {
		c := opts[i]
		switch {
		case esc:
			b.WriteByte(c)
			esc, in = false, true
		case c == '\\':
			esc, in = true, true
		case c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r':
			if in {
				toks = append(toks, b.String())
				b.Reset()
				in = false
			}
		default:
			b.WriteByte(c)
			in = true
		}
	}
	if in {
		toks = append(toks, b.String())
	}
	var keys []string
	for i := 0; i < len(toks); i++ {
		var kv string
		switch t := toks[i]; {
		case t == "-c" && i+1 < len(toks):
			i++
			kv = toks[i]
		case strings.HasPrefix(t, "-c"):
			kv = t[2:]
		case strings.HasPrefix(t, "--"):
			kv = t[2:]
		default:
			continue
		}
		if k, _, ok := strings.Cut(kv, "="); ok && k != "" {
			keys = append(keys, k)
		}
	}
	return keys
}
