package export

import (
	"sort"
	"testing"
)

// TestExportTextWithNoInstance: every one of the six text tables has a text plan whether or not it holds an
// instance_id (query_text holds none: a statement stored once by its hash). A table with no instance_id takes the
// strictest policy over every instance of the store: none unless every instance reads full, normalized (as
// PostgreSQL's) when the strictest is normalized; a store with no instance gives none.
func TestExportTextWithNoInstance(t *testing.T) {
	var names []string
	for tbl := range textTables {
		names = append(names, tbl)
	}
	sort.Strings(names)
	for _, tbl := range names {
		var cols []pcol
		for c := range textRoles[tbl] {
			cols = append(cols, pcol{Column: Column{Name: c}, kind: kString})
		}
		s := &session{c: Config{TextPolicy: func(string) string { return "none" }}}
		r := &Resolved{}
		r.Name = tbl
		if roles, _ := s.textPlan(r, cols); roles == nil {
			t.Errorf("EXPORTNOINST: red - the text table %s with no instance_id has no text plan: its text leaves as stored", tbl)
		}
	}

	const stmt = "SELECT name FROM customers WHERE email = 'ann.lee@example.com'"
	cols := []pcol{{Column: Column{Name: "query_hash"}, kind: kInt64}, {Column: Column{Name: "query"}, kind: kString}}
	two := map[int64][2]string{1: {"a", "postgres"}, 2: {"b", "sqlserver"}}
	for _, c := range []struct {
		name      string
		pol       map[string]string
		instances map[int64][2]string
		want      string // "" = as stored
	}{
		{"every instance full", map[string]string{"a": "full", "b": "full"}, two, ""},
		{"one instance none", map[string]string{"a": "full", "b": "none"}, two, "withheld: this instance's query_text policy is none"},
		{"one normalized, one none", map[string]string{"a": "normalized", "b": "none"}, two, "withheld: this instance's query_text policy is none"},
		{"one instance normalized", map[string]string{"a": "full", "b": "normalized"}, two, "withheld: this instance's query_text policy is normalized"},
		{"a policy the rule does not know", map[string]string{"a": "full", "b": "masked"}, two, "withheld: this instance's query_text policy is none"},
		{"a store with no instance", map[string]string{}, map[int64][2]string{}, "withheld: this instance's query_text policy is none"},
	} {
		pol := c.pol
		s := &session{c: Config{TextPolicy: func(n string) string { return pol[n] }}, instances: c.instances}
		r := &Resolved{}
		r.Name = "query_text"
		roles, idAt := s.textPlan(r, cols)
		if roles == nil {
			continue // said above
		}
		vals := []any{int64(42), stmt}
		s.applyText(roles, idAt, cols, vals)
		got, _ := vals[1].(string)
		switch c.want {
		case "":
			if got != stmt {
				t.Errorf("EXPORTNOINST: red - %s: query_text's statement leaves as %q, want it as stored", c.name, got)
			}
		default:
			if got != c.want {
				t.Errorf("EXPORTNOINST: red - %s: query_text's statement leaves as %q, want %q", c.name, got, c.want)
			}
		}
		if vals[0] != int64(42) {
			t.Errorf("EXPORTNOINST: red - %s: the hash changed to %v", c.name, vals[0])
		}
	}

	// storePolicy is not cached on the session: a stricter instance added after an earlier call changes the verdict.
	pol := map[string]string{"a": "full", "b": "none"}
	s := &session{c: Config{TextPolicy: func(n string) string { return pol[n] }}, instances: map[int64][2]string{1: {"a", "postgres"}}}
	r := &Resolved{}
	r.Name = "query_text"
	roles, idAt := s.textPlan(r, cols)
	if roles != nil {
		vals := []any{int64(42), stmt}
		s.applyText(roles, idAt, cols, vals)
		if got, _ := vals[1].(string); got != stmt {
			t.Errorf("EXPORTNOINST: red - before new instance: query_text's statement leaves as %q, want it as stored", got)
		}
		s.instances[2] = [2]string{"b", "postgres"}
		vals = []any{int64(43), stmt}
		s.applyText(roles, idAt, cols, vals)
		const want = "withheld: this instance's query_text policy is none"
		if got, _ := vals[1].(string); got != want {
			t.Errorf("EXPORTNOINST: red - after new instance under none: query_text's statement leaves as %q, want %q", got, want)
		}
	}
}
