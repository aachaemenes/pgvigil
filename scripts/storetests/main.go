// storetests reads 'go test -json' on its input and fails the CI step when the repository-backed tests did not run:
//
//	go test -json -timeout 45m ./... | go run ./scripts/storetests -floor 'internal/repo=97 internal/web=88'
//
// Its first rule is the one the step exists for: a skip whose words name the store tests' variable
// PGVIGIL_REPO_TEST_DSN or a login that may not create a database (CREATEDB) fails the step by itself, with the
// package and the test's name. The floor is the second net: go test -json does not mark a store test, so a package's
// floor counts every top-level test that ran there, and a store test that skips for other words only lowers it.
// It prints those skips, one line per package with a floor, every failed test with its own output, a failed build's
// words and a package cut by -timeout, then 'storetests: PASS' or 'storetests: FAIL', with exit 0 or 1. A plain
// 'go test ./...' prints no SKIP line at all, which is why the step reads the events instead.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func main() {
	// storetests -find <word> <package folder>...: one '<package> <Test>' line per test that reaches word
	if len(os.Args) > 1 && os.Args[1] == "-find" {
		if len(os.Args) < 4 {
			fmt.Fprintln(os.Stderr, "storetests: -find <word> <package folder>...")
			os.Exit(2)
		}
		found, err := findUsers(os.Args[2], os.Args[3:])
		if err != nil {
			fmt.Fprintln(os.Stderr, "storetests:", err)
			os.Exit(2)
		}
		for _, f := range found {
			fmt.Println(f)
		}
		return
	}
	floor := flag.String("floor", "", "package=count ... : the fewest top-level tests each package must run")
	module := flag.String("module", "github.com/aachaemenes/pgvigil/", "the module path the package names are given under")
	sqlList := flag.String("sqlserver", "", "a file of '<package> <Test>' lines (from -find): the tests that reach SQL Server")
	sqlFloor := flag.Int("sqlserver-floor", 0, "the fewest of those tests that must run")
	storeList := flag.String("store", "", "a file of '<package> <Test>' lines (from -find): the store tests; with it a package's floor counts those alone")
	flag.Parse()
	floors, err := parseFloors(*floor)
	if err != nil {
		fmt.Fprintln(os.Stderr, "storetests:", err)
		os.Exit(2)
	}
	var live *liveTests
	if *sqlList != "" {
		names, err := readList(*sqlList)
		if err != nil {
			fmt.Fprintln(os.Stderr, "storetests:", err)
			os.Exit(2)
		}
		live = &liveTests{names: names, floor: *sqlFloor}
	}
	var store map[string]bool
	if *storeList != "" {
		if store, err = readList(*storeList); err != nil {
			fmt.Fprintln(os.Stderr, "storetests:", err)
			os.Exit(2)
		}
		if len(store) == 0 {
			fmt.Fprintln(os.Stderr, "storetests: the store list "+*storeList+" names no test: a list that found nothing proves nothing")
			os.Exit(2)
		}
	}
	lines, ok := checkAll(os.Stdin, floors, *module, live, store)
	for _, l := range lines {
		fmt.Println(l)
	}
	if !ok {
		os.Exit(1)
	}
}

type event struct {
	Action     string
	Package    string
	Test       string
	Output     string
	ImportPath string
}

// the skip words that say a test did not run for want of what the step sets for it: the store tests' database, a
// login that may create databases, SQL Server, the scale test's switch
var storeSkip = []string{"PGVIGIL_REPO_TEST_DSN", "(CREATEDB)", "PGVIGIL_MSSQL_TEST_DSN", "PGVIGIL_SCALE_TEST",
	// two store tests that skip in words of their own when the step did not give them what they need
	"PGVIGIL_TEST_PG_BINDIR", "could not sign in to the store"}

// notProven: the words a store test skips with when it ran and its rig could not show the case on this machine (the
// approve race row's two waiters): listed in the report by name, the step's verdict left to the other rows
const notProven = "NOT PROVEN"

// readList reads a file of '<package> <Test>' lines (from -find).
func readList(path string) (map[string]bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			names[l] = true
		}
	}
	return names, nil
}

// check reads the event stream and gives the report's lines and whether the step passes.
func check(r io.Reader, floors map[string]int, module string) ([]string, bool) {
	return checkAll(r, floors, module, nil, nil)
}

// checkLive: check, and with live the count of the listed tests (those that reach SQL Server) that ran, held to its
// floor; an empty list FAILS (a list that found nothing proves nothing).
func checkLive(r io.Reader, floors map[string]int, module string, live *liveTests) ([]string, bool) {
	return checkAll(r, floors, module, live, nil)
}

// checkAll: checkLive, and with store (the store tests by name) each package's floor counts the store tests that ran,
// never every top-level test - a new plain test cannot then meet a floor a skipped store test left short.
func checkAll(r io.Reader, floors map[string]int, module string, live *liveTests, store map[string]bool) ([]string, bool) {
	liveRan := 0
	ranStore := map[string]int{} // store tests that ran (passed or failed), by package
	listed := map[string]int{}   // store tests the list names, by package
	for n := range store {
		p, _, _ := strings.Cut(n, " ")
		listed[p]++
	}
	var out []string
	ok := true
	short := func(p string) string {
		p, _, _ = strings.Cut(p, " ") // a build event's 'path [path.test]'
		return strings.TrimPrefix(p, module)
	}
	said := map[[2]string][]string{} // a test's own output lines
	ranTop := map[string]int{}       // top-level tests that ran (passed or failed), by package
	cut := map[string]string{}       // a package's timeout line
	built := map[string][]string{}
	events := 0
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		var e event
		if !strings.HasPrefix(strings.TrimSpace(line), "{") || json.Unmarshal([]byte(line), &e) != nil {
			if strings.TrimSpace(line) != "" {
				out = append(out, line) // go's own words before or between the events
			}
			continue
		}
		events++
		pkg := short(e.Package)
		switch e.Action {
		case "build-output":
			p := short(e.ImportPath)
			built[p] = append(built[p], strings.TrimRight(e.Output, "\n"))
			continue
		case "build-fail":
			p := short(e.ImportPath)
			out = append(out, built[p]...)
			out = append(out, "FAIL "+p+": the build failed")
			ok = false
			continue
		}
		if pkg == "" {
			continue
		}
		key := [2]string{pkg, e.Test}
		switch e.Action {
		case "output":
			o := strings.TrimRight(e.Output, "\n")
			if strings.Contains(o, "panic: test timed out after") {
				cut[pkg] = strings.TrimSpace(o)
			}
			if e.Test != "" {
				said[key] = append(said[key], o)
			}
		case "skip":
			if e.Test == "" {
				continue
			}
			if o, found := storeSkipLine(skipMessage(said[key])); found {
				out = append(out, fmt.Sprintf("SKIP %s %s: %s - a test this step sets the variables for did not run: FAIL", pkg, e.Test, skipWords(o)))
				ok = false
			} else if m := skipMessage(said[key]); holds(m, notProven) {
				// the test ran and its rig could not show the case here: named, so it is never silent, and left to the rest
				out = append(out, fmt.Sprintf("NOT PROVEN %s %s: %s - listed: this run did not prove it", pkg, e.Test, skipWords(m[0])))
				if !strings.Contains(e.Test, "/") { // it ran its rig: counted toward the floor, as a pass or a failure is
					ranTop[pkg]++
					if store[pkg+" "+e.Test] {
						ranStore[pkg]++
					}
				}
			}
		case "pass", "fail":
			// a top-level test that ran to its end; the one the limit cut (its output holds the timeout's panic) is not
			if e.Test != "" && !strings.Contains(e.Test, "/") && !holds(said[key], "panic: test timed out after") {
				ranTop[pkg]++
				if store[pkg+" "+e.Test] {
					ranStore[pkg]++
				}
				if live != nil && e.Action == "pass" && live.names[pkg+" "+e.Test] { // passed against SQL Server: a failed one is not counted
					liveRan++
				}
			}
			if e.Action == "fail" && e.Test != "" {
				out = append(out, "FAIL "+pkg+" "+e.Test)
				for _, o := range said[key] {
					if !strings.HasPrefix(o, "=== ") {
						out = append(out, "  "+o)
					}
				}
				ok = false
			}
			if e.Action == "fail" && e.Test == "" {
				if c, was := cut[pkg]; was {
					out = append(out, fmt.Sprintf("%s was cut by -timeout (%s) after %d top-level tests had run: FAIL, not a pass of what ran before the cut", pkg, c, ranTop[pkg]))
				} else {
					out = append(out, "FAIL "+pkg)
				}
				ok = false
			}
		}
	}
	if err := sc.Err(); err != nil {
		out = append(out, "storetests: reading the events: "+err.Error())
		ok = false
	}
	if events == 0 {
		out = append(out, "storetests: no test ran (no 'go test -json' event on the input)")
		ok = false
	}
	names := make([]string, 0, len(floors))
	for p := range floors {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, p := range names {
		n, f, what := ranTop[p], floors[p], "top-level tests ran"
		if store != nil {
			n, what = ranStore[p], fmt.Sprintf("store tests ran of the %d the list names", listed[p])
		}
		if n < f {
			out = append(out, fmt.Sprintf("%s: %d %s, under its floor %d: FAIL", p, n, what, f))
			ok = false
		} else {
			out = append(out, fmt.Sprintf("%s: %d %s (floor %d)", p, n, what, f))
		}
	}
	if live != nil {
		switch {
		case len(live.names) == 0:
			out = append(out, "storetests: no test reaches SQL Server by the list: FAIL")
			ok = false
		case liveRan < live.floor:
			out = append(out, fmt.Sprintf("tests that passed against SQL Server: %d of the %d that reach it, under its floor %d: FAIL", liveRan, len(live.names), live.floor))
			ok = false
		default:
			out = append(out, fmt.Sprintf("tests that passed against SQL Server: %d of the %d that reach it (floor %d)", liveRan, len(live.names), live.floor))
		}
	}
	if ok {
		out = append(out, "storetests: PASS")
	} else {
		out = append(out, "storetests: FAIL")
	}
	return out, ok
}

// goLine: a line a test's t.Log, t.Skip or t.Error wrote, opened by its 'file.go:N: ' place
var goLine = regexp.MustCompile(`^\s*\S+\.go:\d+: `)

// skipMessage: the skip's own lines - the last 'file.go:N: ' line before the test's '--- SKIP' line, with the lines
// that continue it. A word the test logged earlier (a generated script saying NOT PROVEN) is not its skip's reason.
func skipMessage(lines []string) []string {
	end := len(lines)
	for i, o := range lines {
		if strings.HasPrefix(strings.TrimSpace(o), "--- SKIP") {
			end = i
		}
	}
	for i := end - 1; i >= 0; i-- {
		if goLine.MatchString(lines[i]) {
			return lines[i:end]
		}
	}
	return nil
}

// storeSkipLine: the first of the given lines (a skip's own) that names what this step sets for a store test
func storeSkipLine(lines []string) (string, bool) {
	for _, o := range lines {
		for _, w := range storeSkip {
			if strings.Contains(o, w) {
				return o, true
			}
		}
	}
	return "", false
}

func holds(lines []string, w string) bool {
	for _, o := range lines {
		if strings.Contains(o, w) {
			return true
		}
	}
	return false
}

// skipWords: the skip's own message, without the 'file_test.go:29: ' its line opens with
func skipWords(o string) string {
	o = strings.TrimSpace(o)
	if i := strings.Index(o, ": "); i > 0 && strings.Contains(o[:i], ".go:") {
		return o[i+2:]
	}
	return o
}

// parseFloors reads 'package=count ...' (space- or newline-separated); a bad entry is refused by name.
func parseFloors(s string) (map[string]int, error) {
	f := map[string]int{}
	for _, w := range strings.Fields(s) {
		p, n, found := strings.Cut(w, "=")
		c, err := strconv.Atoi(n)
		switch {
		case !found || p == "":
			return nil, fmt.Errorf("the floor %q is not package=count", w)
		case err != nil || c < 0:
			return nil, fmt.Errorf("the floor %q does not end in a count", w)
		}
		if _, dup := f[p]; dup {
			return nil, fmt.Errorf("the floor for %s is given twice", p)
		}
		f[p] = c
	}
	if len(f) == 0 {
		return nil, fmt.Errorf("no floor given: the step names at least one package=count")
	}
	return f, nil
}

// liveTests: the tests that reach a live server the step starts (by '-find'), and the fewest of them that must run.
type liveTests struct {
	names map[string]bool // '<package> <Test>'
	floor int
}

// findUsers: the tests of each package folder that reach word, as '<folder> <Test>' lines in name order. A function
// reaches it when its body holds word as a string literal, reads a package-level constant or variable whose value
// is that literal, or calls (by name, at any depth, a closure's calls included) a function of the same folder that
// reaches it. A comment that names word reaches nothing. Methods are not followed: a test that reaches word only
// through a method is not listed, which can only lower the count the step holds to its floor. Two things can raise
// it: a test that names word without connecting (t.Setenv(word, "") on a path that then skips or passes alone) is
// listed and, when it passes, counted; and a call is matched by name alone, so a local, a field or a function of the
// same name in another file of the folder (an external _test package, a build-tagged file) counts as the one that
// reaches word. Neither is in the tree at this writing; a floor met by such a test proves less than it says.
func findUsers(word string, dirs []string) ([]string, error) {
	lit := strconv.Quote(word)
	var found []string
	for _, dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		fset := token.NewFileSet()
		funcs := map[string]*ast.FuncDecl{}
		inTest := map[string]bool{}
		named := map[string]bool{} // constants and variables whose value is the literal
		for _, en := range ents {
			if en.IsDir() || !strings.HasSuffix(en.Name(), ".go") {
				continue
			}
			f, err := parser.ParseFile(fset, filepath.Join(dir, en.Name()), nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					if d.Recv == nil && d.Body != nil {
						funcs[d.Name.Name] = d
						inTest[d.Name.Name] = strings.HasSuffix(en.Name(), "_test.go")
					}
				case *ast.GenDecl:
					for _, s := range d.Specs {
						if vs, isVal := s.(*ast.ValueSpec); isVal {
							for i, v := range vs.Values {
								if b, isLit := v.(*ast.BasicLit); isLit && b.Kind == token.STRING && b.Value == lit && i < len(vs.Names) {
									named[vs.Names[i].Name] = true
								}
							}
						}
					}
				}
			}
		}
		reach := map[string]bool{}
		calls := map[string][]string{}
		for name, fd := range funcs {
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if n.Kind == token.STRING && n.Value == lit {
						reach[name] = true
					}
				case *ast.Ident:
					if named[n.Name] {
						reach[name] = true
					}
				case *ast.CallExpr:
					if id, isIdent := n.Fun.(*ast.Ident); isIdent && funcs[id.Name] != nil && id.Name != name {
						calls[name] = append(calls[name], id.Name)
					}
				}
				return true
			})
		}
		for grew := true; grew; { // to a fixpoint: a caller of a function that reaches word reaches it
			grew = false
			for name, cs := range calls {
				for _, c := range cs {
					if reach[c] && !reach[name] {
						reach[name], grew = true, true
					}
				}
			}
		}
		pkg := filepath.ToSlash(filepath.Clean(dir))
		for name := range funcs {
			if reach[name] && inTest[name] && strings.HasPrefix(name, "Test") {
				found = append(found, pkg+" "+name)
			}
		}
	}
	sort.Strings(found)
	return found, nil
}
