package collect

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/platform"
)

// TestSettingNameCoveredTwin: the Go twin of the covered-name test covers by name the seven, a name ending in
// 'command', a name holding pass, pwd, secret, token or key, in any case, and leaves plain settings. It reads the Go side
// alone; TestSettingCoveredTwinsOverOneList compares the two sides over one list.
func TestSettingNameCoveredTwin(t *testing.T) {
	for _, n := range []string{"primary_conninfo", "ssl_key_file", "archive_command", "app.upload_command", "app.db_password",
		"APP.DB_PWD", "app.api_secret", "app.api_token", "app.signing_key", "krb_server_keyfile", "client_tls_key_file", "auth_query_password"} {
		if !settingNameCovered(n) {
			t.Errorf("SETTINGTWIN: red - %s is not covered", n)
		}
	}
	for _, n := range []string{"work_mem", "application_name", "pool_mode", "max_client_conn", "search_path", "app.commander"} {
		if settingNameCovered(n) {
			t.Errorf("SETTINGTWIN: red - the plain %s is covered", n)
		}
	}
}

// TestPoolerConfigValueWord: a SHOW CONFIG value that holds a credential word, under a key no name rule covers -
// PgBouncer 1.25.0's auth_ldap_options can hold the LDAP bind password (ldapbindpasswd, one of PostgreSQL's LDAP
// options) - is stored as '<masked>' under mask_settings on; off keeps it as the pooler gives it; a plain value
// (auth_type ldap) stays under both.
func TestPoolerConfigValueWord(t *testing.T) {
	const bind = "FAKEk0ldap"
	ldap := `ldapurl="ldap://ldap.example.net/dc=example,dc=net?uid?sub" ldapbinddn="cn=pgb,dc=example,dc=net" ldapbindpasswd="` + bind + `"`
	conf := []map[string]any{{"key": "auth_type", "value": "ldap", "changeable": "yes"},
		{"key": "auth_ldap_options", "value": ldap, "changeable": "yes"}}
	for _, sw := range []string{"on", "off"} {
		got := map[string]any{}
		for _, r := range maskPoolerConfig(pgBouncerRows("PgBouncer 1.25.0", nil, nil, nil, nil, conf), sw) {
			if r["kind"] == "config" {
				got[r["key"].(string)] = r["value"]
			}
		}
		v, _ := got["auth_ldap_options"].(string)
		if sw == "on" && v != maskedSetting || sw == "off" && v != ldap {
			t.Errorf("POOLERVALUE mask_settings %s: red - auth_ldap_options shows %q", sw, v)
		}
		if got["auth_type"] != "ldap" {
			t.Errorf("POOLERVALUE mask_settings %s: red - the plain auth_type shows %v", sw, got["auth_type"])
		}
	}
}

// TestPoolerConfigMask: PgBouncer's SHOW CONFIG rows under mask_settings - on: a key the mask covers by its name keeps
// its key and shows '<masked>' (a key file's path among them), every other key as the pooler gives it; off: every value
// as given, as v0.3.0 stored it.
func TestPoolerConfigMask(t *testing.T) {
	conf := []map[string]any{{"key": "client_tls_key_file", "value": "/etc/FAKEk0pool.key", "changeable": "no"},
		{"key": "auth_query_password", "value": "FAKEk0pool", "changeable": "yes"}, {"key": "pool_mode", "value": "session", "changeable": "yes"}}
	for _, sw := range []string{"on", "off"} {
		got := map[string]any{}
		for _, r := range maskPoolerConfig(pgBouncerRows("PgBouncer 1.24.1", nil, nil, nil, nil, conf), sw) {
			if r["kind"] == "config" {
				got[r["key"].(string)] = r["value"]
			}
		}
		for _, k := range []string{"client_tls_key_file", "auth_query_password"} {
			v, _ := got[k].(string)
			if sw == "on" && v != maskedSetting || sw == "off" && !strings.Contains(v, "FAKEk0pool") {
				t.Errorf("POOLERMASK mask_settings %s: red - %s shows %q", sw, k, v)
			}
		}
		if got["pool_mode"] != "session" {
			t.Errorf("POOLERMASK mask_settings %s: red - the plain pool_mode shows %v", sw, got["pool_mode"])
		}
	}
}

// TestSessionSetsMaskOnAServer (PGVIGIL_LAB_PG_DSNS, each server with pg_stat_statements preloaded; skipped without): a
// session's SET of a covered name and of a plain one, read back by the session_sets collector from pg_stat_statements'
// utility rows. Under mask_settings on the covered name's value is not kept and its statement is 'SET <name> =
// <masked>'; the plain one keeps both. Under off (v0.3.0) the covered value and its statement stand as typed - the tag's
// exposure, logged.
func TestSessionSetsMaskOnAServer(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_LAB_PG_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_LAB_PG_DSNS is not set")
	}
	const val = "FAKEk0sess"
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			cancel()
			t.Fatalf("SESSIONSETS connect: %v", err)
		}
		var ver, pre string
		var num int
		_ = conn.QueryRow(ctx, `SELECT current_setting('server_version'), current_setting('server_version_num')::int,
		       current_setting('shared_preload_libraries')`).Scan(&ver, &num, &pre)
		if !strings.Contains(pre, "pg_stat_statements") {
			t.Logf("SESSIONSETS %s: NOT RUN - pg_stat_statements is not preloaded (%q)", ver, pre)
			_ = conn.Close(ctx)
			cancel()
			continue
		}
		for _, q := range []string{`CREATE EXTENSION IF NOT EXISTS pg_stat_statements`, `SELECT pg_stat_statements_reset()`,
			`SET app.api_token = '` + val + `'`, `SET work_mem = '64MB'`, `RESET work_mem`} {
			if _, err := conn.Exec(ctx, q); err != nil {
				t.Fatalf("SESSIONSETS %s: %s: %v", ver, q, err)
			}
		}
		for _, sw := range []string{"on", "off"} {
			rows, err := sessionSetsCollector{}.RunInstance(ctx, conn, platform.Info{HasPgStatStmts: true}, config.Instance{QueryText: "full", MaskSettings: sw}, nil)
			if err != nil {
				t.Fatalf("SESSIONSETS %s %s: %v", ver, sw, err)
			}
			var tok, plain Row
			for _, r := range rows {
				if r["kind"] == "set" && r["command"] == "SET" && r["setting"] == "app.api_token" {
					tok = r
				}
				if r["kind"] == "set" && r["command"] == "SET" && r["setting"] == "work_mem" {
					plain = r
				}
			}
			if tok == nil || plain == nil {
				t.Errorf("SESSIONSETS %s %s: the two SETs were not read (covered %v, plain %v)", ver, sw, tok != nil, plain != nil)
				continue
			}
			q, _ := tok["query"].(string)
			switch sw {
			case "on":
				if tok["value"] != nil || q != "SET app.api_token = "+maskedSetting {
					t.Errorf("SESSIONSETS %s on: red - the covered SET keeps value %v, statement %q", ver, tok["value"], q)
				}
			case "off":
				// from PostgreSQL 18 pg_stat_statements writes a SET's value as $1: the server hides it before pgvigil reads it
				// (17.12 still writes the value as typed, 18.7 writes $1, both read on the lab servers)
				if num >= 180000 && (tok["value"] != nil || strings.Contains(q, val)) ||
					num < 180000 && (tok["value"] != val || !strings.Contains(q, val)) {
					t.Errorf("SESSIONSETS %s off: red - the covered SET is not as the server gives it: value %v, statement %q", ver, tok["value"], q)
				}
			}
			if num < 180000 && plain["value"] != "64MB" || num >= 180000 && plain["value"] != nil {
				t.Errorf("SESSIONSETS %s %s: red - the plain SET's value is %v", ver, sw, plain["value"])
			}
			t.Logf("SESSIONSETS %s %s: covered value %v, statement %q", ver, sw, tok["value"], q)
		}
		_ = conn.Close(ctx)
		cancel()
	}
}
