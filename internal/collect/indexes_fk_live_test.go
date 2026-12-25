package collect

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestRedundantSupportsFKLive: on the server PGVIGIL_FK_DSN names (a superuser's keyword string on a server of the
// run's own), a throwaway database with redundant index pairs, read by the indexes collection's own redundant-index
// query under its own search_path (pg_catalog). A redundant index 'may serve a foreign key' when an enforced foreign
// key of the index's OWN table has its columns as the index's leading key columns, in any order, and the index is
// neither partial nor has any expression column - a DELETE or a key UPDATE on the referenced table scans the
// referencing table, and the referenced side always has its own unique index.
//
// Wanted marked: s1.orders' (cust) - its table's key on cust; s1.lines' (b, a) - a key on (a, b); a partition's own
// (cust), the key cloned to the partition from its partitioned table. Wanted not marked: the same pair on s2.orders,
// a table of the same name with no key; the referenced table s1.customers' redundant (name) and (region), the second
// an int column as the referencing tables' indexes are; s1.orders2's partial (cust); s1.wide's (a) under a key on
// (a, b); s1.nonlead's (c, a) under a key on (a); s1.incl's (a) INCLUDE (b) under a key on (a, b), b only included;
// s1.notes' (cust, lower(note)) under a key on cust, an expression column after the key's column; and, on PostgreSQL
// 18 and later, s1.ne's (cust) under a key declared NOT ENFORCED, which the server never checks.
//
// Then each mutant: one rule of the query changed, the query read again, and the one row the mutant names must
// read the other way - a row that a looser query also passes would prove nothing.
func TestRedundantSupportsFKLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_FK_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_FK_DSN not set: nothing of this test ran")
	}
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("PGVIGIL_FK_DSN: %v", err)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	db := "pfk_" + hex.EncodeToString(b)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel) // registered first, so it runs after the teardown below
	exec := func(on string, stmts ...string) {
		t.Helper()
		cfg := admin.Copy()
		if on != "" {
			cfg.Database = on
		}
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatalf("the lab's admin connect: %v", err)
		}
		defer func() { _ = conn.Close(ctx) }()
		for _, s := range stmts {
			if _, err := conn.Exec(ctx, s); err != nil {
				t.Fatalf("the lab: %s: %v", s, err)
			}
		}
	}
	var ver int
	func() {
		conn, err := pgx.ConnectConfig(ctx, admin)
		if err != nil {
			t.Fatalf("the lab's admin connect: %v", err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if err := conn.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&ver); err != nil {
			t.Fatalf("server_version_num: %v", err)
		}
	}()
	t.Logf("server_version_num %d", ver)
	exec("", `CREATE DATABASE `+db)
	t.Cleanup(func() { exec("", fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, db)) })
	exec(db, `CREATE SCHEMA s1`, `CREATE SCHEMA s2`,
		`CREATE TABLE s1.customers (id int PRIMARY KEY, name text NOT NULL, region int NOT NULL)`,
		`CREATE TABLE s1.orders (id int PRIMARY KEY, cust int NOT NULL REFERENCES s1.customers (id), created int NOT NULL)`,
		`CREATE TABLE s2.orders (id int PRIMARY KEY, cust int NOT NULL, created int NOT NULL)`,
		`CREATE TABLE s1.orders2 (id int PRIMARY KEY, cust int NOT NULL REFERENCES s1.customers (id), created int NOT NULL)`,
		`CREATE TABLE s1.pairs (a int NOT NULL, b int NOT NULL, PRIMARY KEY (a, b))`,
		`CREATE TABLE s1.lines (id int PRIMARY KEY, a int NOT NULL, b int NOT NULL, c int NOT NULL, FOREIGN KEY (a, b) REFERENCES s1.pairs (a, b))`,
		`CREATE TABLE s1.wide (id int PRIMARY KEY, a int NOT NULL, b int NOT NULL, c int NOT NULL, FOREIGN KEY (a, b) REFERENCES s1.pairs (a, b))`,
		`CREATE TABLE s1.nonlead (id int PRIMARY KEY, a int NOT NULL REFERENCES s1.customers (id), b int NOT NULL, c int NOT NULL)`,
		`CREATE TABLE s1.incl (id int PRIMARY KEY, a int NOT NULL, b int NOT NULL, FOREIGN KEY (a, b) REFERENCES s1.pairs (a, b))`,
		`CREATE TABLE s1.notes (id int PRIMARY KEY, cust int NOT NULL REFERENCES s1.customers (id), note text NOT NULL, created int NOT NULL)`,
		`CREATE TABLE s1.parted (id int NOT NULL, cust int NOT NULL REFERENCES s1.customers (id), created int NOT NULL) PARTITION BY RANGE (id)`,
		`CREATE TABLE s1.parted_p1 PARTITION OF s1.parted FOR VALUES FROM (0) TO (100000)`,
		`INSERT INTO s1.customers SELECT g, 'n' || g, g % 7 FROM generate_series(1, 3000) g`,
		`INSERT INTO s1.orders SELECT g, 1 + g % 3000, g FROM generate_series(1, 3000) g`,
		`INSERT INTO s2.orders SELECT g, 1 + g % 3000, g FROM generate_series(1, 3000) g`,
		`INSERT INTO s1.orders2 SELECT g, 1 + g % 3000, g FROM generate_series(1, 3000) g`,
		`INSERT INTO s1.pairs SELECT g, g FROM generate_series(1, 3000) g`,
		`INSERT INTO s1.lines SELECT g, g, g, g FROM generate_series(1, 3000) g`,
		`INSERT INTO s1.wide SELECT g, g, g, g FROM generate_series(1, 3000) g`,
		`INSERT INTO s1.nonlead SELECT g, 1 + g % 3000, g, g % 50 FROM generate_series(1, 3000) g`,
		`INSERT INTO s1.incl SELECT g, g, g FROM generate_series(1, 3000) g`,
		`INSERT INTO s1.notes SELECT g, 1 + g % 3000, 'Note ' || g, g FROM generate_series(1, 3000) g`,
		`INSERT INTO s1.parted SELECT g, 1 + g % 3000, g FROM generate_series(1, 3000) g`,
		`CREATE INDEX fk_s1_cust ON s1.orders (cust)`, `CREATE INDEX fk_s1_cust_created ON s1.orders (cust, created)`,
		`CREATE INDEX fk_s2_cust ON s2.orders (cust)`, `CREATE INDEX fk_s2_cust_created ON s2.orders (cust, created)`,
		`CREATE INDEX fk_lines_ba ON s1.lines (b, a)`, `CREATE INDEX fk_lines_bac ON s1.lines (b, a, c)`,
		`CREATE INDEX fk_cust_name ON s1.customers (name)`, `CREATE INDEX fk_cust_name_region ON s1.customers (name, region)`,
		`CREATE INDEX fk_cust_region ON s1.customers (region)`, `CREATE INDEX fk_cust_region_name ON s1.customers (region, name)`,
		`CREATE INDEX fk_o2_cust ON s1.orders2 (cust) WHERE cust > 0`, `CREATE INDEX fk_o2_cust_created ON s1.orders2 (cust, created) WHERE cust > 0`,
		`CREATE INDEX fk_wide_a ON s1.wide (a)`, `CREATE INDEX fk_wide_ac ON s1.wide (a, c)`,
		`CREATE INDEX fk_nonlead_ca ON s1.nonlead (c, a)`, `CREATE INDEX fk_nonlead_cab ON s1.nonlead (c, a, b)`,
		`CREATE INDEX fk_incl_a ON s1.incl (a) INCLUDE (b)`, `CREATE INDEX fk_incl_ab ON s1.incl (a, b)`,
		`CREATE INDEX fk_notes_cust ON s1.notes (cust, lower(note))`, `CREATE INDEX fk_notes_cust_created ON s1.notes (cust, lower(note), created)`,
		`CREATE INDEX fk_part_cust ON s1.parted_p1 (cust)`, `CREATE INDEX fk_part_cust_created ON s1.parted_p1 (cust, created)`)
	want := map[string]bool{
		"s1.fk_s1_cust": true, "s2.fk_s2_cust": false, "s1.fk_lines_ba": true, "s1.fk_part_cust": true,
		"s1.fk_cust_name": false, "s1.fk_cust_region": false, "s1.fk_o2_cust": false, "s1.fk_wide_a": false,
		"s1.fk_nonlead_ca": false, "s1.fk_incl_a": false, "s1.fk_notes_cust": false,
	}
	if ver >= 180000 {
		exec(db, `CREATE TABLE s1.ne (id int PRIMARY KEY, cust int NOT NULL, created int NOT NULL, FOREIGN KEY (cust) REFERENCES s1.customers (id) NOT ENFORCED)`,
			`INSERT INTO s1.ne SELECT g, 1 + g % 3000, g FROM generate_series(1, 3000) g`,
			`CREATE INDEX fk_ne_cust ON s1.ne (cust)`, `CREATE INDEX fk_ne_cust_created ON s1.ne (cust, created)`)
		want["s1.fk_ne_cust"] = false
	} else {
		t.Logf("s1.fk_ne_cust: not made on PostgreSQL %d (a key NOT ENFORCED came in 18)", ver)
	}
	exec(db, `VACUUM ANALYZE`)

	cfg := admin.Copy()
	cfg.Database = db
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, `SET search_path = pg_catalog`); err != nil { // as the indexes collection reads
		t.Fatalf("search_path: %v", err)
	}
	read := func(query string, log bool) map[string]any {
		t.Helper()
		r, err := conn.Query(ctx, query)
		if err != nil {
			t.Fatalf("the redundant-index query: %v", err)
		}
		rows, err := rowsToMaps(r)
		if err != nil {
			t.Fatalf("its rows: %v", err)
		}
		got := map[string]any{}
		for _, row := range rows {
			got[fmt.Sprint(row["schema_name"])+"."+fmt.Sprint(row["index_name"])] = row["supports_fk"]
			if log {
				t.Logf("redundant %s.%s (%v): supports_fk %v, covered by %v", row["schema_name"], row["index_name"], row["problem"], row["supports_fk"], row["covered_by"])
			}
		}
		return got
	}
	got := read(indexesRedundantSQL, true)
	for name, w := range want {
		v, ok := got[name]
		switch {
		case !ok:
			t.Errorf("%s: not read as redundant - the fixture does not reach its case", name)
		case v != w:
			t.Errorf("%s: supports_fk %v, want %v", name, v, w)
		}
	}

	for _, m := range fkMutants() {
		w, ok := want[m.target]
		if !ok {
			t.Logf("mutant %q: its row %s is not made on PostgreSQL %d", m.name, m.target, ver)
			continue
		}
		mq, err := m.apply(indexesRedundantSQL)
		if err != nil {
			t.Errorf("mutant %q did not apply: %v", m.name, err)
			continue
		}
		v, ok := read(mq, false)[m.target]
		switch {
		case !ok:
			t.Errorf("mutant %q: %s not read as redundant", m.name, m.target)
		case v == w:
			t.Errorf("mutant %q: %s still reads supports_fk %v - its row cannot fail on that rule", m.name, m.target, v)
		default:
			t.Logf("mutant %q: %s reads supports_fk %v against the wanted %v - its row fails on it", m.name, m.target, v, w)
		}
	}
}

// fkMutant changes one rule of the redundant-index query's supports_fk; target is the row that must then read
// the other way.
type fkMutant struct {
	name, target string
	apply        func(q string) (string, error)
}

// fkReplaceOnce returns q with old replaced by repl, or an error when old does not stand in q exactly once.
func fkReplaceOnce(q, old, repl string) (string, error) {
	if n := strings.Count(q, old); n != 1 {
		return "", fmt.Errorf("%q stands %d times in the query, not once", old, n)
	}
	return strings.Replace(q, old, repl, 1), nil
}

func fkMutants() []fkMutant {
	const (
		guard = "and ix.indnkeyatts >= cardinality(cn.conkey)"
		cmp   = "and (select array_agg(ix.indkey[p] order by ix.indkey[p]) from generate_series(0, cardinality(cn.conkey) - 1) p)\n" +
			"             = (select array_agg(k order by k) from unnest(cn.conkey) k)"
		shape = "and ix.indpred is null and ix.indexprs is null"
		join  = "join pg_constraint cn on cn.conrelid = ix.indrelid and cn.contype = 'f'"
		enf   = "and coalesce((to_jsonb(cn) ->> 'conenforced')::boolean, true)"
	)
	one := func(old, repl string) func(string) (string, error) {
		return func(q string) (string, error) { return fkReplaceOnce(q, old, repl) }
	}
	return []fkMutant{
		{"the first column alone", "s1.fk_wide_a", func(q string) (string, error) {
			q, err := fkReplaceOnce(q, guard, "")
			if err != nil {
				return "", err
			}
			return fkReplaceOnce(q, cmp, "and ix.indkey[0] = any(cn.conkey)")
		}},
		{"the key's columns anywhere in the index", "s1.fk_nonlead_ca", one(cmp, "and cn.conkey <@ string_to_array(ix.indkey::text, ' ')::int2[]")},
		{"included columns counted as key columns", "s1.fk_incl_a", one(guard, "")},
		{"an expression column allowed", "s1.fk_notes_cust", one(shape, "and ix.indpred is null")},
		{"a partial index allowed", "s1.fk_o2_cust", one(shape, "and ix.indexprs is null")},
		{"a key cloned to a partition left out", "s1.fk_part_cust", one(join, join+" and cn.conparentid = 0")},
		{"a key NOT ENFORCED counted", "s1.fk_ne_cust", one(enf, "")},
		// postgres_dba's own rule, with its name compare made an oid compare: an index of a table some key
		// REFERENCES, whenever a non-unique index of the referencing table starts with its operator classes
		{"the referenced table's index, by operator classes", "s1.fk_cust_region", func(q string) (string, error) {
			const start, end = "exists (\n      select 1\n        from pg_index ix", ") as supports_fk"
			i, j := strings.Index(q, start), strings.Index(q, end)
			if strings.Count(q, start) != 1 || j < i {
				return "", fmt.Errorf("the supports_fk exists (...) not found once")
			}
			return q[:i] + `exists (
      select 1
        from pg_constraint cn
        join pg_index fi on fi.indrelid = cn.conrelid and not fi.indisunique
       where cn.contype = 'f'
         and cn.confrelid = (select x.indrelid from pg_index x where x.indexrelid = ri.index_id)
         and array_to_string(fi.indclass, ', ') like (ri.opclasses || '%')
    ` + q[j:], nil
		}},
	}
}
