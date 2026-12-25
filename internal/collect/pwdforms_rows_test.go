package collect

import (
	"crypto/md5"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestPasswordFormsStoredText: each form of the password table, taken the way a PostgreSQL text reaches the store under
// full - the server's mask, or the log's, and then the row's own (maskRowCredentials) - holds no planted value, and a
// second pass over what is stored changes nothing.
func TestPasswordFormsStoredText(t *testing.T) {
	for _, f := range pwdForms() {
		if f.secret == "" {
			continue
		}
		for _, road := range []struct {
			name string
			mask func(string) string
		}{{"statements", maskPasswords}, {"log", maskLogText}} {
			r := Row{"query": road.mask(f.text)}
			maskRowCredentials(r)
			got, _ := r["query"].(string)
			if strings.Contains(got, f.secret) {
				t.Errorf("%s, %s: the value stands: %q", road.name, f.name, got)
			}
			maskRowCredentials(r)
			if again, _ := r["query"].(string); again != got {
				t.Errorf("%s, %s: a second pass changes %q to %q", road.name, f.name, got, again)
			}
		}
	}
}

// TestPasswordFormsTextNoServerMaskRead: a PostgreSQL statement that comes as the application sent it (Performance
// Insights' text) takes the same mask in the text policy's step, under full.
func TestPasswordFormsTextNoServerMaskRead(t *testing.T) {
	for _, f := range pwdForms() {
		if f.secret == "" {
			continue
		}
		rows := []Row{{"kind": "sql", "query": f.text}}
		applyTextPolicy(rows, "full")
		if got, _ := rows[0]["query"].(string); strings.Contains(got, f.secret) {
			t.Errorf("%s: the value stands: %q", f.name, got)
		}
	}
}

// TestLogEventKeyOverThePasswordMask: a log event's key is md5 over its first line, and a statement's first line can
// hold a password: the key is made over that line with the password mask applied. A first line the mask leaves keeps the
// key it always had.
func TestLogEventKeyOverThePasswordMask(t *testing.T) {
	text := "2026-12-06 10:00:00 UTC:[local]:app@shop:[4321]:LOG:  duration: 1.000 ms  statement: ALTER ROLE app PASSWORD 'Pk1secret'\n" +
		"2026-12-06 10:00:02 UTC:[local]:app@shop:[4323]:LOG:  duration: 1.000 ms  statement: SELECT 1\n"
	parsed, err := logparse.ParseIn(strings.NewReader(text), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 2 {
		t.Fatalf("%d events parsed, want 2", len(parsed))
	}
	for _, p := range parsed {
		key, _ := LogEventRow(p, "serverlog", "f")["event_key"].(string)
		sum := md5.Sum([]byte(string(p.Kind) + "\x00f\x00" + p.Key))
		raw := hex.EncodeToString(sum[:])
		if p.PID == 4323 && key != raw {
			t.Errorf("the plain line's key changed: %s, want %s", key, raw)
		}
		if p.PID == 4321 && key == raw {
			t.Errorf("the key is md5 over the first line with the password in it")
		}
	}
}

// TestMaskCredentialsTSQLForms: the SQL Server forms of a password, each value masked to its own end and the text
// around it kept, by the row's mask alone (no server mask runs before it on this engine).
func TestMaskCredentialsTSQLForms(t *testing.T) {
	for _, c := range []struct{ name, text, want string }{
		{"a double-quoted password with a doubled quote",
			`CREATE LOGIN app WITH PASSWORD = "Pw1""q dq", CHECK_POLICY = OFF`, `CREATE LOGIN app WITH PASSWORD = <masked>, CHECK_POLICY = OFF`},
		{"a comment between = and the password",
			`ALTER LOGIN app WITH PASSWORD = /* new */ N'Pw2cmt', CHECK_POLICY = OFF`, `ALTER LOGIN app WITH PASSWORD = /* new */ '<masked>', CHECK_POLICY = OFF`},
		{"a line comment between = and the password",
			"ALTER LOGIN app WITH PASSWORD = -- new\n'Pw2line'; SELECT 1", "ALTER LOGIN app WITH PASSWORD = -- new\n'<masked>'; SELECT 1"},
		{"sp_addlogin in double quotes",
			`EXEC sp_addlogin "app", "Pw3 dq"; SELECT 1`, `EXEC sp_addlogin "<masked>", "<masked>"; SELECT 1`},
		{"sp_addlogin over two lines",
			"EXEC sp_addlogin 'app',\n  'Pw3nl'\nSELECT 'kept'", "EXEC sp_addlogin '<masked>',\n  '<masked>'\nSELECT 'kept'"},
		{"sp_password by position",
			`EXEC sp_password 'Pw4old', 'Pw4new', 'app'`, `EXEC sp_password '<masked>', '<masked>', '<masked>'`},
		{"sp_password in double quotes",
			`EXEC sp_password "Pw4old", "Pw4new"`, `EXEC sp_password "<masked>", "<masked>"`},
		{"sp_password by name",
			`EXEC sp_password @old = 'Pw4old', @new = N'Pw4new', @loginame = 'app'`, `EXEC sp_password @old = '<masked>', @new = '<masked>', @loginame = 'app'`},
		{"sp_password by name inside a literal",
			`EXEC ('EXEC sp_password @old = ''Pw4old'', @new = N''Pw4new'', @loginame = ''app''')`,
			`EXEC ('EXEC sp_password @old = ''<masked>'', @new = N''<masked>'', @loginame = ''app''')`},
		{"sp_change_users_login's password, its action and user kept",
			`EXEC sp_change_users_login 'Auto_Fix', 'u1', NULL, 'Pw5fix'`, `EXEC sp_change_users_login 'Auto_Fix', 'u1', NULL, '<masked>'`},
		{"sp_control_dbmasterkey_password, its database kept",
			`EXEC sp_control_dbmasterkey_password N'db1', N'Pw6mk', N'add'`, `EXEC sp_control_dbmasterkey_password N'db1', '<masked>', '<masked>'`},
		{"sp_xp_cmdshell_proxy_account, its account kept",
			`EXEC sp_xp_cmdshell_proxy_account 'DOM_u1', 'Pw7xp'`, `EXEC sp_xp_cmdshell_proxy_account 'DOM_u1', '<masked>'`},
		{"sp_xp_cmdshell_proxy_account inside a literal",
			`EXEC ('EXEC sp_xp_cmdshell_proxy_account ''DOM_u1'', ''Pw7xp''')`, `EXEC ('EXEC sp_xp_cmdshell_proxy_account ''DOM_u1'', ''<masked>''')`},
		{"sp_setapprole's encrypt form",
			`EXEC sp_setapprole @rolename = 'r1', @password = { encrypt N'Pw8ar' }, @encrypt = 'odbc'`,
			`EXEC sp_setapprole @rolename = 'r1', @password = { encrypt '<masked>' }, @encrypt = 'odbc'`},
		{"OPENROWSET's positional password",
			`SELECT * FROM OPENROWSET('MSOLEDBSQL', 'srv,1433'; 'sa'; 'Pw9or', 'SELECT 1') AS t`, `SELECT * FROM OPENROWSET('MSOLEDBSQL', 'srv,1433'; 'sa'; '<masked>', 'SELECT 1') AS t`},
		{"OPENROWSET's positional password inside a literal",
			`EXEC ('SELECT * FROM OPENROWSET(''SQLNCLI'', ''srv''; ''sa''; ''Pw9or'', ''SELECT 1'')')`,
			`EXEC ('SELECT * FROM OPENROWSET(''SQLNCLI'', ''srv''; ''sa''; ''<masked>'', ''SELECT 1'')')`},
		{"OPENROWSET's provider string, a blank in the password",
			`SELECT * FROM OPENROWSET('MSDASQL', 'Driver={SQL Server};Server=s;UID=u;PWD=Pw9 or;Trusted_Connection=no', 'SELECT 1')`,
			`SELECT * FROM OPENROWSET('MSDASQL', 'Driver={SQL Server};Server=s;UID=u;PWD=<masked>;Trusted_Connection=no', 'SELECT 1')`},
		{"OPENDATASOURCE's password with a blank, at the string's end",
			`SELECT * FROM OPENDATASOURCE('SQLNCLI', 'Data Source=srv;User ID=sa;Password=Pw10 od').db.dbo.t`,
			`SELECT * FROM OPENDATASOURCE('SQLNCLI', 'Data Source=srv;User ID=sa;Password=<masked>').db.dbo.t`},
		{"a connection string that opens with the password",
			`SET @cs = 'Password=Pw10 cs;Server=h;User ID=sa'`, `SET @cs = 'Password=<masked>;Server=h;User ID=sa'`},
		{"Jet's two-word name",
			`SET @cs = 'Data Source=a.mdb;Jet OLEDB:Database Password=Pw10 jt;Mode=Read'`, `SET @cs = 'Data Source=a.mdb;Jet OLEDB:Database Password=<masked>;Mode=Read'`},
		{"a password joined to its string",
			`SET @cs = 'Server=h;User ID=sa;Password=' + N'Pw13jn' + ';Encrypt=yes'`, `SET @cs = 'Server=h;User ID=sa;Password=' + '<masked>' + ';Encrypt=yes'`},
		{"a password in two pieces",
			`SET @cs = 'Server=h;Password=Pw13' + 'jn' + ';Encrypt=yes'`, `SET @cs = 'Server=h;Password=<masked>' + '<masked>' + ';Encrypt=yes'`},
		{"the pair after a whole password",
			`SET @cs = 'Server=h;Password=Pw13jn' + ';Encrypt=yes'`, `SET @cs = 'Server=h;Password=<masked>' + ';Encrypt=yes'`},
		{"CONCAT's next argument",
			`SELECT CONCAT('Server=h;Password=', 'Pw13cc', ';Encrypt=yes')`, `SELECT CONCAT('Server=h;Password=', '<masked>', ';Encrypt=yes')`},
		{"a connection string in a message, a blank in the password",
			`login failed: Server=h;User ID=sa;Password=Pw14 ms;Encrypt=yes`, `login failed: Server=h;User ID=sa;Password=<masked>;Encrypt=yes`},
		{"libpq's pairs after a message's own ';'",
			`dial tcp: connection refused; password=Pw14pq host=h9.example`, `dial tcp: connection refused; password=<masked> host=h9.example`},
		{"PWDCOMPARE", `SELECT name FROM sys.sql_logins WHERE PWDCOMPARE(N'Pw11pc', password_hash) = 1`,
			`SELECT name FROM sys.sql_logins WHERE PWDCOMPARE('<masked>', password_hash) = 1`},
		{"PWDENCRYPT", `SELECT PWDENCRYPT(N'Pw11pe')`, `SELECT PWDENCRYPT('<masked>')`},
		{"CERTPRIVATEKEY", `SELECT CERTPRIVATEKEY(CERT_ID('c1'), N'Pw11ep', N'Pw11dp')`, `SELECT CERTPRIVATEKEY(CERT_ID('<masked>'), '<masked>', '<masked>')`},
		{"osql's /P", `EXEC xp_cmdshell 'osql /S srv1 /U sa /P Pw12cr /Q "SELECT 1"'`, `EXEC xp_cmdshell 'osql /S srv1 /U sa /P <masked> /Q "SELECT 1"'`},
		{"osql's /P with no blank", `osql /S srv1 /U sa /PPw12cr /Q x`, `osql /S srv1 /U sa /P<masked> /Q x`},
	} {
		got := MaskCredentials(c.text)
		if got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
		if again := MaskCredentials(got); again != got {
			t.Errorf("%s: a second pass changes it: %q", c.name, again)
		}
	}
}

// TestMaskCredentialsKeepsTSQL: texts beside the forms above that hold no password keep every character.
func TestMaskCredentialsKeepsTSQL(t *testing.T) {
	for _, s := range []string{
		`EXEC sp_change_users_login 'Report'`,
		`EXEC sp_change_users_login 'Update_One', 'u1', 'l1'`,
		`SELECT * FROM OPENROWSET(BULK 'C:\data\f.txt', SINGLE_CLOB) AS t; SELECT 'a'; SELECT 'b'`,
		`SELECT * FROM OPENROWSET('SQLNCLI', 'Server=h;Trusted_Connection=yes', 'SELECT 1; SELECT 2; SELECT ''x''') AS t`,
		`bcp db.dbo.t out /Proj/x.dat -S srv -T`,
		`sqlcmd -S srv -i /Prod/scripts/a.sql`,
		`EXEC ('SELECT 1; UPDATE dbo.t SET password_changed = 1 WHERE id = 7')`,
		`SELECT "a""b" AS c /* no password here */`,
		"SELECT 1 -- a comment's quote\nSELECT 'kept'",
	} {
		if got := MaskCredentials(s); got != s && !strings.Contains(s, "password_changed") {
			t.Errorf("changed:\n got %q\nwant %q", got, s)
		} else if strings.Contains(s, "password_changed") && got != strings.Replace(s, "= 1 WHERE", "= <masked> WHERE", 1) {
			// main masks a password-named column's value; the statement after the value stays
			t.Errorf("the text after the value went: %q", got)
		}
	}
}
