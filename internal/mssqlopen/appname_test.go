package mssqlopen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// appNameSpellings are the keys go-mssqldb reads as the app name in the key=value form, read from the pinned module's
// own source: msdsn.AppName and every adoSynonyms key that maps to it (msdsn/conn_str.go L777-799 in v1.11.2), so a
// spelling a later driver adds is read here too.
func appNameSpellings(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/microsoft/go-mssqldb").Output()
	dir := strings.TrimSpace(string(out))
	if err != nil || dir == "" {
		t.Fatalf("go list -m github.com/microsoft/go-mssqldb: %v (no folder: the module is not in the cache)", err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, "msdsn", "conn_str.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	sp := []string{msdsn.AppName}
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "adoSynonyms" || len(vs.Values) != 1 {
			return true
		}
		cl, ok := vs.Values[0].(*ast.CompositeLit)
		if !ok {
			return true
		}
		for _, e := range cl.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			k, ok := kv.Key.(*ast.BasicLit)
			if !ok {
				continue
			}
			key, err := strconv.Unquote(k.Value)
			if err != nil {
				continue
			}
			switch v := kv.Value.(type) {
			case *ast.Ident:
				if v.Name == "AppName" {
					sp = append(sp, key)
				}
			case *ast.BasicLit:
				if s, _ := strconv.Unquote(v.Value); s == msdsn.AppName {
					sp = append(sp, key)
				}
			}
		}
		return false
	})
	if len(sp) < 2 {
		t.Fatalf("msdsn's adoSynonyms read no synonym of %q: the row reads the wrong file", msdsn.AppName)
	}
	return sp
}

// A key=value string's own app name followed by a password's tail's - in each spelling go-mssqldb folds to the app
// name, the tail's in lower case, in upper case and spaced - is refused as that key given twice: the driver keeps the
// later value (msdsn/conn_str.go L516-520 read the one entry), so the server would record the tail's text as the
// session's application name. One app name in any spelling still opens. The ODBC form folds no synonym
// (normalizeOdbcKey, L1092-1093): 'app name' twice is refused there, and 'app' beside it is another key.
func TestOpenerRefusesAnAppNameTwice(t *testing.T) {
	sp := appNameSpellings(t)
	t.Logf("the driver's app name spellings: %q", sp)
	words := config.MSSQLDSNKeyTwiceWords(stringWhich, msdsn.AppName)
	for _, a := range sp {
		cfg, err := msdsn.Parse("server=127.0.0.1,1;" + a + "=W0one")
		if err != nil || cfg.AppName != "W0one" {
			t.Errorf("%q: the driver does not read it as the app name (%v, %q): the row's spellings are not the driver's", a, err, cfg.AppName)
		}
		if _, err := Open("server=127.0.0.1,1;user id=u;password=Ab3;" + a + "=pgv"); err != nil {
			t.Errorf("one app name written %q: refused: %v", a, err)
		}
		for _, b := range sp {
			for _, tail := range []string{b, strings.ToUpper(b), " " + b + " "} {
				_, err := Open("server=127.0.0.1,1;" + a + "=pgv;user id=u;password=Ab3;" + tail + "=W0mark")
				switch {
				case err == nil:
					t.Errorf("%q then a tail's %q: opened, want %q", a, tail, words)
				case strings.Contains(err.Error(), "W0mark") || strings.Contains(err.Error(), "Ab3"):
					t.Errorf("%q then a tail's %q: holds the password's part: %q", a, tail, err)
				case !strings.Contains(err.Error(), words):
					t.Errorf("%q then a tail's %q: %q does not give the words %q", a, tail, err, words)
				}
			}
		}
	}
	if _, err := Open("odbc:server=127.0.0.1,1;app name=pgv;user id=u;password=Ab3;app name=W0mark"); err == nil || !strings.Contains(err.Error(), words) {
		t.Errorf("the ODBC form's app name twice: %v, want %q", err, words)
	}
	if _, err := Open("odbc:server=127.0.0.1,1;app name=pgv;user id=u;password=Ab3;app=W0mark"); err != nil {
		t.Errorf("the ODBC form's app name and an 'app' key (no synonym there): refused: %v", err)
	}
}
