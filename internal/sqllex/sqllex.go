// Package sqllex reads statement text as the server's lexer does: the one place that says where a literal, a comment and a
// quoted name of a text end. The collector's normalizer, the log parser and the plan reader all ask it.
package sqllex

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var normInListRE = regexp.MustCompile(`(?i)(\bIN\s*)\(\s*\?(?:\s*,\s*\?)+\s*\)`)

// moneyEnd: in[i] is a digit after '$'; the end of a money literal with a decimal point ($12.50, and $12. with no
// fraction digits), or -1 when there is no point or a name follows it ($1.name, $1."col": a PostgreSQL parameter's
// field), never a money literal.
func moneyEnd(in []rune, i int) int {
	for i < len(in) && unicode.IsDigit(in[i]) {
		i++
	}
	if i >= len(in) || in[i] != '.' {
		return -1
	}
	i++
	if i < len(in) && (unicode.IsLetter(in[i]) || in[i] == '_' || in[i] == '"') {
		return -1
	}
	for i < len(in) && unicode.IsDigit(in[i]) {
		i++
	}
	return i
}

// radixRun: the end of the digits of a radix literal whose letter is in[i] (x, o or b), '_' between digits.
func radixRun(in []rune, i int) int {
	letter, j := in[i], i+1
	for j < len(in) && (radixDigit(letter, in[j]) || in[j] == '_' && j+1 < len(in) && radixDigit(letter, in[j+1])) {
		j++
	}
	return j
}

// radixAt: in[i] is '0' and in[i+1] a radix letter that begins a literal - x always (T-SQL writes an empty binary
// value as 0x), o and b only with a digit of their base after them.
func radixAt(in []rune, i int) bool {
	if in[i+1] == 'x' || in[i+1] == 'X' {
		return true
	}
	return i+2 < len(in) && radixDigit(in[i+1], in[i+2])
}

// radixDigit: r is a digit of the base the letter names (x hexadecimal, o octal, b binary).
func radixDigit(letter, r rune) bool {
	switch letter {
	case 'x', 'X':
		return unicode.IsDigit(r) || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F'
	case 'o', 'O':
		return r >= '0' && r <= '7'
	}
	return r == '0' || r == '1'
}

// Normalize rewrites one statement (collect.normalizeSQL says how) and says how the text ends: closer is what would close
// it - ' or " or */ or the dollar quote's own tag - where it ends inside a literal, a quoted name or a block comment, and
// "" where it is closed; line says it ends in a -- comment. An open literal or comment runs to the end.
//
// pg: PostgreSQL's lexer rules (scan.l, standard_conforming_strings on) where the engines differ or T-SQL's are not known:
// a carriage return ends a -- comment as a line feed does, an E'..' literal goes on, its backslash escapes too, at a quote
// on a later line, and a name, a parameter and a number are each a token of their own.
//
// A plain '..' literal (N'..', B'..' and X'..' too) that reads two ways takes the rest of the text with it, and the text
// ends open: a quote inside it or at its end that an odd run of backslashes stands before is a character under
// standard_conforming_strings on and an escaped quote under off, where the literal runs on. The normalizer cannot know
// which the server read, so nothing of either reading is left (it fails closed: under on, a value ending in a backslash,
// 'C:\', takes a later statement of the text with it). An even run is a backslash either way and reads one way.
func Normalize(s string, pg bool) (text, closer string, line bool) { return normalize(s, pg, pg) }

// normalize is Normalize; twoWays: a literal that reads two ways takes the rest of the text with it.
func normalize(s string, pg, twoWays bool) (text, closer string, line bool) {
	in := []rune(s)
	var out strings.Builder
	out.Grow(len(s))
	n := len(in)
	space := false // a pending space: emitted before the next token, never doubled or trailing
	mark := false  // the last rune written is a '?'
	emit := func(r rune) {
		if space && out.Len() > 0 {
			out.WriteByte(' ')
		}
		space = false
		mark = r == '?'
		out.WriteRune(r)
	}
	isIdent := func(r rune) bool { return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	digit := func(r rune) bool { return r >= '0' && r <= '9' }
	prev := func(i int) rune { // the rune before position i
		if i == 0 {
			return ' '
		}
		return in[i-1]
	}
	// inName: in[i] goes on a name, so it opens nothing. PostgreSQL's names are taken whole below, and what ends before
	// in[i] is a name's end, a number's or a parameter's: after 1 or $1 the lexer starts anew (scan.l), so 1$$a$$ and
	// 1E'a' hold a literal.
	inName := func(i int) bool { return !pg && isIdent(prev(i)) }
	// operator: in[i], a '?', stands right after an operand (a name, a closed bracket, a quoted name or a literal), where no
	// literal can: it is jsonb's operator, never the '?' of a text normalized before. T-SQL has no such operator.
	operator := func(i int) bool {
		p := prev(i)
		return pg && i > 0 && (isIdent(p) || p >= 0x80 || strings.ContainsRune(`)]"'`, p))
	}
	quoted := func(i int, backslash bool) int { // the index after the literal whose quote is at i
		end, closed := skipQuoted(in, i, backslash)
		if !closed {
			closer = "'"
		}
		return end
	}
	plain := func(i int) int { // quoted without escapes; the text's end where the literal reads two ways
		end := quoted(i, false)
		for k := i + 1; twoWays && k < end; k++ {
			if in[k] != '\'' {
				continue
			}
			run := 0
			for j := k - 1; j > i && in[j] == '\\'; j-- {
				run++
			}
			if run%2 == 1 {
				closer = "'"
				return n
			}
		}
		return end
	}
	for i := 0; i < n; {
		c := in[i]
		// afterMark: a literal (or a '?' of a text normalized before) ends right before in[i]. A token starts there,
		// whatever the literal's last rune was, so a decimal written right after one is cut too ($$a$$.5), and a name the
		// '?' of a second pass would take for its digits (the '?x' case below: 'a'_1, an alias) is written after a blank: a
		// text normalized twice is itself
		afterMark := mark && !space
		switch {
		case unicode.IsSpace(c) && (!pg || c < 0x80): // past ASCII a blank is a name's character to PostgreSQL
			space = true
			i++
		case c == '-' && i+1 < n && in[i+1] == '-': // line comment: dropped
			for i < n && in[i] != '\n' && (!pg || in[i] != '\r') {
				i++
			}
			line = i >= n
			space = true
		case c == '/' && i+1 < n && in[i+1] == '*': // block comment, nested as Postgres nests them: dropped
			depth := 1
			i += 2
			for i < n && depth > 0 {
				switch {
				case in[i] == '/' && i+1 < n && in[i+1] == '*':
					depth++
					i += 2
				case in[i] == '*' && i+1 < n && in[i+1] == '/':
					depth--
					i += 2
				default:
					i++
				}
			}
			if depth > 0 {
				closer = "*/"
			}
			space = true
		case c == '"': // a quoted identifier stays whole ("" doubles a quote inside it)
			j := i + 1
			for j < n {
				if in[j] == '"' {
					if j+1 < n && in[j+1] == '"' {
						j += 2
						continue
					}
					break
				}
				j++
			}
			if j >= n {
				closer = `"`
			}
			for k := i; k <= j && k < n; k++ {
				emit(in[k])
			}
			i = j + 1
		case c == '\'':
			i = plain(i)
			emit('?')
		case (c == 'e' || c == 'E') && i+1 < n && in[i+1] == '\'' && !inName(i): // E'..' with backslash escapes
			i = quoted(i+1, true)
			for pg && closer == "" {
				q := quoteContinues(in, i)
				if q < 0 {
					break
				}
				i = quoted(q, true)
			}
			emit('?')
		case (c == 'b' || c == 'B' || c == 'x' || c == 'X' || c == 'n' || c == 'N') && i+1 < n && in[i+1] == '\'' && !inName(i):
			i = plain(i + 1)
			emit('?')
		case (c == 'u' || c == 'U') && i+2 < n && in[i+1] == '&' && in[i+2] == '\'' && !inName(i): // U&'..'
			i = quoted(i+2, false)
			emit('?')
		case c == '$' && !inName(i) && i+2 < n && in[i+1] == '.' && unicode.IsDigit(in[i+2]):
			// money with no integer digits ($.5): never a parameter or a dollar quote
			j := i + 2
			for j < n && unicode.IsDigit(in[j]) {
				j++
			}
			emit('?')
			i = j
		case c == '$' && !inName(i) && i+1 < n && !digit(in[i+1]): // $tag$ ... $tag$ (a $1 parameter falls through)
			j := i + 1
			for j < n && (in[j] == '_' || in[j] >= 0x80 || unicode.IsLetter(in[j]) || (j > i+1 && digit(in[j]))) {
				j++
			}
			if j < n && in[j] == '$' {
				tag := in[i : j+1]
				emit('?')
				if end := indexRunes(in, j+1, tag); end >= 0 {
					i = end + len(tag)
					continue
				}
				closer = string(tag) // no closing tag: a literal to the end, as an unclosed '..' is
				i = n
				continue
			}
			emit(c) // not a dollar quote: a $ on its own
			i++
		case c == '$' && !inName(i) && i+1 < n && digit(in[i+1]) && moneyEnd(in, i+1) >= 0:
			// T-SQL money with a decimal point ($12.50, $12., -$3.25: the sign stays, as a number's does); $1, $1.name and
			// $1."col", PostgreSQL's parameters, have no point or a name after it and fall through to stay as they are
			emit('?')
			i = moneyEnd(in, i+1)
		case c == '0' && i+1 < n && strings.ContainsRune("xXoObB", in[i+1]) && !inName(i) && prev(i) != '.' && radixAt(in, i):
			// a binary literal (T-SQL 0x..., an empty 0x too) or PostgreSQL 16's 0x / 0o / 0b integers, '_' between digits
			emit('?')
			i = radixRun(in, i+1)
		case c == '?' && i+1 < n && !inName(i) && !operator(i) && (strings.ContainsRune("xXoObB", in[i+1]) && radixAt(in, i) || in[i+1] == '_' && i+2 < n && unicode.IsDigit(in[i+2])):
			// read-repair: a text the normalizer stored before 0x / 0o / 0b and '_' were literals
			// ('0xDEADBEEF' -> '?xDEADBEEF', '1_000' -> '?_000') is read again under normalized: the '?' takes the digits
			// it left behind
			emit('?')
			if in[i+1] == '_' {
				j := i + 1
				for j < n && (unicode.IsDigit(in[j]) || in[j] == '_' && j+1 < n && unicode.IsDigit(in[j+1])) {
					j++
				}
				i = j
			} else {
				i = radixRun(in, i+1)
			}
		case pg && afterMark && (strings.ContainsRune("xXoObB", c) && radixAt(in, i-1) || c == '_' && i+1 < n && unicode.IsDigit(in[i+1])):
			space = true // the name itself is the next turn's
		case (digit(c) || !pg && unicode.IsDigit(c) || (c == '.' && i+1 < n && (digit(in[i+1]) || !pg && unicode.IsDigit(in[i+1])) && (afterMark || !isIdent(prev(i))))) && !inName(i) && prev(i) != '.':
			j := i
			for j < n && (unicode.IsDigit(in[j]) || in[j] == '.' || in[j] == '_' && j+1 < n && unicode.IsDigit(in[j+1])) {
				j++
			}
			if j < n && (in[j] == 'e' || in[j] == 'E') && j+1 < n && (unicode.IsDigit(in[j+1]) || ((in[j+1] == '+' || in[j+1] == '-') && j+2 < n && unicode.IsDigit(in[j+2]))) {
				j += 2
				for j < n && (unicode.IsDigit(in[j]) || in[j] == '_' && j+1 < n && unicode.IsDigit(in[j+1])) { // PostgreSQL 16's 1e1_0
					j++
				}
			}
			emit('?')
			i = j
		case pg && c == '$' && i+1 < n && digit(in[i+1]): // a parameter
			for emit(c); i+1 < n && digit(in[i+1]); i++ {
				emit(in[i+1])
			}
			i++
		case pg && digit(c): // digits after a name's point (t.0x1) stay as written, an exponent with them
			for ; i < n && digit(in[i]); i++ {
				emit(in[i])
			}
			if i+1 < n && in[i]|0x20 == 'e' && digit(in[i+1]) {
				for emit(in[i]); i+1 < n && digit(in[i+1]); i++ {
					emit(in[i+1])
				}
				i++
			}
		case pg && nameStart(c): // a name, whole
			for ; i < n && (nameStart(in[i]) || digit(in[i]) || in[i] == '$'); i++ {
				emit(in[i])
			}
		default:
			emit(c)
			i++
		}
	}
	return normInListRE.ReplaceAllString(out.String(), "${1}(?)"), closer, line && closer == ""
}

// nameStart: PostgreSQL's ident_start, every character past ASCII among them.
func nameStart(r rune) bool { return r == '_' || r >= 0x80 || r|0x20 >= 'a' && r|0x20 <= 'z' }

// indexRunes is the index of tag in in[from:], -1 when it is not there.
func indexRunes(in []rune, from int, tag []rune) int {
	for i := from; i+len(tag) <= len(in); i++ {
		if in[i] == tag[0] && slices.Equal(in[i:i+len(tag)], tag) {
			return i
		}
	}
	return -1
}

// quoteContinues: the literal that ended before in[i] goes on at the quote whose index this returns, -1 when it does not:
// nothing but blanks and -- comments stands between, a line's end among them.
func quoteContinues(in []rune, i int) int {
	line := false
	for i < len(in) {
		switch {
		case in[i] == '\n' || in[i] == '\r':
			line = true
			i++
		case in[i] < 0x80 && unicode.IsSpace(in[i]):
			i++
		case in[i] == '-' && i+1 < len(in) && in[i+1] == '-':
			for i < len(in) && in[i] != '\n' && in[i] != '\r' {
				i++
			}
		case in[i] == '\'' && line:
			return i
		default:
			return -1
		}
	}
	return -1
}

// skipQuoted returns the index after the string literal that opens at in[i] (a quote); ” always
// doubles a quote, and with backslash set (E'..') a backslash escapes the next rune. An unterminated
// literal runs to the end (closed false): everything after an open quote is literal, never SQL.
func skipQuoted(in []rune, i int, backslash bool) (end int, closed bool) {
	n := len(in)
	j := i + 1
	for j < n {
		switch {
		case backslash && in[j] == '\\':
			j += 2
		case in[j] == '\'':
			if j+1 < n && in[j+1] == '\'' {
				j += 2
				continue
			}
			return j + 1, true
		default:
			j++
		}
	}
	return n, false
}

// Open is how a PostgreSQL text ends (Normalize's closer and line), each literal read as under
// standard_conforming_strings on: where a line of a text goes on, never what of it is kept.
func Open(s string) (closer string, line bool) {
	_, closer, line = normalize(s, true, false)
	return closer, line
}
