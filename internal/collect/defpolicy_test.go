package collect

import (
	"strings"
	"testing"
)

// The definitions a schema read and the indexes collection store follow query_text as statement text does: a view's
// query, a column default or generated expression, a check, an index's predicate, a trigger's WHEN, a partition bound
// and a function's settings can each carry a literal. Under none the stored text is fixed words, under normalized its
// literals and numbers become ?, under full nothing changes; the fingerprints (hash, def_hash) are the collector's,
// taken over the whole text before the policy, so a change is still seen and a policy change records none.

const defMark = "Mk7Q2-defmark"

func defObj(kind, def string) Row {
	return Row{"kind": "obj", "object_kind": kind, "identity": "public.x_" + kind, "definition": def,
		"hash": "h-" + kind, "def_hash": "d-" + kind}
}

func TestDefinitionsUnderThePolicy(t *testing.T) {
	defs := map[string]string{
		"view":       "SELECT t.id FROM t WHERE t.region = '" + defMark + "'::text",
		"column":     "text not null default '" + defMark + "'::text",
		"constraint": "CHECK (region <> '" + defMark + "'::text)",
		"index":      "CREATE INDEX x ON public.t USING btree (id) WHERE (region = '" + defMark + "'::text)",
		"trigger":    "CREATE TRIGGER g BEFORE INSERT ON public.t FOR EACH ROW WHEN ((new.region = '" + defMark + "'::text)) EXECUTE FUNCTION f()",
		"table":      "table partition of public.p FOR VALUES IN ('" + defMark + "')",
		// a function's settings as array_to_string prints proconfig: no quotes around a value
		"function": "function (a integer) returns integer language sql volatile cost 100 set search_path=public, app.tag=" + defMark + " body sha256:0123456789abcdef",
	}
	build := func() []Row {
		var rows []Row
		for k, d := range defs {
			rows = append(rows, defObj(k, d))
		}
		rows = append(rows, defObj("sequence", "sequence bigint start 1"))
		return rows
	}

	t.Run("full", func(t *testing.T) {
		rows := build()
		applyTextPolicy(rows, "full")
		for _, r := range rows {
			k := r["object_kind"].(string)
			if want, ok := defs[k]; ok && r["definition"] != want {
				t.Errorf("full changed %s: %v", k, r["definition"])
			}
		}
	})

	t.Run("none", func(t *testing.T) {
		rows := build()
		applyTextPolicy(rows, "none")
		for _, r := range rows {
			k := r["object_kind"].(string)
			d, _ := r["definition"].(string)
			if strings.Contains(d, defMark) {
				t.Errorf("none kept %s's literal: %q", k, d)
			}
			want := "(not kept under query_text none)"
			if k == "table" {
				want = "a partition of a table (not kept under query_text none)"
			}
			if d != want {
				t.Errorf("none: %s's definition %q, want %q", k, d, want)
			}
			if r["hash"] != "h-"+k || r["def_hash"] != "d-"+k {
				t.Errorf("none changed %s's fingerprints: %v %v", k, r["hash"], r["def_hash"])
			}
		}
	})

	t.Run("none: a table that is no partition", func(t *testing.T) {
		rows := []Row{defObj("table", "partitioned table by RANGE (created) with (fillfactor=70)")}
		applyTextPolicy(rows, "none")
		if d := rows[0]["definition"]; d != "(not kept under query_text none)" {
			t.Errorf("a partitioned parent read as a partition: %q", d)
		}
	})

	t.Run("normalized", func(t *testing.T) {
		rows := build()
		applyTextPolicy(rows, "normalized")
		for _, r := range rows {
			k := r["object_kind"].(string)
			d, _ := r["definition"].(string)
			if strings.Contains(d, defMark) {
				t.Errorf("normalized kept %s's literal: %q", k, d)
			}
			if _, seeded := defs[k]; seeded && !strings.Contains(d, "?") {
				t.Errorf("normalized: %s's literal not replaced by ?: %q", k, d)
			}
		}
		for _, r := range rows {
			switch r["object_kind"] {
			case "table":
				// the drop warning's exception reads the words 'partition of' (0058's findings view, the Schema tab)
				if d := r["definition"].(string); !strings.Contains(" "+d, " partition of ") {
					t.Errorf("normalized lost 'partition of': %q", d)
				}
			case "function":
				// the body's fingerprint is the collector's own text, kept as it is (its digits are no literal); the
				// settings' values are unquoted, so the clause says they are not kept instead of a ? per value
				d := r["definition"].(string)
				if !strings.HasSuffix(d, " body sha256:0123456789abcdef") {
					t.Errorf("normalized changed the body's fingerprint: %q", d)
				}
				if !strings.Contains(d, " set (the values are not kept under query_text normalized) body") {
					t.Errorf("normalized: the settings clause %q", d)
				}
			}
		}
	})

	t.Run("normalized: a cut definition keeps its cut words", func(t *testing.T) {
		rows := []Row{defObj("view", "SELECT '"+defMark+"' ... (cut at 20000 characters)")}
		applyTextPolicy(rows, "normalized")
		if d := rows[0]["definition"].(string); strings.Contains(d, defMark) || !strings.HasSuffix(d, " ... (cut at 20000 characters)") {
			t.Errorf("a cut definition under normalized: %q", d)
		}
	})

	t.Run("a row of another collection with a definition key is not touched", func(t *testing.T) {
		rows := []Row{{"kind": "custom", "definition": "WHERE x = '" + defMark + "'"}}
		applyTextPolicy(rows, "none")
		if rows[0]["definition"] != "WHERE x = '"+defMark+"'" {
			t.Errorf("a row with no def_hash was masked: %v", rows[0]["definition"])
		}
	})
}

// A definition the server prints can hold a line break: an argument's default (a string literal is printed byte for
// byte), a setting's value, an identifier. The settings clause and the partition words are found across them.
func TestDefinitionsWithALineBreak(t *testing.T) {
	for _, c := range []struct{ name, kind, def string }{
		{"a default holding a line break", "function",
			"function (sep text DEFAULT '\n'::text) returns integer language sql volatile cost 100 set app.tag=" + defMark + " body sha256:0123456789abcdef"},
		{"a setting's value holding a line break", "function",
			"function () returns integer language sql volatile set app.tag=a\n" + defMark + " body sha256:0123456789abcdef"},
	} {
		rows := []Row{defObj(c.kind, c.def)}
		applyTextPolicy(rows, "normalized")
		if d, _ := rows[0]["definition"].(string); strings.Contains(d, defMark) {
			t.Errorf("%s: normalized kept the setting's value: %q", c.name, d)
		}
	}
	// the settings clause's own words inside an argument's default are none: the signature after them stays
	words := []Row{defObj("function", "function (x text DEFAULT 'a volatile set b'::text) returns void language sql volatile set app.tag="+defMark)}
	applyTextPolicy(words, "normalized")
	if d := words[0]["definition"]; d != "function (x text DEFAULT ?::text) returns void language sql volatile set "+settingsNotKept {
		t.Errorf("a default that holds the clause's words: normalized gave %q", d)
	}
	rows := []Row{defObj("table", "table partition of public.\"p\nq\" FOR VALUES IN ('"+defMark+"')")}
	applyTextPolicy(rows, "none")
	if d := rows[0]["definition"]; d != "a partition of a table (not kept under query_text none)" {
		t.Errorf("a partition whose parent's name holds a line break lost its 'partition of' words: %q", d)
	}
}

func TestIndexTextsUnderThePolicy(t *testing.T) {
	def := "CREATE INDEX ix ON public.t USING btree (region) WHERE (region = '" + defMark + "'::text)"
	undo := "CREATE INDEX CONCURRENTLY ix ON public.t USING btree (region) WHERE (region = '" + defMark + "'::text);"
	build := func() []Row {
		return []Row{
			{"kind": "inv", "index_name": "ix", "columns": "(region) WHERE (region = '" + defMark + "'::text)", "index_def": def},
			{"kind": "unused", "index_name": "ix", "index_def": def, "covered_by": "iy", "covered_by_def": def,
				"undo_sql": undo, "drop_sql": "DROP INDEX CONCURRENTLY public.ix;"},
			{"kind": "unused", "index_name": "plain", "index_def": "CREATE INDEX plain ON public.t USING btree (id)",
				"undo_sql": "CREATE INDEX CONCURRENTLY plain ON public.t USING btree (id);", "drop_sql": "DROP INDEX CONCURRENTLY public.plain;"},
		}
	}
	keys := []string{"columns", "index_def", "covered_by_def", "undo_sql"}

	t.Run("none", func(t *testing.T) {
		rows := build()
		applyTextPolicy(rows, "none")
		for _, r := range rows {
			for _, k := range keys {
				if v, ok := r[k]; ok && v != "(not kept under query_text none)" {
					t.Errorf("none: %s's %s %q", r["index_name"], k, v)
				}
			}
			if r["index_name"] == "ix" && r["kind"] == "unused" && r["drop_sql"] != "DROP INDEX CONCURRENTLY public.ix;" {
				t.Errorf("none changed the drop script (names only): %v", r["drop_sql"])
			}
		}
	})

	t.Run("normalized", func(t *testing.T) {
		rows := build()
		applyTextPolicy(rows, "normalized")
		for _, r := range rows {
			for _, k := range keys {
				if s, ok := r[k].(string); ok && strings.Contains(s, defMark) {
					t.Errorf("normalized kept %s's literal in %s: %q", r["index_name"], k, s)
				}
			}
		}
		// a script that held a value is no script once its value is ?: it says so; one with none runs as it was
		if u := rows[1]["undo_sql"]; u != "(not kept under query_text normalized: the script holds a value)" {
			t.Errorf("normalized: the undo script with a value %q", u)
		}
		if u := rows[2]["undo_sql"]; u != "CREATE INDEX CONCURRENTLY plain ON public.t USING btree (id);" {
			t.Errorf("normalized changed an undo script with no value: %q", u)
		}
		if d := rows[1]["index_def"].(string); !strings.Contains(d, "?") {
			t.Errorf("normalized: the definition's literal not replaced by ?: %q", d)
		}
	})
}
