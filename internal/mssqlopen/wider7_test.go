package mssqlopen

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// openConnErr opens dsn through the one opener and returns its first connect's error text ("" where it opened).
func openConnErr(t *testing.T, dsn string, wait time.Duration) string {
	t.Helper()
	db, err := Open(dsn)
	if err != nil {
		return "open: " + err.Error()
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	c, err := db.Conn(ctx)
	if err == nil {
		_ = c.Close()
		return ""
	}
	return err.Error()
}

// The network words name the host only where it cannot be a password's text. In the key=value and ODBC forms a
// password written with a ';' as it is ends at that ';', and a server key after it is that password's text, which the
// driver dials: 'user id=u;password=Ab3;server=<host>' is the password 'Ab3;server=<host>' of a string that relies on
// the driver's default host. A string that names a failover partner names neither host: the driver dials the partner
// after any failure of the server's own connect and returns the partner's error alone. Real connects to a port nothing
// listens on at 127.0.0.1 (no resolver asked): the host's text is the mark.
func TestOpenNamesNoTailHost(t *testing.T) {
	p := strconv.Itoa(closedPort(t))
	for _, c := range []struct{ label, dsn, want string }{
		{"key=value, server after the password", "user id=u;password=Ab3;encrypt=disable;server=127.0.0.1," + p, config.MSSQLNetWords("", "connection refused")},
		{"key=value, data source after the password", "user id=u;password=Ab3;encrypt=disable;data source=127.0.0.1," + p, config.MSSQLNetWords("", "connection refused")},
		{"key=value, pwd and then Address", "uid=u;pwd=Ab3;encrypt=disable;Address=127.0.0.1," + p, config.MSSQLNetWords("", "connection refused")},
		{"ODBC, server after the password", "odbc:user id=u;password=Ab3;encrypt=disable;server=127.0.0.1;port=" + p, config.MSSQLNetWords("", "connection refused")},
		{"key=value, a failover partner after the password", "server=127.0.0.1," + p + ";user id=u;password=Ab3;encrypt=disable;failover partner=127.0.0.1", config.MSSQLNetPartnerWords("connection refused")},
		{"key=value, a failover partner before the password", "server=127.0.0.1," + p + ";failover partner=127.0.0.1;user id=u;password=Ab3;encrypt=disable", config.MSSQLNetPartnerWords("connection refused")},
		// the ';' left out before the password: the driver reads no password and dials the host
		// '127.0.0.1 password=W0hmark', a name the resolver is asked for (this row alone asks it)
		{"key=value, the ';' left out before the password", "server=127.0.0.1 password=W0hmark;user id=mon;encrypt=disable", config.MSSQLNetWords("", "no such host")},
		// the host is still named where it cannot be a password's text
		{"key=value, the server before the password", "server=127.0.0.1," + p + ";user id=u;password=Ab3;encrypt=disable", config.MSSQLNetWords("127.0.0.1", "connection refused")},
		{"URL", "sqlserver://u:Ab3@127.0.0.1:" + p + "?encrypt=disable", config.MSSQLNetWords("127.0.0.1", "connection refused")},
	} {
		got := openConnErr(t, c.dsn, 20*time.Second)
		t.Logf("%s: %q", c.label, got)
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.label, got, c.want)
		}
		if !strings.Contains(c.want, "127.0.0.1") && strings.Contains(got, "127.0.0.1") {
			t.Errorf("%s: names the password's tail's host: %q", c.label, got)
		}
	}
}

// A bare context deadline at the connect (a login read that ran out of time returns it bare: go-mssqldb v1.11.2
// token.go nextToken) is the network's, timed out, and still a deadline to a caller's errors.Is; end to end, a server
// that takes the connection and never answers gives the same words (the row waits 30 s at most).
func TestOpenDeadlineIsTheNetworks(t *testing.T) {
	got := judge(context.DeadlineExceeded, nil, "sql1", 5555)
	if want := config.MSSQLNetWords("sql1", "timed out"); got == nil || got.Error() != want {
		t.Errorf("a bare deadline: %v, want %q", got, want)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	held := make(chan net.Conn, 8)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				close(held)
				return
			}
			held <- c
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		for c := range held {
			_ = c.Close()
		}
	})
	done := make(chan string, 1)
	go func() {
		done <- openConnErr(t, fmt.Sprintf("server=127.0.0.1,%d;user id=u;password=Ab3;encrypt=disable", l.Addr().(*net.TCPAddr).Port), 5*time.Second)
	}()
	select {
	case got := <-done:
		t.Logf("a stalled server: %q", got)
		if want := config.MSSQLNetWords("127.0.0.1", "timed out"); got != want {
			t.Errorf("a stalled server: %q, want %q", got, want)
		}
	case <-time.After(30 * time.Second):
		t.Error("a stalled server: the open did not return in 30 s")
	}
	// the same through the opener's path for a login whose password comes from elsewhere (a password_secret's), with
	// no dialer of the caller's (an Admin Test, an action's check): the opener's own connect dialer bounds it too
	creds := make(chan string, 1)
	go func() {
		db, err := OpenDialerCredentials(fmt.Sprintf("server=127.0.0.1,%d;encrypt=disable", l.Addr().(*net.TCPAddr).Port), "u", "Ab3", nil)
		if err != nil {
			creds <- "open: " + err.Error()
			return
		}
		defer func() { _ = db.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := db.Conn(ctx)
		if err == nil {
			_ = c.Close()
			creds <- ""
			return
		}
		creds <- err.Error()
	}()
	select {
	case got := <-creds:
		t.Logf("a stalled server, a password from elsewhere: %q", got)
		if want := config.MSSQLNetWords("127.0.0.1", "timed out"); got != want {
			t.Errorf("a stalled server, a password from elsewhere: %q, want %q", got, want)
		}
	case <-time.After(30 * time.Second):
		t.Error("a stalled server, a password from elsewhere: the open did not return in 30 s")
	}
}

// stallTLS is a connector whose connect fails when its context's deadline runs out, with the text the driver writes
// for a handshake's read that ran out of time (go-mssqldb v1.11.2 tds.go L1292, %v: its type lost); quick fails at once
// with the same text.
type stallTLS struct{ quick bool }

func (s stallTLS) Connect(ctx context.Context) (driver.Conn, error) {
	if !s.quick {
		<-ctx.Done()
	}
	return nil, errors.New("TLS Handshake failed: read tcp 10.0.0.1:51432->10.0.0.2:1433: i/o timeout")
}

func (stallTLS) Driver() driver.Driver { return nil }

// A connect whose own deadline ran out inside the TLS handshake - a server that answers the pre-login and then stalls -
// is the network's, timed out, as a stall before it is; a handshake that fails before the deadline keeps the TLS words.
func TestGuardedDeadlineInTheHandshake(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := guarded{c: stallTLS{}, at: netAt{host: "sql1"}}.Connect(ctx)
	if want := config.MSSQLNetWords("sql1", "timed out"); err == nil || err.Error() != want {
		t.Errorf("a deadline inside the handshake: %v, want %q", err, want)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	_, err = guarded{c: stallTLS{quick: true}, at: netAt{host: "sql1"}}.Connect(ctx2)
	if want := config.MSSQLTLSWords("sql1", ""); err == nil || err.Error() != want {
		t.Errorf("a handshake that fails before the deadline: %v, want %q", err, want)
	}
}

// stallOther is a connector whose connect fails when its context's deadline runs out with an error that is neither a
// TLS handshake's nor the network's: a token provider's, as an Entra sign-in returns it.
type stallOther struct{}

func (stallOther) Connect(ctx context.Context) (driver.Conn, error) {
	<-ctx.Done()
	return nil, errStallOther
}

func (stallOther) Driver() driver.Driver { return nil }

var errStallOther = errors.New("token provider: AADSTS7000215: Invalid client secret provided")

// A failure that is neither TLS-shaped nor the network's keeps its own words when it comes back after the connect's
// deadline: only a handshake's or the network's failure is read as the deadline it ran into.
func TestGuardedDeadlineKeepsOtherWords(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	at := netAt{host: "sql1"}
	_, err := guarded{c: stallOther{}, at: at}.Connect(ctx)
	want := judgeAt(errStallOther, guarded{}.pieces, at)
	if err == nil || err.Error() != want.Error() {
		t.Errorf("a token provider's failure after the deadline: %v, want its own words %q", err, want)
	}
	if err != nil && err.Error() == config.MSSQLNetWords("sql1", "timed out") {
		t.Errorf("a token provider's failure after the deadline reads as the network's timeout: %q", err)
	}
}

// sqlServerDoors are the files outside this package that open a SQL Server through it, each with what its open's error
// writes: every such error is judge's (guarded.Connect), so none of them holds a driver's text of a failed open.
var sqlServerDoors = map[string]string{
	"internal/mssql/mssql.go":            "the collector's note, collection_log, collection_dates, the service log",
	"internal/mssql/actions.go":          "actions_log's detail and the action's reply",
	"internal/mssql/backup_history.go":   "the backup history read's note",
	"internal/dbadash/read.go":           "dbadash_repositories.reason, the DBA Dash pages, the service log",
	"internal/dbadash/import.go":         "the move's marks and its audit row",
	"internal/dbadash/migrate.go":        "the move door's reply",
	"internal/dbadash/pages.go":          "the DBA Dash pages' replies",
	"internal/web/q_customreports.go":    "the custom reports' and Community tools' replies",
	"internal/web/q_instances_admin.go":  "the Admin sync's reply",
	"internal/web/q_instances_checks.go": "the Admin Test's reply and import_admin_file_test's text",
	"internal/web/q_mssql_qs_plans.go":   "the Query Store plans page's reply",
}

// sqlServerOpens reads one Go file and lists its SQL Server opens that are not the one opener's: database/sql's Open
// with the literal "sqlserver", any go-mssqldb New...Connector..., any use of go-mssqldb's azuread package; and whether
// it calls the opener (mssqlopen.Open, OpenDialer, OpenDialerCredentials).
func sqlServerOpens(path, src string) (bad []string, opener bool, err error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
	if err != nil {
		return nil, false, err
	}
	names := map[string]string{}
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		n := filepath.Base(p)
		if p == "github.com/microsoft/go-mssqldb" {
			n = "mssql"
		}
		if im.Name != nil {
			n = im.Name.Name
		}
		names[n] = p
		if p == "github.com/microsoft/go-mssqldb/azuread" {
			bad = append(bad, path+": imports go-mssqldb's azuread")
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		switch names[id.Name] {
		case "database/sql":
			if sel.Sel.Name == "Open" && len(c.Args) > 0 {
				if l, ok := c.Args[0].(*ast.BasicLit); ok && (l.Value == `"sqlserver"` || l.Value == `"mssql"`) {
					bad = append(bad, path+`: database/sql.Open(`+l.Value+`) outside the one opener`)
				}
			}
		case "github.com/microsoft/go-mssqldb":
			if strings.HasPrefix(sel.Sel.Name, "New") && strings.Contains(sel.Sel.Name, "Connector") {
				bad = append(bad, path+": go-mssqldb's "+sel.Sel.Name+" outside the one opener")
			}
		case "github.com/aachaemenes/pgvigil/internal/mssqlopen":
			switch sel.Sel.Name {
			case "Open", "OpenDialer", "OpenDialerCredentials":
				opener = true
			case "NetError":
				bad = append(bad, path+": mssqlopen.NetError with a host of its own (NetErrorFor gives the opener's words for the string)")
			}
		}
		return true
	})
	return bad, opener, nil
}

// The one-judge claim as a row: every product file (cmd/, internal/, app/; tests and scripts/ not shipped) that opens a
// SQL Server opens it through this package, no reader joins network words of its own host (mssqlopen.NetError outside
// this package: the collector's dialer joins NetErrorFor's), and the files that call the opener are exactly
// sqlServerDoors - a new door fails by name until it is named there with what its error writes. A plant a rule shows
// each fails.
func TestEverySQLServerDoorIsJudged(t *testing.T) {
	root := filepath.Join("..", "..")
	var bad, doors []string
	for _, dir := range []string{"cmd", "internal", "app"} {
		werr := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "internal/mssqlopen/") {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			b, opener, err := sqlServerOpens(rel, string(src))
			if err != nil {
				return err
			}
			bad = append(bad, b...)
			if opener {
				doors = append(doors, rel)
			}
			return nil
		})
		if werr != nil && !os.IsNotExist(werr) {
			t.Fatal(werr)
		}
	}
	for _, b := range bad {
		t.Errorf("a SQL Server open no judge reads: %s", b)
	}
	sort.Strings(doors)
	seen := map[string]bool{}
	for _, d := range doors {
		seen[d] = true
		if _, ok := sqlServerDoors[d]; !ok {
			t.Errorf("a SQL Server door not in the census: %s (name it in sqlServerDoors with what its open's error writes)", d)
		}
	}
	for d := range sqlServerDoors {
		if !seen[d] {
			t.Errorf("a door the census names calls the opener no more: %s", d)
		}
	}
	t.Logf("SQL Server doors through the one judge: %d (%s)", len(doors), strings.Join(doors, ", "))
	for _, c := range []struct{ label, src string }{
		{"database/sql's Open", "package x\nimport \"database/sql\"\nfunc f() { _, _ = sql.Open(\"sqlserver\", \"\") }\n"},
		{"go-mssqldb's NewConnector by another name", "package x\nimport m \"github.com/microsoft/go-mssqldb\"\nfunc f() { _, _ = m.NewConnector(\"\") }\n"},
		// go-mssqldb registers its driver under "mssql" as well as "sqlserver" (mssql.go L38)
		{"database/sql's Open of the driver's other name", "package x\nimport \"database/sql\"\nfunc f() { _, _ = sql.Open(\"mssql\", \"\") }\n"},
		{"the network words with a host of its own", "package x\nimport \"github.com/aachaemenes/pgvigil/internal/mssqlopen\"\nfunc f(e error) error { return mssqlopen.NetError(\"h\", e) }\n"},
	} {
		if b, _, err := sqlServerOpens("internal/x/x.go", c.src); err != nil || len(b) != 1 {
			t.Errorf("the plant %s: %v %v, want one line", c.label, b, err)
		}
	}
}
