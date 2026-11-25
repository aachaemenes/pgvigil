package collect

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// scsTexts are the forms maskSQL's two rules mask (plainly fake values): a role's password, an escape-string one, a
// bound parameter, and a connection string's keyword.
var scsTexts = []struct{ name, text, secret string }{
	{"ALTER ROLE ... PASSWORD", "ALTER ROLE app PASSWORD 'FAKEscsA1'", "FAKEscsA1"},
	{"an E'' password", "CREATE ROLE app PASSWORD E'FAKEscsB2'", "FAKEscsB2"},
	{"a connection string's password=", "SELECT dblink_connect('host=h password=FAKEscsC3 dbname=d')", "FAKEscsC3"},
	{"sslpassword=", "SELECT dblink_connect('host=h sslpassword=FAKEscsD4')", "FAKEscsD4"},
}

// maskSQL's answer does not depend on standard_conforming_strings (a box row: PGVIGIL_REPO_TEST_DSN, any server, read
// only). PostgreSQL 18's lexical page: with the setting off "PostgreSQL recognizes backslash escapes in both regular and
// escape string constants", so an ordinary literal's \s and \1 are lexed away before the regular expression sees them.
// Under the setting off maskSQL masks each form as it does with it on, and the server raises no 'nonstandard use of
// escape' warning for it (escape_string_warning on, its default).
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
	defer c.Close(context.Background())
	answer := func(mode, text string) string {
		t.Helper()
		if _, err := c.Exec(ctx, "SET standard_conforming_strings = "+mode+"; SET escape_string_warning = on"); err != nil {
			t.Fatal(err)
		}
		var out string
		if err := c.QueryRow(ctx, "SELECT "+maskSQL("$1::text"), text).Scan(&out); err != nil {
			t.Fatalf("%s, standard_conforming_strings %s: %v", text[:12], mode, err)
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
// transaction pooling (its features page) - for the collector's connection (Connect) and for the job steps' reader
// (jobConn). A box row: PGVIGIL_REPO_TEST_DSN, a login made and dropped by its own name, its role set to off.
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
	defer admin.Close(context.Background())
	role := fmt.Sprintf("scs_mon_%d", time.Now().UnixNano()%1_000_000_000)
	id := pgx.Identifier{role}.Sanitize()
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP ROLE IF EXISTS "+id) })
	if _, err := admin.Exec(ctx, "CREATE ROLE "+id+" LOGIN; ALTER ROLE "+id+" SET standard_conforming_strings = off"); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	asRole := fmt.Sprintf("host=%s port=%d user=%s dbname=%s sslmode=disable", cfg.Host, cfg.Port, role, cfg.Database)
	show := func(c *pgx.Conn) string {
		var v string
		if err := c.QueryRow(ctx, "SHOW standard_conforming_strings").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if c, err := Connect(ctx, config.Instance{Name: "scs", DSNRaw: asRole}); err != nil {
		t.Errorf("Connect as a role whose setting is off: %v", err)
	} else {
		if v := show(c); v != "on" {
			t.Errorf("Connect: standard_conforming_strings is %s for a role set to off - want on", v)
		}
		_ = c.Close(context.Background())
	}
	if c, err := jobConn(ctx, asRole, nil, "pgvigil-scs", true); err != nil {
		t.Errorf("jobConn as a role whose setting is off: %v", err)
	} else {
		if v := show(c); v != "on" {
			t.Errorf("jobConn: standard_conforming_strings is %s for a role set to off - want on", v)
		}
		_ = c.Close(context.Background())
	}
}

// Every form maskSQL masks is also masked by the credential mask every stored row passes after it (applyTextPolicy),
// so a stored text never rested on the server's mask alone.
func TestMaskSQLFormsAlsoMaskedInGo(t *testing.T) {
	for _, x := range scsTexts {
		if strings.Contains(MaskCredentials(x.text), x.secret) {
			t.Errorf("%s: the credential mask keeps the value", x.name)
		}
	}
}
