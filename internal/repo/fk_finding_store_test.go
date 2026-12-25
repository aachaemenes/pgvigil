package repo

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestRedundantFKWordsKeepTheFindingOnAStore: a redundant index's finding read after a read whose row says the index
// does not serve a foreign key, then after one that says it may: the finding's key (alert_finding_key over its
// instance, source, setting and value) and its value are the same, and only its detail gains the words '(it may serve
// a foreign key: check before dropping)' - an alert open on it, which is keyed by that key, stays as it is (this
// version keeps no acknowledgement, mute or dismissal of a finding).
func TestRedundantFKWordsKeepTheFindingOnAStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set: nothing of this test ran")
	}
	ctx := context.Background()
	r, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	id, err := r.EnsureInstance(ctx, "fkwords-"+key, "postgres", "16", 160000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	})
	payload := func(fk bool) string {
		b, err := json.Marshal([]map[string]any{
			{"kind": "db", "dbid": 16384, "datname": "app", "indexes": 2, "index_bytes": 16384, "is_replica": false},
			{"kind": "index", "dbid": 16384, "datname": "app", "indexrelid": 16500, "problem": "redundant",
				"schema_name": "s1", "table_name": "orders", "index_name": "fk_s1_cust", "access_method": "btree",
				"index_bytes": 8192, "table_bytes": 8192, "idx_scan": 0, "covered_by": "s1.fk_s1_cust_created",
				"covered_by_def": "CREATE INDEX fk_s1_cust_created ON s1.orders USING btree (cust, created)",
				"index_def":      "CREATE INDEX fk_s1_cust ON s1.orders USING btree (cust)", "supports_fk": fk,
				"drop_sql": "DROP INDEX CONCURRENTLY s1.fk_s1_cust;",
				"undo_sql": "CREATE INDEX CONCURRENTLY fk_s1_cust ON s1.orders USING btree (cust);"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	read := func() (k, value, detail string) {
		t.Helper()
		if err := conn.QueryRow(ctx, `SELECT pgvigil.alert_finding_key(f.instance_id, f.source, f.setting, f.value), f.value, f.detail
  FROM pgvigil.index_findings f WHERE f.instance_id = $1 AND f.setting = 'redundant index'`, id).Scan(&k, &value, &detail); err != nil {
			t.Fatalf("the finding: %v", err)
		}
		return
	}
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	if _, err := conn.Exec(ctx, `SELECT pgvigil.import_indexes($1, $2, $3::jsonb)`, id, at, payload(false)); err != nil {
		t.Fatalf("the first import: %v", err)
	}
	k1, v1, d1 := read()
	if _, err := conn.Exec(ctx, `SELECT pgvigil.import_indexes($1, $2, $3::jsonb)`, id, at.Add(time.Hour), payload(true)); err != nil {
		t.Fatalf("the second import: %v", err)
	}
	k2, v2, d2 := read()
	t.Logf("before: key %s, value %q, detail %q", k1, v1, d1)
	t.Logf("after:  key %s, value %q, detail %q", k2, v2, d2)
	if k1 != k2 || v1 != v2 {
		t.Errorf("the finding's key or value moved with the foreign-key words: %s %q -> %s %q", k1, v1, k2, v2)
	}
	if strings.Contains(d1, "foreign key") {
		t.Errorf("the detail named a foreign key before the row said so: %q", d1)
	}
	if !strings.Contains(d2, "(it may serve a foreign key: check before dropping)") {
		t.Errorf("the detail did not gain the foreign-key words: %q", d2)
	}
}
