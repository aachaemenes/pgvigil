package collect

import (
	"regexp"
	"strings"
)

// The SQL Server rules of MaskCredentials that read a statement's own words: an EXEC's arguments, OPENROWSET's parts, a
// connection string of pairs parted by ';' and the literals joined to one. Each masks a value to its own end and keeps
// the text around it.

var (
	maskProcRE     = regexp.MustCompile(`(?i)\b(?:sp_addlogin|sp_password|sp_addlinkedsrvlogin|sp_addapprole|sp_approlepassword|sp_setapprole|sp_change_users_login|sp_control_dbmasterkey_password|sp_xp_cmdshell_proxy_account)\b`)
	maskNamedArgRE = regexp.MustCompile(`^@\w+\s*=`)
	maskOldNewRE   = regexp.MustCompile(`(?i)@(?:old|new)\s*=\s*`)
	maskRowsetRE   = regexp.MustCompile(`(?i)\bOPENROWSET\s*\(`)
	maskEncryptRE  = regexp.MustCompile(`(?i)^\{\s*encrypt\s+`)
	maskConcatRE   = regexp.MustCompile(`(?i)\bCONCAT(?:_WS)?\s*\([^()]*$`)
	// a value that is no more than a join between two literals inside an enclosing one: '' + ''
	maskJoinOnlyRE = regexp.MustCompile(`^\s*(?:\+|\|\||,)\s*[nN]?$`)
	// what stands before a pair's name in a string of pairs parted by ';': an earlier pair, or the string's own start
	// (Database Password, New Database Password and Jet OLEDB:Database Password are names of two words)
	maskAfterPairRE = regexp.MustCompile(`(?i)=[^;]*;\s*(?:(?:Jet OLEDB:)?(?:New )?Database\s+)?$`)
	maskOpensRE     = regexp.MustCompile(`(?i)(?:^|[:"'(])\s*(?:(?:Jet OLEDB:)?(?:New )?Database\s+)?$`)
	maskNextPairRE  = regexp.MustCompile(`^[^;'\r\n]*;\s*[A-Za-z][\w :]*=`)
	maskFileSwRE    = regexp.MustCompile(`(?i)(?:^|\s)(?:[-/][iorf]|>{1,2})\s+$`)
)

// maskProcFirst is the first argument that can be a password, of the procedures whose earlier ones are kept (a report's
// or an action's name, a database, a user).
var maskProcFirst = map[string]int{"sp_change_users_login": 3, "sp_control_dbmasterkey_password": 1, "sp_xp_cmdshell_proxy_account": 1}

// tsqlToken is what opens at s[p], read inside an enclosing literal (in: its quotes doubled) or outside one: the offset
// after it, and the form a masked literal takes there - "" for a comment. end == p: none of them opens.
func tsqlToken(s string, p, stop int, in bool) (end int, with string) {
	switch {
	case strings.HasPrefix(s[p:stop], "/*"):
		return commentEnd(s, p, stop), ""
	case strings.HasPrefix(s[p:stop], "--"):
		if k := strings.IndexByte(s[p:stop], '\n'); k >= 0 {
			return p + k, ""
		}
		return stop, ""
	case s[p] == '"':
		return dquoteEnd(s, p, stop), `"` + masked + `"`
	case in && strings.HasPrefix(s[p:stop], "''"):
		end, _, _ = innerValue(s, p, stop)
		return end, "''" + masked + "''"
	case !in:
		if e, ok := literalAtB(s, p); ok {
			return min(e, stop), "'" + masked + "'"
		}
	}
	return p, ""
}

// commentEnd is the offset after the block comment that opens at s[p], one inside it read whole; stop when it never
// closes.
func commentEnd(s string, p, stop int) int {
	depth := 1
	for i := p + 2; i < stop; {
		switch {
		case strings.HasPrefix(s[i:stop], "/*"):
			depth++
			i += 2
		case strings.HasPrefix(s[i:stop], "*/"):
			depth--
			i += 2
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return stop
}

// nextWord is the offset of what stands at p past blanks, line ends and comments.
func nextWord(s string, p, stop int, in bool) int {
	for p < stop {
		if strings.IndexByte(" \t\r\n", s[p]) >= 0 {
			p++
			continue
		}
		if e, with := tsqlToken(s, p, stop, in); e > p && with == "" {
			p = e
			continue
		}
		break
	}
	return p
}

// maskArgsFrom masks each argument of the list s[from:to] that is a literal, in single or in double quotes, from the
// argument numbered first on (0 the first); a comma inside a call is no list's.
func maskArgsFrom(s string, in bool, from, to, first int, eds []edit) []edit {
	arg, depth := 0, 0
	for p := from; p < to; {
		if e, with := tsqlToken(s, p, to, in); e > p {
			if with != "" && arg >= first {
				eds = append(eds, edit{p, e, with})
			}
			p = e
			continue
		}
		switch s[p] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				arg++
			}
		}
		p++
	}
	return eds
}

// procArgs is where the arguments of an EXEC end that open at from - a ';', or a line end no comma stands beside - and
// where its first argument by name begins (end when none has a name).
func procArgs(s string, from, stop int, in bool) (named, end int) {
	named = -1
	last := byte(0) // the last character that is neither blank nor a comment's
	p := from
loop:
	for p < stop {
		if e, with := tsqlToken(s, p, stop, in); e > p {
			if with != "" {
				last = '\''
			}
			p = e
			continue
		}
		switch c := s[p]; {
		case c == ';':
			break loop
		case c == '\n':
			n := nextWord(s, p, stop, in)
			if n >= stop {
				break loop
			}
			e, with := tsqlToken(s, n, stop, in)
			opens := s[n] == '@' || (e > n && with != "") || (in && n+1 < stop && s[n]|0x20 == 'n' && s[n+1] == '\'')
			if last != ',' && s[n] != ',' && (last != 0 || !opens) {
				break loop
			}
		case c == '@' && named < 0 && maskNamedArgRE.MatchString(s[p:stop]):
			named = p
		}
		if strings.IndexByte(" \t\r\n", s[p]) < 0 {
			last = s[p]
		}
		p++
	}
	if named < 0 {
		named = p
	}
	return named, p
}

// maskProcs masks the passwords of an EXEC of a password-taking procedure: its literals by position; one given by name
// is the keyword rule's (@passwd = ...), but for sp_password's @old and @new, which no keyword says.
func maskProcs(s string, spans []litSpan, eds []edit) []edit {
	for _, loc := range maskProcRE.FindAllStringIndex(s, -1) {
		stop := len(s)
		l, in := enclosing(spans, loc[0])
		if in {
			stop = closeAt(s, l)
		}
		name := strings.ToLower(s[loc[0]:loc[1]])
		named, end := procArgs(s, loc[1], stop, in)
		eds = maskArgsFrom(s, in, loc[1], named, maskProcFirst[name], eds)
		if name != "sp_password" {
			continue
		}
		for _, m := range maskOldNewRE.FindAllStringIndex(s[named:end], -1) {
			at := skipToValue(s, named+m[1], end)
			if in && at < end && s[at]|0x20 == 'n' {
				at++
			}
			if at >= end {
				continue
			}
			if e, with := tsqlToken(s, at, end, in); e > at && with != "" {
				eds = append(eds, edit{at, e, with})
			}
		}
	}
	return eds
}

// maskRowsets masks the password of an OPENROWSET with the positional 'datasource'; 'user'; 'password' form: the
// literal after the second ';' of its second argument.
func maskRowsets(s string, spans []litSpan, eds []edit) []edit {
	for _, loc := range maskRowsetRE.FindAllStringIndex(s, -1) {
		stop := len(s)
		l, in := enclosing(spans, loc[0])
		if in {
			stop = closeAt(s, l)
		}
		depth, commas, semis := 1, 0, 0
		for p := loc[1]; p < stop && depth > 0; {
			if e, with := tsqlToken(s, p, stop, in); e > p {
				if with != "" && depth == 1 && commas == 1 && semis == 2 {
					eds = append(eds, edit{p, e, with})
				}
				p = e
				continue
			}
			switch {
			case s[p] == '(':
				depth++
			case s[p] == ')':
				depth--
			case s[p] == ',' && depth == 1:
				commas++
			case s[p] == ';' && depth == 1:
				semis++
			}
			p++
		}
	}
	return eds
}

// skipToValue is at, or the offset of the value past what may stand between a keyword's '=' and it: comments, and
// ODBC's '{ encrypt'. It moves only when a literal, in either quotes, or a 0x value opens there, so a bare value that
// merely opens with '--' or '/*' stays the value.
func skipToValue(s string, at, stop int) int {
	i := at
	for i < stop {
		n := nextWord(s, i, stop, false)
		if n < stop && s[n] == '{' {
			if m := maskEncryptRE.FindString(s[n:stop]); m != "" {
				n += len(m)
			}
		}
		if n == i {
			break
		}
		i = n
	}
	if i == at || i >= stop {
		return at
	}
	if _, ok := literalAtB(s, i); ok || strings.HasPrefix(s[i:stop], masked) || s[i] == '\'' || s[i] == '"' || (i+2 < stop && s[i] == '0' && s[i+1]|0x20 == 'x' && isHexB(s[i+2])) {
		return i
	}
	return at
}

// pairValue is innerValue for a pair's value: where the doubled quotes at p close the literal of the name and open the
// one the value is joined in (” + ”x”), the value ends with that one.
func pairValue(s string, p, stop int) (end int, doubled bool, ok bool) {
	end, doubled, ok = innerValue(s, p, stop)
	if doubled {
		if from := p + strings.Index(s[p:end], "''") + 2; end-2 >= from && maskJoinOnlyRE.MatchString(s[from:end-2]) {
			end, _, _ = innerValue(s, end-2, stop)
		}
	}
	return end, doubled, ok
}

// joinedPieces masks the literals a value goes on in, where the literal l that holds its name closed: 'Password=' +
// 'x', 'Password=x' + 'y' + 'z', 'Password=' || 'x', and an argument of the same CONCAT; with no value before the close
// (empty) the next argument of any call. A piece that opens with ';' starts the string's next pair; one that holds a ';'
// further on is taken whole and is the last.
func joinedPieces(s string, l litSpan, empty bool, eds []edit) []edit {
	concat := maskConcatRE.MatchString(s[:l.start])
	for i, first := l.end, true; ; first = false {
		i = nextWord(s, i, len(s), false)
		switch {
		case strings.HasPrefix(s[i:], "||"):
			i += 2
		case strings.HasPrefix(s[i:], "+"), strings.HasPrefix(s[i:], ",") && (concat || (empty && first)):
			i++
		default:
			return eds
		}
		if i = nextWord(s, i, len(s), false); i >= len(s) {
			return eds
		}
		e, with := tsqlToken(s, i, len(s), false)
		if e == i {
			return eds
		}
		body := s[i:e]
		if k := strings.IndexAny(body, `'"`); k >= 0 {
			body = body[k+1:]
		}
		if strings.HasPrefix(strings.TrimLeft(body, " \t"), ";") {
			return eds
		}
		eds = append(eds, edit{i, e, with})
		if strings.Contains(body, ";") {
			return eds
		}
		i = e
	}
}

// semicolonValue is where the value at at ends in a string of name=value pairs parted by ';' (an OLE DB, ODBC or ADO.NET
// connection string: a blank, a comma or a quote of the other kind is the value's): at the next ';' or line end, or at
// the quote that closes the string. in: the string stands in a literal that opens at from; key is the pair's name's
// offset. ok: it is such a string - an earlier pair stands before the name's ';', or the name opens the string, no blank
// beside its '=', and a further pair follows.
func semicolonValue(s string, in bool, from, key, at, stop int) (end int, ok bool) {
	before := s[from:key]
	if !maskAfterPairRE.MatchString(before) &&
		(!maskOpensRE.MatchString(before) || strings.ContainsAny(s[key:at], " \t\r\n") || !maskNextPairRE.MatchString(s[at:stop])) {
		return at, false
	}
	inner := strings.TrimLeft(before, "nNeE")
	inner = strings.TrimPrefix(inner, "'")
	nested := in && strings.Count(inner, "''")%2 == 1
	dquoted := strings.Count(before, `"`)%2 == 1
	i := at
scan:
	for i < stop {
		switch c := s[i]; {
		case c == ';' || c == '\r' || c == '\n' || (c == '"' && dquoted):
			break scan
		case c == '\'':
			if !in || nested || !strings.HasPrefix(s[i:stop], "''") {
				break scan
			}
			i++ // a quote inside the literal, doubled: the value's own
		}
		i++
	}
	return at + len(strings.TrimRight(s[at:i], " \t")), true
}
