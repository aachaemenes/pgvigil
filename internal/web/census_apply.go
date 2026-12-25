package web

import (
	"slices"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/community/kits"
)

// censusWithheld is the sentence a run of a tool the census names nothing of shows in place of its result under
// normalized and none, naming the tool and the mode ("" under full).
func censusWithheld(t *communityTool, policy string) string {
	if policy == "" || policy == "full" || kits.CensusKnows(t.ID) {
		return ""
	}
	who := t.Name
	if t.Group != "" && t.Group != t.Name {
		who += " (" + t.Group + ")"
	}
	return who + ": its result is withheld by this instance's query_text policy \"" + policy +
		"\" - its columns are not classed for the personal data mask, so it shows under \"full\" only"
}

// censusRun is a run's result by the census and the instance's policy: a tool the census names nothing of is withheld
// whole (its sets and rows gone, the sentence in their place), any other tool's sets go through censusSets.
func censusRun(t *communityTool, policy string, run *instanceRun) {
	if w := censusWithheld(t, policy); w != "" {
		run.Sets, run.Rows, run.Withheld = []resultSet{}, 0, w // an empty list, never null: the page reads its length
		return
	}
	censusSets(t.ID, t.Engine, policy, run.Sets)
}

// communityAuditByPolicy is a community run's audit row by the instance's statement-text policy (B4's audit row, design
// 2's table, the lead's addition). Under full (or no policy) the row as written. Under normalized and none: a script
// tool's statement - the text the asker typed - is normalized by the tool's engine under normalized and left out under
// none; a shipped tool's own statement (pgvigil's words, its values bound apart) stays; the params' values are left
// out, their names and the database kept. The row is changed in place and returned.
func communityAuditByPolicy(row map[string]any, t *communityTool, policy string) map[string]any {
	if policy == "" || policy == "full" || row == nil {
		return row
	}
	if s, ok := row["statement"].(string); ok && t.Kind == "script" {
		if policy == "normalized" {
			row["statement"] = collect.NormalizeSQL(t.Engine, s)
		} else {
			row["statement"] = nil
		}
	}
	if p, ok := row["params"].(map[string]any); ok {
		names := map[string]any{}
		switch v := p["values"].(type) {
		case map[string]string:
			for k := range v {
				names[k] = nil
			}
		case map[string]any:
			for k := range v {
				names[k] = nil
			}
		default:
			names = nil
		}
		if names != nil {
			q := make(map[string]any, len(p))
			for k, v := range p {
				q[k] = v
			}
			q["values"] = names
			row["params"] = q
		}
	}
	return row
}

// censusSets applies the community census (kits.CensusOf) to a tool's result sets by the instance's statement-text
// policy now: under full every cell stays as read. Under normalized and none a column the census keeps stays (a
// figure, a name, a status, the tool's own words); a statement is normalized by its engine's rules under normalized
// and emptied under none; a message, a document and every column the census does not name - a later version's new
// column among them - are emptied (a message has no class or template at hand here: the page's 'or full only').
func censusSets(tool, engine, policy string, sets []resultSet) {
	if policy == "" || policy == "full" {
		return
	}
	for i := range sets {
		for j, col := range sets[i].Columns {
			class := kits.CensusOf(tool, col)
			if class == kits.CensusKeep {
				continue
			}
			for _, row := range sets[i].Rows {
				if j >= len(row) || row[j] == nil {
					continue
				}
				if s, ok := row[j].(string); ok && class == kits.CensusStatement && policy == "normalized" &&
					(collect.LiveTextKept(engine, policy) || tool == "pg_top_statements") { // pg_stat_statements' are parsed ones
					row[j] = collect.NormalizeSQL(engine, s)
					continue
				}
				row[j] = nil
			}
		}
	}
}

// censusStored judges a queued run's stored result by the instance's policy now: it was judged when it was stored, by the
// policy of that time. The stored result does not name its tool, so a column takes the strictest class any tool of the
// engine gives it; one that no tool names is emptied.
func censusStored(engine, policy string, result any) {
	res, ok := result.(map[string]any)
	if !ok || policy == "" || policy == "full" {
		return
	}
	sets, _ := res["sets"].([]any)
	for _, x := range sets {
		set, ok := x.(map[string]any)
		if !ok {
			continue
		}
		cols, _ := set["columns"].([]any)
		rows, _ := set["rows"].([]any)
		parsed := false // pg_top_statements' result: pg_stat_statements' texts
		for _, c := range cols {
			parsed = parsed || c == "queryid"
		}
		for j, c := range cols {
			name, _ := c.(string)
			class := strictestCensus(engine, name)
			if class == kits.CensusKeep {
				continue
			}
			for _, y := range rows {
				row, ok := y.([]any)
				if !ok || j >= len(row) || row[j] == nil {
					continue
				}
				if s, ok := row[j].(string); ok && class == kits.CensusStatement && policy == "normalized" && (collect.LiveTextKept(engine, policy) || parsed) {
					row[j] = collect.NormalizeSQL(engine, s)
					continue
				}
				row[j] = nil
			}
		}
	}
}

// strictestCensus is a column's class over every tool of the engine that names it: keep only where each says so.
func strictestCensus(engine, column string) kits.CensusClass {
	class := kits.CensusFullOnly
	for _, t := range communityTools {
		if t.Engine != engine || !slices.Contains(kits.CensusColumns(t.ID), column) {
			continue
		}
		switch c := kits.CensusOf(t.ID, column); {
		case c != kits.CensusKeep && c != kits.CensusStatement:
			return c
		case class == kits.CensusFullOnly || c == kits.CensusStatement:
			class = c
		}
	}
	return class
}
