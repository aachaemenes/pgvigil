package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const mod = "github.com/aachaemenes/pgvigil/"

// ev is one 'go test -json' event, written as the test2json form gives it.
func ev(action, pkg, test, output string) string {
	b, _ := json.Marshal(map[string]any{"Action": action, "Package": mod + pkg, "Test": test, "Output": output})
	return string(b)
}

// ran is a test's events from its start to its pass: what a test that ran writes.
func ran(pkg, test string) []string {
	return []string{ev("run", pkg, test, ""), ev("output", pkg, test, "=== RUN   "+test+"\n"), ev("output", pkg, test, "--- PASS: "+test+" (0.01s)\n"), ev("pass", pkg, test, "")}
}

func skipped(pkg, test, why string) []string {
	return []string{ev("run", pkg, test, ""), ev("output", pkg, test, "=== RUN   "+test+"\n"), ev("output", pkg, test, "    x_test.go:29: "+why+"\n"),
		ev("output", pkg, test, "--- SKIP: "+test+" (0.00s)\n"), ev("skip", pkg, test, "")}
}

func stream(parts ...[]string) string {
	var all []string
	for _, p := range parts {
		all = append(all, p...)
	}
	return strings.Join(all, "\n") + "\n"
}

func pkgOK(pkg string) []string {
	return []string{ev("output", pkg, "", "ok  \t"+mod+pkg+"\t1.0s\n"), ev("pass", pkg, "", "")}
}

// TestStoreTests: the CI step's read of 'go test -json'. It FAILS on a skip that names the store tests' variable
// (PGVIGIL_REPO_TEST_DSN) or a login that may not create a database (CREATEDB), at any depth; on a package whose
// top-level tests that ran are fewer than its floor, or a floor's package that never ran; on a package cut by
// -timeout, in those words; on a failed test or a failed build. A skip for another reason lowers the count and no more.
func TestStoreTests(t *testing.T) {
	repo3 := stream(ran("internal/repo", "TestA"), ran("internal/repo", "TestB"), ran("internal/repo", "TestC"), pkgOK("internal/repo"))
	for _, c := range []struct {
		name   string
		in     string
		floors map[string]int
		ok     bool
		words  []string
	}{
		{"every test ran, at the floor", repo3, map[string]int{"internal/repo": 3}, true,
			[]string{"internal/repo: 3 top-level tests ran (floor 3)"}},
		{"above the floor", repo3, map[string]int{"internal/repo": 2}, true, []string{"3 top-level tests ran (floor 2)"}},
		{"a skip that names the variable", stream(ran("internal/repo", "TestA"), skipped("internal/repo", "TestB", "PGVIGIL_REPO_TEST_DSN is not set"), pkgOK("internal/repo")),
			map[string]int{"internal/repo": 1}, false, []string{"SKIP internal/repo TestB: PGVIGIL_REPO_TEST_DSN is not set", "FAIL"}},
		{"the other spelling of that skip", stream(skipped("cmd/pgvigil", "TestI", "PGVIGIL_REPO_TEST_DSN not set"), pkgOK("cmd/pgvigil")), nil, false,
			[]string{"SKIP cmd/pgvigil TestI"}},
		{"a subtest's skip that names the variable", stream(ran("internal/web", "TestW"), skipped("internal/web", "TestW/one", "PGVIGIL_REPO_TEST_DSN is not set"), pkgOK("internal/web")),
			map[string]int{"internal/web": 1}, false, []string{"SKIP internal/web TestW/one"}},
		{"a login that may not create a database", stream(skipped("internal/repo", "TestR", "the test login may not create a database (CREATEDB): these tests need a database of their own"), pkgOK("internal/repo")),
			nil, false, []string{"SKIP internal/repo TestR", "CREATEDB"}},
		{"a skip for another reason, the floor held", stream(ran("internal/repo", "TestA"), skipped("internal/repo", "TestV", "pg_stat_io needs PostgreSQL 16"), pkgOK("internal/repo")),
			map[string]int{"internal/repo": 1}, true, []string{"1 top-level tests ran (floor 1)"}},
		{"under the floor", stream(ran("internal/repo", "TestA"), skipped("internal/repo", "TestV", "pg_stat_io needs PostgreSQL 16"), pkgOK("internal/repo")),
			map[string]int{"internal/repo": 2}, false, []string{"internal/repo: 1 top-level tests ran, under its floor 2", "FAIL"}},
		{"a floor's package that never ran", repo3, map[string]int{"internal/repo": 3, "internal/cq": 5}, false,
			[]string{"internal/cq: 0 top-level tests ran, under its floor 5"}},
		{"a package cut by -timeout", stream(ran("internal/repo", "TestA"), ran("internal/repo", "TestB"), []string{ev("run", "internal/repo", "TestSlow", ""),
			ev("output", "internal/repo", "TestSlow", "panic: test timed out after 30m0s\n"), ev("output", "internal/repo", "", "FAIL\t"+mod+"internal/repo\t1800.1s\n"),
			ev("fail", "internal/repo", "TestSlow", ""), ev("fail", "internal/repo", "", "")}), map[string]int{"internal/repo": 2}, false,
			[]string{"internal/repo was cut by -timeout (panic: test timed out after 30m0s) after 2 top-level tests had run: FAIL, not a pass of what ran before the cut"}},
		{"a failed test", stream(ran("internal/repo", "TestA"), []string{ev("run", "internal/repo", "TestF", ""), ev("output", "internal/repo", "TestF", "    f_test.go:12: got 2, want 3\n"),
			ev("output", "internal/repo", "TestF", "--- FAIL: TestF (0.02s)\n"), ev("fail", "internal/repo", "TestF", ""), ev("fail", "internal/repo", "", "")}), nil, false,
			[]string{"FAIL internal/repo TestF", "f_test.go:12: got 2, want 3"}},
		{"a failed build", `{"ImportPath":"` + mod + `internal/web [` + mod + `internal/web.test]","Action":"build-output","Output":"internal/web/x_test.go:3:1: syntax error\n"}` + "\n" +
			`{"ImportPath":"` + mod + `internal/web [` + mod + `internal/web.test]","Action":"build-fail"}` + "\n" + ev("fail", "internal/web", "", "") + "\n", nil, false,
			[]string{"syntax error", "FAIL internal/web"}},
		{"a line that is not JSON", "go: downloading example.com/x v1.0.0\n" + repo3, map[string]int{"internal/repo": 3}, true, []string{"go: downloading example.com/x v1.0.0"}},
		{"no test at all", "", nil, false, []string{"no test ran"}},
		// a store test whose rig could not show its case here (the race row's two waiters) ran its body: it is listed by
		// name as not proven on this run and counted toward its package's floor, never silent and never a failure
		{"a race the rig could not hold", stream(skipped("internal/web", "TestApproveRaceL237", "NOT PROVEN: N3 - only 1 of the two approves waited on the proposal's row at once here (instances made: 1)"), pkgOK("internal/web")),
			map[string]int{"internal/web": 1}, true, []string{"NOT PROVEN internal/web TestApproveRaceL237: NOT PROVEN: N3 - only 1 of the two approves", "- listed: this run did not prove it", "internal/web: 1 top-level tests ran (floor 1)"}},
		// the store tests that skip in words of their own when the step did not give them what they need: each is a
		// store test that did not run, and fails the step by name
		{"no initdb for a cluster of its own", stream(skipped("internal/repo", "TestAgentDoorRoleGuard", "no initdb on PATH (and PGVIGIL_TEST_PG_BINDIR unset): the guard row runs only in a cluster of its own, never on a shared server"), pkgOK("internal/repo")),
			nil, false, []string{"SKIP internal/repo TestAgentDoorRoleGuard", "FAIL"}},
		{"a test role the store would not let sign in", stream(skipped("internal/web", "TestInstanceRightsOnAStore", "the test role, made with its own password, could not sign in to the store (its pg_hba must let a password login connect from here): x"), pkgOK("internal/web")),
			nil, false, []string{"SKIP internal/web TestInstanceRightsOnAStore", "FAIL"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			lines, ok := check(strings.NewReader(c.in), c.floors, mod)
			out := strings.Join(lines, "\n")
			if ok != c.ok {
				t.Errorf("ok %v, want %v; the report:\n%s", ok, c.ok, out)
			}
			for _, w := range c.words {
				if !strings.Contains(out, w) {
					t.Errorf("the report does not say %q:\n%s", w, out)
				}
			}
		})
	}
}

// TestParseFloors: the step's floor list, 'package=count' separated by spaces; anything else is refused by name.
func TestParseFloors(t *testing.T) {
	f, err := parseFloors("internal/repo=97  internal/web=88\ncmd/pgvigil=2")
	if err != nil || len(f) != 3 || f["internal/repo"] != 97 || f["internal/web"] != 88 || f["cmd/pgvigil"] != 2 {
		t.Errorf("parseFloors: %v %v", f, err)
	}
	for _, bad := range []string{"", "   ", "internal/repo", "internal/repo=x", "internal/repo=-1", "=3", "internal/repo=1 internal/repo=2"} {
		if _, err := parseFloors(bad); err == nil || !strings.Contains(err.Error(), "floor") {
			t.Errorf("parseFloors(%q): %v, want an error that names the floor", bad, err)
		}
	}
}

// TestFindUsers: '-find <word> <dir>' lists the tests of a package that reach the word: a test whose body holds it
// as a string, calls a function of the package that does (at any depth, a closure's calls too), or reads a constant
// that holds it. A comment that names it reaches nothing.
func TestFindUsers(t *testing.T) {
	got, err := findUsers("PGVIGIL_X", []string{"testdata/find"})
	want := "testdata/find TestDirect,testdata/find TestViaClosure,testdata/find TestViaConst,testdata/find TestViaHelper"
	if err != nil || strings.Join(got, ",") != want {
		t.Errorf("findUsers: %q %v, want %s", got, err, want)
	}
	if _, err := findUsers("PGVIGIL_X", []string{"testdata/no-such-dir"}); err == nil {
		t.Error("findUsers on a folder that does not exist: no error")
	}
}

// TestLiveCount: with a list of the tests that reach SQL Server, the report counts those that ran and FAILS under its
// floor, on a skip that names PGVIGIL_MSSQL_TEST_DSN, and on an empty list (a list that found nothing proves nothing).
func TestLiveCount(t *testing.T) {
	list := map[string]bool{"internal/mssql TestL1": true, "internal/mssql TestL2": true}
	both := stream(ran("internal/mssql", "TestL1"), ran("internal/mssql", "TestL2"), ran("internal/mssql", "TestOther"), pkgOK("internal/mssql"))
	for _, c := range []struct {
		name  string
		in    string
		live  *liveTests
		ok    bool
		words []string
	}{
		{"both ran, at the floor", both, &liveTests{names: list, floor: 2}, true,
			[]string{"tests that passed against SQL Server: 2 of the 2 that reach it (floor 2)"}},
		{"one skipped for another reason, under the floor", stream(ran("internal/mssql", "TestL1"), skipped("internal/mssql", "TestL2", "no availability group on this server"), pkgOK("internal/mssql")),
			&liveTests{names: list, floor: 2}, false, []string{"tests that passed against SQL Server: 1 of the 2 that reach it, under its floor 2: FAIL"}},
		{"a skip that names the SQL Server variable", stream(ran("internal/mssql", "TestL1"), skipped("internal/mssql", "TestL2", "PGVIGIL_MSSQL_TEST_DSN is not set"), pkgOK("internal/mssql")),
			&liveTests{names: list, floor: 1}, false, []string{"SKIP internal/mssql TestL2: PGVIGIL_MSSQL_TEST_DSN is not set", "FAIL"}},
		{"an empty list", both, &liveTests{names: map[string]bool{}, floor: 0}, false,
			[]string{"no test reaches SQL Server by the list: FAIL"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			lines, ok := checkLive(strings.NewReader(c.in), nil, mod, c.live)
			out := strings.Join(lines, "\n")
			if ok != c.ok {
				t.Errorf("ok %v, want %v; the report:\n%s", ok, c.ok, out)
			}
			for _, w := range c.words {
				if !strings.Contains(out, w) {
					t.Errorf("the report does not say %q:\n%s", w, out)
				}
			}
		})
	}
}

// failedRun is a test's events from its start to its failure.
func failedRun(pkg, test string) []string {
	return []string{ev("run", pkg, test, ""), ev("output", pkg, test, "=== RUN   "+test+"\n"), ev("output", pkg, test, "    x_test.go:40: the answer was wrong\n"),
		ev("output", pkg, test, "--- FAIL: "+test+" (0.01s)\n"), ev("fail", pkg, test, "")}
}

// loggedThenSkipped is a test that logs a line and then skips for its own reason.
func loggedThenSkipped(pkg, test, logged, why string) []string {
	return []string{ev("run", pkg, test, ""), ev("output", pkg, test, "=== RUN   "+test+"\n"), ev("output", pkg, test, "    x_test.go:12: "+logged+"\n"),
		ev("output", pkg, test, "    x_test.go:29: "+why+"\n"), ev("output", pkg, test, "--- SKIP: "+test+" (0.00s)\n"), ev("skip", pkg, test, "")}
}

// TestLiveCountPassesOnly: a test that reaches SQL Server and FAILED against it is not counted toward the floor.
func TestLiveCountPassesOnly(t *testing.T) {
	list := map[string]bool{"internal/mssql TestL1": true, "internal/mssql TestL2": true}
	in := stream(ran("internal/mssql", "TestL1"), failedRun("internal/mssql", "TestL2"), pkgOK("internal/mssql"))
	lines, ok := checkLive(strings.NewReader(in), nil, mod, &liveTests{names: list, floor: 2})
	out := strings.Join(lines, "\n")
	if ok || !strings.Contains(out, "tests that passed against SQL Server: 1 of the 2 that reach it, under its floor 2: FAIL") {
		t.Errorf("one passed and one failed against SQL Server: ok %v, want the count 1 under the floor 2; the report:\n%s", ok, out)
	}
}

// TestSkipReadsItsOwnLine: a skip fails the step only by its own reason - the t.Skip line and the lines that continue
// it - never by a word the test logged before it (a generated script that says NOT PROVEN).
func TestSkipReadsItsOwnLine(t *testing.T) {
	for _, c := range []struct {
		name string
		in   string
		ok   bool
	}{
		{"an earlier log line holds a skip word; the skip's own reason does not",
			stream(loggedThenSkipped("internal/web", "TestA", "-- the script: NOT PROVEN on this edition", "no SQL Server Agent on this server"), pkgOK("internal/web")), true},
		{"the skip's own reason names the store tests' variable",
			stream(loggedThenSkipped("internal/web", "TestB", "a plain line", "PGVIGIL_REPO_TEST_DSN is not set"), pkgOK("internal/web")), false},
		{"the skip's reason continues on a line of its own",
			stream([]string{ev("run", "internal/web", "TestC", ""), ev("output", "internal/web", "TestC", "    x_test.go:29: the store tests' database is missing:\n"),
				ev("output", "internal/web", "TestC", "        PGVIGIL_REPO_TEST_DSN is not set\n"), ev("output", "internal/web", "TestC", "--- SKIP: TestC (0.00s)\n"),
				ev("skip", "internal/web", "TestC", "")}, pkgOK("internal/web")), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			lines, ok := check(strings.NewReader(c.in), nil, mod)
			if ok != c.ok {
				t.Errorf("ok %v, want %v; the report:\n%s", ok, c.ok, strings.Join(lines, "\n"))
			}
		})
	}
}

// TestStoreFloorByName: with the store tests' list, a package's floor counts the store tests that ran, by name - a new
// plain test that passes cannot make up for a store test that skipped - and the report says how many the list names.
func TestStoreFloorByName(t *testing.T) {
	store := map[string]bool{"internal/repo TestS1": true, "internal/repo TestS2": true}
	for _, c := range []struct {
		name  string
		in    string
		ok    bool
		words string
	}{
		{"both store tests ran", stream(ran("internal/repo", "TestS1"), ran("internal/repo", "TestS2"), ran("internal/repo", "TestPlain"), pkgOK("internal/repo")),
			true, "internal/repo: 2 store tests ran of the 2 the list names (floor 2)"},
		{"a store test skipped for another reason, a plain test beside it", stream(ran("internal/repo", "TestS1"), skipped("internal/repo", "TestS2", "this server has no such feature"),
			ran("internal/repo", "TestPlain"), pkgOK("internal/repo")), false, "internal/repo: 1 store tests ran of the 2 the list names, under its floor 2: FAIL"},
	} {
		t.Run(c.name, func(t *testing.T) {
			lines, ok := checkAll(strings.NewReader(c.in), map[string]int{"internal/repo": 2}, mod, nil, store)
			out := strings.Join(lines, "\n")
			if ok != c.ok || !strings.Contains(out, c.words) {
				t.Errorf("ok %v, want %v with %q; the report:\n%s", ok, c.ok, c.words, out)
			}
		})
	}
	// without the list the floor counts every top-level test that ran: the same stream meets the floor by its plain test
	in := stream(ran("internal/repo", "TestS1"), skipped("internal/repo", "TestS2", "this server has no such feature"), ran("internal/repo", "TestPlain"), pkgOK("internal/repo"))
	if lines, ok := check(strings.NewReader(in), map[string]int{"internal/repo": 2}, mod); !ok {
		t.Errorf("without the list the plain test counts toward the floor; the report:\n%s", strings.Join(lines, "\n"))
	}
}
