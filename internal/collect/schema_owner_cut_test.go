package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// TestSchemaOwnerAndCutBesideTheMask (PGVIGIL_REPO_DSN): two objects stored by v0.3.0's read, then migrate's rewrite,
// then one schema read as v0.3.2's collector makes it under mask_settings on, through the schema import:
//   - a function whose body sets a covered setting and whose owner changed in that same read writes ONE history row,
//     its owner's - no 'definition' row for the mask alone;
//   - a view whose definition sets a covered setting past the stored definition's cut (schemaMaxDef) writes no row:
//     the stored text does not change, and the mask alone is no change.
func TestSchemaOwnerAndCutBesideTheMask(t *testing.T) {
	ctx, r, conn, id := storeForRows(t, "schema-owner-cut")
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.schema_changes WHERE instance_id = $1`, id)
	})
	at := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	longView := "CREATE VIEW public.v AS SELECT " + strings.Repeat("1 AS c, ", schemaMaxDef/8+200) +
		"set_config('app.api_token', 'pgvcut1', false) AS s"
	objs := func(owner string) []Row {
		return []Row{
			{"kind": "obj", "dbid": int64(1), "datname": "app", "object_kind": "function", "identity": "public.f()",
				"schema_name": "public", "object_name": "f", "definition": "CREATE FUNCTION public.f() RETURNS void LANGUAGE plpgsql",
				"owner": owner, "acl": "", "body": "BEGIN PERFORM set_config('app.api_token', 'pgvown1', false); END"},
			{"kind": "obj", "dbid": int64(1), "datname": "app", "object_kind": "view", "identity": "public.v",
				"schema_name": "public", "object_name": "v", "definition": longView, "owner": "app", "acl": ""},
		}
	}
	read := func(when time.Time, mask bool, owner string) {
		t.Helper()
		o := objs(owner)
		if mask {
			schemaMaskTexts(o, true)
		}
		schemaFinish(o)
		rows := append([]Row{{"kind": "db", "dbid": int64(1), "datname": "app", "read_at": when, "objects": len(o)}}, o...)
		if err := r.Import(ctx, id, "schema", when, append(rows, Row{"kind": "end"})); err != nil {
			t.Fatal(err)
		}
	}
	read(at, false, "app") // v0.3.0's read: the baseline over the raw texts
	if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"}); err != nil {
		t.Fatal(err)
	}
	read(at.Add(time.Hour), true, "app2")
	rs, err := conn.Query(ctx, `SELECT identity, attribute, coalesce(before, ''), coalesce(after, '')
	  FROM pgvigil.schema_changes WHERE instance_id = $1 ORDER BY identity, attribute`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var got []string
	for rs.Next() {
		var ident, attr, before, after string
		if err := rs.Scan(&ident, &attr, &before, &after); err != nil {
			t.Fatal(err)
		}
		got = append(got, ident+" "+attr)
		if attr == "definition" && before == after {
			t.Errorf("OWNERCUT: red - %s: a 'definition' row whose before and after texts are equal", ident)
		}
	}
	if len(got) != 1 || got[0] != "public.f() owner" {
		t.Errorf("OWNERCUT: red - the read wrote %v, want only [public.f() owner]", got)
	}
}
