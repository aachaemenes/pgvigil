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

// TestSettingsReadDatabaseEntryURL (PGVIGIL_PWDFORMS_DSNS: one DSN a lab server, separated by '|', a login that may
// create a database; skipped without): a database's ALTER DATABASE ... SET entry reaches the store only as a settings
// row of the instance read (pg_settings, source 'database', in the database the collector connects to). On a fresh
// database two entries hold a URL with a password - a custom dotted name no library defines, and search_path (a core
// string setting whose name no rule covers) - and the instance read runs there under mask_settings on. FACT lines print
// what the server shows (SHOW) and whether pg_settings lists each name; red when the stored settings keep a password.
func TestSettingsReadDatabaseEntryURL(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		cfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		ac, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var ver string
		_ = ac.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&ver)
		ver = ver[:2]
		db := fmt.Sprintf("pgv_dburl_%d", os.Getpid())
		v1, v2 := "Pw9"+"dbc", "Pw9"+"dbs"
		for _, s := range []string{
			`DROP DATABASE IF EXISTS ` + db, `CREATE DATABASE ` + db,
			`ALTER DATABASE ` + db + ` SET pgvtest.dsn = 'postgresql://app:` + v1 + `@h/app'`,
			`ALTER DATABASE ` + db + ` SET search_path = '"postgresql://app:` + v2 + `@h/app"', public`,
		} {
			if _, err := ac.Exec(ctx, s); err != nil {
				t.Errorf("DBURL %s: %.60s: %v", ver, s, err)
			}
		}
		dc := cfg.Copy()
		dc.Database = db
		c, err := pgx.ConnectConfig(ctx, dc)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"pgvtest.dsn", "search_path"} {
			var shown string
			var listed int
			_ = c.QueryRow(ctx, `SELECT current_setting($1, true)`, name).Scan(&shown)
			_ = c.QueryRow(ctx, `SELECT count(*) FROM pg_settings WHERE name = $1 AND source = 'database'`, name).Scan(&listed)
			t.Logf("DBURL %s FACT: %s - SHOW %q; pg_settings lists it with source 'database': %d", ver, name, strings.ReplaceAll(strings.ReplaceAll(shown, v1, "<value>"), v2, "<value>"), listed)
		}
		rows, err := c.Query(ctx, instanceSQLFor("on"))
		if err != nil {
			t.Fatalf("DBURL %s: the instance read: %v", ver, err)
		}
		stored := ""
		for rows.Next() {
			vals, _ := rows.Values()
			for k, fd := range rows.FieldDescriptions() {
				if fd.Name == "non_default_settings" {
					stored = fmt.Sprint(vals[k])
				}
			}
		}
		rows.Close()
		for _, v := range []string{v1, v2} {
			if strings.Contains(stored, v) {
				t.Errorf("DBURL %s: red - the instance read under mask_settings on stores a database entry's URL password (%s)", ver, map[string]string{v1: "pgvtest.dsn", v2: "search_path"}[v])
			}
		}
		// the row itself, its URL masked: a green that cannot tell a masked row from a missing one is no green
		// (fmt.Sprint of the decoded value prints its strings unquoted, so the old look for `"search_path"` always read false)
		holds := strings.Contains(stored, "app:<masked>@h")
		t.Logf("DBURL %s: the stored settings hold search_path's row with its URL masked: %v", ver, holds)
		if !holds {
			t.Errorf("DBURL %s: red - the stored settings hold no search_path row with 'app:<masked>@h'", ver)
		}
		_ = c.Close(ctx)
		_, _ = ac.Exec(ctx, `DROP DATABASE IF EXISTS `+db+` WITH (FORCE)`)
		_ = ac.Close(ctx)
		cancel()
	}
}
