package collect

import (
	"bytes"
	"encoding/json"
	"fmt"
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

// schemaMaskSettings is the schema read's settings mask (mask_settings on): an object's definition - a function's
// 'set name=value, ...' among it - and its body, before schemaFinish hashes them, so neither the stored definition,
// its hashes nor the body's hash prefix are made from a covered value.
//
// Where the mask changes a definition or a function's body, the text as read rides beside it (schemaDefUnmasked,
// schemaBodyUnmasked) to schemaFinish, which makes from it the hash and the definition's own hash the row would have
// had over the unmasked text and drops it: the schema import takes a stored row with those hashes as unchanged (a text
// stored before v0.3.2's mask), so no history row is written for it.
func schemaMaskSettings(objs []Row) {
	for _, o := range objs {
		for _, k := range []string{"definition", "body"} {
			if s, ok := o[k].(string); ok {
				if m, did := maskCoveredSettings(s); did {
					o[k] = m
					if k == "body" {
						o[schemaBodyUnmasked] = s
					} else {
						o[schemaDefUnmasked] = s
					}
				}
			}
		}
	}
}

// schemaBodyUnmasked and schemaDefUnmasked are the row fields that carry a function's body and an object's definition
// as read, when the settings mask changed them, from schemaMaskSettings to schemaFinish; they never leave the collector.
const (
	schemaBodyUnmasked = "body_unmasked"
	schemaDefUnmasked  = "definition_unmasked"
)
