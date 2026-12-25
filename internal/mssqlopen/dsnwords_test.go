package mssqlopen

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// mssqlDSNWordsForms are SQL Server connection strings the driver does not parse whose message would repeat a part
// of the password: in the key=value form a password with an unescaped ';' ends there, and its tail is read as other
// keys - a port, a log level - whose bad value the driver's message quotes; in the ODBC form an unclosed brace makes
// the message name the place where the text ended (the string's length); in a URL a value of the query is quoted.
var mssqlDSNWordsForms = []struct{ form, dsn string }{
	{"key=value, a port in the password's tail", "server=127.0.0.1;user id=u;password=Ab3;port=W0mark;database=x"},
	{"key=value, a log level in the password's tail", "server=127.0.0.1;user id=u;password=Ab3;log=W0mark;database=x"},
	{"ODBC, an unclosed brace in the password", "odbc:server=127.0.0.1;user id=u;password={Ab3;W0mark"},
	{"URL, a timeout in the query", "sqlserver://u:Ab3@127.0.0.1:1?dial+timeout=W0mark"},
}

// wantMSSQLWords: an error whose text is the opener's words and holds nothing of the string's password.
func wantMSSQLWords(t *testing.T, label string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error: the string was taken", label)
		return
	}
	got := err.Error()
	if strings.Contains(got, "W0mark") || strings.Contains(got, "Ab3") {
		t.Errorf("%s: the text holds the password's part: %q", label, got)
	}
	if want := config.MSSQLDSNParseWords(stringWhich); !strings.Contains(got, want) {
		t.Errorf("%s: %q does not give the words %q", label, got, want)
	}
}

// Every way into the opener - Open, OpenDialer, OpenDialerCredentials and the failover group read's ARMToken - refuses
// a SQL Server string the driver does not parse in pgvigil's words, never in the driver's message.
func TestOpenerDSNWords(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, f := range mssqlDSNWordsForms {
		_, err := Open(f.dsn)
		wantMSSQLWords(t, f.form+": Open", err)
		_, err = OpenDialer(f.dsn, nil)
		wantMSSQLWords(t, f.form+": OpenDialer", err)
		_, err = OpenDialerCredentials(f.dsn, "u", "Zz9", nil)
		wantMSSQLWords(t, f.form+": OpenDialerCredentials", err)
		_, err = ARMToken(ctx, f.dsn, "https://management.azure.com/")
		wantMSSQLWords(t, f.form+": ARMToken", err)
	}
}
