package collect

import (
	"strings"
	"testing"
)

// TestMaskTSQLPlaces: where a SQL Server password can stand in a statement beside comments, quotes of both kinds, joins
// and dynamic SQL: the value goes, whole, and a second pass changes nothing.
func TestMaskTSQLPlaces(t *testing.T) {
	for _, c := range []struct{ name, text, want string }{
		// the literal a value is joined to
		{"a blank in the first piece", `SET @cs = 'Server=h;PWD=Pw 13' + 'jn' + ';Encrypt=yes'`, `SET @cs = 'Server=h;PWD=<masked>' + '<masked>' + ';Encrypt=yes'`},
		{"a blank at the first piece's end", `SET @cs = 'Server=h;PWD=Pw13 ' + 'jn' + ';Encrypt=yes'`, `SET @cs = 'Server=h;PWD=<masked> ' + '<masked>' + ';Encrypt=yes'`},
		{"a piece that opens with a prefix's letter and holds a ';'", `SET @cs = 'Server=h;Password=' + 'en;Pw13' + ';Encrypt=yes'`, `SET @cs = 'Server=h;Password=' + '<masked>' + ';Encrypt=yes'`},
		{"three pieces", `SET @cs = 'Server=h;Password=' + 'Pw1' + 'Pw2' + ';Encrypt=yes'`, `SET @cs = 'Server=h;Password=' + '<masked>' + '<masked>' + ';Encrypt=yes'`},
		{"CONCAT, the value in two arguments", `SELECT CONCAT('Server=h;Password=Pw13', 'jn', ';Encrypt=yes')`, `SELECT CONCAT('Server=h;Password=<masked>', '<masked>', ';Encrypt=yes')`},
		{"a double-quoted piece", `SET @cs = 'Server=h;Password=' + "Pw13jn" + ';Encrypt=yes'`, `SET @cs = 'Server=h;Password=' + "<masked>" + ';Encrypt=yes'`},
		{"a join inside a literal", `EXEC ('SET @cs = ''Server=h;Password='' + ''Pw13jn''')`, `EXEC ('SET @cs = ''Server=h;Password=''<masked>''')`},
		// what stands between = and the value
		{"a comment, then double quotes", `CREATE LOGIN app WITH PASSWORD = /* new */ "Pw2cmt", CHECK_POLICY = OFF`, `CREATE LOGIN app WITH PASSWORD = /* new */ <masked>, CHECK_POLICY = OFF`},
		{"a nested comment", `ALTER LOGIN app WITH PASSWORD = /* outer /* inner */ end */ N'Pw2cmt'`, `ALTER LOGIN app WITH PASSWORD = /* outer /* inner */ end */ '<masked>'`},
		{"a comment, then a hash", `CREATE LOGIN app WITH PASSWORD = /* hash */ 0x0200DEADBEEF HASHED`, `CREATE LOGIN app WITH PASSWORD = /* hash */ '<masked>' HASHED`},
		{"a comment inside dynamic SQL", `EXEC ('ALTER LOGIN app WITH PASSWORD = /* new */ N''Pw2cmt'', CHECK_POLICY = OFF')`, `EXEC ('ALTER LOGIN app WITH PASSWORD = /* new */ ''<masked>'', CHECK_POLICY = OFF')`},
		{"N'' inside dynamic SQL", `EXEC ('CREATE LOGIN app WITH PASSWORD = N''Pw2nq'', CHECK_POLICY = OFF')`, `EXEC ('CREATE LOGIN app WITH PASSWORD = ''<masked>'', CHECK_POLICY = OFF')`},
		{"encrypt, then double quotes", `EXEC sp_setapprole @rolename = 'r1', @password = { encrypt "Pw8ar" }`, `EXEC sp_setapprole @rolename = 'r1', @password = { encrypt <masked> }`},
		// OPENROWSET's parts
		{"OPENROWSET in double quotes", `SELECT * FROM OPENROWSET('MSOLEDBSQL', 'srv,1433'; 'sa'; "Pw9or", 'SELECT 1') AS t`, `SELECT * FROM OPENROWSET('MSOLEDBSQL', 'srv,1433'; 'sa'; "<masked>", 'SELECT 1') AS t`},
		{"OPENROWSET after a call's comma", `SELECT * FROM OPENROWSET(COALESCE(@p, 'MSOLEDBSQL'), 'srv'; 'sa'; 'Pw9or', 'SELECT 1')`, `SELECT * FROM OPENROWSET(COALESCE(@p, 'MSOLEDBSQL'), 'srv'; 'sa'; '<masked>', 'SELECT 1')`},
		{"OPENROWSET after a comment's comma", `SELECT * FROM OPENROWSET('MSOLEDBSQL', /* srv, port */ 'srv'; 'sa'; 'Pw9or', 'SELECT 1')`, `SELECT * FROM OPENROWSET('MSOLEDBSQL', /* srv, port */ 'srv'; 'sa'; '<masked>', 'SELECT 1')`},
		// an EXEC's arguments
		{"a ';' in a password inside dynamic SQL", `EXEC ('EXEC sp_password ''old;pw'', ''Pw4new'', ''app''')`, `EXEC ('EXEC sp_password ''<masked>'', ''<masked>'', ''<masked>''')`},
		{"comments before named arguments", `EXEC sp_password @old = /* c */ 'Pw4old', @new = /* c */ 'Pw4new', @loginame = 'app'`, `EXEC sp_password @old = /* c */ '<masked>', @new = /* c */ '<masked>', @loginame = 'app'`},
		{"by position, then by name", `EXEC sp_password 'Pw4old', 'Pw4new', @loginame = 'app'`, `EXEC sp_password '<masked>', '<masked>', @loginame = 'app'`},
		{"a quote in a comment", `EXEC sp_addlogin 'app' /* don't */, 'Pw3cm'; SELECT 'kept'`, `EXEC sp_addlogin '<masked>' /* don't */, '<masked>'; SELECT 'kept'`},
		{"a line comment after a comma", "EXEC sp_addlogin 'app', -- comment\n 'Pw3cm'\nSELECT 'kept'", "EXEC sp_addlogin '<masked>', -- comment\n '<masked>'\nSELECT 'kept'"},
		{"the arguments on the next line", "EXEC sp_addlogin\n  'app', 'Pw3nl'", "EXEC sp_addlogin\n  '<masked>', '<masked>'"},
		// a connection string's value
		{"Database Password", `SET @cs = 'Data Source=s;Database Password=Pw10 my secret;Mode=Read'`, `SET @cs = 'Data Source=s;Database Password=<masked>;Mode=Read'`},
		{"a next name with a ':'", `SET @cs = 'Password=Pw10 cs;Jet OLEDB:Engine Type=5'`, `SET @cs = 'Password=<masked>;Jet OLEDB:Engine Type=5'`},
		{"a value that opens with a comma", `SET @cs = 'Server=h;Password=,Pw10cm;Encrypt=yes'`, `SET @cs = 'Server=h;Password=<masked>;Encrypt=yes'`},
		{"a double quote in the value", `SET @cs = 'Server=h;Password=Pw10"dq;Encrypt=yes'`, `SET @cs = 'Server=h;Password=<masked>;Encrypt=yes'`},
		{"a single quote in the value", `SET @cs = 'Server=h;Password=Pw10''sq;Encrypt=yes'`, `SET @cs = 'Server=h;Password=<masked>;Encrypt=yes'`},
		{"a string in a message that opens with the password", `login failed: Password=Pw14 ms;Server=h`, `login failed: Password=<masked>;Server=h`},
		{"a string an earlier mask read to its blank", `SELECT 'Server=h;User ID=sa;PWD=<masked> Secret;Encrypt=yes'`, `SELECT 'Server=h;User ID=sa;PWD=<masked>;Encrypt=yes'`},
		// a client tool's line
		{"/P glued to a value with a '/'", `osql /S srv1 /U sa /PPw12/cr /Q x`, `osql /S srv1 /U sa /P<masked> /Q x`},
	} {
		got := MaskCredentials(c.text)
		if got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
		if again := MaskCredentials(got); again != got {
			t.Errorf("%s: a second pass changes it: %q", c.name, again)
		}
	}
	for _, s := range []string{ // no password: kept whole
		`sqlcmd -S srv -i /Prod -Q "SELECT 1"`,
		"EXEC sp_addlogin\nSELECT 'kept'",
		`SELECT 'a' + 'b', "c" -- password policy`,
	} {
		if got := MaskCredentials(s); got != s {
			t.Errorf("changed:\n got %q\nwant %q", got, s)
		}
	}
	if got := MaskCredentials(`login failed; password = Pw14 for user app`); got != `login failed; password = <masked> for user app` {
		t.Errorf("a message's words after the value went: %q", got)
	}
}

// TestTwoMasksOverOneStatement: PostgreSQL's mask keeps the quote that closes the literal around a pair, so the mask
// that runs over its output reads the statement's later quotes the right way round.
func TestTwoMasksOverOneStatement(t *testing.T) {
	for _, c := range []struct{ name, text, want string }{
		{"a password after a kept FROM", `SELECT 'host=h password = s1x' FROM t WHERE note = 'ok' AND passwd = 'Pw16b'`,
			`SELECT 'host=h password=<masked>' FROM t WHERE note = 'ok' AND passwd = '<masked>'`},
		{"a semicolon string, then FROM", `SELECT 'Server=h;Password=Pw16c' FROM t WHERE id = 1`, `SELECT 'Server=h;Password=<masked>' FROM t WHERE id = 1`},
		{"a semicolon string with a blank in the value", `SELECT 'Server=h;User ID=sa;PWD=Pw16 d;Encrypt=yes'`, `SELECT 'Server=h;User ID=sa;PWD=<masked>;Encrypt=yes'`},
	} {
		rows := []Row{{"kind": "session", "query": c.text}}
		applyTextPolicy(rows, "full")
		got, _ := rows[0]["query"].(string)
		if got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
		if log := maskLogText(c.text); log != c.want {
			t.Errorf("%s, the log's:\n got %q\nwant %q", c.name, log, c.want)
		}
		// a second pass may take more (a libpq value runs on past a ';'), never show more
		applyTextPolicy(rows, "full")
		if again, _ := rows[0]["query"].(string); strings.Contains(again, "Pw16") || len(again) > len(got) {
			t.Errorf("%s: a second pass shows more: %q", c.name, again)
		}
	}
}

// TestMaskQuotedWords: the words the server's message keeps beside a statement the mask changed.
func TestMaskQuotedWords(t *testing.T) {
	for _, c := range []struct{ msg, stmt, want string }{
		{`syntax error at or near ""Pw17dq"" at character 25`, `ALTER ROLE app PASSWORD "Pw17dq"`, `syntax error at or near "<masked>" at character 25`},
		{`syntax error at or near "pass" at character 25`, `ALTER ROLE app PASSWORD pass`, `syntax error at or near "<masked>" at character 25`},
		{`syntax error at or near "masked" at character 25`, `ALTER ROLE app PASSWORD masked`, `syntax error at or near "<masked>" at character 25`},
		{`duplicate key value violates unique constraint "users_email_key"`, `UPDATE users SET password = 'Pw17k'`, `duplicate key value violates unique constraint "users_email_key"`},
		{`relation "users" does not exist`, `UPDATE users SET password = 'Pw17k'`, `relation "users" does not exist`},
		{`invalid input syntax for type integer: "PwA17"`, `SELECT dblink_connect(E'password=Pw\x41\x317')`, `invalid input syntax for type integer: "<masked>"`},
	} {
		m := maskLogText(c.stmt)
		if m == c.stmt {
			t.Errorf("the mask left %q", c.stmt)
		}
		if got := maskQuotedWords(c.msg, c.stmt, m); got != c.want {
			t.Errorf("beside %q:\n got %q\nwant %q", c.stmt, got, c.want)
		}
	}
	if strings.Contains(maskQuotedWords(`erreur de syntaxe sur ou près de « Pw17fr »`, `ALTER ROLE a PASSWORD Pw17fr`, `ALTER ROLE a PASSWORD '<masked>'`), "Pw17fr") {
		t.Error("a translated message keeps the value")
	}
}
