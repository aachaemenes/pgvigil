package repo

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestNamesHeld (PGVIGIL_REPO_DSN, migrated here; skipped without it): the store's membership function
// pgvigil.import_names_held answers, for one instance, whether each name it is given is held under its type - a role = a
// present rolname of role_attributes, a database = a present datname of databases - in order, byte for byte (no case
// folding, no trimming), for THAT instance and THAT type alone; any other type is never held; two lists of different
// lengths are refused. The collector's door: SECURITY DEFINER, EXECUTE to pgvigil_collector, which stands after a
// second apply_roles(), and never to PUBLIC.
func TestNamesHeld(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	red := func(f string, a ...any) { t.Errorf("NAMESHELD: red - "+f, a...) }
	sfx := time.Now().UnixNano() % 1000000000
	var ids []int
	for _, tag := range []string{"a", "b"} {
		id, err := r.EnsureInstance(ctx, fmt.Sprintf("pgv-t-namesheld-%s-%d", tag, sfx), "onprem", "17.0", 170000, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	defer func() {
		bg := context.Background()
		for _, q := range []string{`DELETE FROM pgvigil.role_attributes WHERE instance_id = ANY($1)`,
			`DELETE FROM pgvigil.databases WHERE instance_id = ANY($1)`, `DELETE FROM pgvigil.instances WHERE instance_id = ANY($1)`} {
			if _, err := r.pool.Exec(bg, q, ids); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
	}()
	a, b := ids[0], ids[1]
	role := func(id int, name string, present bool) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, `INSERT INTO pgvigil.role_attributes (instance_id, rolname, snapshot_at, super, inherit, createrole,
			createdb, canlogin, replication, bypassrls, is_present) VALUES ($1, $2, now(), false, true, false, false, true, false, false, $3)`,
			id, name, present); err != nil {
			t.Fatalf("premise - the role %q: %v", name, err)
		}
	}
	database := func(id int, dbid int64, name string, present bool) {
		t.Helper()
		if _, err := r.pool.Exec(ctx, `INSERT INTO pgvigil.databases (instance_id, dbid, datname, snapshot_at, first_seen, is_present)
			VALUES ($1, $2, $3, now(), now(), $4)`, id, dbid, name, present); err != nil {
			t.Fatalf("premise - the database %q: %v", name, err)
		}
	}
	role(a, "app", true)
	role(a, "App Admin", true)
	role(a, "gone", false)
	role(b, "b_only", true)
	database(a, 16384, "shop", true)
	database(a, 16385, "old", false)

	types := []string{"role", "role", "role", "role", "role", "role", "role", "database", "database", "database", "database", "schema", "relation"}
	names := []string{"app", "APP", "app ", "App Admin", "gone", "b_only", "shop", "shop", "Shop", "old", "app", "app", "shop"}
	want := []bool{true, false, false, true, false, false, false, true, false, false, false, false, false}
	got, err := r.NamesHeld(ctx, a, types, names)
	if err != nil {
		red("import_names_held: %v", err)
	} else if fmt.Sprint(got) != fmt.Sprint(want) {
		for i := range want {
			if i >= len(got) || got[i] != want[i] {
				red("instance a, %s %q: held %v, want %v", types[i], names[i], func() any {
					if i < len(got) {
						return got[i]
					}
					return "<no answer>"
				}(), want[i])
			}
		}
	}
	// no trimming either side: a role stored with a trailing space is held as written only ('pad ' asked 'app ' style
	// above is the other side: a name asked with a space that the instance holds without one)
	role(a, "pad ", true)
	if got, err := r.NamesHeld(ctx, a, []string{"role", "role", "role"}, []string{"pad ", "pad", " pad"}); err != nil || fmt.Sprint(got) != "[true false false]" {
		red("instance a, a role stored as %q: held %v (%v), want [true false false] for %q, %q, %q", "pad ", got, err, "pad ", "pad", " pad")
	}
	if got, err := r.NamesHeld(ctx, b, []string{"role", "role"}, []string{"b_only", "app"}); err != nil || fmt.Sprint(got) != "[true false]" {
		red("instance b reads %v %v, want [true false]: another instance's names are never held", got, err)
	}
	if got, err := r.NamesHeld(ctx, a, []string{}, []string{}); err != nil || len(got) != 0 {
		red("an empty list reads %v %v, want an empty answer", got, err)
	}
	if got, err := r.NamesHeld(ctx, a, []string{"role", "role"}, []string{"app"}); err == nil {
		red("two lists of different lengths read %v, want a refusal", got)
	}

	// the door
	var definer bool
	var path string
	if err := r.pool.QueryRow(ctx, `SELECT p.prosecdef, coalesce(array_to_string(p.proconfig, ','), '') FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'pgvigil' AND p.proname = 'import_names_held'`).Scan(&definer, &path); err != nil {
		red("pgvigil.import_names_held is not in the store: %v", err)
		return
	}
	if !definer || path != "search_path=pgvigil, pg_catalog, pg_temp" {
		red("import_names_held: SECURITY DEFINER %v, its settings %q; want true and the pinned search_path", definer, path)
	}
	if _, err := r.pool.Exec(ctx, `SELECT pgvigil.apply_roles()`); err != nil {
		t.Fatalf("premise - a second apply_roles(): %v", err)
	}
	var coll, public bool
	if err := r.pool.QueryRow(ctx, `SELECT has_function_privilege('pgvigil_collector', 'pgvigil.import_names_held(int, text[], text[])', 'EXECUTE'),
		EXISTS (SELECT 1 FROM pg_proc p, aclexplode(coalesce(p.proacl, acldefault('f', p.proowner))) x
		         WHERE p.oid = 'pgvigil.import_names_held(int, text[], text[])'::regprocedure AND x.grantee = 0 AND x.privilege_type = 'EXECUTE')`).Scan(&coll, &public); err != nil {
		t.Fatalf("premise - the grants: %v", err)
	}
	if !coll || public {
		red("after a second apply_roles(): the collector may execute %v (want true), PUBLIC may %v (want false)", coll, public)
	}
	// the reader's rule is failed_login_shown, never this door: apply_roles' collector branch gives the reader nothing
	var reader bool
	if err := r.pool.QueryRow(ctx, `SELECT has_function_privilege('pgvigil_reader', 'pgvigil.import_names_held(int, text[], text[])', 'EXECUTE')`).Scan(&reader); err != nil {
		t.Fatalf("premise - the reader's grant: %v", err)
	}
	if reader {
		red("after a second apply_roles(): the reader may execute the collector's door (want false)")
	}
}
