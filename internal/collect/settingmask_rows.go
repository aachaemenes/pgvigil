package collect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// settingsMaskKeys are the row columns that hold statement text a covered setting's value can stand in: activity's and
// the statements' text, a log event's statement and detail, a pg_cron command and its run's message, a plan's text.
var settingsMaskKeys = []string{"query", "statement", "detail", "command", "return_message", "plan_text", "plan"}

// applySettingsMask runs maskCoveredSettings over every statement text of rows under mask_settings on (anything but
// off) - the text keys and every string of a plan's JSON - and computes again, from the text as it will be stored, each
// key pgvigil made from a text it changed: an activity row's query_hash and a plan's digest key, so no digest of the
// unmasked text is stored either. A log event's key is over its first line alone (logEventKey): the reader made it
// over the masked line beside the plain one, and under on that one is taken. A server's own id (queryid, planid) is the
// server's and stays. Under off nothing changes: the output is v0.3.0's.
func applySettingsMask(rows []Row, maskSettings string) {
	for _, r := range rows {
		if k, ok := r[logEventMaskedKey].(string); ok {
			delete(r, logEventMaskedKey)
			if maskSettings != "off" {
				r["event_key"] = k
			}
		}
	}
	if maskSettings == "off" {
		return
	}
	for _, r := range rows {
		changed := false
		jsonPlan := r["format"] == "json"
		// a statement that bound a set_config's name and value as parameters: read before any mask runs
		params := false
		for _, k := range []string{"query", "statement", "plan_text"} {
			if s, ok := r[k].(string); ok && setConfigParams(s) {
				params = true
			}
		}
		for _, k := range settingsMaskKeys {
			if s, ok := r[k].(string); ok {
				mask := maskCoveredSettings
				if k == "plan_text" && jsonPlan {
					mask = maskJSONText
				}
				if m, did := mask(s); did {
					r[k] = m
					changed = true
				}
			}
		}
		if p, ok := r["plan"]; ok && p != nil && maskStrings(p) {
			changed = true
		}
		if (changed || params) && withholdParams(r) {
			changed = true
		}
		if !changed {
			continue
		}
		if _, has := r["query_hash"]; has {
			if q, ok := r["query"].(string); ok && q != "" {
				r["query_hash"] = textHash(q)
			}
		}
		if pk, ok := r["plan_key"].(string); ok {
			if src, ok := r["source"].(string); ok && digestShaped(pk, src) {
				at, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(r["captured_at"]))
				if t, ok := r["captured_at"].(time.Time); ok {
					at = t
				}
				dat, _ := r["datname"].(string)
				q, _ := r["query"].(string)
				pt, _ := r["plan_text"].(string)
				r["plan_key"] = plans.DigestKey(plans.Source(src), dat, q, pt, at)
			}
		}
	}
}

// maskJSONText is the settings mask over a JSON plan's text (a JSON-format plan_text): maskCoveredSettings on each
// string value INSIDE the document - Query Text's value, an Output or Filter string - each cut to that string's end,
// never across the document, so the document stays valid JSON with every node, and the digest is made over it. Numbers
// are kept as written (json.Number) and nothing is HTML-escaped. A text that does not read as JSON takes the text
// form (the cut to its end). A text-format plan keeps that form: a value there can run over a line.
func maskJSONText(s string) (string, bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return maskCoveredSettings(s)
	}
	if !maskStrings(v) {
		return s, false
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return maskCoveredSettings(s)
	}
	return strings.TrimSuffix(b.String(), "\n"), true
}

// withholdParams withholds a row's parameter lists and every value its plan repeats, beside a statement the settings
// mask touched (a text or a string of its plan changed, or a set_config call bound its name and value as parameters).
// A plan prints a parameter's value in full (auto_explain's "Query Parameters" member and line) and a statement's
// constant again in its nodes (an Output, a Filter): neither holds a head the mask could find. So:
//   - a log event's detail that opens 'parameters:' is withheld whole;
//   - a JSON plan (a JSON plan_text, the plan column, a plan logged as an event and written as JSON) keeps only the
//     names plans.KeepOnly keeps; its Query Text keeps the head's own cut;
//   - a text plan's 'Query Parameters:' line is withheld. Its nodes keep the text form's cut, from a head to the text's
//     end.
//
// A JSON-shaped text that does not read as one document is withheld whole. True when a column changed.
func withholdParams(r Row) bool {
	changed := false
	if d, ok := r["detail"].(string); ok && strings.HasPrefix(strings.ToLower(strings.TrimSpace(d)), "parameters:") {
		if m := "parameters: " + maskedSetting; m != d {
			r["detail"], changed = m, true
		}
	}
	keys := []string{"plan_text"}
	if r["kind_of"] == "plan" {
		keys = append(keys, "statement")
	}
	for _, k := range keys {
		s, ok := r[k].(string)
		if !ok || s == "" {
			continue
		}
		if m := withholdPlanText(s); m != s {
			r[k], changed = m, true
		}
	}
	if p, ok := r["plan"]; ok && p != nil && plans.KeepOnly(p, maskedSetting, maskedQueryText) {
		changed = true
	}
	return changed
}

// withholdPlanText is withholdParams on one plan's text: a JSON document keeps the names plans.KeepOnly keeps, a
// JSON-shaped text that is no single document is the mark alone, and a plan in any other format - text, xml or yaml -
// is the mark alone: a constant printed over several lines can make a later line of any shape, so no line of it is
// kept. A text plan's nodes and numbers stand in the plan's parsed JSON (plans.Build, then KeepOnly), which the Plan
// page draws where the text is the mark.
func withholdPlanText(s string) string { return withholdPlanTextBy(s, maskedQueryText) }

// withholdPlanTextBy is withholdPlanText with the Query Text member passed through queryText (the settings mask's, or
// the password mask's for the stored password pass).
func withholdPlanTextBy(s string, queryText func(string) string) string {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "{") && !strings.HasPrefix(t, "[") {
		return maskedSetting
	}
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return maskedSetting
	}
	if !plans.KeepOnly(v, maskedSetting, queryText) {
		return s
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return maskedSetting
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// maskedQueryText is a plan's Query Text in a withheld plan: the head's own cut (maskCoveredSettings).
func maskedQueryText(s string) string {
	m, _ := maskCoveredSettings(s)
	return m
}

// maskStrings runs maskCoveredSettings over every string inside v (a decoded plan: maps and lists), in place; true
// when one changed.
func maskStrings(v any) bool {
	changed := false
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if s, ok := e.(string); ok {
				if m, did := maskCoveredSettings(s); did {
					x[k] = m
					changed = true
				}
				continue
			}
			if maskStrings(e) {
				changed = true
			}
		}
	case []any:
		for i, e := range x {
			if s, ok := e.(string); ok {
				if m, did := maskCoveredSettings(s); did {
					x[i] = m
					changed = true
				}
				continue
			}
			if maskStrings(e) {
				changed = true
			}
		}
	}
	return changed
}

// MaskPlanSettings is the settings mask on a plan row serve's Explain door stores, and on a stored plan migrate
// rewrites: its query, its text and every string of its JSON, the digest key made again from the text as stored
// whenever the key has the digest's shape (digestShaped) - as the collector re-keys - whatever text or time it was
// made over (a text-format auto_explain plan's key is over its whole body, Query Text line included, and its plan_text
// is the nodes alone; the Explain door's key is over a nanosecond time). MaskSettingsText is the same on one text (the
// door's audit statement).
func MaskPlanSettings(r *plans.Row) bool {
	digest := digestShaped(r.PlanKey, string(r.Source))
	changed := false
	params := setConfigParams(r.Query) || setConfigParams(r.PlanText)
	if m, did := maskCoveredSettings(r.Query); did {
		r.Query, changed = m, true
	}
	textMask := maskCoveredSettings
	if r.Format == "json" {
		textMask = maskJSONText
	}
	if m, did := textMask(r.PlanText); did {
		r.PlanText, changed = m, true
	}
	if len(r.Plan) > 0 {
		var v any
		if err := json.Unmarshal(r.Plan, &v); err == nil && maskStrings(v) {
			if b, err := json.Marshal(v); err == nil {
				r.Plan = b
				changed = true
			}
		}
	}
	// beside a touched query its plan keeps no value (withholdParams' rule)
	if changed || params {
		if m := withholdPlanText(r.PlanText); m != r.PlanText {
			r.PlanText, changed = m, true
		}
		if len(r.Plan) > 0 {
			var v any
			if err := json.Unmarshal(r.Plan, &v); err == nil && plans.KeepOnly(v, maskedSetting, maskedQueryText) {
				if b, err := json.Marshal(v); err == nil {
					r.Plan = b
					changed = true
				}
			}
		}
	}
	if changed && digest {
		r.PlanKey = plans.DigestKey(r.Source, r.Datname, r.Query, r.PlanText, r.CapturedAt)
	}
	return changed
}

// digestShaped says whether a plan key has the digest's shape: its source, a colon and 32 hex digits (plans.DigestKey);
// any other key (a server's own plan id) is kept as it is.
func digestShaped(key, source string) bool {
	h, ok := strings.CutPrefix(key, source+":")
	if !ok || len(h) != 32 {
		return false
	}
	for i := 0; i < len(h); i++ {
		if c := h[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// MaskSettingsText is maskCoveredSettings for a caller outside the package.
func MaskSettingsText(s string) string {
	m, _ := maskCoveredSettings(s)
	return m
}

// maskDefinitionPasswords masks what may be a password or a key in a schema object's or an index's definition, a text the
// server printed: each literal is read as the text it holds, a statement or a connection string (a doubled quote one, and in
// E” a backslash's next byte), and masked by the statement text's whole mask (maskPasswordsWhole); a literal among the
// arguments of a call that takes a key (pwKeyCallNames) is masked whole. A changed literal is written back the server's
// way. What the mask cuts ends with the literal and the text around it stays: the statement mask over the whole definition
// cut a view whose own words name ALTER ROLE and, later, a password. The read runs it before the hashes and migrate's pass
// runs the same one (pwDefinition), so a stored definition and the next read of it are one text. A name in double quotes is
// passed over; a literal the text ends inside is read to the end and left open.
//
// A function's 'set name=value, ...' stands at its definition's end with no quotes (functionSettingsRE): it holds no
// statement, so the whole mask reads it as it stands.
func maskDefinitionPasswords(s string) string {
	if m := functionSettingsRE.FindStringSubmatch(s); m != nil && functionHeadRE.MatchString(s) {
		return maskDefinitionLiterals(m[1]) + maskPasswordsWhole(s[len(m[1]):])
	}
	return maskDefinitionLiterals(s)
}

// functionHeadRE is how the read opens a function's or a procedure's definition.
var functionHeadRE = regexp.MustCompile(`^(?:window function|function|procedure) \(`)

// maskDefinitionLiterals is maskDefinitionPasswords on a text whose every value is a literal.
func maskDefinitionLiterals(s string) string {
	if !strings.Contains(s, "'") {
		return s
	}
	var b strings.Builder
	from := 0           // what is not written yet
	depth, key := 0, -1 // the brackets open here, and the depth a key-taking call's own opened at
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			n := strings.IndexByte(s[i+1:], '"')
			if n < 0 {
				return b.String() + s[from:] // the text ends inside the name
			}
			i += n + 1
			continue
		case '(':
			if depth++; key < 0 && keyCallBefore(s[:i]) {
				key = depth
			}
			continue
		case ')':
			if key == depth {
				key = -1
			}
			depth = max(depth-1, 0)
			continue
		}
		if s[i] != '\'' {
			continue
		}
		at := i
		esc := i > 0 && (s[i-1] == 'E' || s[i-1] == 'e') && (i == 1 || !nameByte(s[i-2]))
		if esc {
			at--
		}
		var text strings.Builder
		closed := false
		for i++; i < len(s); i++ {
			switch {
			case esc && s[i] == '\\' && i+1 < len(s):
				i++
				if s[i] != '\\' && s[i] != '\'' {
					text.WriteByte('\\') // an escape the server does not print: its two bytes stay in the text
				}
				text.WriteByte(s[i])
				continue
			case s[i] != '\'':
				text.WriteByte(s[i])
				continue
			case i+1 < len(s) && s[i+1] == '\'':
				text.WriteByte('\'')
				i++
				continue
			}
			closed = true
			break
		}
		m := maskPasswordsWhole(text.String())
		if key >= 0 {
			m = "<masked>"
		}
		if m != text.String() {
			b.WriteString(s[from:at])
			if strings.Contains(m, `\`) {
				b.WriteString("E")
				m = strings.ReplaceAll(m, `\`, `\\`)
			}
			b.WriteString("'" + strings.ReplaceAll(m, "'", "''"))
			if closed {
				b.WriteString("'")
			}
			from = min(i+1, len(s))
		}
	}
	return b.String() + s[from:]
}

// keyCallNames are pwKeyCallNames as a set.
var keyCallNames = func() map[string]bool {
	out := map[string]bool{}
	for _, n := range strings.Split(pwKeyCallNames, "|") {
		out[n] = true
	}
	return out
}()

// keyCallBefore says whether s, the text before an opening bracket, ends with the name of a call that takes a key.
func keyCallBefore(s string) bool {
	s = strings.TrimSuffix(strings.TrimRight(s, " \t\r\n"), `"`)
	i := len(s)
	for i > 0 && nameByte(s[i-1]) {
		i--
	}
	return keyCallNames[strings.ToLower(s[i:])]
}

// nameByte says whether c can stand in a name written without quotes.
func nameByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// schemaMaskTexts masks the read's objects before schemaFinish hashes them, so neither a stored definition nor its
// hashes are made from a value (a body's hash prefix is made from its text, a covered setting's value aside): a password in a definition whatever the configuration, and under
// mask_settings on (settings) the covered settings in a definition - a function's 'set name=value, ...' among it - and in
// a body.
//
// Beside a text a mask changed ride its earlier forms, to schemaFinish, which makes from them the hashes the row would
// have had and drops them: the schema import takes a stored row with one of those hashes as unchanged, so no history row
// is written for a mask. A body's one earlier form is the body as read. A definition's (schemaDefWas, the text as read
// first) are what a stored row can hold: the text as read (every release before this one kept a
// definition's password), the text after the password pass alone, after the settings mask alone, and after the settings mask and then the pass.
func schemaMaskTexts(objs []Row, settings bool) {
	for _, o := range objs {
		if raw, ok := o["definition"].(string); ok {
			pw := maskDefinitionPasswords(raw)
			now, forms := pw, []string{raw}
			if settings {
				only, _ := maskCoveredSettings(raw)
				now, _ = maskCoveredSettings(pw)
				forms = append(forms, pw, only, maskDefinitionPasswords(only))
			}
			var was []string
			for _, f := range forms {
				if f != now && !slices.Contains(was, f) {
					was = append(was, f)
				}
			}
			if len(was) > 0 {
				o["definition"], o[schemaDefWas] = now, was
			}
		}
		if body, ok := o["body"].(string); ok && settings {
			if m, did := maskCoveredSettings(body); did {
				o["body"], o[schemaBodyUnmasked] = m, body
			}
		}
	}
}

// schemaBodyUnmasked and schemaDefWas are the row fields that carry a function's body as read and an object's
// definition in its earlier forms, when a mask changed them, to schemaFinish; they never leave the collector.
const (
	schemaBodyUnmasked = "body_unmasked"
	schemaDefWas       = "definition_was"
)
