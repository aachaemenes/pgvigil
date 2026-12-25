package plans

import (
	"encoding/json"
	"strings"
)

// exprKeys are the plan properties that hold expressions, where a statement's literals show up (a filter's
// constant, an index condition's value, an output column's expression, the query text).
var exprKeys = map[string]bool{
	"Filter": true, "Index Cond": true, "Recheck Cond": true, "Hash Cond": true, "Merge Cond": true, "Join Filter": true,
	"TID Cond": true, "One-Time Filter": true, "Output": true, "Sort Key": true, "Presorted Key": true, "Group Key": true,
	"Cache Key": true, "Function Call": true, "Table Function Call": true, "Query Text": true, "Query Parameters": true,
	"Order By": true, "Run Condition": true, "Hash Key": true, "Repeatable Seed": true, "Sampling Parameters": true,
	"Window": true, "Conflict Filter": true, "Remote SQL": true, "Partial Key": true,
	// a GROUPING SETS node's sets: an array of key lists per set (read on PostgreSQL 18.6 and 13.23)
	"Group Keys": true, "Hash Keys": true,
	// the text form's tablesample line ('Sampling: bernoulli (..) REPEATABLE (..)')
	"Sampling": true,
}

// Mask applies the instance's query-text policy (config query_text) to a plan row, as the collector's text
// policy does to statement rows: "none" leaves no plan (ok false: the row is not stored, since a plan's
// conditions carry the statement's literals); "normalized" passes every expression property (and the query) through
// normalize, which replaces literals, and rebuilds the stored text from the masked form; "full" or "" changes
// nothing.
func Mask(r *Row, mode string, normalize func(string) string) (ok bool) {
	switch mode {
	case "", "full":
		return true
	case "none":
		return false
	}
	if r.Query != "" {
		r.Query = normalize(r.Query)
	}
	switch {
	case r.Format == "text" && r.PlanText != "":
		// a text no plan is read from (another format, a cut one) cannot be masked line by line: it is not kept
		lines, start := planLines(r.PlanText)
		if start < 0 {
			r.PlanText, r.Plan = "", nil
			return false
		}
		kept := lines[:0]
		for i, l := range lines[start:] {
			kept = append(kept, maskPlanLine(l, i == 0, normalize))
		}
		r.PlanText = strings.Join(kept, "\n")
		if r.Plan != nil { // the JSON form of the masked text, with the query's
			obj, err := ParseText(r.PlanText)
			if err != nil {
				return false
			}
			if r.Query != "" {
				obj["Query Text"] = r.Query
			}
			if b, err := json.Marshal(obj); err == nil {
				r.Plan = b
			}
		}
	case r.Plan != nil:
		var v any
		if err := json.Unmarshal(r.Plan, &v); err == nil {
			maskValue(v, normalize)
			if b, err := json.Marshal(v); err == nil {
				r.Plan = b
				if r.Format == "json" {
					r.PlanText = string(b)
				}
			}
		}
	case r.Format == "json":
		r.PlanText = "" // a JSON plan that did not parse cannot be masked: it is not kept
		return false
	}
	r.Rekey()
	return true
}

// Rekey makes a digest key again: Build computed it over the raw text, and recomputed over the masked text it carries no
// hash of a literal or a password (the query_text promise of README: not even its hash).
func (r *Row) Rekey() {
	if strings.HasPrefix(r.PlanKey, string(r.Source)+":") {
		r.PlanKey = digestKey(r.Source, r.Datname, r.Query, r.PlanText, r.CapturedAt)
	}
}

// maskPlanLine is one line of a text plan with no literal of the statement's: the root's line and a child node's (->) as
// they are, an expression's value normalized, and an unknown property's value, an extension's or a later version's, only
// where it quotes nothing.
func maskPlanLine(l string, root bool, normalize func(string) string) string {
	body := strings.TrimLeft(l, " ")
	indent := l[:len(l)-len(body)]
	k, v, found := strings.Cut(body, ": ")
	switch {
	case !strings.Contains(l, "\n") && (root || strings.HasPrefix(body, "->")):
		return l
	case found && exprKeys[k]:
		return indent + k + ": " + normalize(v)
	case found && !plainValue(k, v) && (k != "Relations" || strings.Contains(v, "'")):
		return indent + k + ": ?"
	case !found && !plainValue("", quotedNameRE.ReplaceAllString(body, "x")): // a target relation's line is names
		return indent + "?"
	}
	return l
}

// plainValue: an unknown property's value holds no quoted text and no document. The settings a plan ran under are the
// server's own.
func plainValue(k, v string) bool { return k == "Settings" || !strings.ContainsAny(v, "'\"{[") }

func maskValue(v any, normalize func(string) string) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if exprKeys[k] {
				x[k] = normalizeAll(e, normalize)
				continue
			}
			if t, ok := e.(string); ok {
				if !plainName[k] && !plainValue(k, t) {
					x[k] = "?" // a property not in the list whose value quotes a text
				}
				continue
			}
			if k != "Settings" {
				maskValue(e, normalize)
			}
		}
	case []any:
		for i, e := range x {
			if t, ok := e.(string); ok && !plainValue("", t) {
				x[i] = "?"
				continue
			}
			maskValue(e, normalize)
		}
	}
}

// plainName: the properties whose value is a name, quotes in it or not.
var plainName = map[string]bool{"Relation Name": true, "Schema": true, "Alias": true, "Index Name": true, "Function Name": true,
	"CTE Name": true, "Tuplestore Name": true, "Subplan Name": true, "Trigger Name": true, "Constraint Name": true, "Relation": true,
	"Node Type": true, "Custom Plan Provider": true, "Table Function Name": true}

// normalizeAll is an expression property's value with every string in it normalized, at any depth of arrays (a
// grouping set's "Group Keys" is an array of key lists).
func normalizeAll(v any, normalize func(string) string) any {
	switch x := v.(type) {
	case string:
		return normalize(x)
	case []any:
		for i, e := range x {
			x[i] = normalizeAll(e, normalize)
		}
	}
	return v
}
