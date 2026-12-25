package advisor

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

// TestHooksSetOnlyByTestFiles: testHooks is the seam the advisor's live rows act through - each of its function fields
// nil, and each other field its zero value, in the product. Every .go file of this package that is not a _test.go file
// is read: none may assign testHooks or one of its fields, change one, take its address, or give testHooks a value in
// its declaration; and every read of a function field must be the form 'if h := testHooks.<field>; h != nil', so a
// field no test set is never called. A name written in parentheses, '(testHooks).<field>' or '(testHooks.<field>)', is
// read as the bare name in every one of those checks. The function fields are taken from testHooks' own declaration,
// and each must be read at least once, so a renamed or a removed seam cannot pass this row by reading nothing.
func TestHooksSetOnlyByTestFiles(t *testing.T) {
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("the package's files: %v", err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, n, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		files = append(files, f)
	}
	// testHooks' declaration: its function fields, and no value given to it there
	funcs := map[string]bool{}
	declared := 0
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			v, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for _, nm := range v.Names {
				if nm.Name != "testHooks" {
					continue
				}
				declared++
				if len(v.Values) > 0 {
					t.Errorf("%s: testHooks is given a value in its declaration", fset.Position(v.Pos()))
				}
				st, ok := v.Type.(*ast.StructType)
				if !ok {
					t.Fatalf("%s: testHooks is not declared as a struct", fset.Position(v.Pos()))
				}
				for _, fl := range st.Fields.List {
					if _, ok := fl.Type.(*ast.FuncType); ok {
						for _, fn := range fl.Names {
							funcs[fn.Name] = true
						}
					}
				}
			}
			return true
		})
	}
	if declared != 1 || len(funcs) == 0 {
		t.Fatalf("testHooks declared %d time(s) with %d function field(s); want once, with its function fields", declared, len(funcs))
	}
	var hooked func(ast.Expr) (string, bool)
	hooked = func(x ast.Expr) (string, bool) { // testHooks itself ("") or one of its fields
		switch v := x.(type) {
		case *ast.ParenExpr:
			return hooked(v.X)
		case *ast.Ident:
			return "", v.Name == "testHooks"
		case *ast.SelectorExpr:
			// '(testHooks).<field>' is the same field: the name in parentheses is read as the bare name
			if id, ok := ast.Unparen(v.X).(*ast.Ident); ok && id.Name == "testHooks" {
				return v.Sel.Name, true
			}
		}
		return "", false
	}
	ident := func(x ast.Expr, name string) bool { id, ok := x.(*ast.Ident); return ok && id.Name == name }
	name := func(field string) string {
		if field == "" {
			return "testHooks"
		}
		return "testHooks." + field
	}
	reads := map[string]int{}
	for _, f := range files {
		// guarded: a function field's read in the guard form; written: an operand already reported as assigned,
		// changed or taken the address of, so it is not reported again as a read
		guarded, written := map[ast.Expr]bool{}, map[ast.Expr]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.IfStmt:
				// 'if h := testHooks.<func field>; h != nil' - visited before its Init's selector
				if as, ok := v.Init.(*ast.AssignStmt); ok && as.Tok == token.DEFINE && len(as.Lhs) == 1 && len(as.Rhs) == 1 {
					if fld, ok := hooked(as.Rhs[0]); ok && funcs[fld] {
						h, _ := as.Lhs[0].(*ast.Ident)
						if c, ok := v.Cond.(*ast.BinaryExpr); ok && h != nil && c.Op == token.NEQ && ident(c.X, h.Name) && ident(c.Y, "nil") {
							guarded[ast.Unparen(as.Rhs[0])] = true
						}
					}
				}
			case *ast.AssignStmt:
				for _, l := range v.Lhs {
					if fld, ok := hooked(l); ok {
						written[ast.Unparen(l)] = true
						t.Errorf("%s: %s is assigned outside a _test.go file", fset.Position(l.Pos()), name(fld))
					}
				}
			case *ast.IncDecStmt:
				if fld, ok := hooked(v.X); ok {
					written[ast.Unparen(v.X)] = true
					t.Errorf("%s: %s is changed outside a _test.go file", fset.Position(v.Pos()), name(fld))
				}
			case *ast.UnaryExpr:
				if fld, ok := hooked(v.X); ok && v.Op == token.AND {
					written[ast.Unparen(v.X)] = true
					t.Errorf("%s: the address of %s is taken outside a _test.go file", fset.Position(v.Pos()), name(fld))
				}
			case *ast.SelectorExpr:
				if fld, ok := hooked(v); ok && fld != "" && !written[v] {
					reads[fld]++
					if funcs[fld] && !guarded[v] {
						t.Errorf("%s: %s is read outside the form 'if h := %s; h != nil'", fset.Position(v.Pos()), name(fld), name(fld))
					}
				}
			}
			return true
		})
	}
	var fields []string
	for fld := range funcs {
		fields = append(fields, fld)
	}
	sort.Strings(fields)
	var counts []string
	for _, fld := range fields {
		counts = append(counts, fmt.Sprintf("%s %d", name(fld), reads[fld]))
		if reads[fld] == 0 {
			t.Errorf("%s is read nowhere outside the _test.go files: the seam this row guards is gone or renamed", name(fld))
		}
	}
	t.Logf("%d file(s) read; the function fields' guarded reads: %s", len(files), strings.Join(counts, ", "))
}
