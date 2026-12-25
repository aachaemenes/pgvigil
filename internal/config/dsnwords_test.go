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

// The words name the string and why its text is not shown; they are built from which alone, so no byte of the
// string itself can be in them.
func TestDSNParseWordsNameTheStringAndNotItsText(t *testing.T) {
	for _, which := range []string{"the pgbouncer DSN", "the instance's dsn, read again for database app"} {
		w := DSNParseWords(which)
		if !strings.HasPrefix(w, which+" does not parse as a PostgreSQL connection string; ") {
			t.Errorf("DSNParseWords(%q) = %q: want it to open with the string's name and 'does not parse as a PostgreSQL connection string; '", which, w)
		}
		if !strings.Contains(w, "not shown because it can hold the password") {
			t.Errorf("DSNParseWords(%q) = %q: want it to say why the text is not shown", which, w)
		}
		if w := DSNAtWords(which); !strings.HasPrefix(w, which+" is refused: an '@' or a '/' in it is written as it is") ||
			!strings.Contains(w, "%40") || !strings.Contains(w, "%2F") || !strings.Contains(w, "%3F") || !strings.Contains(w, "not shown because it can hold the password") {
			t.Errorf("DSNAtWords(%q) = %q: want the string's name, the '@' or '/', how each is written (%%40, %%2F, and a '?' %%3F) and why the text is not shown", which, w)
		}
		// a host's '@': the cure is not %40 (a keyword host= value is never decoded, and a URL's %40 in a host is
		// what makes it)
		if w := DSNHostAtWords(which); !strings.HasPrefix(w, which+" is refused: a host it names holds an '@'") ||
			strings.Contains(w, "write it %40") || !strings.Contains(w, "not shown because it can hold the password") {
			t.Errorf("DSNHostAtWords(%q) = %q: want the string's name, the host's '@', no %%40 cure and why the text is not shown", which, w)
		}
		if w := DSNSchemeWords(which); !strings.HasPrefix(w, which+" is refused: it reads as a URL but does not open with postgres:// or postgresql://") ||
			!strings.Contains(w, "write it as postgres://") || !strings.Contains(w, "not shown because it can hold the password") {
			t.Errorf("DSNSchemeWords(%q) = %q: want the string's name, the prefix it lacks, the cure and why the text is not shown", which, w)
		}
		if w := DSNQueryAtWords(which); !strings.HasPrefix(w, which+" is refused: a '?' stands before its '@'") ||
			!strings.Contains(w, "%3F") || !strings.Contains(w, "%40") || !strings.Contains(w, "not shown because it can hold the password") {
			t.Errorf("DSNQueryAtWords(%q) = %q: want the string's name, the '?' before the '@', the cures (%%3F, %%40) and why the text is not shown", which, w)
		}
		if w := DSNFileWords(which); !strings.HasPrefix(w, which+" names a file pgvigil cannot read") ||
			!strings.Contains(w, "the file's path and the string's text are not shown") {
			t.Errorf("DSNFileWords(%q) = %q: want the string's name, the file it names and that neither the path nor the text is shown", which, w)
		}
	}
	w := MSSQLDSNParseWords("the DBA Dash repository's dsn")
	if !strings.HasPrefix(w, "the DBA Dash repository's dsn does not parse as a SQL Server connection string; ") ||
		!strings.Contains(w, "not shown because it can hold the password") {
		t.Errorf("MSSQLDSNParseWords = %q: want the string's name, 'does not parse as a SQL Server connection string; ' and why the text is not shown", w)
	}
}

// The driver calls that parse or open a connection string, by import path: a PostgreSQL one is made only inside
// internal/pgdsn; the others are checked where they stand.
var (
	pgParseCalls = map[string]map[string]bool{
		"github.com/jackc/pgx/v5":         {"ParseConfig": true, "ParseConfigWithOptions": true, "Connect": true, "ConnectWithOptions": true},
		"github.com/jackc/pgx/v5/pgxpool": {"ParseConfig": true, "New": true},
		"github.com/jackc/pgx/v5/pgconn":  {"ParseConfig": true, "ParseConfigWithOptions": true, "Connect": true, "ConnectWithOptions": true},
	}
	otherParseCalls = map[string]func(string) bool{
		"database/sql":                          func(n string) bool { return n == "Open" },
		"github.com/microsoft/go-mssqldb/msdsn": func(n string) bool { return n == "Parse" },
		// NewConnectorConfig and NewConnectorWithProcessQueryText take a parsed msdsn.Config and return no error: the
		// parse is msdsn.Parse's, checked where it stands
		"github.com/microsoft/go-mssqldb": func(n string) bool {
			return strings.HasPrefix(n, "NewConnector") && n != "NewConnectorConfig" && n != "NewConnectorWithProcessQueryText" ||
				strings.HasPrefix(n, "NewAccessTokenConnector")
		},
	}
	// a package's name where it differs from its path's last element
	defaultImportName = map[string]string{"github.com/jackc/pgx/v5": "pgx", "github.com/microsoft/go-mssqldb": "mssql"}
)

const (
	pgdsnPath     = "github.com/aachaemenes/pgvigil/internal/pgdsn"
	pgxStdlibPath = "github.com/jackc/pgx/v5/stdlib"
)

// TestEveryDSNParseSaysTheWords reads the product's Go files (tests left out) with Go's own parser for every use of
// a driver call that parses or opens a connection string, found by each file's own import names - so an import
// under another name and a method value (p := pgx.ParseConfig) count as a call. A PostgreSQL one (pgx's, pgxpool's
// or pgconn's ParseConfig, ParseConfigWithOptions, Connect, ConnectWithOptions, pgxpool.New) is refused anywhere
// but internal/pgdsn, the one helper that gives the words; a caller goes through pgdsn.Parse or pgdsn.ParsePool.
// pgx's database/sql driver (github.com/jackc/pgx/v5/stdlib, a blank import too) and database/sql's OpenDB are
// refused anywhere but internal/pgdsn, and database/sql's Open with a driver named by anything but the literal
// "sqlserver" anywhere: either would parse a PostgreSQL string in the driver at its first connect. The OpenDB rule
// has one row of its own: an OpenDB whose one argument is a name its function assigns once, from go-mssqldb's
// NewConnector* (the DBA Dash read's open, its dialer bounding the login by the read's time); any other OpenDB
// outside internal/pgdsn is refused, an Open of the "mssql" driver name too.
// Any other (database/sql's Open, go-mssqldb's msdsn.Parse and its NewConnector* that take a string) is checked where it
// stands: its error is tested right after the call, the error branch gives the words, and the driver's error is
// used in that branch nowhere but its nil test - so a branch that hands the message on beside the words
// (fmt.Errorf("%w: %v", words, err)) fails here too.
func TestEveryDSNParseSaysTheWords(t *testing.T) {
	fset := token.NewFileSet()
	var files, helperCalls, viaHelper, others int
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
			names := map[string]string{} // local name -> import path
			for _, imp := range f.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				_, pg := pgParseCalls[path]
				_, other := otherParseCalls[path]
				name := defaultImportName[path]
				if name == "" {
					name = path[strings.LastIndex(path, "/")+1:]
				}
				if imp.Name != nil {
					name = imp.Name.Name
				}
				if name == "." && (pg || other) {
					bad = append(bad, rel+": "+path+" imported with '.': its calls cannot be read")
				}
				// pgx's database/sql driver parses the string at its first connect, past pgdsn's words; a blank import
				// registers it as well
				if path == pgxStdlibPath && !inHelper {
					bad = append(bad, rel+": "+path+" imported (as '"+name+"') outside internal/pgdsn: database/sql would parse a PostgreSQL string in the driver")
				}
				if name != "_" && name != "." {
					names[name] = path
				}
			}
			use := func(e ast.Expr) (path, sel string) {
				s, ok := e.(*ast.SelectorExpr)
				if !ok {
					return "", ""
				}
				x, ok := s.X.(*ast.Ident)
				if !ok {
					return "", ""
				}
				return names[x.Name], s.Sel.Name
			}
			at := func(n ast.Node) string { return rel + ":" + strconv.Itoa(fset.Position(n.Pos()).Line) }

			checked := map[*ast.SelectorExpr]bool{}
			check := func(call *ast.CallExpr, lhs []ast.Expr, ifs *ast.IfStmt) {
				s := call.Fun.(*ast.SelectorExpr)
				checked[s] = true
				errName := ""
				if len(lhs) > 0 {
					if id, ok := lhs[len(lhs)-1].(*ast.Ident); ok && id.Name != "_" {
						errName = id.Name
					}
				}
				if errName == "" {
					bad = append(bad, at(call)+": "+s.Sel.Name+"'s error is not kept")
					return
				}
				var branch ast.Stmt
				if ifs != nil {
					if c, ok := ifs.Cond.(*ast.BinaryExpr); ok {
						if x, ok := c.X.(*ast.Ident); ok && x.Name == errName {
							if y, ok := c.Y.(*ast.Ident); ok && y.Name == "nil" {
								switch c.Op {
								case token.NEQ:
									branch = ifs.Body
								case token.EQL:
									branch = ifs.Else
								}
							}
						}
					}
				}
				if branch == nil {
					bad = append(bad, at(call)+": "+s.Sel.Name+"'s error is not tested ("+errName+" != nil) right after the call")
					return
				}
				words, used := false, false
				ast.Inspect(branch, func(n ast.Node) bool {
					switch v := n.(type) {
					case *ast.CallExpr:
						name := ""
						switch fn := v.Fun.(type) {
						case *ast.SelectorExpr:
							name = fn.Sel.Name
						case *ast.Ident:
							name = fn.Name
						}
						if strings.Contains(name, "DSNParseError") || strings.Contains(name, "DSNParseWords") {
							words = true
						}
					case *ast.Ident:
						if v.Name == errName {
							used = true
						}
					}
					return true
				})
				if !words {
					bad = append(bad, at(call)+": "+s.Sel.Name+"'s error branch does not give the words")
				}
				if used {
					bad = append(bad, at(call)+": "+s.Sel.Name+"'s error branch uses the driver's error ("+errName+") beyond its nil test")
				}
			}
			otherCall := func(e ast.Expr) *ast.CallExpr {
				c, ok := e.(*ast.CallExpr)
				if !ok {
					return nil
				}
				path, sel := use(c.Fun)
				if f := otherParseCalls[path]; f != nil && f(sel) {
					return c
				}
				return nil
			}
			stmtList := func(list []ast.Stmt) {
				for i, st := range list {
					if ifs, ok := st.(*ast.IfStmt); ok {
						if a, ok := ifs.Init.(*ast.AssignStmt); ok && len(a.Rhs) == 1 {
							if c := otherCall(a.Rhs[0]); c != nil {
								check(c, a.Lhs, ifs)
							}
						}
						continue
					}
					a, ok := st.(*ast.AssignStmt)
					if !ok || len(a.Rhs) != 1 {
						continue
					}
					if c := otherCall(a.Rhs[0]); c != nil {
						var next *ast.IfStmt
						if i+1 < len(list) {
							next, _ = list[i+1].(*ast.IfStmt)
						}
						check(c, a.Lhs, next)
					}
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.BlockStmt:
					stmtList(v.List)
				case *ast.CaseClause:
					stmtList(v.Body)
				case *ast.CommClause:
					stmtList(v.Body)
				}
				return true
			})
			// the OpenDB rule's own row: an OpenDB whose one argument is a name the same function assigns once, from a
			// go-mssqldb NewConnector* call (the DBA Dash read's, a dialer of its own set on it) opens the SQL Server
			// driver, read from that assignment
			mssqlOpenDB := map[*ast.SelectorExpr]bool{}
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				assigned, fromMssql := map[string]int{}, map[string]bool{}
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					a, ok := n.(*ast.AssignStmt)
					if !ok {
						return true
					}
					for _, l := range a.Lhs {
						if id, ok := l.(*ast.Ident); ok {
							assigned[id.Name]++
						}
					}
					if len(a.Lhs) >= 1 && len(a.Rhs) == 1 {
						if c, ok := a.Rhs[0].(*ast.CallExpr); ok {
							if path, sel := use(c.Fun); path == "github.com/microsoft/go-mssqldb" && strings.HasPrefix(sel, "NewConnector") {
								if id, ok := a.Lhs[0].(*ast.Ident); ok {
									fromMssql[id.Name] = true
								}
							}
						}
					}
					return true
				})
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					c, ok := n.(*ast.CallExpr)
					if !ok || len(c.Args) != 1 {
						return true
					}
					s, ok := c.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					if path, sel := use(s); path == "database/sql" && sel == "OpenDB" {
						if id, ok := c.Args[0].(*ast.Ident); ok && fromMssql[id.Name] && assigned[id.Name] == 1 {
							mssqlOpenDB[s] = true
						}
					}
					return true
				})
			}
			ast.Inspect(f, func(n ast.Node) bool {
				s, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				path, sel := use(s)
				switch {
				case path == pgdsnPath && (sel == "Parse" || sel == "ParsePool"):
					viaHelper++
				case pgParseCalls[path][sel]:
					if inHelper {
						helperCalls++
					} else {
						bad = append(bad, at(s)+": "+path+"."+sel+" outside internal/pgdsn (parse through pgdsn.Parse or pgdsn.ParsePool)")
					}
				case otherParseCalls[path] != nil && otherParseCalls[path](sel):
					others++
					if !checked[s] {
						bad = append(bad, at(s)+": "+sel+" is not a call whose error is tested right after it (a method value, or a call inside an expression)")
					}
				case path == "database/sql" && sel == "OpenDB" && !inHelper && !mssqlOpenDB[s]:
					// its connector's driver cannot be read from the call
					bad = append(bad, at(s)+": database/sql.OpenDB outside internal/pgdsn: the driver it opens cannot be read here")
				}
				return true
			})
			// database/sql's Open with a driver named by anything but the literal "sqlserver": a PostgreSQL driver there
			// would parse the string at its first connect and repeat it in that error
			ast.Inspect(f, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if path, sel := use(c.Fun); path != "database/sql" || sel != "Open" {
					return true
				}
				if len(c.Args) == 0 {
					return true
				}
				if l, ok := c.Args[0].(*ast.BasicLit); !ok || l.Kind != token.STRING || l.Value != `"sqlserver"` {
					bad = append(bad, at(c)+": database/sql.Open with a driver other than the literal \"sqlserver\"")
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 || helperCalls < 2 || viaHelper < 20 {
		t.Errorf("read %d files: %d driver parse calls in internal/pgdsn, %d calls of pgdsn.Parse / ParsePool - want 100 or more files, the helper's own calls and every PostgreSQL parse (20 or more) through the helper", files, helperCalls, viaHelper)
	}
	for _, b := range bad {
		t.Error(b)
	}
	t.Logf("%d files read: %d PostgreSQL parses through pgdsn, %d driver parse calls inside it, %d other driver calls checked; %d faults", files, viaHelper, helperCalls, others, len(bad))
}
