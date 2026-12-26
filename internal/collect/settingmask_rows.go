package collect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/plans"
)

// settingsMaskKeys are the row columns that hold statement text a covered setting's value can stand in: activity's and
// the statements' text and its shape, a log event's statement and detail, a pg_cron command and its run's message, a
// plan's text, a pgaudit entry's parameters. A log event's message and a job's definition and script take the mask beside
// them (applySettingsMask), and the server's words beside a statement the mask cut take maskBeside.
var settingsMaskKeys = []string{"query", "statement", "shape", "detail", "command", "return_message", "plan_text", "plan", "parameters"}

// rowStepCode carries a pgAgent step's code beside its output, as read, to applySettingsMask alone, which drops it in
// every mode: an SQL step's output is the server's own message, and under on it is withheld beside a code the mask cuts.
const rowStepCode = "step_code"

// applySettingsMask runs maskCoveredSettings over every statement text of rows under mask_settings on (anything but
// off) - the text keys and every string of a plan's JSON - and computes again, from the text as it will be stored, each
// key pgvigil made from a text it changed: an activity row's query_hash and a plan's digest key, so no digest of the
// unmasked text is stored either. A log event's key is over its first line alone (logEventKey): the reader made it
// over the masked line beside the plain one, and under on that one is taken. A server's own id (queryid, planid) is the
// server's and stays. Under off nothing changes: the output is v0.3.0's.
func applySettingsMask(rows []Row, maskSettings string) {
	codes := map[int]string{}
	for i, r := range rows {
		if c, ok := r[rowStepCode].(string); ok {
			codes[i] = c
		}
		delete(r, rowStepCode)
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
	for i, r := range rows {
		changed := false
		jsonPlan := r["format"] == "json"
		raw, _ := r["statement"].(string)
		// the row's statement or command sets a covered setting: the server's words beside it can quote the value
		beside := settingsTouch(codes[i])
		// a statement that bound a set_config's name and value as parameters: read before any mask runs
		params := false
		for _, k := range []string{"query", "statement", "plan_text", "parameters"} {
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
					beside = beside || k == "statement" || k == "command"
				}
			}
		}
		if p, ok := r["plan"]; ok && p != nil && maskStrings(p) {
			changed = true
		}
		// a log event's own first line under full ('duration: ... statement: SET app.token = ...')
		if s, ok := r["message"].(string); ok && r["kind"] == "event" {
			if m, did := maskCoveredSettings(s); did {
				r["message"], changed = m, true
			}
		}
		if (beside || params) && maskBeside(r, raw) {
			changed = true
		}
		// a job's definition (a pgAgent step's command stands in it), and its script made again from the masked row
		if r["kind"] == "job" {
			if d, ok := r["definition"]; ok && d != nil && maskStrings(d) {
				changed = true
			}
			if _, has := r["script"]; has && changed {
				mode, _ := r["text_setting"].(string)
				r["script"] = jobScript(r, mode)
			}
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

// settingsTouch is true when the settings mask cuts the statement s, or s binds a set_config's name and value as
// parameters (setConfigParams).
func settingsTouch(s string) bool {
	_, did := maskCoveredSettings(s)
	return did || setConfigParams(s)
}

// maskBeside masks the server's own words in a row whose statement or command sets a covered setting: the message can
// quote the value ('invalid input syntax for type integer: "<value>"'), and the row's statement no longer shows it. A
// job run's message and a pgAgent step's output are withheld whole, as they are beside a password (cronMessageSQL). A log
// event's message keeps its words but for the ones maskMessageWords takes; so does its detail's first line, and the
// lines after it are withheld, since a DETAIL line prints a row's values with no quotes ('Failing row contains (1,
// <value>)'). A lock wait's detail names processes alone, a deadlock's its statements, which the mask has read, and a
// 'parameters:' detail is withholdParams'. A message stored in the road's form holds no word of the statement. raw is the
// statement before the settings mask. True when a column changed.
func maskBeside(r Row, raw string) bool {
	changed := false
	put := func(k, was, m string) {
		if m != was {
			r[k], changed = m, true
		}
	}
	for _, k := range []string{"return_message", "output"} {
		if s, ok := r[k].(string); ok && s != "" && (r["kind"] == "run" || k == "output") {
			put(k, s, maskedSetting)
		}
	}
	if road, _ := r["road_stored"].(bool); road || r["kind"] != "event" {
		return changed
	}
	stmt, _ := r["statement"].(string)
	if s, ok := r["message"].(string); ok {
		put("message", s, maskMessageWords(s, raw, stmt))
	}
	kind, _ := r["kind_of"].(string)
	d, ok := r["detail"].(string)
	if !ok || kind == string(logparse.LockWait) || kind == string(logparse.Deadlock) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(d)), "parameters:") {
		return changed
	}
	first, rest, more := strings.Cut(d, "\n")
	first = maskMessageWords(first, raw, stmt)
	if more && rest != "" {
		first += "\n" + maskedSetting
	}
	put("detail", d, first)
	return changed
}

// maskMessageWords is maskQuotedWords for a server's message beside a statement the settings mask cut, and stricter: a
// word the message quotes stays only where the statement as stored (stmt) shows it, whatever its shape, since the value
// may never have stood in the statement (a bound parameter) or stood there in another spelling; and a literal of the
// statement as read (raw) that stmt no longer holds goes wherever the message prints it, in quotes or not (a RAISE).
func maskMessageWords(msg, raw, stmt string) string {
	lits := literalsOf(raw)
	if len(lits)*len(msg) > 1<<26 {
		return maskedSetting // too many to look for one by one: none of its words is kept
	}
	for _, l := range lits {
		if len(l) > 2 && strings.Contains(msg, l) && !strings.Contains(stmt, l) {
			msg = strings.ReplaceAll(msg, l, maskedSetting)
		}
	}
	return maskQuotedWords(msg, `\`, stmt) // a raw text with an escape: no word stays for its shape alone
}

// literalsOf is the text of each '...' literal of s, a doubled quote in it read as one, and of each dollar quote, each
// text once.
func literalsOf(s string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(l string) {
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	for i := 0; i < len(s); {
		switch {
		case s[i] == '\'':
			n := pastQuote(s, i+1, '\'', false)
			add(strings.ReplaceAll(strings.TrimSuffix(s[i+1:n], "'"), "''", "'"))
			i = n
			continue
		case s[i] == '$' && (i == 0 || !pgIdentByte(s[i-1])):
			if n := dollarTag(s[i:]); n > 0 {
				body, _, _ := strings.Cut(s[i+n:], s[i:i+n])
				add(body)
				i += n // what stands inside it is read too: a statement's own literals
				continue
			}
		}
		i++
	}
	return out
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
//   - a log event's detail that opens 'parameters:' and a pgaudit record's parameters are withheld whole;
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
	if p, ok := r["parameters"].(string); ok && p != "" && p != maskedSetting { // a pgaudit record's
		r["parameters"], changed = maskedSetting, true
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

// maskDefinitionPasswords masks what may be a password or a key in a schema object's definition. The read runs it before
// the hashes and the stored-text pass runs the same one (pwDefinition), so a stored definition and the next read of it are
// one text. First each literal is read as the text it holds, a statement or a connection string, and masked by the
// statement text's whole mask (maskLiterals); then the text as it stands takes maskBody's mask, each value to its own end,
// for a value outside such a text (a key-taking call's argument, a column named password compared with a literal). The
// statement mask over the whole definition would cut it: a view whose literals name ALTER ROLE and, later, a password lost
// its rest.
func maskDefinitionPasswords(s string) string { return maskPlanText(maskLiterals(s)) }

// maskLiterals is s, a text the server printed, with maskLogText run inside each of its literals: the literal's own text
// is read (a doubled quote one, and in E” a backslash's next byte), and written back the server's way when the mask
// changed it - its quotes doubled, E” with its backslashes doubled where it holds one. What the mask cuts ends with the
// literal, and the text around it stays. A name in double quotes is passed over; a literal the text ends inside is read to
// the end and left open.
func maskLiterals(s string) string {
	if !strings.Contains(s, "'") {
		return s
	}
	var b strings.Builder
	from := 0 // what is not written yet
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			n := strings.IndexByte(s[i+1:], '"')
			if n < 0 {
				return b.String() + s[from:] // the text ends inside the name
			}
			i += n + 1
			continue
		}
		if s[i] != '\'' {
			continue
		}
		at := i
		esc := i > 0 && (s[i-1] == 'E' || s[i-1] == 'e') && (i == 1 || !identByte(s[i-2]))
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
		if m := maskLogText(text.String()); m != text.String() {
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

// schemaMaskTexts masks the read's objects before schemaFinish hashes them, so neither a stored definition nor its
// hashes are made from a value (a body's hash prefix is made from its text, a covered setting's value aside): a password in a definition whatever the configuration, and under
// mask_settings on (settings) the covered settings in a definition - a function's 'set name=value, ...' among it - and in
// a body.
//
// Beside a text a mask changed ride its earlier forms, to schemaFinish, which makes from them the hashes the row would
// have had and drops them: the schema import takes a stored row with one of those hashes as unchanged, so no history row
// is written for a mask. A body's one earlier form is the body as read. A definition's (schemaDefWas, the text as read
// first) are what a stored row can hold: the text as read (a release before v0.3.2, and v0.3.2, whose read kept a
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
