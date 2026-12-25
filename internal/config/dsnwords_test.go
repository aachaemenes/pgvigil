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
		// NewConnectorConfig takes a config msdsn.Parse made and returns no error: nothing of a string reaches it
		"github.com/microsoft/go-mssqldb": func(n string) bool {
			return (strings.HasPrefix(n, "NewConnector") && n != "NewConnectorConfig") || strings.HasPrefix(n, "NewAccessTokenConnector")
		},
	}
	// a package's name where it differs from its path's last element
	defaultImportName = map[string]string{"github.com/jackc/pgx/v5": "pgx", "github.com/microsoft/go-mssqldb": "mssql"}
	// droppedParses are the msdsn.Parse calls whose error is dropped, by file and function: each reads a field of a
	// string that parses (its target, its keep-alive, its login) and leaves a string that does not to the opener,
	// which refuses it in its own words. Each is written 'if x, err := msdsn.Parse(...); err == nil { ... }' with no
	// else and its error used nowhere else; a named one that is gone fails the row, so the list holds no dead name.
	droppedParses = map[string]bool{"internal/mssql/mssql.go:Connect": true, "internal/mssql/mssql.go:msLogin": true}
)

const (
	pgdsnPath     = "github.com/aachaemenes/pgvigil/internal/pgdsn"
	pgxStdlibPath = "github.com/jackc/pgx/v5/stdlib"
	// mssqlOpenDir is the one SQL Server opener: the one place an OpenDB of a go-mssqldb connector stands
	mssqlOpenDir = "internal/mssqlopen/"
)

// TestEveryDSNParseSaysTheWords reads the product's Go files (tests left out) with Go's own parser for every use of
// a driver call that parses or opens a connection string, found by each file's own import names - so an import
// under another name and a method value (p := pgx.ParseConfig) count as a call. A PostgreSQL one (pgx's, pgxpool's
// or pgconn's ParseConfig, ParseConfigWithOptions, Connect, ConnectWithOptions, pgxpool.New) is refused anywhere
// but internal/pgdsn, the one helper that gives the words; a caller goes through pgdsn.Parse or pgdsn.ParsePool.
// pgx's database/sql driver (github.com/jackc/pgx/v5/stdlib, a blank import too) and database/sql's OpenDB are
// refused anywhere but internal/pgdsn, and database/sql's Open with a driver named by anything but the literal
// "sqlserver" anywhere: either would parse a PostgreSQL string in the driver at its first connect. The OpenDB rule
// reads no argument, so it names the one other place an OpenDB stands - internal/mssqlopen, the one SQL Server opener,
// whose connectors are go-mssqldb's - and refuses an OpenDB anywhere else. A dropped parse error is allowed only at a
// named field read (droppedParses), in its one form.
// Any other (database/sql's Open, go-mssqldb's msdsn.Parse and NewConnector*) is checked where it
// stands: its error is tested right after the call, the error branch gives the words, and the driver's error is
// used in that branch nowhere but its nil test - so a branch that hands the message on beside the words
// (fmt.Errorf("%w: %v", words, err)) fails here too.
func TestEveryDSNParseSaysTheWords(t *testing.T) {
	fset := token.NewFileSet()
	var files, helperCalls, viaHelper, others int
	var bad []string
	droppedSeen := map[string]bool{}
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
			fn := ""                     // the function the statements being read stand in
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
				dropped := false
				if ifs != nil {
					if c, ok := ifs.Cond.(*ast.BinaryExpr); ok {
						if x, ok := c.X.(*ast.Ident); ok && x.Name == errName {
							if y, ok := c.Y.(*ast.Ident); ok && y.Name == "nil" {
								switch c.Op {
								case token.NEQ:
									branch = ifs.Body
								case token.EQL:
									branch = ifs.Else
									dropped = ifs.Else == nil
								}
							}
						}
					}
				}
				if dropped && droppedParses[rel+":"+fn] {
					// a named field read: its error is dropped, and used nowhere in its body
					used := false
					ast.Inspect(ifs.Body, func(n ast.Node) bool {
						if id, ok := n.(*ast.Ident); ok && id.Name == errName {
							used = true
						}
						return true
					})
					if used {
						bad = append(bad, at(call)+": "+s.Sel.Name+"'s dropped error ("+errName+") is used in its body")
					}
					droppedSeen[rel+":"+fn] = true
					return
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
			for _, d := range f.Decls {
				fn = ""
				if fd, ok := d.(*ast.FuncDecl); ok {
					fn = fd.Name.Name
				}
				ast.Inspect(d, func(n ast.Node) bool {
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
				case path == "database/sql" && sel == "OpenDB" && !inHelper && !strings.HasPrefix(rel, mssqlOpenDir):
					// its connector's driver cannot be read from the call
					bad = append(bad, at(s)+": database/sql.OpenDB outside internal/pgdsn and internal/mssqlopen: the driver it opens cannot be read here")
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
	for name := range droppedParses {
		if !droppedSeen[name] {
			bad = append(bad, name+": a named dropped parse is not there in its form (if x, err := msdsn.Parse(...); err == nil, no else): take the name out or put the form back")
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
