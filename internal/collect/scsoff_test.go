package collect

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// scsOffConns opens two connections from PGVIGIL_REPO_DSN: one to a new database whose standard_conforming_strings is
// set off (ALTER DATABASE ... SET, a setting a site may choose), one to the DSN's own database with the setting at its
// default (on). With the setting off the server reads a backslash inside a plain '...' literal as an escape, as it reads
// one inside E'...'. The new database is dropped at the test's end.
func scsOffConns(ctx context.Context, t *testing.T, tag string) (off, on *pgx.Conn) {
	t.Helper()
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN is not set")
	}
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
	t.Cleanup(func() { _ = ac.Close(context.Background()) })
	db := fmt.Sprintf("pgv_scsoff_%s_%d", tag, os.Getpid())
	id := pgx.Identifier{db}.Sanitize()
	_, _ = ac.Exec(ctx, `DROP DATABASE IF EXISTS `+id)
	if _, err := ac.Exec(ctx, `CREATE DATABASE `+id); err != nil {
		t.Fatalf("SCSOFF: the database: %v", err)
	}
	t.Cleanup(func() { _, _ = ac.Exec(context.Background(), `DROP DATABASE IF EXISTS `+id+` WITH (FORCE)`) })
	if _, err := ac.Exec(ctx, `ALTER DATABASE `+id+` SET standard_conforming_strings = off`); err != nil {
		t.Fatalf("SCSOFF: the setting: %v", err)
	}
	oc := cfg.Copy()
	oc.Database = db
	if off, err = pgx.ConnectConfig(ctx, oc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = off.Close(context.Background()) })
	if on, err = pgx.ConnectConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = on.Close(context.Background()) })
	for _, c := range []struct {
		conn *pgx.Conn
		want string
	}{{off, "off"}, {on, "on"}} {
		var got string
		if err := c.conn.QueryRow(ctx, `SHOW standard_conforming_strings`).Scan(&got); err != nil || got != c.want {
			t.Fatalf("SCSOFF: the setting reads %q (err %v), want %q", got, err, c.want)
		}
	}
	return off, on
}

// scsRow is one text through one of the collector's reads: the password it holds and the read's text with the
// setting on.
type scsRow struct{ name, text, secret, want string }

// scsGrade grades one read: it fails, it keeps the password, or it differs from the read with the setting on.
func scsGrade(t *testing.T, name string, r scsRow, got string, err error) {
	t.Helper()
	switch {
	case err != nil:
		t.Errorf("%s: red - the read fails: %v", name, err)
	case strings.Contains(got, r.secret):
		t.Errorf("%s: red - the password comes back unmasked: %q", name, got)
	case got != r.want:
		t.Errorf("%s: red - the read is %q, want %q", name, got, r.want)
	default:
		t.Logf("%s: %q", name, got)
	}
}

// TestMaskSQLWithStandardConformingStringsOff: the password mask the collector sends to a monitored server (maskSQL)
// reads the same in a database whose standard_conforming_strings is off as with the setting on - a connection
// string's password= pair, a PASSWORD literal and a URL's password are masked, and no read fails.
func TestMaskSQLWithStandardConformingStringsOff(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	off, on := scsOffConns(ctx, t, "mask")
	rows := []scsRow{
		{"password= pair", "host=db user=app password=pw-scs1-hunter2 dbname=app", "hunter2",
			"host=db user=app password=<masked> dbname=app"},
		{"PASSWORD literal", "ALTER ROLE app PASSWORD 'pw-scs2-hunter2'", "hunter2", "ALTER ROLE app PASSWORD '<masked>'"},
		{"URL", "psql postgresql://app:pw-scs3-hunter2@db/app", "hunter2", "psql postgresql://app:<masked>@db/app"},
	}
	for _, leg := range []struct {
		name string
		conn *pgx.Conn
	}{{"off", off}, {"on", on}} {
		for _, r := range rows {
			var got string
			err := leg.conn.QueryRow(ctx, `SELECT `+maskSQL("$1::text"), r.text).Scan(&got)
			scsGrade(t, "SCSOFF "+leg.name+" maskSQL "+r.name, r, got, err)
		}
	}
}
