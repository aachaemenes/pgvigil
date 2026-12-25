package collect

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

// TestMaskedReadJITSetFails (PGVIGIL_PWDFORMS_DSNS; skipped without): a JIT setting the server refuses is the read's
// error in words that name it - never answered by the fallback's constant in silence - and the connection is left
// outside any transaction and still answers.
func TestMaskedReadJITSetFails(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	saved := maskJITOffSQL
	defer func() { maskJITOffSQL = saved }()
	maskJITOffSQL = `SELECT set_config('jit', 'pgv_not_a_value', true)`
	for _, dsn := range strings.Split(dsns, "|") {
		ctx0, cancel, c, num := maskJITConn(t, dsn)
		ver := num[:2]
		ctx, tally := withNotRead(ctx0)
		_, err := readMasked(ctx, c, "settings", `SELECT 1 AS x`, `SELECT 1 AS x`)
		t.Logf("JITSET %s a refused setting: %v; the fallback's rows %d; transaction status %q", ver, err, tally.n, c.PgConn().TxStatus())
		if err == nil || !strings.Contains(err.Error(), "turning the server's JIT off for the masked read") || !strings.Contains(err.Error(), "jit") {
			t.Errorf("JITSET %s red - a refused JIT setting gave %v; want the read's error naming it", ver, err)
		}
		if tally.n != 0 || len(tally.where) != 0 {
			t.Errorf("JITSET %s red - the fallback answered a refused JIT setting (%d rows)", ver, tally.n)
		}
		var one int
		if ts := c.PgConn().TxStatus(); ts != 'I' {
			t.Errorf("JITSET %s red - after a refused JIT setting the connection's transaction status is %q, not 'I'", ver, ts)
		} else if err := c.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil || one != 1 {
			t.Errorf("JITSET %s red - the connection does not answer after a refused JIT setting: %v", ver, err)
		}
		_ = c.Close(ctx)
		cancel()
	}
}

// TestMaskedReadJITGuardOn10 (PGVIGIL_PG10_DSN, a PostgreSQL 10 server; skipped without): the WHERE of maskJITOffSQL is
// what keeps a masked read working on a server with no jit setting - with the plain SET LOCAL in its place the read
// fails there ('unrecognized configuration parameter'), and with the shipped text it reads.
func TestMaskedReadJITGuardOn10(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_PG10_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_PG10_DSN is not set")
	}
	ctx, cancel, c, num := maskJITConn(t, dsn)
	defer cancel()
	defer func() { _ = c.Close(ctx) }()
	saved := maskJITOffSQL
	maskJITOffSQL = `SET LOCAL jit = off`
	_, errPlain := readMasked(ctx, c, "settings", `SELECT 1 AS x`, `SELECT 1 AS x`)
	maskJITOffSQL = saved
	rows, errShipped := readMasked(ctx, c, "settings", `SELECT 1 AS x`, `SELECT 1 AS x`)
	t.Logf("JITGUARD %s: the plain SET LOCAL: %v; the shipped statement: %v, %d rows", num, errPlain, errShipped, len(rows))
	if errPlain == nil || !strings.Contains(errPlain.Error(), "unrecognized configuration parameter") {
		t.Errorf("JITGUARD red - the plain SET LOCAL on PostgreSQL 10 gave %v; this row's server is not one with no jit setting", errPlain)
	}
	if errShipped != nil || len(rows) != 1 {
		t.Errorf("JITGUARD red - the shipped statement on PostgreSQL 10: %v (%d rows)", errShipped, len(rows))
	}
}

// maskJITReads is every declaration of this package that sends the mask (maskSQL, or maskSQLBound with a bound of its
// own), and how: through readMasked, or as a builder that only makes the SQL text a listed read sends.
var maskJITReads = map[string]string{
	"activityCollector.Run":          "readMasked",
	"jobsCollector.Run":              "readMasked",
	"jobStepsCollector.Run":          "readMasked",
	"schemaDDL":                      "readMasked",
	"statementsCollector.Run":        "readMasked",
	"statementsMonitorCollector.Run": "readMasked",
	"vacuumCollector.Run":            "readMasked",
	"jobTextSQL":                     "builder",
	"pgagentCodeSQL":                 "builder",
	"pgagentOutputSQL":               "builder",
	"cronMessageSQL":                 "builder",
	"cronRunsSQLFor":                 "builder",
	"rewriteCronText":                "cronPairs", // migrate's stored pg_cron text, on the repository
}

// TestMaskedReadsGoThroughTheHelper reads this package's sources (not its tests) for every declaration that mentions
// maskSQL, or a builder that does (a function that makes no database call, or a package variable), to a fixed point,
// and holds that set to maskJITReads: a declaration on the list calls its helper (or, a builder, makes no database
// call), and a declaration that sends maskSQL and is not on the list turns this row red - so no read sends the mask
// outside the helpers that turn the server's JIT off. Its limit, said: a listed declaration that calls its helper for
// one read and runs another masked text itself passes; the helpers' own declarations are not read. What that leaves
// open is a slow masked read, never a text shown unmasked (every read masks through maskSQL), and a change inside
// readMasked or queryMasked that drops the setting turns the live row TestMaskedReadJIT red.
func TestMaskedReadsGoThroughTheHelper(t *testing.T) {
	type decl struct {
		file string
		node ast.Node // the body of a function, the values of a variable
	}
	decls := map[string]decl{}
	fset := token.NewFileSet()
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range ents {
		n := en.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, n, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Body == nil {
					continue
				}
				name := d.Name.Name
				if d.Recv != nil && len(d.Recv.List) > 0 {
					rt := d.Recv.List[0].Type
					if s, ok := rt.(*ast.StarExpr); ok {
						rt = s.X
					}
					if id, ok := rt.(*ast.Ident); ok {
						name = id.Name + "." + name
					}
				}
				decls[name] = decl{n, d.Body}
			case *ast.GenDecl:
				if d.Tok != token.VAR && d.Tok != token.CONST {
					continue
				}
				for _, s := range d.Specs {
					vs := s.(*ast.ValueSpec)
					for i, id := range vs.Names {
						switch {
						case len(vs.Values) == len(vs.Names):
							decls[id.Name] = decl{n, vs.Values[i]}
						case len(vs.Values) == 1: // several names from one call
							decls[id.Name] = decl{n, vs.Values[0]}
						}
					}
				}
			}
		}
	}
	mentions := func(n ast.Node, names map[string]bool) bool {
		found := false
		ast.Inspect(n, func(x ast.Node) bool {
			if id, ok := x.(*ast.Ident); ok && names[id.Name] {
				found = true
			}
			return !found
		})
		return found
	}
	dbCall := func(n ast.Node) bool {
		found := false
		ast.Inspect(n, func(x ast.Node) bool {
			if c, ok := x.(*ast.CallExpr); ok {
				if s, ok := c.Fun.(*ast.SelectorExpr); ok {
					switch s.Sel.Name {
					case "Query", "QueryRow", "Exec", "Begin", "BeginTx", "SendBatch", "CopyFrom":
						found = true
					}
				}
			}
			return !found
		})
		return found
	}
	calls := func(n ast.Node, fn string) bool {
		found := false
		ast.Inspect(n, func(x ast.Node) bool {
			if c, ok := x.(*ast.CallExpr); ok {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == fn {
					found = true
				}
			}
			return !found
		})
		return found
	}
	helpers := map[string]bool{"maskSQL": true, "maskSQLBound": true, "readMasked": true, "queryMasked": true, "cronPairs": true}
	tainted := map[string]bool{"maskSQL": true, "maskSQLBound": true}
	sends := map[string]decl{}
	for changed := true; changed; {
		changed = false
		for name, d := range decls {
			if helpers[name] || sends[name].node != nil || !mentions(d.node, tainted) {
				continue
			}
			sends[name] = d
			changed = true
			if !strings.Contains(name, ".") && !dbCall(d.node) {
				tainted[name] = true // a builder: what mentions it sends the mask too
			}
		}
	}
	var names []string
	for name := range sends {
		names = append(names, name)
	}
	sort.Strings(names)
	t.Logf("JITHELPER the declarations that send maskSQL: %s", strings.Join(names, ", "))
	for _, name := range names {
		d := sends[name]
		how, ok := maskJITReads[name]
		switch {
		case !ok:
			t.Errorf("JITHELPER red - %s (%s) sends maskSQL and is on no list: run it through readMasked and add it to maskJITReads", name, d.file)
		case how == "builder" && dbCall(d.node):
			t.Errorf("JITHELPER red - %s (%s) is listed as a builder and makes a database call", name, d.file)
		case how != "builder" && !calls(d.node, how):
			t.Errorf("JITHELPER red - %s (%s) sends maskSQL and does not call %s", name, d.file, how)
		}
	}
	for name := range maskJITReads {
		if _, ok := sends[name]; !ok {
			t.Errorf("JITHELPER red - %s is on maskJITReads and no longer sends maskSQL: take it off the list", name)
		}
	}
}
