package dbadash

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/microsoft/go-mssqldb/integratedauth"
	"github.com/microsoft/go-mssqldb/msdsn"
)

// mssqlModule is the module cache's folder of go-mssqldb at the version go.mod pins.
func mssqlModule(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/microsoft/go-mssqldb").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		t.Fatalf("go list -m github.com/microsoft/go-mssqldb: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// The key=value form's synonyms keyTwice folds are the driver's own, read from its source in the module cache: msdsn's
// adoSynonyms map, each name to its key, resolved through msdsn's string constants - the same pairs, no more, no less.
func TestKeyTwiceSynonymsAreTheDrivers(t *testing.T) {
	dir := filepath.Join(mssqlModule(t), "msdsn")
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	consts := map[string]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, s := range g.Specs {
				vs := s.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if i < len(vs.Values) {
						if l, ok := vs.Values[i].(*ast.BasicLit); ok && l.Kind == token.STRING {
							v, _ := strconv.Unquote(l.Value)
							consts[n.Name] = v
						}
					}
				}
			}
		}
	}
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
	syn := map[string]string{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			vs, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, id := range vs.Names {
				if id.Name != "adoSynonyms" || i >= len(vs.Values) {
					continue
				}
				if cl, ok := vs.Values[i].(*ast.CompositeLit); ok {
					for _, el := range cl.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							syn[lit(kv.Key)] = lit(kv.Value)
						}
					}
				}
			}
			return true
		})
	}
	if len(syn) < 20 {
		t.Fatalf("msdsn's adoSynonyms read as %d pairs: the row reads the wrong file", len(syn))
	}
	if !maps.Equal(syn, mssqlSynonyms) {
		t.Errorf("go-mssqldb's synonyms %v, keyTwice folds %v", syn, mssqlSynonyms)
	}
	if consts["Port"] != msdsn.Port || consts["Protocol"] != msdsn.Protocol || consts["Server"] != msdsn.Server {
		t.Errorf("msdsn's key constants read %q %q %q", consts["Port"], consts["Protocol"], consts["Server"])
	}
}

// providerMissing says whether the driver's own lookup has no provider named a (its message for a name it does not
// hold, integratedauth/auth.go L50-55).
func providerMissing(a string) bool {
	_, err := integratedauth.GetIntegratedAuthenticator(msdsn.Config{Parameters: map[string]string{"authenticator": a}})
	return err != nil && err.Error() == "provider "+a+" not found"
}

// The authenticators the read lets through are this build's own: each is one the driver's lookup finds, krb5 (whose
// package this build does not import), a name in another case and a name no package registers are ones it does not
// find, and the module registers no provider beyond ntlm, winsspi and krb5.
func TestReadAuthenticatorsAreTheBuildsOwn(t *testing.T) {
	own := authenticators(runtime.GOOS)
	for _, a := range own {
		if providerMissing(a) {
			t.Errorf("authenticator %s: the driver has no such provider in this build", a)
		}
	}
	for _, a := range []string{"krb5", "NTLM", "W0mark", ""} {
		if !providerMissing(a) {
			t.Errorf("authenticator %q: the driver's lookup found it, so the list misses it", a)
		}
	}
	reg := regexp.MustCompile(`SetIntegratedAuthenticationProvider\("([^"]+)"`)
	var registered []string
	root := filepath.Join(mssqlModule(t), "integratedauth")
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range reg.FindAllStringSubmatch(string(b), -1) {
			registered = append(registered, m[1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(registered)
	if want := []string{"krb5", "ntlm", "winsspi"}; !slices.Equal(registered, want) {
		t.Errorf("the module registers %q, the list knows %q: a provider was added or renamed", registered, want)
	}
	t.Logf("this build's authenticators %q; the module registers %q", own, registered)
}
