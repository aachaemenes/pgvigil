package collect

import (
	"bytes"
	"regexp"
	"sort"
	"strings"
)

// settingSeven are the settings v0.3.0 already masked by their names (mask_settings: off keeps exactly these).
const settingSeven = `'primary_conninfo','archive_command','restore_command','archive_cleanup_command',
                            'recovery_end_command','ssl_passphrase_command','ssl_key_file'`

// settingCovered is the one test of a covered setting name under mask_settings: on, as SQL over the name expression n:
// one of the seven, a name ending in 'command' (a shell command can hold a credential in a form no keyword test sees:
// sshpass -p, curl -u), or a name holding pass, pwd, secret, token or key - except a name of settingTypedCore (an enum
// or a boolean of the core). Every place the collector stores a setting's value decides with it - the server's list
// (instance.go), a role's ALTER ROLE ... SET (roles.go) - and so does RewriteStored over the copies already stored.
func settingCovered(n string) string {
	return `(lower(` + n + `) NOT IN (` + settingTypedCoreSQL + `) AND (lower(` + n + `) IN (` + settingSeven + `) OR ` + n + ` ~* 'command$' OR ` +
		n + ` ~* '(pass|pwd|secret|token|key)'))`
}

// maskedSetting stands in a covered setting's value wherever the collector stores one.
const maskedSetting = "<masked>"

var settingCoveredRE = regexp.MustCompile(`(?i)(command$|pass|pwd|secret|token|key)`)

var settingSevenNames = map[string]bool{"primary_conninfo": true, "archive_command": true, "restore_command": true,
	"archive_cleanup_command": true, "recovery_end_command": true, "ssl_passphrase_command": true, "ssl_key_file": true}

// settingTypedCore is every core setting whose name holds a covered word and whose type PostgreSQL fixes as enum or
// boolean, read from the runtime-config pages of PostgreSQL 13 to 18 (each version's every page): an enum's value is
// one of the server's own words and a boolean's is on or off, so neither can carry a credential. settingCovered and
// settingNameCovered leave these names out, so the settings list shows them, migrate rewrites no stored copy of them to
// '<masked>', and no history row reads '<masked>' to a value that never changed. A custom setting cannot take one of
// these names: its name holds a dot. Still covered:
//   - an extension's or a managed service's setting whose name holds a covered word, whatever its type
//     (rds.accepted_password_auth_method, azure.accepted_password_auth_method): a dotted name's type is not fixed by
//     PostgreSQL's pages, and the name test reads no type;
//   - every core setting of a covered name whose type is string or integer: ssl_key_file, krb_server_keyfile, the
//     settings ending in 'command' (all strings), and max_index_keys (an integer).
//
// TestSettingTypedCoreOnAServer compares the list with each lab server's own pg_settings.
var settingTypedCore = []struct {
	name, kind string
	from, to   int // the major versions whose pages list it
}{
	{"password_encryption", "enum", 13, 18},
	{"ssl_passphrase_command_supports_reload", "boolean", 13, 18},
	{"md5_password_warnings", "boolean", 18, 18},
}

// settingTypedCoreSQL and settingTypedCoreNames are settingTypedCore's names as SQL literals (settingCovered) and as a
// set (settingNameCovered): the two sides read one list.
var settingTypedCoreSQL, settingTypedCoreNames = typedCoreForms()

func typedCoreForms() (string, map[string]bool) {
	lits, set := make([]string, 0, len(settingTypedCore)), map[string]bool{}
	for _, s := range settingTypedCore {
		lits, set[s.name] = append(lits, `'`+s.name+`'`), true
	}
	return strings.Join(lits, ","), set
}

// settingNameCovered is settingCovered's twin in Go, for a value the collector reads outside SQL: a session's SET
// (session_sets), PgBouncer's SHOW CONFIG and a statement's text. TestSettingCoveredTwinsOverOneList reads the two over
// one list of names, another case among them.
func settingNameCovered(name string) bool {
	l := strings.ToLower(name)
	return !settingTypedCoreNames[l] && (settingSevenNames[l] || settingCoveredRE.MatchString(name))
}

// setNamePart is one part of a setting's name in statement text: bare (an ASCII letter or '_', or any character from
// U+0080 up - the server's lexer takes every byte from 0x80 up into an identifier - then digits and '$' too),
// double-quoted, or U&"..." with an optional UESCAPE '...' (the spaces around UESCAPE may be left out); setNamePat is
// dotted parts, then an optional subscript (an UPDATE that sets one element of an array column), then = or TO. The
// subscript runs to the last ']' before the '=' with no '=' or ';' in it, so a nested one is read whole. White space is
// [\s\v]: the server counts a vertical tab as white space, Go's \s does not.
const (
	setNamePart  = `(?:U&"(?:[^"]|"")*"(?:[\s\v]*uescape[\s\v]*'[^']*')?|"(?:[^"]|"")*"|(?:[A-Za-z_]|[^\x00-\x7F])(?:[A-Za-z0-9_$]|[^\x00-\x7F])*)`
	setSubscript = `(?:[\s\v]*\[[^=;]*\])?`
	setNamePat   = `(` + setNamePart + `(?:[\s\v]*\.[\s\v]*` + setNamePart + `)*)` + setSubscript + `[\s\v]*(?:=|\bto\b)`
)

var (
	// setHeadRE is SET (SESSION or LOCAL after it), a setting name, then = or TO: the form of SET, ALTER SYSTEM SET,
	// ALTER ROLE / USER / DATABASE / FUNCTION ... SET, a function's 'set name=value' and an UPDATE's SET. setHeadQuotedRE
	// is the same head with a double-quoted name right after SET, SESSION or LOCAL and no white space before it (a
	// token needs none before a quote).
	setHeadRE       = regexp.MustCompile(`(?i)\bset[\s\v]+(?:(?:session|local)[\s\v]+)?` + setNamePat)
	setHeadQuotedRE = regexp.MustCompile(`(?i)\bset(?:[\s\v]+(?:session|local))?("(?:[^"]|"")*"(?:[\s\v]*\.[\s\v]*` + setNamePart + `)*)` + setSubscript + `[\s\v]*(?:=|\bto\b)`)
	// setEntryRE is a later entry of such a list: a comma, a name, then = or TO.
	setEntryRE = regexp.MustCompile(`(?i),[\s\v]*` + setNamePat)
	// setColumnListRE is an UPDATE's SET of a column list, (a, b) = ..., its names in group 1: a list that names one
	// covered column is masked from its '=' (a row constructor or a sub-select gives every value at once, and no part of
	// it is read to tell which value is whose).
	setColumnListRE = regexp.MustCompile(`(?i)\bset[\s\v]*\(([^()]*)\)[\s\v]*=`)
	// setListOpenRE is any SET '(': one that setColumnListRE cannot read (a name or a subscript in the list holds a
	// parenthesis) is cut from its '(' when a covered name stands after it (listRestCovered). setHeadSubRE and
	// setHeadQuotedSubRE are a head's name followed by '[': a subscript the head's own pattern cannot read (an '=' or a
	// ';' inside it, a CASE, a jsonb key) is cut from that '['.
	setListOpenRE      = regexp.MustCompile(`(?i)\bset[\s\v]*\(`)
	setHeadSubRE       = regexp.MustCompile(`(?i)\bset[\s\v]+(?:(?:session|local)[\s\v]+)?(` + setNamePart + `(?:[\s\v]*\.[\s\v]*` + setNamePart + `)*)[\s\v]*\[`)
	setHeadQuotedSubRE = regexp.MustCompile(`(?i)\bset(?:[\s\v]+(?:session|local))?("(?:[^"]|"")*"(?:[\s\v]*\.[\s\v]*` + setNamePart + `)*)[\s\v]*\[`)
	// setEntryListRE and setEntrySubRE are a later entry that setEntryRE does not read: a column list, ', (a, b) = ...',
	// and a name followed by a subscript. assignRE is the '=' after either; fieldRE is a field after a subscript.
	setEntryListRE = regexp.MustCompile(`,[\s\v]*\(`)
	setEntrySubRE  = regexp.MustCompile(`(?i),[\s\v]*(` + setNamePart + `(?:[\s\v]*\.[\s\v]*` + setNamePart + `)*)[\s\v]*\[`)
	assignRE       = regexp.MustCompile(`^[\s\v]*=`)
	fieldRE        = regexp.MustCompile(`^(?i)[\s\v]*\.[\s\v]*(` + setNamePart + `)`)
	subscriptRE    = regexp.MustCompile(`^[\s\v]*\[`)
	// listCoveredRE is settingCoveredRE over a list of names: a name's end stands anywhere in it.
	listCoveredRE = regexp.MustCompile(`(?i)(command\b|primary_conninfo|pass|pwd|secret|token|key)`)
	// setSubscriptRE is a list entry's subscript, dropped before its name is read; setColumnNameRE is one list entry
	// that reads whole as a name - an entry that does not (a quoted name holding a comma splits into parts that do not)
	// is a name pgvigil cannot read, and is covered
	setSubscriptRE  = regexp.MustCompile(`\[[^\]]*\]`)
	setColumnNameRE = regexp.MustCompile(`^(?:` + setNamePart + `)(?:[\s\v]*\.[\s\v]*` + setNamePart + `)*$`)
	// setConfigRE is set_config( in any case, after a schema or not, its name double-quoted or not; plainNameArgRE is the
	// one first argument read as a name: ONE plain '...' literal with no backslash, alone before the comma - or before
	// the mask's own mark at the text's end, the form this function leaves, so a second pass reads it the same.
	// uCallRE is a function named by a U&"..." identifier before '(': a set_config pgvigil cannot read.
	setConfigRE    = regexp.MustCompile(`(?i)(?:\bset_config|"set_config")[\s\v]*\(`)
	uCallRE        = regexp.MustCompile(`(?i)U&"(?:[^"]|"")*"(?:[\s\v]*uescape[\s\v]*'[^']*')?[\s\v]*\(`)
	plainNameArgRE = regexp.MustCompile(`^[\s\v]*'((?:[^'\\]|'')*)'(?:[\s\v]*,| ` + regexp.QuoteMeta(maskedSetting) + `$)`)
	// dollarQuoteRE is a dollar quote's delimiter ($$ or $tag$), never a parameter ($1); a tag takes any character from
	// U+0080 up, as the server's lexer takes any byte from 0x80 up
	dollarQuoteRE = regexp.MustCompile(`\$(?:(?:[A-Za-z_]|[^\x00-\x7F])(?:[A-Za-z0-9_]|[^\x00-\x7F])*)?\$`)
)

// setHeads is every SET head in t, of either form (setHeadRE, setHeadQuotedRE), in the order they start.
func setHeads(t string) [][]int {
	heads := append(setHeadRE.FindAllStringSubmatchIndex(t, -1), setHeadQuotedRE.FindAllStringSubmatchIndex(t, -1)...)
	sort.Slice(heads, func(i, j int) bool { return heads[i][0] < heads[j][0] })
	return heads
}

// headNameCovered is the name test of a SET head or list entry as read in the text: a name that is not a plain or
// double-quoted ASCII identifier (U&"...", a byte from 0x80 up) is a name pgvigil cannot read and is covered; any other
// is the covered-name test of the name as the server folds it.
func headNameCovered(raw string) bool {
	if strings.Contains(strings.ToUpper(raw), `U&"`) {
		return true
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] >= 0x80 {
			return true
		}
	}
	return settingNameCovered(setName(raw))
}

// readings are the texts the heads are read in, every one with s's offsets: s as written; s with every comment opener
// blank wherever it stands, inside a literal or a dollar-quoted body too (blankAllComments: a head with a comment inside
// it that stands in a DO body, a dblink_exec string or a pg_cron command, which the server reads when it runs that
// text), and the same with a line comment ended by a line feed alone (blankAllCommentsLF: a bare carriage return inside
// a comment does not end it there); and s with its comments blank read as the lexer reads them - with a plain literal's
// quotes alone (standard_conforming_strings on) and with a backslash escaping inside every plain literal too (off). A
// head any reading finds is masked: a reading only adds, and no reading is dropped for another.
func readings(s string) []string {
	if !strings.Contains(s, "--") && !strings.Contains(s, "/*") {
		return []string{s}
	}
	rd := []string{s}
	for _, t := range []string{blankAllComments(s), blankAllCommentsLF(s), blankComments(s, false), blankComments(s, true)} {
		dup := false
		for _, u := range rd {
			dup = dup || u == t
		}
		if !dup {
			rd = append(rd, t)
		}
	}
	return rd
}

// blankAllComments is s with each comment's bytes written as blanks wherever a comment opener stands - no literal is
// read, so an opener inside a literal or a dollar-quoted body blanks from there (to its line's end, or to its matching
// '*/') - the line ends kept, so every offset stays. A line comment ends at a line feed or a carriage return, as the
// server's lexer ends it.
func blankAllComments(s string) string {
	b := []byte(s)
	for i := 0; i < len(b); {
		switch {
		case b[i] == '-' && i+1 < len(b) && b[i+1] == '-':
			i = blankLineComment(b, i)
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '*':
			i = blankBlockComment(b, i)
		default:
			i++
		}
	}
	return string(b)
}

// blankLineComment writes a line comment's bytes from i as blanks, up to the line feed or carriage return that ends it
// (both kept), and returns the offset past it.
func blankLineComment(b []byte, i int) int {
	for i < len(b) && b[i] != '\n' && b[i] != '\r' {
		b[i] = ' '
		i++
	}
	return i
}

// blankAllCommentsLF is blankAllComments with a line comment ended by a line feed alone: its bare carriage returns are
// blank too, so a head on the line after one is read (the reading that ends a comment at the carriage return reads a
// name of the comment's rest instead).
func blankAllCommentsLF(s string) string {
	b := []byte(s)
	for i := 0; i < len(b); {
		switch {
		case b[i] == '-' && i+1 < len(b) && b[i+1] == '-':
			for i < len(b) && b[i] != '\n' {
				b[i] = ' '
				i++
			}
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '*':
			i = blankBlockComment(b, i)
		default:
			i++
		}
	}
	return string(b)
}

// blankBlockComment writes a block comment's bytes from i as blanks, the ones nested in it too, the line ends kept,
// up to its matching '*/' or the text's end, and returns the offset past it.
func blankBlockComment(b []byte, i int) int {
	for depth := 0; i < len(b); {
		if b[i] == '/' && i+1 < len(b) && b[i+1] == '*' {
			depth++
			b[i], b[i+1] = ' ', ' '
			i += 2
			continue
		}
		if b[i] == '*' && i+1 < len(b) && b[i+1] == '/' {
			depth--
			b[i], b[i+1] = ' ', ' '
			i += 2
			if depth == 0 {
				return i
			}
			continue
		}
		if b[i] != '\n' && b[i] != '\r' {
			b[i] = ' '
		}
		i++
	}
	return i
}

// blankComments is s with each comment's bytes - '--' to its line's end (a line feed or a carriage return),
// '/* ... */' with the ones nested in it - written as blanks, the line ends kept, so every offset stays (a comment is white space to the server, between SET
// and the name, before '=' or TO, inside set_config's parentheses). It walks the text once and skips what is no
// comment: a plain quoted literal (a doubled quote stays inside it; with backslash a backslash escapes the next byte
// too), an E'...' literal (a backslash always escapes), a dollar-quoted literal and a double-quoted identifier, so a
// comment opener inside one of them opens no comment. A literal or a comment left open runs to the text's end.
func blankComments(s string, backslash bool) string {
	if !strings.Contains(s, "--") && !strings.Contains(s, "/*") {
		return s
	}
	b := []byte(s)
	for i := 0; i < len(b); {
		switch {
		case b[i] == '\'':
			esc := backslash || (i > 0 && (b[i-1] == 'E' || b[i-1] == 'e') && (i < 2 || !pgIdentByte(b[i-2])))
			i = pastQuote(b, i+1, '\'', esc)
		case b[i] == '"':
			i = pastQuote(b, i+1, '"', false)
		case b[i] == '$' && (i == 0 || !pgIdentByte(b[i-1])):
			n := dollarTag(b[i:])
			if n == 0 {
				i++
				continue
			}
			tag := b[i : i+n]
			if j := bytes.Index(b[i+n:], tag); j >= 0 {
				i += n + j + len(tag)
			} else {
				i = len(b)
			}
		case b[i] == '-' && i+1 < len(b) && b[i+1] == '-':
			i = blankLineComment(b, i)
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '*':
			i = blankBlockComment(b, i)
		default:
			i++
		}
	}
	return string(b)
}

// pgIdentByte is a byte a PostgreSQL identifier can hold: an ASCII letter or digit, '_', '$', or any byte from 0x80 up
// (identByte in textpolicy.go reads T-SQL's '@' and '#' too).
func pgIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 || (c >= '0' && c <= '9') || (c|0x20 >= 'a' && c|0x20 <= 'z')
}

// pastQuote is the offset just past the quote q that closes a quoted run opened before i - a doubled q stays inside,
// and with esc a backslash escapes the byte after it - or the text's end when none closes it.
func pastQuote[T string | []byte](b T, i int, q byte, esc bool) int {
	for i < len(b) {
		switch {
		case esc && b[i] == '\\':
			i += 2
		case b[i] == q && i+1 < len(b) && b[i+1] == q:
			i += 2
		case b[i] == q:
			return i + 1
		default:
			i++
		}
	}
	return len(b)
}

// argsOf is the text of an argument list from just after its '(' to its matching ')', or to the text's end
func argsOf(rest string) string {
	if n := bracketEnd(rest, '(', ')', false); n >= 0 {
		return rest[:n]
	}
	return rest
}

// bracketEnd is the offset in rest, read from just after an opening bracket, of the one that closes it, or -1 when none
// does. A bracket inside a double-quoted name, a literal or a dollar quote closes nothing; one of those left open runs to
// the text's end. An E'...' literal's backslash escapes; with backslash every literal's does (standard_conforming_strings
// off).
func bracketEnd(rest string, open, end byte, backslash bool) int {
	depth := 1
	for i := 0; i < len(rest); {
		switch c := rest[i]; {
		case c == '"':
			i = pastQuote(rest, i+1, '"', false)
			continue
		case c == '\'':
			esc := backslash || (i > 0 && rest[i-1]|0x20 == 'e' && (i < 2 || !pgIdentByte(rest[i-2])))
			i = pastQuote(rest, i+1, '\'', esc)
			continue
		case c == '$' && (i == 0 || !pgIdentByte(rest[i-1])):
			if n := dollarTag(rest[i:]); n > 0 {
				tag := rest[i : i+n]
				j := strings.Index(rest[i+len(tag):], tag)
				if j < 0 {
					return -1
				}
				i += j + 2*len(tag)
				continue
			}
		case c == open:
			depth++
		case c == end:
			if depth--; depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}

// dollarTag is the length of the dollar quote's delimiter s opens with ($$ or $tag$, dollarQuoteRE's), 0 when it opens
// with none. It reads no further than that.
func dollarTag[T string | []byte](s T) int {
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case c == '$':
			return i + 1
		case !pgIdentByte(c) || i == 1 && c >= '0' && c <= '9':
			return 0
		}
	}
	return 0
}

// backslashReadings are the two ways a server reads a backslash in a plain literal; a text with none reads one way.
func backslashReadings(s string) []bool {
	if strings.Contains(s, `\`) {
		return []bool{false, true}
	}
	return []bool{false}
}

// plainFirstArg is the text of the first argument of a call's list, rest from just after its '(', where that argument is
// ONE plain '...' literal that holds no backslash, alone before its comma (or before the mask's own mark at the text's
// end), comments between them being white space. It reads no further than that comma; ok is false for any other argument.
func plainFirstArg(rest string) (name string, ok bool) {
	b := []byte(rest[:min(len(rest), 4096)]) // a setting's name is short: a first argument longer than this is not read as one
	skip := func(i int) int {
		for i < len(b) {
			switch {
			case b[i] == ' ' || b[i] >= '\t' && b[i] <= '\r':
				i++
			case b[i] == '-' && i+1 < len(b) && b[i+1] == '-':
				i = blankLineComment(b, i)
			case b[i] == '/' && i+1 < len(b) && b[i+1] == '*':
				i = blankBlockComment(b, i)
			default:
				return i
			}
		}
		return i
	}
	i := skip(0)
	if i >= len(b) || b[i] != '\'' {
		return "", false
	}
	end := pastQuote(b, i+1, '\'', false)
	if b[end-1] != '\'' || end == i+1 || bytes.IndexByte(b[i:end], '\\') >= 0 {
		return "", false
	}
	name = strings.ReplaceAll(string(b[i+1:end-1]), "''", "'")
	if rest[end:] == " "+maskedSetting {
		return name, true
	}
	i = skip(end)
	return name, i < len(b) && b[i] == ','
}

// subscriptTail reads what follows a name's '[' in an UPDATE's SET, rest from just after that '[': the subscript, then
// any further subscripts and fields. covered is true when a field's name is covered; assigned when an '=' ends it, or
// when a bracket is left open, so what follows is not known; n is how far it read.
func subscriptTail(rest string, backslash bool) (covered, assigned bool, n int) {
	at := 0
	for {
		e := bracketEnd(rest[at:], '[', ']', backslash)
		if e < 0 {
			return covered, true, len(rest)
		}
		at += e + 1
		for m := fieldRE.FindStringSubmatchIndex(rest[at:]); m != nil; m = fieldRE.FindStringSubmatchIndex(rest[at:]) {
			covered = covered || headNameCovered(rest[at+m[2]:at+m[3]])
			at += m[1]
		}
		m := subscriptRE.FindStringIndex(rest[at:])
		if m == nil {
			return covered, assignRE.MatchString(rest[at:]), at
		}
		at += m[1]
	}
}

// setConfigParams is true when s (read as written and with its comments blank) holds a set_config call whose argument
// list holds no string constant (set_config($1, $2, false)). maskCoveredSettings leaves that text as it is, since no
// value stands in it - the name and the value were bound as parameters. So the parameter list beside such a statement
// (a plan's Query Parameters, a log event's 'parameters:' detail) is withheld, as it is beside a statement the mask cut.
func setConfigParams(s string) bool {
	left := 64*len(s) + 1<<16 // what the argument lists' reads may cost over the whole text (maskCoveredSettings)
	for _, t := range readings(s) {
		for _, c := range setConfigRE.FindAllStringIndex(t, -1) {
			args := argsOf(t[c[1]:])
			if left -= len(args); left < 0 {
				return true
			}
			if strings.Contains(args, "?") && !strings.Contains(args, "$") {
				continue // normalized: each literal is a ?, no parameter was bound
			}
			if !strings.Contains(args, "'") && !dollarQuoteRE.MatchString(args) {
				return true
			}
		}
	}
	return false
}

// setName is a name as setHeadRE or setEntryRE read it, as the server folds it: quotes and the spaces around a dot
// dropped, lower case (a quoted name keeps its case on the server; the name test reads any case).
func setName(s string) string {
	s = strings.NewReplacer(`""`, `"`, `"`, ``, " ", "", "\t", "", "\n", "", "\r", "", "\v", "", "\f", "").Replace(s)
	return strings.ToLower(s)
}

// maskCoveredSettings is a statement text under mask_settings on: where it sets a covered setting (settingNameCovered),
// everything from the first byte after that head's '=' or TO - or after set_config()'s name literal - to the end of the
// text is the mask, so no byte of the value is kept whatever the value's own quoting. A HEAD FAILS CLOSED ON A NAME IT
// CANNOT READ: a comment is white space in every head (blankComments); a SET name that is not a plain or double-quoted
// ASCII identifier (U&"...", a letter outside ASCII) is covered; set_config's first argument is read as the name only
// when it is ONE plain '...' literal with no backslash alone before the comma - any other first argument (a literal
// dollar-quoted or with a U& or E prefix, a typed, cast or parenthesised one, two literals joined across a line, any
// expression) is
// covered from the first byte after '(', and the one form left alone is an argument list with no string constant at
// all (set_config($1, $2, false), the statements' own text). The heads are found wherever they
// stand, inside a comment, a literal or a function body too, and nothing reads where a value ends: a ';' inside a value
// cannot be told from a statement's end, so the text after it goes too. A list entry 'name = value' after a comma, read
// after a SET head, masks from that head's value (a function's settings 'set a=b, c=d'; an UPDATE's second column, its
// second column list, an element or a field of one). A
// covered name an UPDATE sets is masked the same way, one element of a covered array column too, and an UPDATE's SET
// of a column list that names one covered column (or an entry pgvigil cannot read as a name) is masked from its '=':
// that over-mask is the cost of reading no statement's start. The
// second value is false when nothing was masked. A second pass changes nothing.
func maskCoveredSettings(s string) (string, bool) {
	start := -1
	take := func(at int) {
		if start < 0 || at < start {
			start = at
		}
	}
	rd := readings(s)
	// what the bracket reads may cost over the whole text, so a text of many open brackets is not read once for each:
	// spend takes one read's cost (n its end, -1 or the text's length when nothing closes it), true when none is left
	left := 64*len(s) + 1<<16
	slashes := backslashReadings(s)
	spend := func(rest string, n int) bool {
		if n < 0 {
			n = len(rest)
		}
		left -= n
		return left < 0
	}
	// a set_config( is decided once, by where it starts; every reading holds s's offsets
	seen := map[int]bool{}
	for _, t := range rd {
		heads := setHeads(t)
		for _, h := range heads {
			if headNameCovered(t[h[2]:h[3]]) {
				take(h[1])
			}
		}
		// a covered later entry of a SET, in any of its forms, cuts from the value of the nearest SET before it
		if vals := setValues(t, heads); len(vals) > 0 {
			entry := func(at int) {
				if n := sort.SearchInts(vals, at+1); n > 0 {
					take(vals[n-1])
				}
			}
			for _, e := range setEntryRE.FindAllStringSubmatchIndex(t, -1) {
				if headNameCovered(t[e[2]:e[3]]) {
					entry(e[0])
				}
			}
			for _, e := range setEntryListRE.FindAllStringIndex(t, -1) {
				if e[0] < vals[0] {
					continue
				}
				for _, bs := range slashes {
					n := bracketEnd(t[e[1]:], '(', ')', bs)
					if spend(t[e[1]:], n) || n >= 0 && assignRE.MatchString(t[e[1]+n+1:]) && listRestCovered(t[e[1]:e[1]+n]) {
						entry(e[0]) // a spent budget reads no further: covered
					}
				}
				if left < 0 {
					break
				}
			}
			for _, e := range setEntrySubRE.FindAllStringSubmatchIndex(t, -1) {
				if e[0] < vals[0] {
					continue
				}
				for _, bs := range slashes {
					field, assigned, n := subscriptTail(t[e[1]:], bs)
					if spend(t[e[1]:], n) || assigned && (field || headNameCovered(t[e[2]:e[3]])) {
						entry(e[0])
					}
				}
				if left < 0 {
					break
				}
			}
		}
		for _, c := range setConfigRE.FindAllStringIndex(t, -1) {
			if start >= 0 && c[0] >= start {
				break // the text from start on goes: a call in it moves nothing
			}
			if seen[c[0]] {
				continue
			}
			seen[c[0]] = true
			// the first argument read in every reading: ONE plain literal alone before the comma is the name, and a name
			// any reading reads covered cuts (a reading that cuts the literal short reads another name than one that
			// reads it whole, so no reading stops the others)
			named := false
			for _, u := range rd {
				rest := u[c[1]:]
				if m := plainNameArgRE.FindStringSubmatchIndex(rest); m != nil {
					if settingNameCovered(strings.ToLower(strings.ReplaceAll(rest[m[2]:m[3]], "''", "'"))) {
						take(c[1] + m[3] + 1) // after the name's closing quote
						named = true
					}
				}
			}
			// the name is known only when the argument itself, its comments read from its '(' on, is that one literal: a
			// comment mark inside a literal opens no comment there, whatever another reading makes of it. Its own name is
			// tested too: a comment mark earlier in the text can hide it from every reading above
			if name, ok := plainFirstArg(s[c[1]:]); ok {
				if !named && settingNameCovered(strings.ToLower(name)) {
					take(c[1]) // no other reading found it: the call from its '(' on
				}
				continue
			}
			// any other first argument is a name not known: covered from the first byte after '(' - unless the list
			// holds no string constant at all in any reading (set_config($1, $2, false))
			for _, u := range rd {
				if left < 0 {
					take(c[1])
					break
				}
				args := argsOf(u[c[1]:])
				if spend(u[c[1]:], len(args)) || strings.Contains(args, "'") || dollarQuoteRE.MatchString(args) {
					take(c[1])
					break
				}
			}
		}
		// a function named by a U&"..." identifier is a set_config pgvigil cannot read: covered from after its '('
		for _, c := range uCallRE.FindAllStringIndex(t, -1) {
			take(c[1])
		}
		// a head's covered name followed by a subscript its own pattern cannot read: cut from the '['
		headAt := map[int]bool{}
		for _, h := range heads {
			headAt[h[0]] = true
		}
		for _, re := range []*regexp.Regexp{setHeadSubRE, setHeadQuotedSubRE} {
			for _, m := range re.FindAllStringSubmatchIndex(t, -1) {
				// a head whose pattern read a subscript may have read a field and a later subscript as part of it
				if !headAt[m[0]] && headNameCovered(t[m[2]:m[3]]) {
					take(m[1] - 1)
				}
				for _, bs := range slashes {
					field, assigned, n := subscriptTail(t[m[1]:], bs)
					if spend(t[m[1]:], n) || assigned && field {
						take(m[1] - 1)
					}
				}
				if left < 0 {
					break
				}
			}
		}
		// a SET '(' the column-list pattern cannot read: cut from the '(' when a covered name stands after it
		listAt := map[int]bool{}
		for _, l := range setColumnListRE.FindAllStringIndex(t, -1) {
			listAt[l[0]] = true
		}
		for _, o := range setListOpenRE.FindAllStringIndex(t, -1) {
			if listAt[o[0]] {
				continue
			}
			if listRestCovered(t[o[1]-1:]) {
				take(o[1] - 1)
			}
			break // a later one's text stands in this one's: covered from here, or none of them
		}
		// an UPDATE's SET of a column list: one covered name in the list masks from its '='
		for _, l := range setColumnListRE.FindAllStringSubmatchIndex(t, -1) {
			for _, col := range strings.Split(t[l[2]:l[3]], ",") {
				name := strings.TrimSpace(setSubscriptRE.ReplaceAllString(col, ""))
				if !setColumnNameRE.MatchString(name) || headNameCovered(name) {
					take(l[1])
					break
				}
			}
		}
	}
	if start < 0 {
		return s, false
	}
	out := s[:start] + " " + maskedSetting
	return out, out != s
}

// setValues is where the value of each SET in t begins, in order: after a head's '=' or TO, after a column list's '=',
// at the '(' of a list and the '[' of a subscript that no pattern reads to its '='.
func setValues(t string, heads [][]int) []int {
	at := map[int]int{} // a SET's start: where its value begins
	for _, re := range []*regexp.Regexp{setHeadSubRE, setHeadQuotedSubRE, setListOpenRE} {
		for _, m := range re.FindAllStringIndex(t, -1) {
			at[m[0]] = m[1] - 1
		}
	}
	for _, l := range setColumnListRE.FindAllStringIndex(t, -1) {
		at[l[0]] = l[1]
	}
	for _, h := range heads {
		at[h[0]] = h[1]
	}
	vals := make([]int, 0, len(at))
	for _, v := range at {
		vals = append(vals, v)
	}
	sort.Ints(vals)
	return vals
}

// listRestCovered is the text after a SET '(' that setColumnListRE cannot read: true when a covered name could stand in
// it - a word the name test covers anywhere in it, a U&"..." name, or any character from U+0080 up (a name pgvigil
// cannot read is covered). A storage parameter list (ALTER TABLE ... SET (fillfactor = 70)) holds none of them.
func listRestCovered(r string) bool {
	if listCoveredRE.MatchString(r) || strings.Contains(strings.ToUpper(r), `U&"`) {
		return true
	}
	for i := 0; i < len(r); i++ {
		if r[i] >= 0x80 {
			return true
		}
	}
	return false
}

// roleConfigCovered is a role's or a database's 'name=value' entry c masked under mask_settings: on: its name covered,
// or a password the password mask reads anywhere in it (roleEntryPassword). roleConfigCoveredOff is v0.3.0's (off).
func roleConfigCovered(c string) string {
	return `(` + settingCovered(`split_part(`+c+`, '=', 1)`) + ` OR ` + roleEntryPassword(c) + `)`
}

// roleEntryPassword is the test that a text c holds a password the password mask reads, by the mask's own constants: a
// connection pair's name and its '=' with blanks around it (pwPairWordsRE, pwSepRE: passfile=, sslkey=, pwd = ... as
// libpq reads them), or a URL's user, its ':' and anything to the last '@' of its line (pwURLRE: a password that holds
// a space or an '@', or a URL that names no user). Any match masks the whole entry.
func roleEntryPassword(c string) string {
	return c + ` ~* ` + sqlLit(pwPairWordsRE+pwSepRE+`=`) + ` OR ` + c + ` ~* ` + sqlLit(pwURLRE)
}

func roleConfigCoveredOff(c string) string {
	return `(split_part(` + c + `, '=', 1) ~* '(pass|secret|token|key)' OR ` + c + ` ~* E'password\\s*=' OR ` + c + ` ~ E'://[^:/@\\s]+:[^@\\s]+@')`
}

// roleConfigMasked is the stored form of a masked entry: its name and the collector's mark.
func roleConfigMasked(c string) string { return `split_part(` + c + `, '=', 1) || '=********'` }
