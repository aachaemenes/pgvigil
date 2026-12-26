package pgdsn

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestInstanceSessionHoldsStandardStrings (PGVIGIL_REPO_DSN): a session pgvigil opens for its own reads holds
// standard_conforming_strings on in a database set to off; skipped from PostgreSQL 19, where it is always on.
func TestInstanceSessionHoldsStandardStrings(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := cfg.Copy()
	admin.Database = "postgres"
	ac, err := pgx.ConnectConfig(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ac.Close(context.Background()) }()
	var num int
	if err := ac.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&num); err != nil {
		t.Fatal(err)
	}
	if num >= 190000 {
		t.Skipf("PostgreSQL %d: the setting is always on", num)
	}
	db := pgx.Identifier{fmt.Sprintf("pgv_scs_%d", os.Getpid())}.Sanitize()
	defer func() { _, _ = ac.Exec(context.Background(), `DROP DATABASE IF EXISTS `+db+` WITH (FORCE)`) }()
	if _, err := ac.Exec(ctx, `CREATE DATABASE `+db); err != nil {
		t.Fatal(err)
	}
	if _, err := ac.Exec(ctx, `ALTER DATABASE `+db+` SET standard_conforming_strings = off`); err != nil {
		t.Fatal(err)
	}
	own := cfg.Copy()
	own.Database = fmt.Sprintf("pgv_scs_%d", os.Getpid())
	c, err := ConnectInstance(ctx, own)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	var v string
	if err := c.QueryRow(ctx, `SELECT current_setting('standard_conforming_strings')`).Scan(&v); err != nil || v != "on" {
		t.Errorf("SCS: red - the session reads %q, %v; want on", v, err)
	}
}
