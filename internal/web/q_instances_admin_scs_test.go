package web

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/engines"
	"github.com/aachaemenes/pgvigil/internal/platform"
	"github.com/jackc/pgx/v5"
)

// dsnWithDB names another database in a test connection string (keyword form: a later key wins; URL form: its path).
func dsnWithDB(t *testing.T, dsn, db string) string {
	t.Helper()
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		u.Path = "/" + db
		return u.String()
	}
	return dsn + " dbname=" + db
}

// Admin > Instances' connection test holds standard_conforming_strings on (a box row: PGVIGIL_REPO_TEST_DSN, a
// superuser; two databases of the run, made and dropped by their own names; skipped from PostgreSQL 19, where the
// setting is always on). The platform's fingerprint reads 'apg\_%' and 'aurora\_%' as LIKE patterns: under the setting
// off the backslash is lexed away, 'apg\_%' reads 'apg_%', and a custom setting named apgx.knob matches it - a server
// that is not Aurora reads as Aurora. Two databases carry that setting, one set to off and one left on: the connection
// test's answer (the collections that will not run there, and why) must be the same for both. Two checks come first, so
// the row cannot pass for another reason: a plain connection to the database set to off does fingerprint Aurora (the
// setting reaches the fingerprint), and the list of collections that will not run does change with the fingerprint.
func TestConnectionTestHoldsStandardConformingStrings(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	var num int
	if err := admin.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&num); err != nil {
		t.Fatal(err)
	}
	if num >= 190000 {
		t.Skipf("PostgreSQL %d: standard_conforming_strings is always on from 19", num)
	}
	stamp := time.Now().UnixNano() % 1_000_000_000
	dbs := map[string]string{"off": fmt.Sprintf("scs_ct_off_%d", stamp), "on": fmt.Sprintf("scs_ct_on_%d", stamp)}
	for _, mode := range []string{"off", "on"} {
		id := pgx.Identifier{dbs[mode]}.Sanitize()
		defer func() { _, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+id+" WITH (FORCE)") }()
		stmts := []string{"CREATE DATABASE " + id, "ALTER DATABASE " + id + " SET apgx.knob = '1'"}
		if mode == "off" {
			stmts = append(stmts, "ALTER DATABASE "+id+" SET standard_conforming_strings = off")
		}
		for _, s := range stmts {
			if _, err := admin.Exec(ctx, s); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
	}
	// first check: on a plain connection the database set to off reads the setting off and fingerprints Aurora, the one
	// left on fingerprints the server as it is
	kinds := map[string]platform.Kind{}
	for _, mode := range []string{"off", "on"} {
		c, err := pgx.Connect(ctx, dsnWithDB(t, dsn, dbs[mode]))
		if err != nil {
			t.Fatalf("the row's own database %s could not be reached (not a red of the setting): %v", dbs[mode], err)
		}
		var v string
		if err := c.QueryRow(ctx, "SHOW standard_conforming_strings").Scan(&v); err != nil {
			t.Fatal(err)
		}
		info, err := platform.Detect(ctx, c, "")
		_ = c.Close(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if v != mode {
			t.Fatalf("the database meant %s reads standard_conforming_strings %s: the row cannot show its case", mode, v)
		}
		kinds[mode] = info.Kind
	}
	if kinds["off"] != platform.Aurora || kinds["on"] == platform.Aurora {
		t.Fatalf("a plain connection fingerprints %s under off and %s under on - want aurora, then not aurora: the planted setting does not reach the fingerprint, so the row cannot show its case", kinds["off"], kinds["on"])
	}
	// second check: the list of collections that will not run changes with the fingerprint for the instance tested
	in := config.Instance{Name: "scs-connection-test", Engine: config.EnginePostgres}
	asOn, _ := engines.NotRunning(nil, in, &platform.Info{Kind: kinds["on"], ServerVersionNum: num}, nil)
	asAurora, _ := engines.NotRunning(nil, in, &platform.Info{Kind: platform.Aurora, ServerVersionNum: num}, nil)
	if reflect.DeepEqual(asOn, asAurora) {
		t.Fatal("the collections that will not run are the same for aurora and for this server: the row cannot show its case")
	}
	// the row: the connection test's answer is the same for both databases
	off := testConnectionList(ctx, config.EnginePostgres, dsnWithDB(t, dsn, dbs["off"]), nil, in, nil)
	on := testConnectionList(ctx, config.EnginePostgres, dsnWithDB(t, dsn, dbs["on"]), nil, in, nil)
	if !off.ok || !on.ok || off.listNote != "" || on.listNote != "" {
		t.Fatalf("the connection test did not read both databases (not a red of the setting): off %q %q, on %q %q", off.detail, off.listNote, on.detail, on.listNote)
	}
	if !reflect.DeepEqual(off.notRun, on.notRun) || off.collections != on.collections {
		t.Errorf("the connection test of a database set to standard_conforming_strings off answers another list than the same database left on (its fingerprint read the planted setting as Aurora's): off %v, on %v", off.notRun, on.notRun)
	}
}
