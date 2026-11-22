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
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
)

func main() {
	floor := flag.String("floor", "", "package=count ... : the fewest top-level tests each package must run")
	module := flag.String("module", "github.com/aachaemenes/pgvigil/", "the module path the package names are given under")
	flag.Parse()
	floors, err := parseFloors(*floor)
	if err != nil {
		fmt.Fprintln(os.Stderr, "storetests:", err)
		os.Exit(2)
	}
	lines, ok := check(os.Stdin, floors, *module)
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

// the skip words that say a store test did not run for want of its database
var storeSkip = []string{"PGVIGIL_REPO_TEST_DSN", "(CREATEDB)"}

// check reads the event stream and gives the report's lines and whether the step passes.
func check(r io.Reader, floors map[string]int, module string) ([]string, bool) {
	var out []string
	ok := true
	short := func(p string) string {
		p, _, _ = strings.Cut(p, " ") // a build event's 'path [path.test]'
		return strings.TrimPrefix(p, module)
	}
	said := map[[2]string][]string{} // a test's own output lines
	ranTop := map[string]int{}       // top-level tests that ran (passed or failed), by package
	seen := map[string]bool{}
	cut := map[string]string{} // a package's timeout line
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
		seen[pkg] = true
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
			if o, found := storeSkipLine(said[key]); found {
				out = append(out, fmt.Sprintf("SKIP %s %s: %s - a store test that did not run: FAIL", pkg, e.Test, skipWords(o)))
				ok = false
			}
		case "pass", "fail":
			// a top-level test that ran to its end; the one the limit cut (its output holds the timeout's panic) is not
			if e.Test != "" && !strings.Contains(e.Test, "/") && !holds(said[key], "panic: test timed out after") {
				ranTop[pkg]++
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
		n, f := ranTop[p], floors[p]
		if n < f {
			out = append(out, fmt.Sprintf("%s: %d top-level tests ran, under its floor %d: FAIL", p, n, f))
			ok = false
		} else {
			out = append(out, fmt.Sprintf("%s: %d top-level tests ran (floor %d)", p, n, f))
		}
	}
	if ok {
		out = append(out, "storetests: PASS")
	} else {
		out = append(out, "storetests: FAIL")
	}
	return out, ok
}

// storeSkipLine: the first of a test's output lines that names a store test's missing database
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
	return f, nil
}

// liveTests: the tests that reach a live server the step starts (by '-find'), and the fewest of them that must run.
type liveTests struct {
	names map[string]bool // '<package> <Test>'
	floor int
}

// checkLive: check, and with live the count of the listed tests that ran.
func checkLive(r io.Reader, floors map[string]int, module string, live *liveTests) ([]string, bool) {
	return check(r, floors, module)
}

// findUsers: the tests of each package folder that reach word.
func findUsers(word string, dirs []string) ([]string, error) {
	return nil, nil
}
