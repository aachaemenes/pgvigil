package collect

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/platform"
)

// TestInstanceSettingsMaskOnAServer (PGVIGIL_LAB_PG_DSNS: one superuser DSN a lab server, separated by '|'; skipped
// without): the instance read's settings list with a value planted in settings the server defines and the settings
// mask covers by its name - basebackup_to_shell.command where that module is loaded (PostgreSQL 15 and later, by
// shared_preload_libraries; a name ending in 'command') and krb_server_keyfile on every version (a name holding 'key').
// The instance read as the collector runs it by default shows each of them as '<masked>' and holds no byte of the
// planted value. A custom name no loaded library defines is not planted: pg_settings does not list it, so the read
// never shows it (extensions.go's own note; read on lab servers: 0 of 6 such names listed on 13, 16 and 18, by ALTER
// SYSTEM or ALTER DATABASE) - the name rule is read over such names by TestSettingsMaskNamesOnAServer. The planted settings are
// reset by a cleanup registered before the first SET.
func TestInstanceSettingsMaskOnAServer(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_LAB_PG_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_LAB_PG_DSNS is not set")
	}
	const val = "FAKEk0set"
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			cancel()
			t.Fatalf("SETTINGSMASK connect: %v", err)
		}
		var ver string
		var hasBB int
		_ = conn.QueryRow(ctx, `SELECT current_setting('server_version'),
		       (SELECT count(*) FROM pg_settings WHERE name = 'basebackup_to_shell.command')::int`).Scan(&ver, &hasBB)
		values := map[string]string{"krb_server_keyfile": "/etc/" + val + ".keytab"}
		if hasBB == 1 {
			values["basebackup_to_shell.command"] = `sshpass -p ` + val + ` ssh b@h "cat > /b/%f"`
		}
		var planted []string
		t.Cleanup(func() {
			cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
			defer ccancel()
			c, err := pgx.Connect(cctx, dsn)
			if err != nil {
				t.Errorf("SETTINGSMASK %s: the cleanup could not connect: %v", ver, err)
				return
			}
			defer func() { _ = c.Close(cctx) }()
			for _, n := range planted {
				if _, err := c.Exec(cctx, `ALTER SYSTEM RESET `+n); err != nil {
					t.Errorf("SETTINGSMASK %s: the cleanup's RESET %s: %v", ver, n, err)
				}
			}
			_, _ = c.Exec(cctx, `SELECT pg_reload_conf()`)
			time.Sleep(time.Second)
			var left int
			_ = c.QueryRow(cctx, `SELECT count(*) FROM pg_file_settings WHERE setting LIKE '%`+val+`%'`).Scan(&left)
			t.Logf("SETTINGSMASK %s: reset, %d planted lines left in the configuration files", ver, left)
			if left != 0 {
				t.Errorf("SETTINGSMASK %s: the planted settings were not reset (%d lines)", ver, left)
			}
		})
		for _, n := range []string{"krb_server_keyfile", "basebackup_to_shell.command"} {
			v, ok := values[n]
			if !ok {
				continue
			}
			if _, err := conn.Exec(ctx, `ALTER SYSTEM SET `+n+` = '`+strings.ReplaceAll(v, `'`, `''`)+`'`); err != nil {
				t.Fatalf("SETTINGSMASK %s: SET %s: %v", ver, n, err)
			}
			planted = append(planted, n)
		}
		if hasBB != 1 {
			t.Logf("SETTINGSMASK %s: basebackup_to_shell NOT RUN - the module is not loaded on this server", ver)
		}
		_, _ = conn.Exec(ctx, `SELECT pg_reload_conf()`)
		time.Sleep(time.Second)
		_ = conn.Close(ctx)
		if conn, err = pgx.Connect(ctx, dsn); err != nil { // a fresh session, the reloaded file read at its start
			cancel()
			t.Fatalf("SETTINGSMASK %s: the read's connection: %v", ver, err)
		}
		rows, err := instanceCollector{}.Run(ctx, conn, platform.Info{})
		if err != nil || len(rows) != 1 {
			_ = conn.Close(ctx)
			cancel()
			t.Fatalf("SETTINGSMASK %s: the instance read: %v (%d rows)", ver, err, len(rows))
		}
		list, b := settingsListOf(t, ver, rows[0])
		if strings.Contains(string(b), val) {
			t.Errorf("SETTINGSMASK %s: red - the settings list holds the planted value", ver)
		}
		for _, n := range planted {
			v, listed := list[n]
			switch {
			case !listed:
				t.Errorf("SETTINGSMASK %s: %s is planted and not in the list: the row proves nothing for it", ver, n)
			case v != "<masked>":
				t.Errorf("SETTINGSMASK %s: red - %s shows %v (want <masked>)", ver, n, v)
			}
		}
		t.Logf("SETTINGSMASK %s: %d settings listed, %d planted", ver, len(list), len(planted))
		settingsSwitchLegs(ctx, t, conn, ver, planted, val)
		_ = conn.Close(ctx)
		cancel()
	}
}

// TestSettingsMaskNamesOnAServer (PGVIGIL_LAB_PG_DSNS, as above): the two value expressions of the instance read run by
// each server's own regular expressions over a name list - a custom name ending in 'command', one with each credential
// word (password, secret, token, key, pwd), krb_server_keyfile, basebackup_to_shell.command - beside settings they must
// leave alone (work_mem, application_name) and a value with a password= keyword. Under on every credential name is
// '<masked>', the plain ones are as given and the keyword is cut; under off (v0.3.0's expression) the custom names are as
// given - the tag's exposure, logged.
func TestSettingsMaskNamesOnAServer(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_LAB_PG_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_LAB_PG_DSNS is not set")
	}
	const val = "FAKEk0set"
	credential := []string{"app.upload_command", "app.db_password", "app.api_secret", "app.api_token", "app.signing_key",
		"app.db_pwd", "krb_server_keyfile", "basebackup_to_shell.command"}
	plain := map[string]string{"work_mem": "4MB", "application_name": "psql"}
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			cancel()
			t.Fatalf("SETTINGSNAMES connect: %v", err)
		}
		var ver string
		_ = conn.QueryRow(ctx, `SELECT current_setting('server_version')`).Scan(&ver)
		in := map[string]string{"app.conn": "host=h password=" + val}
		for _, n := range credential {
			in[n] = "x " + val
		}
		for n, v := range plain {
			in[n] = v
		}
		b, _ := json.Marshal(in)
		rows, err := conn.Query(ctx, `SELECT name, `+settingValueOn+` AS v_on, `+settingValueOff+` AS v_off
		  FROM (SELECT key AS name, value AS setting FROM jsonb_each_text($1::jsonb)) s`, string(b))
		if err != nil {
			_ = conn.Close(ctx)
			cancel()
			t.Fatalf("SETTINGSNAMES %s: %v", ver, err)
		}
		on, off := map[string]string{}, map[string]string{}
		for rows.Next() {
			var n, a, z string
			if err := rows.Scan(&n, &a, &z); err != nil {
				t.Fatalf("SETTINGSNAMES %s: %v", ver, err)
			}
			on[n], off[n] = a, z
		}
		rows.Close()
		_ = conn.Close(ctx)
		cancel()
		shown := 0
		for _, n := range credential {
			if on[n] != "<masked>" {
				t.Errorf("SETTINGSNAMES %s: red - on: %s gives %q (want <masked>)", ver, n, on[n])
			}
			if strings.Contains(off[n], val) {
				shown++
			}
		}
		for n, v := range plain {
			if on[n] != v || off[n] != v {
				t.Errorf("SETTINGSNAMES %s: red - %s is not as given: on %q, off %q (want %q)", ver, n, on[n], off[n], v)
			}
		}
		if on["app.conn"] != "host=h password=<masked>" || off["app.conn"] != "host=h password=<masked>" {
			t.Errorf("SETTINGSNAMES %s: red - the password= keyword: on %q, off %q", ver, on["app.conn"], off["app.conn"])
		}
		t.Logf("SETTINGSNAMES %s: under off (v0.3.0's expression) %d of the %d credential names are as given", ver, shown, len(credential))
	}
}

// TestRolesConfigMaskOnAServer (PGVIGIL_LAB_PG_DSNS, as above): a role's ALTER ROLE ... SET entries through the roles
// read's own statement on each server. A role of the row's own (dropped by a cleanup registered first) carries a 'pwd'
// name, a name ending in 'command', a password= keyword and a plain entry. Under on the first three are '<name>=********'
// and the plain one is kept; under off (v0.3.0's rule) the 'pwd' and 'command' entries are as given - the tag's exposure.
func TestRolesConfigMaskOnAServer(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_LAB_PG_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_LAB_PG_DSNS is not set")
	}
	const val = "FAKEk0set"
	role := "pgv_rolemask_" + strconv.Itoa(os.Getpid())
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			cancel()
			t.Fatalf("ROLESMASK connect: %v", err)
		}
		var ver string
		_ = conn.QueryRow(ctx, `SELECT current_setting('server_version')`).Scan(&ver)
		t.Cleanup(func() {
			cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
			defer ccancel()
			if c, err := pgx.Connect(cctx, dsn); err == nil {
				_, _ = c.Exec(cctx, `DROP ROLE IF EXISTS `+role)
				_ = c.Close(cctx)
			}
		})
		for _, q := range []string{`CREATE ROLE ` + role + ` NOLOGIN`,
			`ALTER ROLE ` + role + ` SET app.db_pwd = '` + val + `'`,
			`ALTER ROLE ` + role + ` SET app.upload_command = 'curl -u u:` + val + ` h'`,
			`ALTER ROLE ` + role + ` SET app.conn = 'host=h password=` + val + `'`,
			`ALTER ROLE ` + role + ` SET search_path = 'app'`} {
			if _, err := conn.Exec(ctx, q); err != nil {
				t.Fatalf("ROLESMASK %s: %s: %v", ver, q, err)
			}
		}
		for _, sw := range []string{"on", "off"} {
			var cfg []string
			if err := conn.QueryRow(ctx, `SELECT config FROM (`+rolesRolesSQLFor(sw)+`) x WHERE name = $1`, role).Scan(&cfg); err != nil {
				t.Fatalf("ROLESMASK %s %s: %v", ver, sw, err)
			}
			got := map[string]string{}
			for _, c := range cfg {
				k, v, _ := strings.Cut(c, "=")
				got[k] = v
			}
			want := map[string]string{"app.db_pwd": "********", "app.upload_command": "********", "app.conn": "********", "search_path": "app"}
			if sw == "off" {
				want["app.db_pwd"], want["app.upload_command"] = val, "curl -u u:"+val+" h"
			}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("ROLESMASK %s mask_settings %s: red - %s shows %q (want %q)", ver, sw, k, got[k], v)
				}
			}
			t.Logf("ROLESMASK %s mask_settings %s: %v", ver, sw, cfg)
		}
		_ = conn.Close(ctx)
		cancel()
	}
}

// settingsListOf is an instance row's settings list by name, and its JSON as read.
func settingsListOf(t *testing.T, ver string, row Row) (map[string]any, []byte) {
	t.Helper()
	b, _ := json.Marshal(row["non_default_settings"])
	var list []map[string]any
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatalf("SETTINGSMASK %s: the settings list does not read as a list: %v", ver, err)
	}
	got := map[string]any{}
	for _, s := range list {
		got[s["name"].(string)] = s["value"]
	}
	return got, b
}

// settingsSwitchLegs reads the instance through RunInstance under mask_settings: on - each planted setting
// '<masked>' - and off - each planted setting as the server gives it, as v0.3.0 stored it.
func settingsSwitchLegs(ctx context.Context, t *testing.T, conn *pgx.Conn, ver string, planted []string, val string) {
	t.Helper()
	for _, sw := range []string{"on", "off"} {
		rows, err := instanceCollector{}.RunInstance(ctx, conn, platform.Info{}, config.Instance{MaskSettings: sw}, nil)
		if err != nil || len(rows) != 1 {
			t.Fatalf("SETTINGSMASK %s mask_settings %s: the instance read: %v", ver, sw, err)
		}
		list, _ := settingsListOf(t, ver, rows[0])
		for _, n := range planted {
			v, _ := list[n].(string)
			switch {
			case sw == "on" && v != "<masked>":
				t.Errorf("SETTINGSMASK %s mask_settings on: red - %s shows %q (want <masked>)", ver, n, v)
			case sw == "off" && !strings.Contains(v, val):
				t.Errorf("SETTINGSMASK %s mask_settings off: red - %s shows %q (want the value as the server gives it)", ver, n, v)
			}
		}
	}
}
