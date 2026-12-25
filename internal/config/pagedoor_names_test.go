package config

import (
	"strings"
	"testing"
)

// A page instance's refusal names a key only from the drivers' own lists, in the list's spelling, and never a value:
// a SQL Server credential whose password was written with a ';' as it is, and a PostgreSQL keyword credential whose
// password was written with a space as it is, carry the password's tail (W0mark) as a key, as a fedauth value and as a
// known key's value; the refusal holds none of it. A key the driver knows prints as the list writes it ('WSID' is
// workstation id); a name the driver does not know ('Sslmode' to pgconn, which compares keys as written) prints as the
// fixed words.
func TestPageDoorNamesComeFromTheList(t *testing.T) {
	for _, c := range []struct{ label, engine, dsn, want, not string }{
		{"SQL Server, the mark as a key", EngineSQLServer, "server=b;user id=r;password=Ab3;W0mark=1;database=d", "is not one a page door opens", ""},
		{"SQL Server, the mark as a krb5- key", EngineSQLServer, "server=b;user id=r;password=Ab3;krb5-W0mark=1;database=d", "is not one a page door opens", ""},
		{"SQL Server, the mark as a fedauth value", EngineSQLServer, "server=b;user id=r;password=Ab3;fedauth=W0mark;database=d", "own identity", ""},
		{"SQL Server, the mark as a known key's value", EngineSQLServer, "server=b;user id=r;password=Ab3;workstation id=W0mark;database=d", "driver option workstation id is not one", ""},
		{"SQL Server, a synonym in the list's spelling", EngineSQLServer, "server=b;user id=r;password=Ab3;WSID=x;database=d", "driver option workstation id is not one", "WSID"},
		{"SQL Server, a known fedauth value in the list's spelling", EngineSQLServer, "server=b;user id=r;password=Ab3;fedauth=activedirectorymsi;database=d", "own identity (fedauth=ActiveDirectoryMSI)", "activedirectorymsi"},
		{"PostgreSQL, the mark as a key", EnginePostgres, "host=b user=r password=Ab3 W0mark=1 dbname=d", "is not one a page door opens", ""},
		{"PostgreSQL, the mark as a known key's value", EnginePostgres, "host=b user=r password=Ab3 application_name=W0mark dbname=d", "driver option application_name is not one", ""},
		{"PostgreSQL, the mark as an identity key's value", EnginePostgres, "host=b user=r password=Ab3 krbsrvname=W0mark dbname=d", "own identity (krbsrvname)", ""},
		{"PostgreSQL, a name pgconn does not know", EnginePostgres, "host=b user=r password=Ab3 Sslmode=require dbname=d", "is not one a page door opens", "Sslmode"},
	} {
		got := PageDSNRefusal("p1", c.engine, c.dsn)
		t.Logf("%s: %q", c.label, got)
		if strings.Contains(strings.ToLower(got), "w0mark") || strings.Contains(got, "Ab3") {
			t.Errorf("%s: the refusal holds the password's part: %q", c.label, got)
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: %q does not give %q", c.label, got, c.want)
		}
		if c.not != "" && strings.Contains(got, c.not) {
			t.Errorf("%s: %q prints %q as the string writes it", c.label, got, c.not)
		}
	}
	// go-mssqldb folds a synonym into its key in the key=value form alone (msdsn splitConnectionString's adoSynonyms):
	// its URL reader keeps a query key as written in lower case (splitConnectionStringURL) and its ODBC reader in lower
	// case with its closing spaces dropped (normalizeOdbcKey), and neither reads a synonym. A page row's options go into
	// the URL BuildDSN writes, so 'Initial Catalog' there is no database the driver opens - the door refuses it, naming it
	// as the synonym list spells it, as public main does; in a key=value credential the driver itself folds it.
	for _, c := range []struct{ label, dsn, want string }{
		{"URL, initial catalog", "sqlserver://r:Ab3@b?initial+catalog=erp", "driver option initial catalog is not one a page door opens"},
		{"URL, application intent", "sqlserver://r:Ab3@b?application+intent=ReadOnly", "driver option application intent is not one a page door opens"},
		{"ODBC, initial catalog", "odbc:server=b;user id=r;password=Ab3;initial catalog=erp", "driver option initial catalog is not one a page door opens"},
		{"key=value, initial catalog (the driver folds it)", "server=b;user id=r;password=Ab3;initial catalog=erp", ""},
	} {
		got := PageDSNRefusal("p1", EngineSQLServer, c.dsn)
		t.Logf("%s: %q", c.label, got)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.label, got, c.want)
		}
	}
	for _, c := range []struct{ options, want string }{
		{"Initial Catalog=erp", "driver option initial catalog is not one a page door opens"},
		{"Application Intent=ReadOnly", "driver option application intent is not one a page door opens"},
		{"database=erp&applicationintent=ReadOnly", ""},
	} {
		got := PageDoorRefusal("p1", EngineSQLServer, "sql", c.options)
		t.Logf("options %q: %q", c.options, got)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("options %q: %q, want %q", c.options, got, c.want)
		}
	}
	// the page row's own driver options (PageDoorRefusal) the same
	for _, c := range []struct{ engine, auth, options string }{
		{EngineSQLServer, "sql", "W0mark=1"},
		{EngineSQLServer, "sql", "krb5-W0mark=1"},
		{EnginePostgres, "password", "W0mark=1"},
	} {
		got := PageDoorRefusal("p1", c.engine, c.auth, c.options)
		t.Logf("%s options %q: %q", c.engine, c.options, got)
		if got == "" || strings.Contains(strings.ToLower(got), "w0mark") {
			t.Errorf("%s options %q: want a refusal without the mark, got %q", c.engine, c.options, got)
		}
	}
}
