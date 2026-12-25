package collect

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestSettingCoveredTwinsOverOneList (PGVIGIL_REPO_DSN, any PostgreSQL server): the settings mask's name test in SQL
// (settingCovered) and in Go (settingNameCovered) give the same answer for every name of one list - the seven named
// settings, a name ending in 'command', each covered word, names in another case, names neither covers, the core enum
// and boolean settings of a covered name (settingTypedCore) and the typed settings of a covered name that stay covered.
func TestSettingCoveredTwinsOverOneList(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	names := []string{"primary_conninfo", "PRIMARY_CONNINFO", "archive_command", "Restore_Command", "ssl_key_file", "SSL_KEY_FILE",
		"basebackup_to_shell.command", "app.upload_command", "app.commander", "app.command_timeout", "app.jwt_secret", "APP.JWT_SECRET",
		"app.db_pwd", "app.api_token", "app.api_key", "app.keyword_list", "app.passenger", "work_mem", "search_path", "statement_timeout",
		"shared_preload_libraries", "app.tenant", "password_encryption", "PASSWORD_ENCRYPTION", "md5_password_warnings",
		"ssl_passphrase_command_supports_reload", "rds.accepted_password_auth_method", "azure.accepted_password_auth_method",
		"max_index_keys", "krb_server_keyfile"}
	rows, err := conn.Query(ctx, `SELECT n, `+settingCovered("n")+` FROM unnest($1::text[]) n`, names)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var n string
		var sql bool
		if err := rows.Scan(&n, &sql); err != nil {
			t.Fatal(err)
		}
		seen++
		if goSide := settingNameCovered(n); goSide != sql {
			t.Errorf("SETTINGTWINS: red - %q: SQL says %v, Go says %v", n, sql, goSide)
		}
	}
	if seen != len(names) {
		t.Errorf("SETTINGTWINS: %d names read, want %d", seen, len(names))
	}
}
