package collect

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/platform"
)

// typedCoreSample is a value each name of settingTypedCore takes on every version that has it.
var typedCoreSample = map[string]string{"password_encryption": "scram-sha-256", "ssl_passphrase_command_supports_reload": "on",
	"md5_password_warnings": "off"}

// typedCoreKept are names the settings mask keeps covering, a typed value or not: an extension's or a managed service's
// setting (a dotted name; myext.key_rotation stands for an extension's own boolean) and the core settings of a covered
// name whose type is string or integer.
var typedCoreKept = []string{"rds.accepted_password_auth_method", "azure.accepted_password_auth_method", "myext.key_rotation",
	"ssl_key_file", "krb_server_keyfile", "ssl_passphrase_command", "archive_command", "max_index_keys"}

// TestSettingTypedCoreLeftOut (the Go side always; the SQL side with PGVIGIL_REPO_DSN, any PostgreSQL server): one row
// per name of settingTypedCore - the core settings whose names hold a covered word and whose type PostgreSQL's pages fix
// as enum or boolean. Neither settingNameCovered (in either case) nor settingCovered covers it, a statement that sets it
// keeps its value, and a role's entry of it is not masked. Every name of typedCoreKept stays covered on both sides and
// in a statement. The list holds no string or integer setting.
func TestSettingTypedCoreLeftOut(t *testing.T) {
	ctx := context.Background()
	var conn *pgx.Conn
	if dsn := os.Getenv("PGVIGIL_REPO_DSN"); dsn != "" {
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close(ctx) }()
		conn = c
	} else {
		t.Log("TYPEDCORE: the SQL side NOT RUN - PGVIGIL_REPO_DSN is not set")
	}
	sqlSide := func(t *testing.T, name, entry string) (covered, roleMasked bool) {
		t.Helper()
		if err := conn.QueryRow(ctx, `SELECT `+settingCovered("$1::text")+`, `+roleConfigCovered("$2::text"), name, entry).Scan(&covered, &roleMasked); err != nil {
			t.Fatal(err)
		}
		return covered, roleMasked
	}
	for _, s := range settingTypedCore {
		t.Run(s.name, func(t *testing.T) {
			if s.kind != "enum" && s.kind != "boolean" {
				t.Errorf("TYPEDCORE: %s is listed as %s: only an enum or a boolean is left out", s.name, s.kind)
			}
			v, ok := typedCoreSample[s.name]
			if !ok {
				t.Fatalf("TYPEDCORE: %s has no sample value in this row", s.name)
			}
			for _, n := range []string{s.name, strings.ToUpper(s.name)} {
				if settingNameCovered(n) {
					t.Errorf("TYPEDCORE: red - %s (%s, %d to %d) is covered in Go", n, s.kind, s.from, s.to)
				}
			}
			stmt := "SET " + s.name + " = '" + v + "'"
			if got, changed := maskCoveredSettings(stmt); changed {
				t.Errorf("TYPEDCORE: red - %q is stored as %q", stmt, got)
			}
			if conn != nil {
				covered, roleMasked := sqlSide(t, strings.ToUpper(s.name), s.name+"="+v)
				if covered {
					t.Errorf("TYPEDCORE: red - %s is covered in SQL", s.name)
				}
				if roleMasked {
					t.Errorf("TYPEDCORE: red - a role's entry %s=%s is masked", s.name, v)
				}
			}
		})
	}
	for _, n := range typedCoreKept {
		if !settingNameCovered(n) {
			t.Errorf("TYPEDCORE: red - %s is no longer covered in Go", n)
		}
		stmt := "SET " + n + " = 'pgvtc1'"
		if got, _ := maskCoveredSettings(stmt); strings.Contains(got, "pgvtc1") {
			t.Errorf("TYPEDCORE: red - %q is stored as %q", stmt, got)
		}
		if conn != nil {
			if covered, roleMasked := sqlSide(t, n, n+"=pgvtc1"); !covered || !roleMasked {
				t.Errorf("TYPEDCORE: red - %s: covered in SQL %v, a role's entry masked %v (want both)", n, covered, roleMasked)
			}
		}
	}
}

// TestSettingTypedCoreOnAServer (PGVIGIL_LAB_PG_DSNS: one superuser DSN a lab server, separated by '|'; skipped
// without): on each server,
//   - the core settings in its own pg_settings (no dot in the name) whose names the covered words hit and whose vartype is
//     enum or bool are exactly the names of settingTypedCore its major version is listed for;
//   - each such setting planted by ALTER SYSTEM is shown by the instance read as the collector runs it by default
//     (mask_settings on) with the value the server gives, never '<masked>'.
//
// The planted settings are reset by a cleanup registered before the first SET.
func TestSettingTypedCoreOnAServer(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_LAB_PG_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_LAB_PG_DSNS is not set")
	}
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			cancel()
			t.Fatalf("TYPEDCORELAB connect: %v", err)
		}
		var ver string
		var num int
		if err := conn.QueryRow(ctx, `SELECT current_setting('server_version'), current_setting('server_version_num')::int`).Scan(&ver, &num); err != nil {
			t.Fatal(err)
		}
		major := num / 10000
		rows, err := conn.Query(ctx, `SELECT name, vartype FROM pg_settings
		   WHERE position('.' in name) = 0 AND vartype IN ('enum', 'bool') AND (name ~* '(pass|pwd|secret|token|key)' OR name ~* 'command$')
		   ORDER BY name`)
		if err != nil {
			t.Fatal(err)
		}
		server := map[string]string{}
		for rows.Next() {
			var n, k string
			if err := rows.Scan(&n, &k); err != nil {
				t.Fatal(err)
			}
			server[n] = k
		}
		rows.Close()
		want := map[string]string{}
		for _, s := range settingTypedCore {
			if major >= s.from && major <= s.to {
				want[s.name] = map[string]string{"enum": "enum", "boolean": "bool"}[s.kind]
			}
		}
		var names []string
		for n, k := range server {
			names = append(names, n+" ("+k+")")
			if want[n] != k {
				t.Errorf("TYPEDCORELAB %s: red - the server's %s (%s) is not on the list for %d", ver, n, k, major)
			}
		}
		for n, k := range want {
			if server[n] != k {
				t.Errorf("TYPEDCORELAB %s: the list has %s (%s) for %d and the server's pg_settings does not", ver, n, k, major)
			}
		}
		sort.Strings(names)
		t.Logf("TYPEDCORELAB %s: the server's typed core settings of a covered name: %s", ver, strings.Join(names, ", "))
		var planted []string
		t.Cleanup(func() {
			cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
			defer ccancel()
			c, err := pgx.Connect(cctx, dsn)
			if err != nil {
				t.Errorf("TYPEDCORELAB %s: the cleanup could not connect: %v", ver, err)
				return
			}
			defer func() { _ = c.Close(cctx) }()
			for _, n := range planted {
				if _, err := c.Exec(cctx, `ALTER SYSTEM RESET `+n); err != nil {
					t.Errorf("TYPEDCORELAB %s: the cleanup's RESET %s: %v", ver, n, err)
				}
			}
			_, _ = c.Exec(cctx, `SELECT pg_reload_conf()`)
		})
		for n := range want {
			if _, err := conn.Exec(ctx, `ALTER SYSTEM SET `+n+` = '`+typedCoreSample[n]+`'`); err != nil {
				t.Fatalf("TYPEDCORELAB %s: SET %s: %v", ver, n, err)
			}
			planted = append(planted, n)
		}
		_, _ = conn.Exec(ctx, `SELECT pg_reload_conf()`)
		time.Sleep(time.Second)
		_ = conn.Close(ctx)
		if conn, err = pgx.Connect(ctx, dsn); err != nil {
			cancel()
			t.Fatalf("TYPEDCORELAB %s: the read's connection: %v", ver, err)
		}
		got, err := instanceCollector{}.Run(ctx, conn, platform.Info{})
		if err != nil || len(got) != 1 {
			_ = conn.Close(ctx)
			cancel()
			t.Fatalf("TYPEDCORELAB %s: the instance read: %v (%d rows)", ver, err, len(got))
		}
		list, _ := settingsListOf(t, ver, got[0])
		for _, n := range planted {
			var given string
			_ = conn.QueryRow(ctx, `SELECT setting FROM pg_settings WHERE name = $1`, n).Scan(&given)
			v, listed := list[n]
			switch {
			case !listed:
				t.Errorf("TYPEDCORELAB %s: %s is planted and not in the list: the row proves nothing for it", ver, n)
			case v != given:
				t.Errorf("TYPEDCORELAB %s: red - %s shows %v under mask_settings on (the server gives %q)", ver, n, v, given)
			default:
				t.Logf("TYPEDCORELAB %s: %s shows %q", ver, n, given)
			}
		}
		_ = conn.Close(ctx)
		cancel()
	}
}

// TestStoredRewriteTypedCore (PGVIGIL_REPO_DSN): a settings list and a role's settings as v0.3.0 stored them, with each
// name of settingTypedCore, two managed services' settings of a covered name, a core string setting of a covered name
// and a plain setting. migrate's rewrite under mask_settings on keeps each typed core value and the role's
// password_encryption entry, masks the others of a covered name, and the first instance read after it, sending the list
// as the v0.3.2 read masks it, writes no history row. A second call changes nothing.
func TestStoredRewriteTypedCore(t *testing.T) {
	ctx, r, conn, id := storeForRows(t, "stored-typedcore")
	const mark = "pgvtc9"
	at := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	s := func(name, value string) map[string]any { return map[string]any{"name": name, "value": value} }
	var raw, read []any
	for _, e := range settingTypedCore {
		raw = append(raw, s(e.name, typedCoreSample[e.name]))
		read = append(read, s(e.name, typedCoreSample[e.name]))
	}
	for _, n := range []string{"rds.accepted_password_auth_method", "azure.accepted_password_auth_method", "krb_server_keyfile"} {
		raw = append(raw, s(n, mark+"-"+n))
		read = append(read, s(n, maskedSetting))
	}
	raw, read = append(raw, s("work_mem", "4MB")), append(read, s("work_mem", "4MB"))
	if err := r.Import(ctx, id, "instance", at, []map[string]any{{"platform": "onprem", "non_default_settings": raw}}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.role_attributes (instance_id, rolname, snapshot_at, super, inherit, createrole,
	       createdb, canlogin, replication, bypassrls, config) VALUES ($1, 'app_user', $2, false, true, false, false, true, false, false, $3)`,
		id, at, []string{"password_encryption=md5", "app.api_key=" + mark}); err != nil {
		t.Fatal(err)
	}
	history := func() int64 {
		var n int64
		_ = conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.instance_setting_history WHERE instance_id = $1`, id).Scan(&n)
		return n
	}
	before := history()
	w, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"})
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := conn.QueryRow(ctx, `SELECT non_default_settings FROM pgvigil.instance_state WHERE instance_id = $1`, id).Scan(&list); err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, e := range list {
		got[e["name"].(string)] = e["value"]
	}
	for _, e := range read {
		m := e.(map[string]any)
		if got[m["name"].(string)] != m["value"] {
			t.Errorf("TYPEDCORESTORE: red - after the rewrite %s reads %v, want %v", m["name"], got[m["name"].(string)], m["value"])
		}
	}
	var cfg []string
	_ = conn.QueryRow(ctx, `SELECT config FROM pgvigil.role_attributes WHERE instance_id = $1 AND rolname = 'app_user'`, id).Scan(&cfg)
	if strings.Join(cfg, "; ") != "password_encryption=md5; app.api_key=********" {
		t.Errorf("TYPEDCORESTORE: red - the role's settings read %q after the rewrite, want password_encryption=md5 kept and app.api_key masked", cfg)
	}
	if err := r.Import(ctx, id, "instance", at.Add(time.Hour), []map[string]any{{"platform": "onprem", "non_default_settings": read}}); err != nil {
		t.Fatal(err)
	}
	if n := history() - before; n != 0 {
		t.Errorf("TYPEDCORESTORE: red - the first read after the rewrite wrote %d history rows, want 0", n)
	}
	again, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"})
	if err != nil {
		t.Fatal(err)
	}
	if again.Total() != 0 {
		t.Errorf("TYPEDCORESTORE: red - a second call changed %d rows", again.Total())
	}
	t.Logf("TYPEDCORESTORE: the first call changed %d rows (the list %d, the roles %d); %d history rows before the read",
		w.Total(), w.State, w.Roles, before)
}
