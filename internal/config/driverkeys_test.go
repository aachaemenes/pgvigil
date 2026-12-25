package config

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// modDir is the module cache's folder of a module at the version go.mod pins.
func modDir(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", path).Output()
	if err != nil {
		t.Fatalf("go list -m %s: %v", path, err)
	}
	d := strings.TrimSpace(string(out))
	if d == "" {
		t.Fatalf("go list -m %s: no folder (the module is not in the cache)", path)
	}
	return d
}

// goFiles parses every Go file of a folder but its tests.
func goFiles(t *testing.T, dir string) []*ast.File {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []*ast.File
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		t.Fatalf("%s: no Go file", dir)
	}
	return out
}

// stringConsts is every string constant the files declare, by name.
func stringConsts(files []*ast.File) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, s := range g.Specs {
				vs := s.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					if l, ok := vs.Values[i].(*ast.BasicLit); ok && l.Kind == token.STRING {
						if v, err := strconv.Unquote(l.Value); err == nil {
							out[n.Name] = v
						}
					}
				}
			}
		}
	}
	return out
}

// keysRead is every key the files read by name from a map named params or a Parameters or RuntimeParams field: a
// string literal, or one of the string constants.
func keysRead(files []*ast.File, consts map[string]string) []string {
	var out []string
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			ix, ok := n.(*ast.IndexExpr)
			if !ok {
				return true
			}
			name := ""
			switch x := ix.X.(type) {
			case *ast.Ident:
				name = x.Name
			case *ast.SelectorExpr:
				name = x.Sel.Name
			}
			if name != "params" && name != "Parameters" && name != "RuntimeParams" {
				return true
			}
			switch k := ix.Index.(type) {
			case *ast.BasicLit:
				if v, err := strconv.Unquote(k.Value); err == nil && k.Kind == token.STRING {
					out = append(out, v)
				}
			case *ast.Ident:
				if v, ok := consts[k.Name]; ok {
					out = append(out, v)
				}
			}
			return true
		})
	}
	return out
}

// mapLiteral is the key and value texts of the map literal a file gives the name (a var or an assignment), values
// resolved through the string constants.
func mapLiteral(files []*ast.File, name string, consts map[string]string) map[string]string {
	out := map[string]string{}
	lit := func(e ast.Expr) string {
		switch v := e.(type) {
		case *ast.BasicLit:
			s, _ := strconv.Unquote(v.Value)
			return s
		case *ast.Ident:
			return consts[v.Name]
		}
		return ""
	}
	read := func(cl *ast.CompositeLit) {
		for _, el := range cl.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				out[lit(kv.Key)] = lit(kv.Value)
			}
		}
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.ValueSpec:
				for i, id := range v.Names {
					if id.Name == name && i < len(v.Values) {
						if cl, ok := v.Values[i].(*ast.CompositeLit); ok {
							read(cl)
						}
					}
				}
			case *ast.AssignStmt:
				for i, l := range v.Lhs {
					if id, ok := l.(*ast.Ident); ok && id.Name == name && i < len(v.Rhs) {
						if cl, ok := v.Rhs[i].(*ast.CompositeLit); ok {
							read(cl)
						}
					}
				}
			}
			return true
		})
	}
	return out
}

// The lists of driver keys pgvigil prints a name from hold every key the pinned drivers know, read from each driver's
// own source in the module cache: go-mssqldb's msdsn key constants and every key its msdsn, azuread, integratedauth
// and integratedauth/krb5 packages read by name, msdsn's synonyms (each to its key) and azuread's fedauth values;
// pgconn's connection keys (notRuntimeParams) and its libpq spellings. A driver that learns a key fails this row until
// the list has it. (libpq's own keywords are not a module: they come from PostgreSQL's page, driverkeys.go.)
func TestDriverKeyListsHoldThePinnedDrivers(t *testing.T) {
	ms := modDir(t, "github.com/microsoft/go-mssqldb")
	msdsnFiles := goFiles(t, filepath.Join(ms, "msdsn"))
	msConsts := stringConsts(msdsnFiles)
	var msKeys []string
	for _, n := range []string{"Database", "Encrypt", "Password", "UserID", "Server", "EpaEnabled"} {
		if msConsts[n] == "" {
			t.Errorf("msdsn: the key constant %s is not read: the row reads the wrong file", n)
		}
	}
	for n, v := range msConsts {
		// msdsn's exported list: its exported string constants are its key names (conn_str.go L61-92 in v1.11.2)
		if ast.IsExported(n) {
			msKeys = append(msKeys, v)
		}
	}
	msKeys = append(msKeys, keysRead(msdsnFiles, msConsts)...)
	for _, sub := range []string{"azuread", "integratedauth", filepath.Join("integratedauth", "krb5")} {
		files := goFiles(t, filepath.Join(ms, sub))
		msKeys = append(msKeys, keysRead(files, stringConsts(files))...)
	}
	seen := map[string]bool{}
	for _, k := range msKeys {
		if seen[k] {
			continue
		}
		seen[k] = true
		if MSSQLKey(k) != strings.ToLower(strings.TrimSpace(k)) {
			t.Errorf("go-mssqldb knows the key %q: mssqlKeys lacks it", k)
		}
		if k := strings.TrimSpace(k); MSSQLPlainKey(k) != strings.ToLower(k) {
			t.Errorf("go-mssqldb knows the key %q: MSSQLPlainKey gives %q", k, MSSQLPlainKey(k))
		}
	}
	syn := mapLiteral(msdsnFiles, "adoSynonyms", msConsts)
	if len(syn) < 20 {
		t.Errorf("msdsn's adoSynonyms read as %d pairs: the row reads the wrong file", len(syn))
	}
	for s, k := range syn {
		if MSSQLKey(s) != k {
			t.Errorf("go-mssqldb reads %q as %q: MSSQLKey gives %q", s, k, MSSQLKey(s))
		}
		// a synonym is the key=value form's alone: in a URL or an ODBC string it is no key the driver reads
		if MSSQLPlainKey(s) != "" || !MSSQLSynonym(s) {
			t.Errorf("the synonym %q: MSSQLPlainKey gives %q, MSSQLSynonym %v - want no key and a synonym", s, MSSQLPlainKey(s), MSSQLSynonym(s))
		}
	}
	fed := 0
	for n, v := range stringConsts(goFiles(t, filepath.Join(ms, "azuread"))) {
		if strings.HasPrefix(n, "ActiveDirectory") && strings.HasPrefix(v, "ActiveDirectory") {
			fed++
			if MSSQLFedauth(v) != v {
				t.Errorf("go-mssqldb knows the fedauth value %q: mssqlFedauth lacks it", v)
			}
		}
	}
	if fed < 10 {
		t.Errorf("azuread's fedauth values read as %d: the row reads the wrong file", fed)
	}
	t.Logf("go-mssqldb: %d keys read, %d synonyms, %d fedauth values", len(seen), len(syn), fed)

	pgx := modDir(t, "github.com/jackc/pgx/v5")
	pgFiles := goFiles(t, filepath.Join(pgx, "pgconn"))
	conn := mapLiteral(pgFiles, "notRuntimeParams", nil)
	if len(conn) < 15 {
		t.Errorf("pgconn's notRuntimeParams read as %d keys: the row reads the wrong file", len(conn))
	}
	for k := range conn {
		if PGKey(k) != k {
			t.Errorf("pgconn knows the key %q: pgKeys lacks it", k)
		}
	}
	// the libpq spellings pgconn takes for its own names (config.go: "dbname": "database")
	spell := 0
	for _, f := range pgFiles {
		ast.Inspect(f, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			for _, el := range cl.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				k, kok := kv.Key.(*ast.BasicLit)
				v, vok := kv.Value.(*ast.BasicLit)
				if kok && vok && k.Value == `"dbname"` && v.Value == `"database"` {
					spell++
					if PGKey("dbname") != "dbname" {
						t.Error("pgconn reads dbname as database: pgKeys lacks dbname")
					}
				}
			}
			return true
		})
	}
	if spell == 0 {
		t.Error(`pgconn's "dbname": "database" is not read: the row reads the wrong file`)
	}
	t.Logf("pgconn: %d connection keys", len(conn))
	// pgx's own keys (its ParseConfig takes them out of the settings it would send: statement_cache_capacity and its
	// kin) and pgxpool's (pool_max_conns and its kin), each read by name from RuntimeParams
	var own []string
	for _, dir := range []string{pgx, filepath.Join(pgx, "pgxpool")} {
		files := goFiles(t, dir)
		own = append(own, keysRead(files, stringConsts(files))...)
	}
	pool := 0
	for _, k := range own {
		if strings.HasPrefix(k, "pool_") {
			pool++
		}
		if PGKey(k) != k {
			t.Errorf("pgx or pgxpool knows the key %q: pgKeys lacks it", k)
		}
	}
	if len(own) < 11 || pool < 8 {
		t.Errorf("pgx's and pgxpool's own keys read as %d (%d pool_ keys): the row reads the wrong file", len(own), pool)
	}
	t.Logf("pgx and pgxpool: %d keys of their own", len(own))
}
