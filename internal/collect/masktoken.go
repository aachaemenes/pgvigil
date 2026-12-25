package collect

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The token read: a text is read from its start, one unit a match of
// pwTokenRE, so each quote is known to open or close a literal, a quoted identifier, a dollar-quoted body or a comment
// before a word is read. Then, for the words PASSWORD, "password" and IDENTIFIED BY:
//
//	[a] a word OUTSIDE every token, then its separator and its value, is masked as before (the comment, dollar, E'...'
//	    with a backslash, quoted-literal and bare-word rules, and a plain literal holding a backslash, which a server
//	    with standard_conforming_strings off reads otherwise, masked to the end);
//	[b] a word INSIDE a token (a literal, a quoted identifier, a dollar-quoted body, a line or a block comment) and
//	    followed by more of that token has the token's rest masked after it - the token may hold a statement of its own
//	    (pg_cron's command, a DO body, a commented-out line); a word that is the token's last content ('password',
//	    '%password') is kept;
//	[c] where the read cannot tell - a block comment that nests or never closes, a tagged dollar quote (the closing tag
//	    would need a back reference), a plain literal holding a backslash before a quote (read the other way with
//	    standard_conforming_strings off), an E'...' literal right after an identifier character (the server reads an
//	    identifier and a plain literal), any unclosed token - the rest of the text from the first word at or past that
//	    point is masked.
//
// In [b] and [c] the word password whose next non-blank character is '=' is passed over: the pair rule takes that value
// (after password, blanks and '=' every alternative of pwPairRE reads a value that is not empty), and a word masked
// there would leave the pair rule's own mark - a literal left open to the text's end - for a second pass to read again.
//
// The same pattern drives both copies: maskWords in Go (regexp, leftmost-first) and maskWordsSQL in the server
// (regexp_matches ... 'g', leftmost-longest). Its alternatives are written so both pick the same unit at every
// position: where two can match there, the one listed first is the longer. It holds no capture group: a unit's kind
// is told from its own text, the same way in both copies (pwKind, pwKindSQL).

// pwTokenRE, in its order: a word; a point of doubt, which runs to the text's end - a tagged dollar quote's opening
// tag and all after it, a quoted identifier, an E'...', a U&'...' or a plain literal that never closes, a block comment
// that never closes or nests, an untagged dollar quote that never closes; a closed token - a quoted identifier, an
// E'...', U&'...' or plain literal with every piece the server joins to it, a line comment, a block comment of one
// level, an untagged dollar-quoted body, a $n parameter; anything else - a run of slashes before no '*', a run of
// characters that open nothing, or one that could.
const pwTokenRE = `(?i)(?:PASSWORD|IDENTIFIED[ \t\n\r\f\v]+BY|IDENTIFIED)` +
	`|\$[^$ \t\n\r\f\v0-9'"][^$ \t\n\r\f\v'"]*\$(?:.|\n)*` +
	`|(?:U&)?"(?:[^"]|"")*$` +
	`|E'` + pwEBody + `\\?$` +
	`|U&'` + pwPlainBody + `$` +
	`|'` + pwPlainBody + `$` +
	`|/\*(?:[^*/]|\*+[^*/]|/+[^*/])*(?:\*+|/+|/+\*(?:.|\n)*)?$` +
	`|\$\$(?:[^$]|\$[^$])*\$?$` +
	`|(?:U&)?"(?:[^"]|"")*"` +
	`|E'` + pwEBody + `'(?:` + pwContinueRE + `'` + pwEBody + `')*` +
	`|U&'` + pwPlainBody + `'(?:` + pwContinueRE + `'` + pwPlainBody + `')*` +
	`|'` + pwPlainBody + `'(?:` + pwContinueRE + `'` + pwPlainBody + `')*` +
	`|--[^\n\r]*` +
	`|/\*(?:[^*/]|\*+[^*/]|/+[^*/])*\*+/` +
	`|\$\$(?:[^$]|\$[^$])*\$\$` +
	`|\$[0-9]+` +
	`|/+[^*/'"$EeUuPpIi-][^'"$/EeUuPpIi-]*|[^'"$/EeUuPpIi-]+|[EeUuPpIi$/-]`

// pwClosedUnit is every closed form, whole, in one pattern (the unit's opener picks its alternative), for a unit that
// reaches the text's end - a doubt always does, a closed token may too. One pattern, not six: the server keeps 32
// compiled patterns, and a read past that compiles the token pattern again for each text (eight times slower, as
// measured on a lab server). The dollar signs of the dollar form stand apart in its text: a read may stand inside a
// dollar-quoted body.
const pwClosedUnit = `(?i)^(?:(?:U&)?"(?:[^"]|"")*"` +
	`|E'` + pwEBody + `'(?:` + pwContinueRE + `'` + pwEBody + `')*` +
	`|U&'` + pwPlainBody + `'(?:` + pwContinueRE + `'` + pwPlainBody + `')*` +
	`|'` + pwPlainBody + `'(?:` + pwContinueRE + `'` + pwPlainBody + `')*` +
	`|/\*(?:[^*/]|\*+[^*/]|/+[^*/])*\*+/` +
	`|\$[$](?:[^$]|\$[^$])*\$[$])$`

// pwAnyWordRE is the cheap test: a text holding neither word takes none of the token read.
const pwAnyWordRE = `(password|identified)`

// pwWordTextMax is the bound on a text that holds a word: such a text longer than pwWordTextMax characters is read as
// its first pwWordTextMax characters with the mark '<masked>' in place of the rest - the mark the open tail's rule
// writes for what it masks to a text's end - and the token read then runs on that as on any text. The word test still
// reads the whole text, so a word that stands only past the bound makes the text cut; a text with no word is never
// cut. The token read's cost grows with a text's units: on the statements read's own bound (700 rows of 16,384
// characters, each holding a word) the server copy took 37 to 43 ms a row uncut, 26 to 30 s for the read, and one such
// read of four fell back whole at its 30 s; with a bound of 2,048 the same rows took 3.8 to 4.9 s (5.4 to 7.1 ms a row,
// on a lab host at load1 7 to 11) - under half the measuring row's 15 s bar (masklong_test.go), so it is 2,048.
//
// Characters on both copies, so both cut at the same place and never inside a character: the server's left() and
// length() count characters in the database's encoding, the Go copy counts runes. On a UTF8 database, and on LATIN1
// read with client_encoding UTF8 (each character one rune), the two agree; on SQL_ASCII the server counts bytes, so
// there a text holding bytes above 127 is cut at a byte count and its last character may be split.
//
// The mask's own output of a cut text ends in the mark ('<masked>', or '<masked>' in quotes where the quoted rule took
// the mark into a literal) and is at most about 2.2 times the bound (the pair rule's 'pwd=x ' to 'pwd=<masked> ' is the
// widest growth). Every growth the mask makes writes the mark, so a text that holds the mark anywhere and no more than
// pwWordTextReread characters is read whole - a cut text, and a text a short value grew past the bound - and a second
// pass over a stored text (the upgrade's password pass, migrate's pg_cron rewrite) leaves it as it is.
const (
	pwWordTextMax    = 2048
	pwWordTextReread = 3 * pwWordTextMax
)

// pwWordsInRE is a word inside a unit, each form whole: the quoted option name, the word, IDENTIFIED BY.
const pwWordsInRE = `(?i)("password"|password|identified[ \t\n\r\f\v]+by|identified)`

// pwPlainBackslashRE is the word before a plain literal that holds a backslash anywhere, then the rest of the text:
// with standard_conforming_strings off a backslash escapes what follows it, a quote too, so the literal's end is not
// told - it is masked from the value to the end as pwEStringRE does for an E'...' literal, and no escape pair is read
// (a rule that reads none cannot misread one). The cost, with the setting on (the default): a password holding a
// backslash loses the statement's rest after it in the stored text.
const pwPlainBackslashRE = `(` + pwWordRE + pwSepRE + `)'(?:[^'\\]|'')*\\.*$`

const pwBlanks = " \t\n\r\f\v"

var (
	pwTokenRegexp   = regexp.MustCompile(pwTokenRE)
	pwAnyWordRegexp = regexp.MustCompile(`(?i)` + pwAnyWordRE)
	pwWordsInRegexp = regexp.MustCompile(pwWordsInRE)
	pwClosedRegexp  = regexp.MustCompile(pwClosedUnit)
	wordCommentAt   = regexp.MustCompile(`(?is)^` + pwCommentRE)
	wordDollarAt    = regexp.MustCompile(`(?is)^` + pwDollarRE)
	wordEStringAt   = regexp.MustCompile(`(?is)^` + pwEStringRE)
	wordBackslashAt = regexp.MustCompile(`(?is)^` + pwPlainBackslashRE)
	wordQuotedAt    = regexp.MustCompile(`(?i)^` + pwQuotedRE)
	wordBareAt      = regexp.MustCompile(`(?i)^(` + pwQuotedNameRE + `|PASSWORD)[ \t\n\r\f\v]+`)
	wordUescapeAt   = regexp.MustCompile(`(?is)^` + pwUescapeRE)
	wordUescapeRead = regexp.MustCompile(`(?is)^` + pwUescapeReadRE)
	wordUescapeCont = regexp.MustCompile(`(?is)^` + pwUescapeContRE)
)

// uescapeCutAt: the text from a word on is U&"password" UESCAPE before no escape literal the read takes, or before one
// continued on a later line - masked from the word to the end (pwUescapeRE); uescapeCutSQL is its twin on a1.s.
func uescapeCutAt(rest string) bool {
	return wordUescapeAt.MatchString(rest) && (!wordUescapeRead.MatchString(rest) || wordUescapeCont.MatchString(rest))
}

var uescapeCutSQL = `(a1.s ~* ` + sqlLit(`^`+pwUescapeRE) + ` AND (a1.s !~* ` + sqlLit(`^`+pwUescapeReadRE) + ` OR a1.s ~* ` +
	sqlLit(`^`+pwUescapeContRE) + `))`

// The kinds: 1 a word, 2 a quoted identifier, 3 an E'...' literal, 4 a U&'...' literal, 5 a plain literal, 6 a line
// comment, 7 a block comment, 8 an untagged dollar-quoted body, 9 a $n parameter, 10 a point of doubt, 11 anything else.

// pwKind is a unit's kind from its own text; atEnd: the unit reaches the text's end (only such a unit can be a doubt).
// A word is told by its first letter: no other unit longer than one character opens with p or i (pwTokenRE's runs
// hold neither), and no pattern is run for it.
func pwKind(u string, atEnd bool) int {
	l := strings.ToLower(u)
	open := func(k int) int {
		if !atEnd || pwClosedRegexp.MatchString(u) {
			return k
		}
		return 10
	}
	switch {
	case len(u) > 1 && (l[0] == 'p' || l[0] == 'i'):
		return 1
	case strings.HasPrefix(u, "--"):
		return 6
	case strings.HasPrefix(u, "/*"):
		return open(7)
	case strings.HasPrefix(u, "$"):
		switch {
		case len(u) == 1:
			return 11
		case u[1] >= '0' && u[1] <= '9':
			return 9
		case u[1] == '$':
			return open(8)
		}
		return 10
	case strings.HasPrefix(u, "'"):
		return open(5)
	case strings.HasPrefix(u, `"`), strings.HasPrefix(l, `u&"`):
		return open(2)
	case strings.HasPrefix(l, `u&'`):
		return open(4)
	case strings.HasPrefix(l, `e'`):
		return open(3)
	}
	return 11
}

// pwKindSQL is pwKind in SQL, on a unit u that starts at off in a text of length n: no pattern runs for a unit that
// does not reach the text's end (a CASE, so the order holds).
func pwKindSQL(u, off, n string) string {
	open := func(k string) string {
		return `CASE WHEN ` + off + ` + length(` + u + `) - 1 < ` + n + ` THEN ` + k + ` WHEN ` + u + ` ~ ` + sqlLit(pwClosedUnit) + ` THEN ` + k + ` ELSE 10 END`
	}
	return `CASE WHEN length(` + u + `) > 1 AND lower(left(` + u + `, 1)) IN ('p', 'i') THEN 1` +
		` WHEN left(` + u + `, 2) = '--' THEN 6` +
		` WHEN left(` + u + `, 2) = '/*' THEN ` + open("7") +
		` WHEN left(` + u + `, 1) = '$' THEN CASE WHEN length(` + u + `) = 1 THEN 11 WHEN substr(` + u + `, 2, 1) BETWEEN '0' AND '9' THEN 9` +
		` WHEN substr(` + u + `, 2, 1) = '$' THEN ` + open("8") + ` ELSE 10 END` +
		` WHEN left(` + u + `, 1) = '''' THEN ` + open("5") +
		` WHEN left(` + u + `, 1) = '"' OR lower(left(` + u + `, 3)) = 'u&"' THEN ` + open("2") +
		` WHEN lower(left(` + u + `, 3)) = 'u&''' THEN ` + open("4") +
		` WHEN lower(left(` + u + `, 2)) = 'e''' THEN ` + open("3") +
		` ELSE 11 END`
}

// pwTokenCloser is what ends a token of a kind (none for a line comment, which ends at its line).
func pwTokenCloser(k int) string {
	switch k {
	case 2:
		return `"`
	case 6:
		return ""
	case 7:
		return `*/`
	case 8:
		return `$$`
	}
	return `'`
}

type pwUnit struct {
	k, off, end int
	u           string
}

// isWord: the unit is a word - kind 1, or a quoted identifier that is the option name "password", written plain or as
// a U& identifier.
func (x pwUnit) isWord() bool {
	return x.k == 1 || (x.k == 2 && strings.TrimPrefix(strings.ToLower(x.u), "u&") == `"password"`)
}

// pwWordTextBound is a text that holds a word within the bound (pwWordTextMax): s itself, or its first pwWordTextMax
// runes and the mark.
func pwWordTextBound(s string) string {
	if len(s) <= pwWordTextMax {
		return s // never more runes than bytes
	}
	n := 0
	for i := range s {
		if n == pwWordTextMax {
			if strings.Contains(s, "<masked>") && utf8.RuneCountInString(s) <= pwWordTextReread {
				return s
			}
			return s[:i] + "<masked>"
		}
		n++
	}
	return s
}

// pwWordTextBoundSQL is pwWordTextBound in SQL, on a text expression x, with the bound k (pwWordTextMax; another
// only in the measuring row) and its re-read window three times it.
func pwWordTextBoundSQL(x string, bound int) string {
	k, r := strconv.Itoa(bound), strconv.Itoa(3*bound)
	return `CASE WHEN length(` + x + `) <= ` + k + ` THEN ` + x +
		` WHEN strpos(` + x + `, '<masked>') > 0 AND length(` + x + `) <= ` + r + ` THEN ` + x +
		` ELSE left(` + x + `, ` + k + `) || '<masked>' END`
}

// maskWords is the token read in Go (the twin of maskWordsSQL), on the text within the bound (pwWordTextBound): the
// statement places, whose stored text must equal what the server copy gives at collection.
func maskWords(s string) string {
	if !pwAnyWordRegexp.MatchString(s) {
		return s
	}
	return maskWordsWhole(pwWordTextBound(s))
}

// maskWordsWhole is the token read on the whole text, with no bound: the upgrade's pass over what no server copy
// writes (a stored plan, a schema object's definition, a schema change's texts, Performance Insights' text, a custom
// check's rows), where a cut would destroy a text that holds no value - the Go copy has no cost reason for the bound.
func maskWordsWhole(s string) string {
	if !pwAnyWordRegexp.MatchString(s) {
		return s
	}
	var us []pwUnit
	for _, m := range pwTokenRegexp.FindAllStringIndex(s, -1) {
		u := s[m[0]:m[1]]
		us = append(us, pwUnit{pwKind(u, m[1] == len(s)), m[0], m[1], u})
	}
	head := maskVerbRE.MatchString(s) && maskRoleRE.MatchString(s)
	am := make([]int, len(us)) // [a]: the length a word's rule takes from the word on, -1 none
	ap := make([]string, len(us))
	doubt := -1
	for i, x := range us {
		am[i] = -1
		if x.isWord() {
			rest := s[x.off:]
			switch {
			case wordCommentAt.MatchString(rest), wordDollarAt.MatchString(rest), wordEStringAt.MatchString(rest), wordBackslashAt.MatchString(rest),
				uescapeCutAt(rest):
				am[i] = len(rest)
			default:
				if loc := wordQuotedAt.FindStringIndex(rest); loc != nil {
					am[i] = loc[1]
				} else if head && bareAt(rest) {
					am[i] = len(rest)
				}
			}
			if am[i] >= 0 {
				after := s[x.end:]
				ap[i] = x.u + after[:len(after)-len(strings.TrimLeft(after, pwBlanks))]
			}
		}
		if doubt < 0 && x.isDoubt(s) {
			doubt = x.off
		}
	}
	cons := make([]bool, len(us)) // inside what an earlier word's rule took
	end := -1
	for i, x := range us {
		cons[i] = end >= 0 && x.off < end
		if am[i] >= 0 && x.off+am[i] > end {
			end = x.off + am[i]
		}
	}
	fw, cw := -1, "" // [c]: the first unit at or past the point of doubt that holds a word it may start from
	if doubt >= 0 {
		for i, x := range us {
			if !cons[i] && x.off >= doubt && pwAnyWordRegexp.MatchString(x.u) {
				if cw = x.cPrefix(s); cw != "" {
					fw = i
					break
				}
			}
		}
	}
	var b strings.Builder
	for i, x := range us {
		switch {
		case cons[i], fw >= 0 && i > fw:
		case i == fw:
			b.WriteString(cw)
		case am[i] >= 0:
			b.WriteString(ap[i])
			b.WriteString("'<masked>'")
		default:
			b.WriteString(x.maskInToken())
		}
	}
	return b.String()
}

// isDoubt: a point the read cannot tell (kind 10), a plain literal holding a backslash before a quote, or an E'...'
// literal right after an identifier character.
func (x pwUnit) isDoubt(s string) bool {
	switch x.k {
	case 10:
		return true
	case 5:
		return strings.Contains(x.u, `\'`)
	case 3:
		if x.off == 0 {
			return false
		}
		c := s[x.off-1]
		return c >= 0x80 || c == '_' || c == '$' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	}
	return false
}

// pairAhead: the word is password itself and its next non-blank character is '=' (the pair rule's value).
func pairAhead(word, after string) bool {
	return strings.ToLower(word) == "password" && strings.HasPrefix(strings.TrimLeft(after, pwBlanks), "=")
}

// cPrefix is [c] at a unit: the unit up to its first word that is no pair's name, then the mark ("" when it has none).
func (x pwUnit) cPrefix(s string) string {
	if x.isWord() {
		if pairAhead(x.u, s[x.end:]) {
			return ""
		}
		return x.u + "<masked>"
	}
	locs := pwWordsInRegexp.FindAllStringIndex(x.u, -1)
	for j, l := range locs {
		next := len(x.u)
		if j+1 < len(locs) {
			next = locs[j+1][0]
		}
		if !pairAhead(x.u[l[0]:l[1]], x.u[l[1]:next]) {
			return x.u[:l[1]] + "<masked>"
		}
	}
	return ""
}

// maskInToken is [b]: inside a token, the first word followed by more of the token (another word after it, or any
// non-blank character but a pair's '=') keeps the token up to that word, then the mark and the token's closer.
func (x pwUnit) maskInToken() string {
	if x.k < 2 || x.k > 8 || x.isWord() {
		return x.u
	}
	closer := pwTokenCloser(x.k)
	cnt := x.u[:len(x.u)-len(closer)]
	locs := pwWordsInRegexp.FindAllStringIndex(cnt, -1)
	for j, l := range locs {
		next := len(cnt)
		if j+1 < len(locs) {
			next = locs[j+1][0]
		}
		piece := strings.Trim(cnt[l[1]:next], pwBlanks)
		if (piece != "" && !pairAhead(cnt[l[0]:l[1]], piece)) || (piece == "" && j < len(locs)-1) {
			return cnt[:l[1]] + "<masked>" + closer
		}
	}
	return x.u
}

// bareAt is the bare-word rule at a word: PASSWORD and white space, then anything but a quote, a $n parameter, NULL
// as a whole word or the text's end.
func bareAt(rest string) bool {
	m := wordBareAt.FindStringIndex(rest)
	if m == nil {
		return false
	}
	after := rest[m[1]:]
	switch {
	case after == "", after[0] == '\'':
		return false
	case after[0] == '$' && len(after) > 1 && after[1] >= '0' && after[1] <= '9':
		return false
	case len(after) >= 4 && strings.EqualFold(after[:4], "NULL") && (len(after) == 4 || strings.IndexByte(" \t\n\r\f\v;),", after[4]) >= 0):
		return false
	}
	return true
}

// maskWordsSQL is the token read in the server, on expr (the twin of maskWords): regexp_matches over pwTokenRE with
// its order and no capture group, each unit's offset and kind, [a] [b] [c] read by window functions, and string_agg
// in that order - on the text within the bound (pwWordTextBoundSQL), formed once in its own subquery.
//
// Both subqueries that hold no FROM - bw here (the bound's text) and z in maskWordsReadSQL (the text, its length and
// its role head) - end in OFFSET 0, which keeps the planner from pulling them up into the units' rows: pulled up, each
// unit evaluated the role head's two patterns and length() again over the text, and the bound's CASE again over the
// whole input, so a row cost its units times its input's length (a 16,384-character input cut to 512: 46 to 60 ms a
// row; fenced, the same output byte for byte in 2 to 4 ms, measured on 13 and 18).
func maskWordsSQL(expr string, bound int) string {
	return `(SELECT ` + maskWordsReadSQL(`bw.t`) + ` FROM (SELECT ` + pwWordTextBoundSQL(`(`+expr+`)::text`, bound) + ` AS t OFFSET 0) bw)`
}

// maskWordsReadSQL is maskWordsSQL's read on a text expression that is already within the bound.
func maskWordsReadSQL(expr string) string {
	tok, win := sqlLit(pwTokenRE), sqlLit(pwWordsInRE)
	blanks := `E' \t\n\r\f\x0b'`
	// the word list of a unit's text, and the pieces between them: regexp_split_to_array and regexp_matches agree
	words := func(text string) string {
		return `(SELECT regexp_split_to_array(` + text + `, ` + win + `) AS p, ARRAY(SELECT g.m[1] FROM regexp_matches(` + text + `, ` + win +
			`, 'g') WITH ORDINALITY AS g(m, o) ORDER BY o) AS w) v`
	}
	prefix := `(SELECT string_agg(y.p[j] || y.w[j], '' ORDER BY j) FROM generate_series(1, y.i) j)`
	pair := func(i string) string { // the i-th word is password and the piece after it opens with '='
		return `(lower(v.w[` + i + `]) = 'password' AND left(ltrim(v.p[` + i + ` + 1], ` + blanks + `), 1) = '=')`
	}
	isWord := `(t.k = 1 OR (t.k = 2 AND lower(t.u) IN ('"password"', 'u&"password"')))`
	// no two dollar signs side by side in the SQL text: a read may stand inside a dollar-quoted body
	closer := `(CASE a1.k WHEN 2 THEN '"' WHEN 6 THEN '' WHEN 7 THEN '*/' WHEN 8 THEN repeat('$', 2) ELSE '''' END)`
	cnt := `left(a1.u, length(a1.u) - length(` + closer + `))`
	piece := `btrim(v.p[i + 1], ` + blanks + `)`
	inToken := `(SELECT ` + prefix + ` || '<masked>' || ` + closer +
		` FROM (SELECT v.p, v.w, (SELECT min(i) FROM generate_series(1, cardinality(v.w)) i WHERE (` + piece + ` <> '' AND NOT ` + pair("i") +
		`) OR (` + piece + ` = '' AND i < cardinality(v.w))) AS i FROM ` + words(cnt) + `) y WHERE y.i IS NOT NULL)`
	// a unit's text holds a word, without a pattern (the per-unit tests run none: see pwClosedUnit)
	hasWord := func(u string) string {
		return `(strpos(lower(` + u + `), 'password') > 0 OR strpos(lower(` + u + `), 'identified') > 0)`
	}
	// the text itself is never carried in a unit's row - the window levels sort their rows, and a 16,384-character text
	// copied once a unit made a long text's units cost hundreds of microseconds each (the safety rows): it is
	// read from expr where a word needs what follows it (s, pn), and a unit's previous character comes from lag()
	x := `(` + expr + `)::text`
	// no percent sign in the SQL text: the DDL log's and pg_cron's reads pass their SQL through a format string
	cPrefix := `CASE WHEN b.w THEN CASE WHEN b.pn THEN NULL ELSE b.u || '<masked>' END` +
		` ELSE (SELECT ` + prefix + ` || '<masked>' FROM (SELECT v.p, v.w, (SELECT min(i) FROM` +
		` generate_series(1, cardinality(v.w)) i WHERE NOT ` + pair("i") + `) AS i FROM ` + words("b.u") + `) y WHERE y.i IS NOT NULL) END`
	am := `CASE WHEN a1.s IS NULL THEN NULL` +
		` WHEN a1.s ~* ` + sqlLit(`^`+pwCommentRE) + ` OR a1.s ~* ` + sqlLit(`^`+pwDollarRE) + ` OR a1.s ~* ` + sqlLit(`^`+pwEStringRE) +
		` OR a1.s ~* ` + sqlLit(`^`+pwPlainBackslashRE) + ` OR ` + uescapeCutSQL + ` THEN length(a1.s)` +
		` WHEN substring(a1.s from ` + sqlLit(`(?i)^(`+pwQuotedRE+`)`) + `) IS NOT NULL THEN length(substring(a1.s from ` + sqlLit(`(?i)^(`+pwQuotedRE+`)`) + `))` +
		` WHEN a1.hd AND a1.s ~* ` + sqlLit(`^`+pwBareRE) + ` THEN length(a1.s) END`
	after := `substr(a1.s, length(a1.u) + 1)` // a word's rest of the text, from s (the text from the word on)
	ap := `CASE WHEN a1.s IS NOT NULL THEN a1.u || left(` + after + `, length(` + after + `) - length(ltrim(` + after + `, ` + blanks + `))) END`
	pc := `ascii(right(t.pu, 1))` // the previous unit's last character
	doubt := `(t.k = 10 OR (t.k = 5 AND strpos(t.u, ` + sqlLit(`\'`) + `) > 0) OR (t.k = 3 AND t.off > 1 AND (` + pc + ` > 127` +
		` OR ` + pc + ` BETWEEN 48 AND 57 OR ` + pc + ` BETWEEN 65 AND 90 OR ` + pc + ` BETWEEN 97 AND 122 OR ` + pc + ` IN (36, 95))))`
	// pn: the word is password and its next non-blank character is '=' (a CASE: the text is read for a word alone)
	pn := `CASE WHEN ` + isWord + ` AND lower(t.u) = 'password' THEN left(ltrim(substr(` + x + `, t.off + length(t.u)), ` + blanks +
		`), 1) = '=' ELSE false END`
	return `(SELECT string_agg(CASE WHEN c.cons THEN '' WHEN c.n > c.fw THEN '' WHEN c.n = c.fw THEN c.cw` +
		` WHEN c.am IS NOT NULL THEN c.ap || '''<masked>''' ELSE coalesce(c.bo, c.u) END, '' ORDER BY c.n)` +
		` FROM (SELECT c1.*, min(CASE WHEN c1.cw IS NOT NULL THEN c1.n END) OVER () AS fw` +
		` FROM (SELECT b.*, CASE WHEN NOT b.cons AND b.off >= b.d AND ` + hasWord("b.u") + ` THEN ` + cPrefix + ` END AS cw` +
		` FROM (SELECT a.*, coalesce(a.off < max(a.off + a.am) OVER (ORDER BY a.n ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING), false) AS cons,` +
		` min(CASE WHEN a.dbt THEN a.off END) OVER () AS d` +
		` FROM (SELECT a1.n, a1.u, a1.off, a1.w, a1.pn, a1.dbt, ` + am + ` AS am, ` + ap + ` AS ap,` +
		` CASE WHEN a1.k BETWEEN 2 AND 8 AND NOT a1.w AND ` + hasWord("a1.u") + ` THEN ` + inToken + ` END AS bo` +
		` FROM (SELECT t.n, t.k, t.u, t.off, t.hd, ` + isWord + ` AS w, CASE WHEN ` + isWord + ` THEN substr(` + x + `, t.off) END AS s, ` +
		doubt + ` AS dbt, ` + pn + ` AS pn` +
		` FROM (SELECT r.n, r.u, r.off, r.pu, r.hd, ` + pwKindSQL("r.u", "r.off", "r.len") + ` AS k` +
		` FROM (SELECT q.o AS n, q.m[1] AS u, z.hd, z.len, (sum(length(q.m[1])) OVER (ORDER BY q.o) - length(q.m[1]) + 1)::int AS off,` +
		` lag(q.m[1]) OVER (ORDER BY q.o) AS pu` +
		` FROM (SELECT ` + x + ` AS x, length(` + x + `) AS len, ` + pwRoleHeadSQL(x) + ` AS hd OFFSET 0) z,` +
		` regexp_matches(z.x, ` + tok + `, 'g') WITH ORDINALITY AS q(m, o)) r) t) a1) a) b) c1) c)`
}
