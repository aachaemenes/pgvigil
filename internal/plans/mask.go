package plans

import (
	"encoding/json"
	"regexp"
	"strings"
)

// keptTextForms are the values explain's text format writes after a kept label (KeepKey) on a line of its own, read in
// src/backend/commands/explain.c at REL_13_STABLE to REL_18_STABLE: the sort line ('Sort Method: %s  %s: NkB', its
// method from tuplesort.c's tuplesort_method_name and its space from tuplesort_space_type_name, both read at 13 and 18),
// the memoize cache's mode (14 and later: 'binary' or 'logical'), the resolution of ON CONFLICT ('NOTHING' or 'UPDATE')
// and its arbiter indexes (ExplainPropertyList over the indexes' names), and a node's storage (18: 'Storage: %s  Maximum
// Storage: NkB', its type from tuplestore.c's 'Disk' or 'Memory'). Every other kept label is written in text format
// inside a node line or not at all, so a text line that opens with one is no line explain wrote. An arbiter index's
// name is read as an unquoted identifier: a name outside that form is masked with its label (the open line: a
// constant's later line that holds exactly one of these forms is kept).
var keptTextForms = map[string]*regexp.Regexp{
	"Sort Method":              regexp.MustCompile(`^(?:still in progress|top-N heapsort|quicksort|external sort|external merge)  (?:Disk|Memory): [0-9]+kB$`),
	"Cache Mode":               regexp.MustCompile(`^(?:binary|logical)$`),
	"Conflict Resolution":      regexp.MustCompile(`^(?:NOTHING|UPDATE)$`),
	"Conflict Arbiter Indexes": regexp.MustCompile(`^[\pL_][\pL\pN_$]*(?:, [\pL_][\pL\pN_$]*)*$`),
	"Storage":                  regexp.MustCompile(`^(?:Disk|Memory)  Maximum Storage: [0-9]+kB$`),
}

// KeptTextValue reports whether value, written after label and ': ' on a text plan's line, is in a form explain's text
// format writes for that kept label (keptTextForms).
func KeptTextValue(label, value string) bool {
	re := keptTextForms[label]
	return re != nil && re.MatchString(value)
}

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
	// text format alone: a sample scan's method and its arguments on one line (explain.c show_tablesample, 'Sampling: %s (',
	// L2626 at REL_13_STABLE and L3054 at REL_18_STABLE)
	"Sampling": true,
}

// keepKeys are the plan members explain.c writes from a catalog name, from the query's own alias or from one of its
// own fixed words - never from an expression or a value. They were read in src/backend/commands/explain.c at
// REL_13_STABLE to REL_18_STABLE: every ExplainPropertyText and ExplainPropertyList call whose key is written out,
// and ExplainTargetRel's object tags. In a plan where KeepOnly runs, every other string is replaced whole. So a member
// that a later major or an extension adds (postgres_fdw's Remote SQL among them) is masked until it is read and listed
// here. A member is listed by its name alone: no value of it is read.
var keepKeys = map[string]bool{
	// ExplainNode's fixed words: the node's name, its place under its parent, and the strategy, partial mode,
	// operation, join type, set operation command and scan direction it prints by name
	"Node Type": true, "Parent Relationship": true, "Strategy": true, "Partial Mode": true, "Operation": true,
	"Join Type": true, "Command": true, "Scan Direction": true,
	// the planner's name of a subplan (SubPlan n, InitPlan n, CTE name) and a custom scan's provider name
	"Subplan Name": true, "Custom Plan Provider": true,
	// ExplainTargetRel and the scans: catalog names (a relation, its schema, an index, a function, a CTE, a named
	// tuplestore, xmltable or json_table) and the query's alias of the relation
	"Relation Name": true, "Schema": true, "Alias": true, "Index Name": true, "Function Name": true,
	"Table Function Name": true, "CTE Name": true, "Tuplestore Name": true,
	// ON CONFLICT: NOTHING or UPDATE, and the arbiter indexes' names
	"Conflict Resolution": true, "Conflict Arbiter Indexes": true,
	// report_triggers: catalog names
	"Trigger Name": true, "Constraint Name": true, "Relation": true,
	// the sort's and the memoize node's fixed words, the TABLESAMPLE method's function name, the serialization's
	// format (17 and later) and a node's storage (18)
	"Sort Method": true, "Sort Space Type": true, "Sort Methods Used": true, "Cache Mode": true, "Sampling Method": true,
	"Format": true, "Storage": true,
}

// KeepKey reports whether a plan member of that name is on the keep list: a text plan's 'Key: value' line is kept
// by the same list as the JSON form's member.
func KeepKey(name string) bool { return keepKeys[name] }

// textLabels are the labels explain's TEXT format writes before ': ' at the start of a line, at REL_13_STABLE to
// REL_18_STABLE, read in src/backend/commands/explain.c of each (18's explain_format.c holds the writers alone): an
// ExplainProperty* call outside the non-text branches, a label a show_* helper is called with (the quals, the keys,
// the 'Rows Removed by' counts, the incremental sort's groups), and a text branch's own label (Buffers, I/O Timings,
// Heap Blocks, the hash, aggregate and memoize lines, Serialization, Memory, Storage, the JIT lines, WAL). The table
// of textlabels_test.go gives each its line in each major, and the labels the non-text branches alone write (Node
// Type, Command, Join Type, Index Name, Relation Name, Schema, Alias, the costs, the counters ...), none of them
// here: in text format their values stand inside another line or nowhere. A line whose text before its first ': ' is
// not one of these is no line explain wrote with a label - a constant printed over several lines makes such lines -
// and the parser makes no member of it. 'Worker <n>' is a label too (TextLabel).
var textLabels = map[string]bool{
	// the summary, the settings, auto_explain's query lines and JIT's text lines
	"Planning Time": true, "Execution Time": true, "Settings": true, "Query Identifier": true, "Query Text": true,
	"Query Parameters": true, "Functions": true, "Options": true, "Timing": true, "Serialization": true, "Memory": true,
	// a node's own lines
	"Inner Unique": true, "Heap Fetches": true, "Workers Planned": true, "Workers Launched": true, "Single Copy": true,
	"Output": true, "Disabled": true, "Index Searches": true, "Window": true, "Params Evaluated": true,
	"Subplans Removed": true,
	// the show_* helpers' labels
	"Filter": true, "Join Filter": true, "One-Time Filter": true, "Recheck Cond": true, "Index Cond": true,
	"TID Cond": true, "Hash Cond": true, "Merge Cond": true, "Order By": true, "Run Condition": true,
	"Function Call": true, "Table Function Call": true, "Conflict Filter": true, "Sort Key": true, "Group Key": true,
	"Hash Key": true, "Presorted Key": true, "Rows Removed by Filter": true, "Rows Removed by Join Filter": true,
	"Rows Removed by Index Recheck": true, "Rows Removed by Conflict Filter": true, "Full-sort Groups": true,
	"Pre-sorted Groups": true,
	// the sort, sample, hash, aggregate, memoize, bitmap and storage lines
	"Sort Method": true, "Sampling": true, "Buckets": true, "Batches": true, "Planned Partitions": true,
	"Cache Key": true, "Cache Mode": true, "Hits": true, "Heap Blocks": true, "Storage": true,
	// buffers, I/O timings and WAL
	"Buffers": true, "I/O Timings": true, "WAL": true,
	// ON CONFLICT and MERGE
	"Conflict Resolution": true, "Conflict Arbiter Indexes": true, "Tuples Inserted": true, "Conflicting Tuples": true,
	"Tuples": true,
}

// TextLabel reports whether label is one explain's text format writes before ': ' (textLabels, or 'Worker <n>').
func TextLabel(label string) bool {
	if textLabels[label] {
		return true
	}
	n, ok := strings.CutPrefix(label, "Worker ")
	if !ok || n == "" {
		return false
	}
	for _, c := range n {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// KeepOnly withholds a plan document's values: in v (a decoded JSON plan: maps and lists, in place) every string is
// replaced whole by mark, except a string under a key of keepKeys and the "Query Text" member, which is passed through
// queryText. Numbers, booleans, keys and the structure stay, so the document stays valid JSON with every node. The
// second value is true when a string changed.
func KeepOnly(v any, mark string, queryText func(string) string) bool {
	return keepOnly(v, "", mark, queryText)
}

func keepOnly(v any, key, mark string, queryText func(string) string) bool {
	changed := false
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if s, ok := e.(string); ok {
				if m := keptString(k, s, mark, queryText); m != s {
					x[k], changed = m, true
				}
				continue
			}
			if keepOnly(e, k, mark, queryText) {
				changed = true
			}
		}
	case []any:
		for i, e := range x {
			if s, ok := e.(string); ok {
				if m := keptString(key, s, mark, queryText); m != s {
					x[i], changed = m, true
				}
				continue
			}
			if keepOnly(e, key, mark, queryText) {
				changed = true
			}
		}
	}
	return changed
}

func keptString(key, s, mark string, queryText func(string) string) string {
	switch {
	case keepKeys[key]:
		return s
	case key == "Query Text":
		return queryText(s)
	}
	return mark
}

// Mask applies the instance's query-text policy (config query_text) to a plan row, as the collector's text
// policy does to statement rows: "none" leaves no plan (ok false: the row is not stored, since a plan's
// conditions carry the statement's literals); "normalized" keeps a JSON plan with every expression property (and the
// query) passed through normalize, which replaces literals, and keeps no text-format plan (ok false); "full" or ""
// changes nothing.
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
	if r.Format == "text" {
		// a text-format plan - auto_explain's from the server log, pg_store_plans' text column - is not kept under
		// normalized: its writers print labels of their own (pg_store_plans' 'Tid Cond' is explain's 'TID Cond'), a
		// value or a statement over several lines as it stands, and a reader can cut a message before its root, so no
		// reading of its lines can tell where every constant stands; a JSON plan is masked by its structure and kept
		r.PlanText, r.Plan = "", nil
		return false
	}
	switch {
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
