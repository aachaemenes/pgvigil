package plans

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// A plan's connection (Connect) keeps the database's own standard_conforming_strings, since the statement it plans is the
// application's and is read as the application's session reads it; and pgvigil's own check on that connection
// (RepoSecretsCols) reads the same with the setting off: a function whose name only looks like a ui_* one ('uix') is
// none. A box row: PGVIGIL_REPO_DSN names a PostgreSQL; a database of this run, set to off, made and dropped by its own
// name; skipped from PostgreSQL 19 (the setting is always on).
func TestConnectKeepsTheDatabasesStringSetting(t *testing.T) {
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
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = db
	own, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = own.Exec(ctx, "CREATE SCHEMA pgvigil; CREATE FUNCTION pgvigil.uixyz() RETURNS int LANGUAGE sql AS 'SELECT 1'; "+
		"ALTER DATABASE "+id+" SET standard_conforming_strings = off")
	_ = own.Close(ctx)
	if err != nil {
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
	if v != "off" {
		t.Errorf("a plan's connection: standard_conforming_strings is %s in a database set to off - want the database's own", v)
	}
	var owner, readAll, hashes bool
	if err := c.QueryRow(ctx, "SELECT "+RepoSecretsCols, pgx.QueryExecModeExec).Scan(&owner, &readAll, &hashes); err != nil {
		t.Fatal(err)
	}
	if hashes {
		t.Error("with the setting off, pgvigil.uixyz() counts as a function that reads the UI's hashes")
	}
}
