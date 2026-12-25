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

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/platform"
	"github.com/jackc/pgx/v5"
)

// TestCustomCheckPathLive: on the server PGVIGIL_CPATH_DSN names (a superuser's keyword string on a server of the
// run's own), a throwaway database where the application's schema public holds a view pgv_target, and a login holding
// pg_monitor alone. A DBA's own check that names the view without its schema runs through the custom collection on
// the collector's own connection to the instance (Connect). Wanted: the check is not resolved to public's view - it
// fails with the server's own error (42P01, relation "pgv_target" does not exist), as that check's own result with
// status error, while the collection itself succeeds (no collector fault of the instance) and its state and check
// rows are written.
func TestCustomCheckPathLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_CPATH_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_CPATH_DSN not set: nothing of this test ran")
	}
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("PGVIGIL_CPATH_DSN: %v", err)
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(b)
	db, mon, pw := "pcc_"+key, "pcc_mon_"+key, "pcc"+key
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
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
	exec("", fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' IN ROLE pg_monitor`, mon, pw), fmt.Sprintf(`CREATE DATABASE %s`, db))
	t.Cleanup(func() {
		exec("", fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, db), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, mon))
	})
	exec(db, `CREATE VIEW public.pgv_target AS SELECT 4242 AS value`, fmt.Sprintf(`GRANT SELECT ON public.pgv_target TO %s`, mon))

	SetCustomChecks([]CustomCheck{{Name: "pathcheck", SQL: "SELECT value FROM pgv_target", Rule: "rows"}}, true)
	t.Cleanup(func() { SetCustomChecks(nil, false) })
	in := config.Instance{Name: "cpcustom", DSNRaw: fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", admin.Host, admin.Port, mon, pw, db)}
	conn, err := Connect(ctx, in)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	cc := &customCollector{last: map[string]time.Time{}}
	rows, err := cc.RunInstance(ctx, conn, platform.Info{}, in, nil)
	if err != nil {
		t.Fatalf("the custom collection failed as a whole (a collector fault of the instance): %v", err)
	}
	var kinds []string
	var res Row
	for _, r := range rows {
		kinds = append(kinds, fmt.Sprint(r["kind"]))
		if r["kind"] == "result" && r["check_name"] == "pathcheck" {
			res = r
		}
	}
	t.Logf("the collection's rows: %s; the check's result: status %v, rows %v, error %v", strings.Join(kinds, ", "), res["status"], res["row_count"], res["error"])
	if res == nil {
		t.Fatalf("no result row for the check")
	}
	if res["status"] != "error" {
		t.Fatalf("the check that names pgv_target without its schema ran (status %v, %v row(s)): it was resolved to the view public.pgv_target under the login's path", res["status"], res["row_count"])
	}
	e, _ := res["error"].(string)
	if !strings.Contains(e, `"pgv_target" does not exist`) || !strings.Contains(e, "42P01") {
		t.Errorf("the check's error is not the server's own 42P01 for pgv_target: %q", e)
	}
}
