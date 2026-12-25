package collect

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// defPassSecret is the value planted in every definition of this file.
const defPassSecret = "pgvdefpw7"

// defPassObjects are one database's objects as the server's read returns them (g: a password in a function's SET clause, which
// stands with no quotes): a view that opens a connection with a
// password in its text, a column whose default is one, a function with one in an argument's default and a plain body, and
// a view that holds none but names ALTER ROLE and, later, a password in its own words (pgvigil's role_findings: the
// statement mask's bare-word rule took its text from there to its end).
func defPassObjects(extra string) []Row {
	o := func(kind, identity, def string) Row {
		return Row{"kind": "obj", "dbid": int64(1), "datname": "app", "object_kind": kind, "identity": identity, "schema_name": "public",
			"object_name": strings.TrimPrefix(identity, "public."), "definition": def, "owner": "app", "acl": ""}
	}
	f := o("function", "public.f(text)", "function (p text DEFAULT 'host=h password="+defPassSecret+" dbname=d'::text) returns void language plpgsql volatile")
	f["body"] = "BEGIN PERFORM 1;" + extra + " END"
	g := o("function", "public.g()", "function () returns void language sql volatile cost 100 set search_path=app, app.dsn=host=h password="+defPassSecret+" dbname=d")
	g["body"] = "SELECT 1"
	return []Row{
		o("view", "public.v", " SELECT r.id\n   FROM dblink('host=h user=u password="+defPassSecret+" dbname=d'::text, 'SELECT 1'::text) r(id integer)"+extra+";"),
		o("column", "public.t.c", "text not null default 'postgres://u:"+defPassSecret+"@h/d'::text"),
		f,
		o("view", "public.advice", defPassAdvice),
		g,
	}
}

const defPassAdvice = " SELECT 'ALTER ROLE '::text || w.rolname || ' NOLOGIN'::text AS fix,\n    (w.rolname || ' is admitted only by password ('::text) || " +
	"array_to_string(w.methods, ', '::text) || ') and its password expired '::text || w.valid_until AS message\n   FROM w\n  WHERE w.valid_until < now();"

// TestSchemaReadMasksADefinitionsPassword: the read hides a password in a definition whatever mask_settings says, keeps
// the text around it, and leaves a view that only names one as it is; no hash is made from the value.
func TestSchemaReadMasksADefinitionsPassword(t *testing.T) {
	for _, settings := range []bool{true, false} {
		objs := defPassObjects("")
		schemaMaskTexts(objs, settings)
		schemaFinish(objs)
		for i, o := range objs {
			def, _ := o["definition"].(string)
			if strings.Contains(def, defPassSecret) {
				t.Errorf("DEFPASS settings %v: red - %v stores its password: %q", settings, o["identity"], def)
			}
			if _, has := o["unmasked_hash"]; has != (i != 3) {
				t.Errorf("DEFPASS settings %v: red - %v sends earlier hashes: %v, want %v", settings, o["identity"], has, i != 3)
			}
			if _, left := o[schemaDefWas]; left {
				t.Errorf("DEFPASS: red - %v carries its earlier forms out of the read", o["identity"])
			}
		}
		for i, keep := range []string{"r(id integer)", "'::text", "language plpgsql volatile body sha256:"} {
			if def, _ := objs[i]["definition"].(string); !strings.Contains(def, keep) {
				t.Errorf("DEFPASS settings %v: red - %v lost the text after its password: %q", settings, objs[i]["identity"], def)
			}
		}
		if objs[3]["definition"] != defPassAdvice {
			t.Errorf("DEFPASS settings %v: red - a view with no password changed: %q", settings, objs[3]["definition"])
		}
	}
}

// TestSchemaReadAfterThePasswordPass (PGVIGIL_REPO_DSN): the objects above as a release before the mask stored them (their
// text and their hashes as read), under query_text none's form and full's (a body's text after its hash), then
//   - migrate's password pass and the settings rewrite: every password gone, the advice view and its hashes as they were,
//     and each row exactly the row the next read stores;
//   - or no pass (a store v0.3.2 made: its record says the pass is done, its read kept a definition's password);
//
// and in both the next read writes 0 history rows, no table of the schema read holds the password after it, and a real
// change still writes its rows.
func TestSchemaReadAfterThePasswordPass(t *testing.T) {
	ctx, r, conn, id := storeForRows(t, "schema-defpass")
	wipe := func() {
		for _, tb := range []string{"schema_changes", "schema_objects", "schema_databases"} {
			_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.`+tb+` WHERE instance_id = $1`, id)
		}
	}
	t.Cleanup(wipe)
	at := time.Now().UTC().Add(-6 * time.Hour).Truncate(time.Second)
	list := func(sql string) (out []string) {
		t.Helper()
		rows, err := conn.Query(ctx, sql, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const stored = `SELECT identity || E'\x1f' || definition || E'\x1f' || hash || E'\x1f' || def_hash FROM pgvigil.schema_objects WHERE instance_id = $1 ORDER BY identity`
	const changes = `SELECT identity || ' ' || change || ' ' || coalesce(attribute, '') FROM pgvigil.schema_changes WHERE instance_id = $1 ORDER BY 1`
	for _, mode := range []string{"none", "full"} { // the hashed form alone, and with a body's text after it
		for _, settings := range []bool{true, false} {
			for _, pass := range []bool{true, false} {
				wipe()
				read := func(when time.Time, mask bool, extra string) {
					t.Helper()
					objs := defPassObjects(extra)
					if mask {
						schemaMaskTexts(objs, settings)
					}
					schemaFinishMode(objs, mode)
					rows := append([]Row{{"kind": "db", "dbid": int64(1), "datname": "app", "read_at": when, "objects": len(objs)}}, objs...)
					if err := r.Import(ctx, id, "schema", when, append(rows, Row{"kind": "end"})); err != nil {
						t.Fatal(err)
					}
				}
				read(at, false, "")
				before := list(stored)
				var passed []string
				if pass {
					if _, err := PasswordPass(ctx, conn, id, nil); err != nil {
						t.Fatal(err)
					}
					passed = list(stored)
					if n := strings.Count(strings.Join(passed, "\n"), defPassSecret); n != 0 {
						t.Errorf("DEFPASS %s: red - %d passwords stand after the pass", mode, n)
					}
					advice := func(rows []string) string {
						return rows[slices.IndexFunc(rows, func(s string) bool { return strings.HasPrefix(s, "public.advice") })]
					}
					if advice(passed) != advice(before) {
						t.Errorf("DEFPASS %s: red - the pass changed a view with no password: %q", mode, advice(passed))
					}
				}
				read(at.Add(time.Hour), true, "")
				after := list(stored)
				if pass && !slices.Equal(passed, after) {
					t.Errorf("DEFPASS %s settings %v: red - the pass's rows are not the next read's:\n%q\n%q", mode, settings, passed, after)
				}
				if got := list(changes); len(got) != 0 {
					t.Errorf("DEFPASS %s settings %v pass %v: red - the next read recorded %q, want none", mode, settings, pass, got)
				}
				if left := list(`SELECT row_to_json(o)::text FROM pgvigil.schema_objects o WHERE o.instance_id = $1
				   UNION ALL SELECT row_to_json(c)::text FROM pgvigil.schema_changes c WHERE c.instance_id = $1`); strings.Contains(strings.Join(left, "\n"), defPassSecret) {
					t.Errorf("DEFPASS %s settings %v pass %v: red - the password stands after the read", mode, settings, pass)
				}
				read(at.Add(2*time.Hour), true, " /* 2 */")
				if got, want := list(changes), []string{"public.f(text) changed definition", "public.v changed definition"}; !slices.Equal(got, want) {
					t.Errorf("DEFPASS %s settings %v pass %v: red - a real change recorded %q, want %q", mode, settings, pass, got, want)
				}
			}
		}
	}
}

// TestIndexReadMasksAKey: under full an index's definitions lose the key of an encryption call and keep the rest, its undo
// script is not kept, and an index that holds no value stays as the server printed it.
func TestIndexReadMasksAKey(t *testing.T) {
	const plain = "CREATE INDEX users_password_hash_idx ON public.users USING btree (lower(password_hash)) WHERE (state = 'open'::text)"
	held := "CREATE INDEX t_enc ON public.t USING hash (pgp_sym_encrypt(ssn, '" + defPassSecret + "'::text)) WHERE (kind = 7)"
	rows := []Row{
		{"index_def": held, "covered_by_def": nil, "undo_sql": held + ";", "columns": "pgp_sym_encrypt(ssn, '" + defPassSecret + "'::text)"},
		{"index_def": plain, "undo_sql": plain + ";", "columns": "lower(password_hash)"},
	}
	applyTextPolicy(rows, "full")
	for k, v := range rows[0] {
		if s, _ := v.(string); strings.Contains(s, defPassSecret) {
			t.Errorf("INDEXPASS: red - %s stores the key: %q", k, s)
		}
	}
	if s, _ := rows[0]["index_def"].(string); !strings.HasPrefix(s, "CREATE INDEX t_enc ON public.t USING hash (pgp_sym_encrypt(ssn, ") || !strings.HasSuffix(s, "WHERE (kind = 7)") {
		t.Errorf("INDEXPASS: red - the definition lost its text: %q", s)
	}
	if rows[0]["undo_sql"] != undoScriptSecret {
		t.Errorf("INDEXPASS: red - the undo script stands without its key: %q", rows[0]["undo_sql"])
	}
	if rows[1]["index_def"] != plain || rows[1]["undo_sql"] != plain+";" || rows[1]["columns"] != "lower(password_hash)" {
		t.Errorf("INDEXPASS: red - an index with no value changed: %v", rows[1])
	}
}

// TestDefinitionUnderNormalized: a definition whose password ends its literal, then another literal: under normalized both
// are gone (a mark in the first one's place, read by the normalizer, left the second readable).
func TestDefinitionUnderNormalized(t *testing.T) {
	for _, def := range []string{
		" SELECT dblink_connect('host=h password=" + defPassSecret + "'::text), 'pgvnext8'::text AS note;",
		" SELECT 'ALTER ROLE r PASSWORD ''" + defPassSecret + "'''::text, 'pgvnext8'::text AS note;",
	} {
		objs := []Row{{"kind": "obj", "object_kind": "view", "identity": "public.v", "definition": def, "owner": "o", "acl": ""}}
		schemaMaskTexts(objs, true)
		schemaFinishMode(objs, "normalized")
		applyTextPolicy(objs, "normalized")
		got, _ := objs[0]["definition"].(string)
		if strings.Contains(got, "pgvnext8") || strings.Contains(got, defPassSecret) || !strings.HasSuffix(got, "AS note;") {
			t.Errorf("DEFNORM: red - %q is stored as %q", def, got)
		}
	}
	const typed = `SELECT "password=pw1" AS a, 'pgvnext8' FROM "users"`
	if got := AuditStatement(typed, "normalized", true); strings.Contains(got, "pgvnext8") {
		t.Errorf("DEFNORM: red - the audit row under normalized keeps a literal: %q", got)
	}
}

// TestDefinitionPasswordForms: every form of the password mask's table that plants a value, as the server prints it inside a
// view's literal (its quotes doubled; E” and doubled backslashes where it holds one), and two whose quote is escaped.
func TestDefinitionPasswordForms(t *testing.T) {
	forms := append(pwdForms(),
		pwdForm{name: "an E'' value with an escaped quote", text: `ALTER ROLE r PASSWORD E'foo\'` + defPassSecret + `'`, secret: defPassSecret},
		pwdForm{name: "an E'' value with an escaped backslash", text: `ALTER ROLE r PASSWORD E'foo\\' || 'x' -- ` + "\n", secret: `foo\\`})
	n, red := 0, 0
	for _, f := range forms {
		if f.secret == "" {
			continue
		}
		n++
		lit := "'" + strings.ReplaceAll(f.text, "'", "''") + "'"
		if strings.Contains(f.text, `\`) {
			lit = "E'" + strings.NewReplacer(`\`, `\\`, "'", "''").Replace(f.text) + "'"
		}
		def := " SELECT " + lit + "::text AS s,\n    t.id\n   FROM t;"
		got := maskDefinitionPasswords(def)
		if strings.Contains(got, f.secret) {
			red++
			t.Errorf("DEFFORMS: red - %s: %q keeps its value: %q", f.name, def, got)
		}
		if !strings.HasPrefix(got, " SELECT ") || !strings.HasSuffix(got, "::text AS s,\n    t.id\n   FROM t;") {
			t.Errorf("DEFFORMS: red - %s: the text around the literal is gone: %q", f.name, got)
		}
		if again := maskDefinitionPasswords(got); again != got {
			t.Errorf("DEFFORMS: red - %s: a second pass changes it: %q to %q", f.name, got, again)
		}
	}
	t.Logf("DEFFORMS %d forms, %d readable", n, red)
}

// TestDefinitionPass (PGVIGIL_REPO_DSN): the definitions' own pass over a store whose password pass is recorded done: a
// password gone from a schema change's two texts, an object no longer present and an index's texts, the text around it
// kept, a second run 0 rows.
func TestDefinitionPass(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "schema-defonly")
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	def := " SELECT dblink('host=h password=" + defPassSecret + " dbname=d'::text);"
	idx := "CREATE INDEX i ON public.t USING hash (pgp_sym_encrypt(ssn, '" + defPassSecret + "'::text))"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO pgvigil.schema_changes (instance_id, snapshot_at, dbid, kind, identity, change, attribute, before, after)
		   VALUES ($1, $2, 1, 'view', 'public.v', 'changed', 'definition', $3, $3)`, []any{id, time.Now().UTC(), def}},
		{`INSERT INTO pgvigil.schema_objects (instance_id, dbid, kind, identity, hash, def_hash, first_seen, snapshot_at, definition, is_present)
		   VALUES ($1, 1, 'view', 'public.v', 'h', 'd', $2, $2, $3, false)`, []any{id, at, def}},
		{`INSERT INTO pgvigil.index_inventory (instance_id, dbid, indexrelid, datname, schema_name, table_name, index_name, index_def, first_seen, snapshot_at)
		   VALUES ($1, 1, 1, 'app', 'public', 't', 'i', $2, $3, $3)`, []any{id, idx, at}},
		{`INSERT INTO pgvigil.index_state (instance_id, dbid, indexrelid, problem, datname, index_def, undo_sql, first_seen, snapshot_at)
		   VALUES ($1, 1, 1, 'unused', 'app', $2::text, $2::text || ';', $3, $3)`, []any{id, idx, at}},
	} {
		if _, err := conn.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("DEFONLY: the plant (%.60s): %v", q.sql, err)
		}
	}
	t.Cleanup(func() {
		for _, tb := range []string{"schema_changes", "schema_objects", "index_inventory", "index_state"} {
			_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.`+tb+` WHERE instance_id = $1`, id)
		}
	})
	n, err := DefinitionPass(ctx, conn, id, nil)
	if err != nil || n != 5 { // the index_state row once for its definition, once for its script
		t.Fatalf("DEFONLY: red - %d rows, %v; want 5", n, err)
	}
	var undo string
	if err := conn.QueryRow(ctx, `SELECT undo_sql FROM pgvigil.index_state WHERE instance_id = $1`, id).Scan(&undo); err != nil || undo != undoScriptSecret {
		t.Errorf("DEFONLY: red - the undo script of an index that holds a key is %q, %v", undo, err)
	}
	var held, kept int
	if err := conn.QueryRow(ctx, `WITH x AS (SELECT before || after AS s FROM pgvigil.schema_changes WHERE instance_id = $1
	   UNION ALL SELECT definition FROM pgvigil.schema_objects WHERE instance_id = $1 UNION ALL SELECT index_def FROM pgvigil.index_inventory WHERE instance_id = $1)
	 SELECT count(*) FILTER (WHERE strpos(s, $2) > 0), count(*) FILTER (WHERE s LIKE '%dbname=d%' OR s LIKE '%USING hash%') FROM x`, id, defPassSecret).Scan(&held, &kept); err != nil {
		t.Fatal(err)
	}
	if held != 0 || kept != 3 {
		t.Errorf("DEFONLY: red - %d texts hold the password, %d kept the text around it; want 0 and 3", held, kept)
	}
	if n, err := DefinitionPass(ctx, conn, id, nil); err != nil || n != 0 {
		t.Errorf("DEFONLY: red - a second pass changed %d rows, %v", n, err)
	}
}
