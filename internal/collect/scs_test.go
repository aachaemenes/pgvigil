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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// scsTexts are the forms maskSQL's two rules mask (plainly fake values): a role's password, an escape-string one,
// IDENTIFIED BY, a bound parameter, and a connection string's keyword. inGo says the credential mask after it masks the
// form too (a bound parameter $1 is no secret: the server's mask replaces it, the Go mask has no reason to).
var scsTexts = []struct {
	name, text, secret string
	inGo               bool
}{
	{"ALTER ROLE ... PASSWORD", "ALTER ROLE app PASSWORD 'FAKEscsA1'", "FAKEscsA1", true},
	{"an E'' password", "CREATE ROLE app PASSWORD E'FAKEscsB2'", "FAKEscsB2", true},
	{"IDENTIFIED BY", "CREATE USER app IDENTIFIED BY 'FAKEscsE5'", "FAKEscsE5", true},
	{"a bound parameter", "ALTER ROLE app PASSWORD $1", "$1", false},
	{"a connection string's password=", "SELECT dblink_connect('host=h password=FAKEscsC3 dbname=d')", "FAKEscsC3", true},
	{"sslpassword=", "SELECT dblink_connect('host=h sslpassword=FAKEscsD4')", "FAKEscsD4", true},
}

// skipFrom19 skips a row that sets standard_conforming_strings off: from PostgreSQL 19 the setting is always on and
// cannot be set off (that page's runtime-config-compatible entry).
func skipFrom19(ctx context.Context, t *testing.T, c *pgx.Conn) {
	t.Helper()
	var num int
	if err := c.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&num); err != nil {
		t.Fatal(err)
	}
	if num >= 190000 {
		t.Skipf("PostgreSQL %d: standard_conforming_strings is always on from 19", num)
	}
}

// maskSQL's answer does not depend on standard_conforming_strings (a box row: PGVIGIL_REPO_TEST_DSN, any server, read
// only). PostgreSQL 18's lexical page: with the setting off "PostgreSQL recognizes backslash escapes in both regular and
// escape string constants", so an ordinary literal's \s and \1 are lexed away before the regular expression sees them.
// Under the setting off maskSQL masks each form as it does with it on, and the server raises no 'nonstandard use of
// escape' warning for it (escape_string_warning on, its default). Each statement is sent in pgx's exec mode, so the
// server parses it again under each setting: a statement pgx prepared and cached under 'on' would be reused under
// 'off' and could never show the fault.
func TestMaskSQLHoldsUnderStandardConformingStringsOff(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	var notices []string
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Severity+": "+n.Message) }
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	skipFrom19(ctx, t, c)
	answer := func(mode, text string) string {
		t.Helper()
		if _, err := c.Exec(ctx, "SET standard_conforming_strings = "+mode+"; SET escape_string_warning = on"); err != nil {
			t.Fatal(err)
		}
		var out string
		if err := c.QueryRow(ctx, "SELECT "+maskSQL("$1::text"), pgx.QueryExecModeExec, text).Scan(&out); err != nil {
			t.Fatalf("standard_conforming_strings %s: %v", mode, err)
		}
		return out
	}
	for _, x := range scsTexts {
		on := answer("on", x.text)
		notices = nil
		off := answer("off", x.text)
		if strings.Contains(on, x.secret) {
			t.Errorf("%s: maskSQL keeps the value with the setting on", x.name)
		}
		if off != on {
			t.Errorf("%s: maskSQL's answer with the setting off differs from its answer with it on (the value kept: %v)", x.name, strings.Contains(off, x.secret))
		}
		if len(notices) > 0 {
			t.Errorf("%s: with the setting off the server warned %d time(s): %s", x.name, len(notices), notices[0])
		}
	}
}

// Every monitored connection that runs maskSQL holds standard_conforming_strings on as a startup parameter - a role's
// or a database's off does not reach it, and PgBouncer keeps a startup parameter consistent where it keeps no SET in
// transaction pooling (its features page) - for the collector's connection (Connect) and for the job actions' logins
// (jobConn). A box row: PGVIGIL_REPO_TEST_DSN, a login with a password of this run made and dropped by its own name,
// its role set to off. A connect that fails is the row's own fault, said so, never a red of the setting.
func TestMonitoredConnectionsHoldStandardConformingStrings(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(context.Background()) }()
	skipFrom19(ctx, t, admin)
	role := fmt.Sprintf("scs_mon_%d", time.Now().UnixNano()%1_000_000_000)
	id := pgx.Identifier{role}.Sanitize()
	// the drop is deferred after the close, so it runs before it: the row's login never outlives the run
	defer func() { _, _ = admin.Exec(context.Background(), "DROP ROLE IF EXISTS "+id) }()
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	pw := "scs" + hex.EncodeToString(b)
	if _, err := admin.Exec(ctx, "CREATE ROLE "+id+" LOGIN PASSWORD '"+pw+"'; ALTER ROLE "+id+" SET standard_conforming_strings = off"); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	asRole := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", cfg.Host, cfg.Port, role, pw, cfg.Database)
	show := func(c *pgx.Conn) string {
		var v string
		if err := c.QueryRow(ctx, "SHOW standard_conforming_strings").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	c, err := Connect(ctx, config.Instance{Name: "scs", DSNRaw: asRole})
	if err != nil {
		t.Fatalf("Connect: the row's own login could not connect (not a red of the setting): %v", err)
	}
	if v := show(c); v != "on" {
		t.Errorf("Connect: standard_conforming_strings is %s for a role set to off - want on", v)
	}
	_ = c.Close(context.Background())
	j, err := jobConn(ctx, asRole, nil, "pgvigil-scs", true)
	if err != nil {
		t.Fatalf("jobConn: the row's own login could not connect (not a red of the setting): %v", err)
	}
	if v := show(j); v != "on" {
		t.Errorf("jobConn (the job actions' login): standard_conforming_strings is %s for a role set to off - want on", v)
	}
	_ = j.Close(context.Background())
}

// A GUARD ROW, green on main too: every form maskSQL masks that is a secret is also masked by the credential mask every
// stored row passes after it (applyTextPolicy), so a stored text never rested on the server's mask alone.
func TestMaskSQLFormsAlsoMaskedInGo(t *testing.T) {
	for _, x := range scsTexts {
		if x.inGo && strings.Contains(MaskCredentials(x.text), x.secret) {
			t.Errorf("%s: the credential mask keeps the value", x.name)
		}
	}
}

// The per-database dials (connectCounted: indexes, extensions, functions, amcheck, tables, schema, roles, vacuum) hold
// standard_conforming_strings on in a database set to off - their own patterns (indexes.go's 'CREATE \1INDEX ...' undo,
// extensions.go's library name) read their backslashes as written. A box row: PGVIGIL_REPO_TEST_DSN, a database of
// this run set to off, made and dropped by its own name.
func TestPerDatabaseDialsHoldStandardConformingStrings(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(context.Background()) }()
	skipFrom19(ctx, t, admin)
	db := fmt.Sprintf("scs_db_%d", time.Now().UnixNano()%1_000_000_000)
	id := pgx.Identifier{db}.Sanitize()
	defer func() { _, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+id+" WITH (FORCE)") }()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+id); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "ALTER DATABASE "+id+" SET standard_conforming_strings = off"); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = db
	c, err := connectCounted(ctx, config.Instance{Name: "scs-db", DSNRaw: dsn}, cfg)
	if err != nil {
		t.Fatalf("connectCounted: the row's own database could not be reached (not a red of the setting): %v", err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	var v string
	if err := c.QueryRow(ctx, "SHOW standard_conforming_strings").Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != "on" {
		t.Errorf("a per-database dial: standard_conforming_strings is %s in a database set to off - want on", v)
	}
	var undo string
	if err := c.QueryRow(ctx, `SELECT regexp_replace('CREATE UNIQUE INDEX i ON t (a)', '^CREATE (UNIQUE )?INDEX', 'CREATE \1INDEX CONCURRENTLY')`,
		pgx.QueryExecModeExec).Scan(&undo); err != nil {
		t.Fatal(err)
	}
	if undo != "CREATE UNIQUE INDEX CONCURRENTLY i ON t (a)" {
		t.Errorf("indexes.go's undo pattern on a per-database dial reads %q - want the UNIQUE kept", undo)
	}
}
