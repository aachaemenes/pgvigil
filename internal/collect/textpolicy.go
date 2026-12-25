package collect

import (
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"hash/fnv"
	"regexp"
	"strings"
	"unicode"
)

// Query-text policy (config query_text: full | normalized | none). Statement text is the one thing a
// monitor stores that can carry data: a literal in a WHERE clause, a value in an INSERT. "full" keeps
// the text as the server shows it (credentials masked on the way out, always); "normalized" replaces
// every literal with ? and drops comments before the text leaves the collector, and keys the text by a
// hash of that normalized form (one row per statement shape, nothing of the raw text kept); "none"
// stores no statement text and no text hash at all, only the counters. The policy runs in RunOnce on
// every row, after the collector and before the import, so each collector stays unaware of it.

// textPolicyKeys are the row columns that hold statement text: activity and statements rows carry
// query; log rows carry statement and detail (a deadlock's detail quotes the other process's statement).
var textPolicyKeys = []string{"query", "statement", "detail"}

// A schema object's definition and an index's definition are text the server prints with literals in it: a view's
// query, a column default or generated expression, a check, an index's predicate, a trigger's WHEN, a partition bound,
// a function's settings. They follow the policy as statement text does: under none the stored text is fixed words,
// under normalized its literals and numbers are ?. A schema object row is known by its def_hash and an index row by
// its index_def; the schema read takes its fingerprints (hash, def_hash) over the whole text before the policy runs,
// so a changed definition is still recorded as a change, and a change of policy alone records none.
const (
	definitionNotKept     = "(not kept under query_text none)"
	partitionNotKept      = "a partition of a table (not kept under query_text none)"
	settingsNotKept       = "(the values are not kept under query_text normalized)"
	undoScriptNotKept     = "(not kept under query_text normalized: the script holds a value)"
	undoScriptSecret      = "(not kept: the script holds a password or a key)"
	definitionDefHashKey  = "def_hash"
	definitionIndexDefKey = "index_def"
)

// indexTextKeys are an index row's definitions: the index's own, the covering index's, the undo script and the key
// columns with their expressions and predicate as pg_get_indexdef prints them.
var indexTextKeys = []string{"index_def", "covered_by_def", "undo_sql", "columns"}

// definitionTailRE finds the collector's own words at a definition's end - a function's body fingerprint and the
// note of a cut (schemaFinish) - kept as they are under normalized: their digits are no literal.
var definitionTailRE = regexp.MustCompile(`(?: body sha256:[0-9a-f]{16})?(?: \.\.\. \(cut at [0-9]+ characters\))?$`)

// partitionOfRE: a table's definition names its parent and its bound after 'partition of ' (the schema read's table
// arm); the bound prints as 'FOR VALUES ...' or 'DEFAULT'. The drop warning's exception reads the words 'partition of'
// (0058's findings view, the Schema tab), so a partition's fixed words keep them.
var partitionOfRE = regexp.MustCompile(`(?s)(?:^| )partition of .+ (?:FOR VALUES |DEFAULT(?: |$))`)

// functionSettingsRE: a function's or a procedure's settings clause comes last in its definition, after its
// volatility and the optional strict, security definer, leakproof, parallel, cost and rows words, as
// array_to_string prints proconfig: 'set name=value, ...' with no quotes, so normalizeSQL would keep its values. A
// definition can hold a line break (an argument's default, a setting's value): '.' matches it here ((?s)).
var functionSettingsRE = regexp.MustCompile(`(?s)^(.*? (?:immutable|stable|volatile)(?: strict)?(?: security definer)?(?: leakproof)?(?: parallel (?:safe|restricted))?(?: cost [^ ]+)?(?: rows [^ ]+)?) set .*$`)

// applyDefinitionPolicy masks a schema object's or an index row's definitions in place under none and normalized.
func applyDefinitionPolicy(r Row, mode string) {
	if _, ok := r[definitionDefHashKey]; ok {
		if def, isStr := r["definition"].(string); isStr {
			r["definition"] = definitionUnderPolicy(def, r["object_kind"], mode)
		}
	}
	if _, ok := r[definitionIndexDefKey]; ok {
		for _, k := range indexTextKeys {
			s, isStr := r[k].(string)
			if !isStr {
				continue
			}
			switch {
			case mode == "none":
				r[k] = definitionNotKept
			case k == "undo_sql":
				// a script whose value became ? is no script: it is kept only where it holds no value at all
				if normalizeSQL(s) != s {
					r[k] = undoScriptNotKept
				}
			default:
				r[k] = normalizeSQL(s)
			}
		}
	}
}

// maskIndexTexts masks a password or a key in an index row's definitions under full (a key-taking call in an expression,
// a predicate's literal), as the schema read masks the same text (maskDefinitionPasswords); an undo script that holds one
// is no script without it.
func maskIndexTexts(r Row) {
	if _, ok := r[definitionIndexDefKey]; !ok {
		return
	}
	for _, k := range indexTextKeys {
		s, isStr := r[k].(string)
		if !isStr {
			continue
		}
		if k == "undo_sql" {
			r[k] = maskUndoScript(s)
		} else {
			r[k] = maskDefinitionPasswords(s)
		}
	}
}

// maskUndoScript is an index's undo script as it is stored: whole, or not at all where it holds a password or a key.
func maskUndoScript(s string) string {
	if maskDefinitionPasswords(s) != s {
		return undoScriptSecret
	}
	return s
}

// definitionUnderPolicy is one schema object's stored definition under mode (none or normalized).
func definitionUnderPolicy(def string, kind any, mode string) string {
	if mode == "none" {
		if kind == "table" && partitionOfRE.MatchString(def) {
			return partitionNotKept
		}
		return definitionNotKept
	}
	loc := definitionTailRE.FindStringIndex(def)
	head, tail := def[:loc[0]], def[loc[0]:]
	if kind == "function" || kind == "procedure" {
		if m := functionSettingsRE.FindStringSubmatch(head); m != nil {
			return normalizeSQL(m[1]) + " set " + settingsNotKept + tail
		}
	}
	return normalizeSQL(head) + tail
}

// applyTextPolicy rewrites the text columns of rows in place according to mode; an unknown or empty
// mode is "full" (nothing changes). A row that keys its text by query_hash (activity) gets the hash of
// the normalized text under normalized, so identical shapes share one query_text row and the raw
// text's fingerprint is not kept, and no hash at all under none.
func applyTextPolicy(rows []Row, mode string) {
	for _, r := range rows {
		policyEventKey(r, mode) // a slow statement's log event key (logevents.go), its carriers dropped in every mode
	}
	if mode == "" || mode == "full" {
		for _, r := range rows {
			maskIndexTexts(r)
		}
		return
	}
	for _, r := range rows {
		applyDefinitionPolicy(r, mode)
		// the detail of a corruption event and of the pganalyze classes' events is the server's own message (a damaged
		// page, a temp file's size, a crash's signal, a conflict's reason: logparse keeps any statement text out of it,
		// in "statement", which follows the policy below), so it stays whole; a plan carries the statement's text and
		// literals and a normalized plan loses its shape and every number, so plans are stored under full only
		kind, _ := r["kind_of"].(string)
		if kind == "plan" {
			r["statement"] = nil
		}
		for _, k := range textPolicyKeys {
			if k == "detail" && logparse.DetailIsMessage(logparse.Kind(kind)) {
				continue
			}
			v, ok := r[k]
			if !ok || v == nil {
				continue
			}
			s, isStr := v.(string)
			if !isStr {
				continue
			}
			switch mode {
			case "none":
				r[k] = nil
			case "normalized":
				r[k] = normalizeSQL(s)
			}
		}
		if _, has := r["query_hash"]; has {
			switch mode {
			case "none":
				r["query_hash"] = nil
			case "normalized":
				if q, ok := r["query"].(string); ok && q != "" {
					r["query_hash"] = textHash(q)
				} else {
					r["query_hash"] = nil
				}
			}
		}
	}
}

// textHash keys normalized text: FNV-64a as a signed 64-bit value (the column is bigint). It differs
// from the server-side hashtextextended used under full, so a repository that switches modes keeps two
// key spaces; each row joins its own text row either way.
func textHash(s string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return int64(h.Sum64())
}

var normInListRE = regexp.MustCompile(`(?i)(\bIN\s*)\(\s*\?(?:\s*,\s*\?)+\s*\)`)

// normalizeSQL rewrites one statement in a single pass over its runes: comments (-- to the end of the
// line, /* */ nested) are dropped, string literals ('..' with ” doubling, E'..' with backslash escapes,
// B'..' X'..' N'..' U&'..', $tag$..$tag$ with the tag matched exactly) and numbers (not a parameter $n,
// not part of an identifier) become ?, double-quoted identifiers stay whole, whitespace collapses to
// one space, and IN (?, ?, ...) collapses to IN (?). One pass, so an unpaired quote inside a comment or
// an escaped quote inside a string never desynchronises what follows. A text rule, not a parser: it is
// meant to keep data out of the repository, not to produce pg_stat_statements' exact form. A '..' literal that reads
// one way under standard_conforming_strings on and another under off (a backslash before a quote in it: plainEnd) is
// cut to ? with everything after it.
func normalizeSQL(s string) string {
	in := []rune(s)
	var out strings.Builder
	out.Grow(len(s))
	n := len(in)
	space := false // a pending space: emitted before the next token, never doubled or trailing
	emit := func(r rune) {
		if space && out.Len() > 0 {
			out.WriteByte(' ')
		}
		space = false
		out.WriteRune(r)
	}
	isIdent := func(r rune) bool { return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	// boundary is the position right after the last literal cut to ?: a token starts there, as PostgreSQL's lexer
	// reads it, whatever the literal's last rune was (a dollar quote ends in '$', a number in a digit - both runes an
	// identifier may hold), so a number or a dollar quote written right after a literal is cut too, and a second pass,
	// which reads '?' there, changes nothing
	boundary := -1
	prev := func(i int) rune { // the rune before position i (for the number and prefix rules)
		if i == 0 || i == boundary {
			return ' '
		}
		return in[i-1]
	}
	lit := func(end int) { // a literal that ends before position end, cut to ?
		emit('?')
		boundary = end
	}
	for i := 0; i < n; {
		c := in[i]
		switch {
		case unicode.IsSpace(c):
			space = true
			i++
		case c == '-' && i+1 < n && in[i+1] == '-': // line comment: dropped
			for i < n && in[i] != '\n' {
				i++
			}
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
			for k := i; k <= j && k < n; k++ {
				emit(in[k])
			}
			i = j + 1
		case c == '\'':
			i = plainEnd(in, i)
			lit(i)
		case (c == 'e' || c == 'E') && i+1 < n && in[i+1] == '\'' && !isIdent(prev(i)): // E'..' with backslash escapes
			i = skipQuoted(in, i+1, true)
			lit(i)
		case (c == 'b' || c == 'B' || c == 'x' || c == 'X' || c == 'n' || c == 'N') && i+1 < n && in[i+1] == '\'' && !isIdent(prev(i)):
			i = plainEnd(in, i+1)
			lit(i)
		case (c == 'u' || c == 'U') && i+2 < n && in[i+1] == '&' && in[i+2] == '\'' && !isIdent(prev(i)): // U&'..'
			i = skipQuoted(in, i+2, false)
			lit(i)
		case c == '$' && !isIdent(prev(i)) && i+1 < n && !unicode.IsDigit(in[i+1]): // $tag$ ... $tag$ (a $1 parameter falls through)
			j := i + 1
			for j < n && (in[j] == '_' || unicode.IsLetter(in[j]) || (j > i+1 && unicode.IsDigit(in[j]))) {
				j++
			}
			if j < n && in[j] == '$' {
				tag := string(in[i : j+1])
				rest := string(in[j+1:])
				if end := strings.Index(rest, tag); end >= 0 {
					i = j + 1 + len([]rune(rest[:end])) + len([]rune(tag))
					lit(i)
					continue
				}
			}
			emit(c) // not a dollar quote: a $ on its own
			i++
		case (unicode.IsDigit(c) || (c == '.' && i+1 < n && unicode.IsDigit(in[i+1]))) && !isIdent(prev(i)) && prev(i) != '.':
			j := i
			for j < n && (unicode.IsDigit(in[j]) || in[j] == '.' || in[j] == '_') { // PostgreSQL 16 takes '_' between digits
				j++
			}
			if j < n && (in[j] == 'e' || in[j] == 'E') && j+1 < n && (unicode.IsDigit(in[j+1]) || ((in[j+1] == '+' || in[j+1] == '-') && j+2 < n && unicode.IsDigit(in[j+2]))) {
				j += 2
				for j < n && unicode.IsDigit(in[j]) {
					j++
				}
			}
			// what follows a number without a break is part of the literal (0x1F, 0o17, 0b101 from PostgreSQL 16; older
			// servers read a trailing name as its own token, which this cuts with the number): no digit stays
			for j < n && (in[j] == '_' || unicode.IsLetter(in[j]) || unicode.IsDigit(in[j])) {
				j++
			}
			i = j
			lit(i)
		default:
			emit(c)
			i++
		}
	}
	return normInListRE.ReplaceAllString(out.String(), "${1}(?)")
}

// plainEnd returns the index after the '..' literal that opens at in[i] (a quote; N'..' too), or the text's end when
// the literal reads two ways: a quote inside it or at its end that an odd run of backslashes stands before is a
// character under standard_conforming_strings on and an escaped quote under off, where the literal runs on. The
// normalizer cannot know which the server read, so that literal and everything after it are one literal - nothing of
// either reading is left (it fails closed: under on, a value ending in a backslash, 'C:\', takes the rest of the text
// with it, a later statement of the text too). An even run is a backslash either way and reads one way. B'..' and
// X'..' take it as well, though PostgreSQL's lexer may read a bit or hex literal one way under either setting (not
// checked here against its source): for them it can only mask more, never
// less, and only for a literal that is not valid.
func plainEnd(in []rune, i int) int {
	end := skipQuoted(in, i, false)
	for k := i + 1; k < end; k++ {
		if in[k] != '\'' {
			continue
		}
		run := 0
		for j := k - 1; j > i && in[j] == '\\'; j-- {
			run++
		}
		if run%2 == 1 {
			return len(in)
		}
	}
	return end
}

// skipQuoted returns the index after the string literal that opens at in[i] (a quote); ” always
// doubles a quote, and with backslash set (E'..') a backslash escapes the next rune. An unterminated
// literal runs to the end: everything after an open quote is literal, never SQL.
func skipQuoted(in []rune, i int, backslash bool) int {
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
			return j + 1
		default:
			j++
		}
	}
	return n
}
