package collect

import "regexp"

// A PostgreSQL schema object's definition and an index's definition are text the server prints with literals in it: a
// view's query, a column default or generated expression, a check, an index's predicate, a trigger's WHEN, a partition
// bound, a function's settings. They follow the policy as statement text does: under none the stored text is fixed
// words, under normalized its literals and numbers are ?. A schema object row is known by its def_hash and an index row
// by its index_def; the schema read takes its fingerprints (hash, def_hash) over the whole text before the policy runs,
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
// definition can hold a line break (an argument's default, a setting's value): '.' matches it here ((?s)). It is read
// over the text with its literals and quoted names blank (blankQuoted), so the same words inside an argument's default
// are none.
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

// blankQuoted is s with what stands inside its literals and its double-quoted names written as blanks, every offset kept.
func blankQuoted(s string) string {
	b := []byte(s)
	for i := 0; i < len(b); {
		if b[i] != '\'' && b[i] != '"' {
			i++
			continue
		}
		esc := b[i] == '\'' && i > 0 && (b[i-1] == 'E' || b[i-1] == 'e') && (i < 2 || !pgIdentByte(b[i-2]))
		end := pastQuote(b, i+1, b[i], esc)
		for k := i + 1; k < end-1; k++ {
			b[k] = ' '
		}
		i = end
	}
	return string(b)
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
		if m := functionSettingsRE.FindStringSubmatchIndex(blankQuoted(head)); m != nil {
			return normalizeSQL(head[:m[3]]) + " set " + settingsNotKept + tail
		}
	}
	return normalizeSQL(head) + tail
}
