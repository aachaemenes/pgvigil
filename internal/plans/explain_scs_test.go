package plans

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// A plan's connection (Connect) holds standard_conforming_strings on in a database set to off, so its own patterns
// (RepoSecretsCols' LIKE 'ui\_%') read as written. A box row: PGVIGIL_REPO_DSN names a PostgreSQL; a database of this
// run, set to off, made and dropped by its own name; skipped from PostgreSQL 19 (the setting is always on).
func TestConnectHoldsStandardConformingStrings(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(context.Background()) }()
	var num int
	if err := admin.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&num); err != nil {
		t.Fatal(err)
	}
	if num >= 190000 {
		t.Skipf("PostgreSQL %d: the setting is always on", num)
	}
	db := fmt.Sprintf("scs_plan_%d", time.Now().UnixNano()%1_000_000_000)
	id := pgx.Identifier{db}.Sanitize()
	defer func() { _, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+id+" WITH (FORCE)") }()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+id); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "ALTER DATABASE "+id+" SET standard_conforming_strings = off"); err != nil {
		t.Fatal(err)
	}
	c, err := Connect(ctx, dsn, nil, db, "pgvigil-scs", 10*time.Second)
	if err != nil {
		t.Fatalf("Connect: the row's own database could not be reached (not a red of the setting): %v", err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	var v string
	if err := c.QueryRow(ctx, "SHOW standard_conforming_strings").Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != "on" {
		t.Errorf("a plan's connection: standard_conforming_strings is %s in a database set to off - want on", v)
	}
}
