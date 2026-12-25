package collect

import (
	"strings"
	"testing"
)

// TestMaskCoveredSettingsInText: under mask_settings on, a statement text that sets a covered setting keeps no byte of
// its value. The heads are SET (SESSION or LOCAL, = or TO; ALTER SYSTEM, ALTER ROLE / USER / DATABASE / FUNCTION ... SET
// carry one), a later entry of such a list after a comma, and set_config() with a literal covered name, found wherever
// they stand - inside a comment, a literal or a function body too. From the first byte after the head's '=' / TO, or
// after the name's literal, to the end of the text the text is the mask: no reading of where a value ends. A covered
// name an UPDATE sets is masked the same way (the named cost). Plain settings are kept, and a second pass changes
// nothing.
func TestMaskCoveredSettingsInText(t *testing.T) {
	for _, c := range setTextCases() {
		got, _ := maskCoveredSettings(c.in)
		if got != c.want {
			t.Errorf("SETTEXT: red - %q masked to %q, want %q", c.in, got, c.want)
		}
		if again, _ := maskCoveredSettings(got); again != got {
			t.Errorf("SETTEXT: red - %q masked again to %q", got, again)
		}
	}
}

// TestSettingTextPrefilterIsASuperset: every text of the cases that the mask changes passes the stored rewrite's SQL
// prefilter (strpos(lower(text), 'set') > 0), so the prefilter never skips a stored text the mask would change.
func TestSettingTextPrefilterIsASuperset(t *testing.T) {
	for _, c := range setTextCases() {
		if _, did := maskCoveredSettings(c.in); did && !strings.Contains(strings.ToLower(c.in), "set") {
			t.Errorf("SETPREFILTER: red - %q is changed by the mask and skipped by the prefilter", c.in)
		}
	}
}

// setTextCases are the settings mask's text cases: each input and the text it is stored as.
func setTextCases() []struct{ in, want string } {
	const m = maskedSetting
	return []struct{ in, want string }{
		{"SET app.api_token = 'sk-live-1'", "SET app.api_token = " + m},
		{"set session app.api_token to 'x'", "set session app.api_token to " + m},
		{`SET LOCAL "app.jwt_secret" = 'x'; SELECT 1`, `SET LOCAL "app.jwt_secret" = ` + m},
		{"ALTER SYSTEM SET archive_command = 'sshpass -p x scp %p h:%f'", "ALTER SYSTEM SET archive_command = " + m},
		{"ALTER ROLE app IN DATABASE d SET app.db_pwd = 'x'", "ALTER ROLE app IN DATABASE d SET app.db_pwd = " + m},
		{"ALTER DATABASE d SET app.upload_command TO 'curl -u u:x h'", "ALTER DATABASE d SET app.upload_command TO " + m},
		{"SELECT set_config('app.api_token', 'x', false)", "SELECT set_config('app.api_token' " + m},
		// a first argument that is not one plain '...' literal alone before the comma is a name not known: covered, masked
		// from the first byte after the opening parenthesis
		{"SELECT set_config(E'app.api_token', 'x', false)", "SELECT set_config( " + m},
		{"SELECT set_config($$app.api_token$$, 'sk1', false)", "SELECT set_config( " + m},
		{"SELECT set_config(U&'app.api_token', 'sk1', false)", "SELECT set_config( " + m},
		{`SELECT set_config(E'app.api_t\x6fken', 'sk1', false)`, "SELECT set_config( " + m},
		{"SELECT set_config(CAST('app.api_token' AS text), 'sk1', false)", "SELECT set_config( " + m},
		{"SELECT set_config(text 'app.api_token', 'sk1', false)", "SELECT set_config( " + m},
		{"SELECT set_config(('app.api_token'), 'sk1', false)", "SELECT set_config( " + m},
		{"SELECT set_config('app.'\n'api_token', 'sk1', false)", "SELECT set_config( " + m},
		{"SELECT set_config('app.api\\_token', 'sk1', false)", "SELECT set_config( " + m},
		// set_config in any case, with a schema, its name quoted
		{"SELECT pg_catalog.set_config('app.api_token', 'sk1', false)", "SELECT pg_catalog.set_config('app.api_token' " + m},
		{`SELECT "set_config"('app.api_token', 'sk1', false)`, `SELECT "set_config"('app.api_token' ` + m},
		{"SELECT SET_CONFIG('app.api_token', 'sk1', false)", "SELECT SET_CONFIG('app.api_token' " + m},
		// a comment is white space in every head: between SET and the name, before '=' or TO, inside set_config's parentheses
		{"SET /*t*/ app.api_token = 'sk1'", "SET /*t*/ app.api_token = " + m},
		{"SET /* a /* nested */ b */ app.api_token = 'sk1'", "SET /* a /* nested */ b */ app.api_token = " + m},
		{"SET app.api_token -- c\n= 'sk1'", "SET app.api_token -- c\n= " + m},
		{"SELECT set_config( /* c */ 'app.api_token', 'sk1', false)", "SELECT set_config( /* c */ 'app.api_token' " + m},
		// a name that is not a plain or double-quoted ASCII identifier is covered
		{`SET U&"app.api_token" = 'sk1'`, `SET U&"app.api_token" = ` + m},
		{`SET U&"app!002eapi_token" UESCAPE '!' = 'sk1'`, `SET U&"app!002eapi_token" UESCAPE '!' = ` + m},
		{"SET café.api_token = 'sk1'", "SET café.api_token = " + m},
		{"SELECT set_config( 'App.Api_Token' , 'x', false)", "SELECT set_config( 'App.Api_Token' " + m},
		// a list whose first name is not covered and whose second is (a function's settings as the schema read stores them)
		{"set search_path=app, app.api_token=x", "set search_path= " + m},
		{"language sql set search_path=public, pg_temp, app.secret_key=abc", "language sql set search_path= " + m},
		// an UPDATE that sets a column whose name the test covers
		{"UPDATE t SET api_key = 'k' WHERE id = 1", "UPDATE t SET api_key = " + m},
		{"UPDATE t SET a = 1, api_key = 'k' WHERE id = 1", "UPDATE t SET a = " + m},
		// a head inside a comment, and inside a dollar-quoted body
		{"SELECT 1 /* SET app.api_token = later */ FROM t", "SELECT 1 /* SET app.api_token = " + m},
		{"DO $$ BEGIN PERFORM set_config('app.api_token', 'x', true); END $$", "DO $$ BEGIN PERFORM set_config('app.api_token' " + m},
		// kept: nothing covered is set
		{"SET work_mem = '64MB'", "SET work_mem = '64MB'"},
		{"SET search_path TO app, public", "SET search_path TO app, public"},
		{"RESET app.api_token", "RESET app.api_token"},
		{"SET ROLE app_owner", "SET ROLE app_owner"},
		{"SELECT set_config('work_mem', '1GB', false)", "SELECT set_config('work_mem', '1GB', false)"},
		{"SELECT token, api_key FROM t WHERE id = 1", "SELECT token, api_key FROM t WHERE id = 1"},
		{"ALTER ROLE app SET app.api_token FROM CURRENT", "ALTER ROLE app SET app.api_token FROM CURRENT"},
		// the one set_config form left alone: an argument list with no string constant (the statements' own text)
		{"SELECT set_config($1, $2, false)", "SELECT set_config($1, $2, false)"},
		// a comment that only names a setting
		{"SELECT 1 -- app.api_token is rotated monthly", "SELECT 1 -- app.api_token is rotated monthly"},
		{`SET "work_mem" = '1GB'`, `SET "work_mem" = '1GB'`},
	}
}
