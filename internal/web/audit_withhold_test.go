package web

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// auditWithholdFaults reads every function of files for each call of auditRun and returns one line for each call
// whose failure can still let its answer out. A call is answered when it stands in 'if e := <call>; e != nil { ...;
// return }' with no reply inside that branch; a closure whose last statement is 'return <the auditRun call>' passes its
// error on, and then each call of that closure must be answered the same way. Every answered call is listed in sites
// as '<file> <function>'.
func auditWithholdFaults(fset *token.FileSet, files map[string]*ast.File) (faults, sites []string) {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, d := range files[name].Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			passOn := map[string]bool{}        // closures that return auditRun's error
			passed := map[*ast.CallExpr]bool{} // the auditRun call each of them returns
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				as, ok := n.(*ast.AssignStmt)
				if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
					return true
				}
				id, ok1 := as.Lhs[0].(*ast.Ident)
				fl, ok2 := as.Rhs[0].(*ast.FuncLit)
				if !ok1 || !ok2 || len(fl.Body.List) == 0 {
					return true
				}
				if ret, ok := fl.Body.List[len(fl.Body.List)-1].(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
					if c, ok := ret.Results[0].(*ast.CallExpr); ok && isAuditRun(c) {
						passOn[id.Name], passed[c] = true, true
					}
				}
				return true
			})
			var stack []ast.Node
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if n == nil {
					stack = stack[:len(stack)-1]
					return true
				}
				stack = append(stack, n)
				c, ok := n.(*ast.CallExpr)
				if !ok || passed[c] {
					return true
				}
				callee := ""
				if isAuditRun(c) {
					callee = "auditRun"
				} else if id, ok := c.Fun.(*ast.Ident); ok && passOn[id.Name] {
					callee = id.Name + " (a closure that returns auditRun's error)"
				}
				if callee == "" {
					return true
				}
				where := fmt.Sprintf("%s:%d (%s, %s)", name, fset.Position(c.Pos()).Line, fd.Name.Name, callee)
				if why := answered(stack); why != "" {
					faults = append(faults, where+": "+why)
				} else {
					sites = append(sites, name+" "+fd.Name.Name)
				}
				return true
			})
		}
	}
	return faults, sites
}

func isAuditRun(c *ast.CallExpr) bool {
	sel, ok := c.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "auditRun"
}

// answered says why the call on top of stack is not answered by a return before the reply ("" = it is).
func answered(stack []ast.Node) string {
	if len(stack) < 3 {
		return "its error is not read"
	}
	c := stack[len(stack)-1]
	as, ok := stack[len(stack)-2].(*ast.AssignStmt)
	if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 || as.Rhs[0] != c {
		return "its error is not taken into a name an if reads"
	}
	e, ok := as.Lhs[0].(*ast.Ident)
	if !ok || e.Name == "_" {
		return "its error is thrown away"
	}
	ifs, ok := stack[len(stack)-3].(*ast.IfStmt)
	if !ok || ifs.Init != as {
		return "its error is not read by the if it opens"
	}
	be, ok := ifs.Cond.(*ast.BinaryExpr)
	if !ok || be.Op != token.NEQ {
		return "the if does not test the error against nil with !="
	}
	x, okx := be.X.(*ast.Ident)
	y, oky := be.Y.(*ast.Ident)
	if !okx || !oky || x.Name != e.Name || y.Name != "nil" {
		return "the if does not test this call's error against nil"
	}
	body := ifs.Body.List
	if len(body) == 0 {
		return "the failure branch is empty: the answer goes on"
	}
	if _, ok := body[len(body)-1].(*ast.ReturnStmt); !ok {
		return "the failure branch does not end in a return: the answer goes on"
	}
	replies := false
	ast.Inspect(ifs.Body, func(n ast.Node) bool {
		if cc, ok := n.(*ast.CallExpr); ok {
			switch f := cc.Fun.(type) {
			case *ast.SelectorExpr:
				replies = replies || f.Sel.Name == "reply"
			case *ast.Ident:
				replies = replies || f.Name == "reply"
			}
		}
		return true
	})
	if replies {
		return "the failure branch writes the answer with reply"
	}
	return ""
}

// TestEveryAuditRunFailureWithholds: a result whose audit row cannot be written is withheld - the plan read, a custom
// report's rows, the Community tools runs and their help, a refused run and the histogram each answer with the
// failure and return before their answer is written. auditRun returns an error whenever its write fails
// (TestAuditRunNamesNoConnection reads that, and a refused run's 500, on a pool that cannot connect); this row reads
// every caller in this package for the return on that error, and wants each of the roads below found and answered,
// so a walk that reads nothing cannot pass.
func TestEveryAuditRunFailureWithholds(t *testing.T) {
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, p, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[p] = f
	}
	faults, sites := auditWithholdFaults(fset, files)
	for _, f := range faults {
		t.Errorf("an audit row's failure that does not withhold its result: %s", f)
	}
	found := map[string]bool{}
	for _, s := range sites {
		found[s] = true
	}
	for _, want := range []string{
		"q_mssql_qs_plans.go MSSQLPlanCachePlan", // the plan read (four rows: three failures and the plan)
		"q_mssql_index_depth.go MSSQLHistogram",  // the histogram
		"q_customreports.go CustomReportRun",     // a custom report's rows
		"q_customreports.go refuseRunStatus",     // a refused run
		"q_community.go CommunityRun",            // a Community tools run
	} {
		if !found[want] {
			t.Errorf("no answered audit row read in %s: the census did not reach that road (sites read: %v)", want, sites)
		}
	}
	help := false
	for _, s := range sites {
		help = help || strings.HasPrefix(s, "q_community.go ") && !strings.HasSuffix(s, " CommunityRun")
	}
	if !help {
		t.Errorf("no answered audit row read for a Community tool's help in q_community.go (sites read: %v)", sites)
	}
}

// TestAuditWithholdCensusCatchesAPlant: each way a caller could let its answer out after a failed audit row is read
// as a fault, and the two shapes the package uses (the direct call, and a closure that returns the error) are not.
func TestAuditWithholdCensusCatchesAPlant(t *testing.T) {
	const head = "package web\n"
	plants := map[string]string{
		"noreturn.go":  head + "func (s *Server) A(w W) { if err := s.auditRun(c, r); err != nil { writeErr(w, 500, err) }; s.reply(w, nil, nil, nil) }\n",
		"replies.go":   head + "func (s *Server) B(w W) { if err := s.auditRun(c, r); err != nil { s.reply(w, nil, nil, nil); return } }\n",
		"discard.go":   head + "func (s *Server) C(w W) { _ = s.auditRun(c, r); s.reply(w, nil, nil, nil) }\n",
		"bare.go":      head + "func (s *Server) D(w W) { s.auditRun(c, r); s.reply(w, nil, nil, nil) }\n",
		"closure.go":   head + "func (s *Server) E(w W) { f := func() error { return s.auditRun(c, r) }; f(); s.reply(w, nil, nil, nil) }\n",
		"eqnil.go":     head + "func (s *Server) F(w W) { if err := s.auditRun(c, r); err == nil { return }; s.reply(w, nil, nil, nil) }\n",
		"othererr.go":  head + "func (s *Server) G(w W) { var e2 error; if err := s.auditRun(c, r); e2 != nil { _ = err; return }; s.reply(w, nil, nil, nil) }\n",
		"emptybody.go": head + "func (s *Server) H(w W) { if err := s.auditRun(c, r); err != nil { }; s.reply(w, nil, nil, nil) }\n",
		"golaunch.go":  head + "func (s *Server) I(w W) { go s.auditRun(c, r); s.reply(w, nil, nil, nil) }\n",
	}
	good := head + "func (s *Server) J(w W) { if err := s.auditRun(c, r); err != nil { writeErr(w, 500, err); return }; s.reply(w, nil, nil, nil) }\n" +
		"func (s *Server) K(w W) { row := func(m M) error { return s.auditRun(c, m) }; if aerr := row(m); aerr != nil { writeErr(w, 500, aerr); return }; s.reply(w, nil, nil, nil) }\n"
	for name, src := range plants {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		faults, _ := auditWithholdFaults(fset, map[string]*ast.File{name: f})
		if len(faults) != 1 {
			t.Errorf("plant %s: %d fault(s) %v, want 1", name, len(faults), faults)
		}
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "good.go", good, 0)
	if err != nil {
		t.Fatal(err)
	}
	faults, sites := auditWithholdFaults(fset, map[string]*ast.File{"good.go": f})
	if len(faults) != 0 || len(sites) != 2 {
		t.Errorf("the package's two shapes: faults %v, sites %v; want none and two", faults, sites)
	}
}
