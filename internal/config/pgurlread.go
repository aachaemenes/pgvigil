package config

import (
	"strconv"
	"strings"
)

// PGURLRead reads a postgres:// or postgresql:// connection string as pgx v5.12.0 does (pgconn's parse_url.go, its own
// parser, not net/url: a '#' and a ';' are plain bytes there): the keys the URL's own parts give - user and password
// from the user part (up to the first '@' that stands before any '/'), host and port from the host part (a bracketed
// IPv6 address whole), database from the path - and its query's keys in the string's order, each decoded as pgx
// decodes it. It is the one reader of a URL's keys: pgdsn's key-twice refusal and PGPortShown both read through it. ok
// is false for a string with neither prefix and where this reader does not read the string to its end as pgx does
// (a bracket left open or followed by another byte, a pair with no '=' or a second '=', a key that does not decode).
func PGURLRead(dsn string) (parts map[string]bool, query []string, ok bool) {
	p, found := strings.CutPrefix(dsn, "postgresql://")
	if !found {
		p, found = strings.CutPrefix(dsn, "postgres://")
	}
	if !found {
		return nil, nil, false
	}
	parts = map[string]bool{}
	if i := strings.IndexAny(p, "@/"); i >= 0 && p[i] == '@' {
		user, pw, _ := strings.Cut(p[:i], ":")
		if user != "" {
			parts["user"] = true
		}
		if pw != "" {
			// the driver takes a password from the user part when it is not empty (parse_url.go L88-94)
			parts["password"] = true
		}
		p = p[i+1:]
	}
	var hosts, ports strings.Builder
	for {
		if strings.HasPrefix(p, "[") {
			end := strings.IndexByte(p, ']')
			if end < 2 {
				return nil, nil, false
			}
			hosts.WriteString(p[1:end])
			p = p[end+1:]
			if p != "" && strings.IndexByte(":/?,", p[0]) < 0 {
				return nil, nil, false
			}
		} else {
			i := strings.IndexAny(p, ":/?,")
			if i < 0 {
				i = len(p)
			}
			hosts.WriteString(p[:i])
			p = p[i:]
		}
		if strings.HasPrefix(p, ":") {
			p = p[1:]
			i := strings.IndexAny(p, "/?,")
			if i < 0 {
				i = len(p)
			}
			ports.WriteString(p[:i])
			p = p[i:]
		}
		if !strings.HasPrefix(p, ",") {
			break
		}
		p = p[1:]
		hosts.WriteByte(',')
		ports.WriteByte(',')
	}
	if strings.Trim(hosts.String(), ", ") != "" {
		parts["host"] = true
	}
	if strings.Trim(ports.String(), ", ") != "" {
		parts["port"] = true
	}
	if rest, ok := strings.CutPrefix(p, "/"); ok {
		db, q, hasQuery := strings.Cut(rest, "?")
		if db != "" {
			parts["database"] = true
		}
		p = ""
		if hasQuery {
			p = "?" + q
		}
	}
	params, hasQuery := strings.CutPrefix(p, "?")
	if !hasQuery {
		return parts, nil, true
	}
	for params != "" {
		pair := params
		if i := strings.IndexByte(params, '&'); i >= 0 {
			pair, params = params[:i], params[i+1:]
		} else {
			params = ""
		}
		rawKey, rawValue, found := strings.Cut(pair, "=")
		if !found || strings.IndexByte(rawValue, '=') >= 0 {
			return nil, nil, false
		}
		key, ok := pgURIDecode(rawKey)
		if !ok {
			return nil, nil, false
		}
		query = append(query, key)
	}
	return parts, query, true
}

// pgURIDecode decodes a URL's key as pgx's parse_url.go does: the spaces around it trimmed, a space inside refused, each
// '%' and its two hex digits one byte (a '%' with fewer than two after it, a byte that is no hex, or %00 refused).
func pgURIDecode(raw string) (string, bool) {
	s := strings.Trim(raw, " ")
	if strings.Contains(s, " ") {
		return "", false
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", false
		}
		v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil || v == 0 {
			return "", false
		}
		b.WriteByte(byte(v))
		i += 2
	}
	return b.String(), true
}
