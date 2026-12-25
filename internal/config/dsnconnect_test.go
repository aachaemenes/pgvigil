package config

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// pgConnectCalls are the driver calls that open a PostgreSQL connection or a pool from a parsed or a raw string, and
// the ones that make the config a connection or a pool opens from (ParseConfig): a config made outside internal/pgdsn
// carries no hook, so a server's error at any of its connects - a pool's later ones included - would keep its words.
var pgConnectCalls = map[string]map[string]bool{
	"github.com/jackc/pgx/v5":         {"Connect": true, "ConnectConfig": true, "ConnectWithOptions": true, "ParseConfig": true, "ParseConfigWithOptions": true},
	"github.com/jackc/pgx/v5/pgxpool": {"New": true, "NewWithConfig": true, "ParseConfig": true},
	"github.com/jackc/pgx/v5/pgconn":  {"Connect": true, "ConnectConfig": true, "ConnectWithOptions": true, "ParseConfig": true, "ParseConfigWithOptions": true},
	// the driver's database/sql door: each opens connections from a config, and a blank import of the package
	// registers the name 'pgx' for sql.Open - the import itself is read below
	pgxStdlibPath: {"OpenDB": true, "OpenDBFromPool": true, "GetConnector": true, "GetPoolConnector": true, "RegisterConnConfig": true},
}

// hookFields are the config fields through which a server's error at a connect, or the connect's own reading of it,
// could be set outside internal/pgdsn: OnPgError is where pgdsn judges a server's words at every connect, a pool's
// later ones included, and OAuthTokenProvider turns on a sign-in path whose server error the driver reads without
// that hook.
var hookFields = map[string]bool{"OnPgError": true, "OAuthTokenProvider": true}

// reportedSettings are the names through which the settings a server or a pooler reports back at a connect could be
// read outside internal/pgdsn: a pooler echoes a setting from the startup packet back as a ParameterStatus (PgBouncer
// 1.26.1 does, for the settings it tracks), and in the keyword form that setting can be a password's part after an
// unquoted space - its name and its value. The driver keeps each on the connection (PgConn.ParameterStatus); no file
// outside internal/pgdsn names it, so no such value reaches a log, a stored row or a page.
var reportedSettings = map[string]bool{"ParameterStatus": true}

// TestEveryConnectGoesThroughPgdsn reads the product's Go files (tests left out) with Go's own parser, by each file's
// own import names, for every use of a driver call that opens a PostgreSQL connection or pool - a method value
// counts as a use. Such a call stands only in internal/pgdsn: a server that refuses a setting at the connect repeats
// the setting's name or value, which in the keyword form can be a password's part after an unquoted space, and only
// pgdsn.Connect and pgdsn.NewPool give that refusal in pgvigil's words (pgdsn.ConnectInstance, a monitored server's
// connect with pgvigil's own search_path, connects through pgdsn.Connect). Every caller goes through them, the strings a
// person types (an instance's, the repository's, a door's) and the ones the code builds alike. The driver's
// ParseConfig stands only there too (a config made elsewhere carries no hook), and so does a read of the settings a
// server or a pooler reports back (reportedSettings).
func TestEveryConnectGoesThroughPgdsn(t *testing.T) {
	fset := token.NewFileSet()
	var files, viaHelper, helperCalls, helperHooks int
	var bad []string
	for _, dir := range []string{"../../internal", "../../cmd", "../../app"} {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				return err
			}
			files++
			rel := p[len("../../"):]
			inHelper := strings.HasPrefix(rel, "internal/pgdsn/")
			names := map[string]string{}
			for _, imp := range f.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				name := defaultImportName[path]
				if name == "" {
					name = path[strings.LastIndex(path, "/")+1:]
				}
				if imp.Name != nil {
					name = imp.Name.Name
				}
				if name == "." && pgConnectCalls[path] != nil {
					bad = append(bad, rel+": "+path+" imported with '.': its calls cannot be read")
				}
				if path == pgxStdlibPath && !inHelper {
					bad = append(bad, rel+": "+path+" imported outside internal/pgdsn (its database/sql driver connects without pgdsn's rule; a blank import registers it for sql.Open)")
				}
				if name != "_" && name != "." {
					names[name] = path
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && reportedSettings[id.Name] && !inHelper {
					bad = append(bad, rel+":"+strconv.Itoa(fset.Position(id.Pos()).Line)+": "+id.Name+" named outside internal/pgdsn (a setting a pooler echoes back at the connect can be a password's part)")
					return true
				}
				if id, ok := n.(*ast.Ident); ok && hookFields[id.Name] {
					if inHelper {
						helperHooks++
					} else {
						bad = append(bad, rel+":"+strconv.Itoa(fset.Position(id.Pos()).Line)+": "+id.Name+" named outside internal/pgdsn (a server's error at the connect is judged by pgdsn's hook alone)")
					}
					return true
				}
				s, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				x, ok := s.X.(*ast.Ident)
				if !ok {
					return true
				}
				path := names[x.Name]
				switch {
				case path == pgdsnPath && (s.Sel.Name == "Connect" || s.Sel.Name == "ConnectInstance" || s.Sel.Name == "NewPool"):
					viaHelper++
				case pgConnectCalls[path][s.Sel.Name]:
					if inHelper {
						helperCalls++
					} else {
						bad = append(bad, rel+":"+strconv.Itoa(fset.Position(s.Pos()).Line)+": "+path+"."+s.Sel.Name+" outside internal/pgdsn (parse through pgdsn.Parse or pgdsn.ParsePool, connect through pgdsn.Connect or pgdsn.NewPool)")
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 || helperCalls < 2 || viaHelper < 20 || helperHooks < 1 {
		t.Errorf("read %d files: %d driver connect calls in internal/pgdsn, %d calls of pgdsn.Connect / ConnectInstance / NewPool, %d uses of the connect hook's fields in internal/pgdsn - want 100 or more files, the helper's own connect and pool calls, every connect (20 or more) through the helper, and the hook set there", files, helperCalls, viaHelper, helperHooks)
	}
	for _, b := range bad {
		t.Error(b)
	}
	t.Logf("%d files read: %d connects through pgdsn, %d driver connect calls and %d hook fields inside it; %d faults", files, viaHelper, helperCalls, helperHooks, len(bad))
}
