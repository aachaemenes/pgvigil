package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestCIStoreTestsRun: ci.yml's build job runs the repository-backed tests on each PostgreSQL of its matrix. Its go
// test step sets PGVIGIL_REPO_TEST_DSN (the store tests skip without it, so a green job said nothing of them), migrates
// that database first, runs 'go test -p 1 -json' (one package at a time: the packages' tests migrate the one server
// themselves, and the migrations make and grant roles of the whole server) under a -timeout long enough for
// internal/repo whole, and pipes it to scripts/storetests with a floor for every PostgreSQL version of the matrix,
// counted in the store tests by name, in a bash shell that fails on a pipeline's first failure - so a skip that names
// the variable, a count under its floor or a package cut by the limit fails the job instead of thinning it.
func TestCIStoreTestsRun(t *testing.T) {
	build := ciJob(ciRepoFile(t, ".github/workflows/ci.yml"), "build")
	if build == "" {
		t.Fatal("ci.yml has no job build")
	}
	step := ciStep(build, "go test, with the repository-backed tests")
	if step == "" {
		t.Fatal("ci.yml's build job has no step 'go test, with the repository-backed tests'")
	}
	for _, c := range []struct{ re, says string }{
		{`(?m)^\s+PGVIGIL_REPO_TEST_DSN:\s*\S`, "sets PGVIGIL_REPO_TEST_DSN"},
		// the store tests build their own databases' DSNs on the keyword form ('... dbname=<theirs>' appended, or
		// refused when it is a URL), so a URL here fails or skips them for the variable's form, not their code
		{`(?m)^\s+PGVIGIL_REPO_TEST_DSN:\s*host=\S+( \S+=\S+)* dbname=pgvigil_test( \S+=\S+)*\s*$`, "sets PGVIGIL_REPO_TEST_DSN in the keyword form the store tests build on (host=... dbname=pgvigil_test ...)"},
		{`(?m)^\s+shell:\s*bash\s*$`, "runs in 'shell: bash' (bash -eo pipefail: the pipeline fails when go test or the read fails)"},
		{`pgvigil migrate`, "migrates the store tests' database before the tests"},
		{`go test -p 1 -json -count=1 -timeout (\d+)m \./\.\.\.`, "runs 'go test -p 1 -json -count=1 -timeout <n>m ./...' (-p 1: one package on the server at a time, so one package's migrate never meets another's on the server's roles; -count=1: a result go test replays from its cache is not a test that ran on this PostgreSQL)"},
		{`\| go run \./scripts/storetests -floor `, "pipes the events to scripts/storetests with its floors"},
		// the floors count the store tests by name (the list the step's find makes from their source), never every
		// top-level test of a package: a plain test added to a package would otherwise stand in for a store test that
		// skipped
		{`go run \./scripts/storetests -find PGVIGIL_REPO_TEST_DSN \$\(cat "\$RUNNER_TEMP/test-dirs\.txt"\) > "\$RUNNER_TEMP/store-tests\.txt"`, "lists the store tests by name from their source (-find PGVIGIL_REPO_TEST_DSN)"},
		{`-floor "\$F" -store "\$RUNNER_TEMP/store-tests\.txt"`, "counts each package's floor in the store tests that ran, by name (-store)"},
		// the SQL Server live tests run too: SQL Server 2022 started in the step from its image by digest, its sa
		// password made there and masked (never a literal in this public file), and the count of the tests that
		// reach SQL Server (found in their source) held to a floor
		{`docker run -d --name mssql -e ACCEPT_EULA=Y -e MSSQL_SA_PASSWORD -p 127\.0\.0\.1:1433:1433 mcr\.microsoft\.com/mssql/server@sha256:[0-9a-f]{64}`, "starts SQL Server from its image pinned by digest, the licence accepted by the image's own ACCEPT_EULA switch and the sa password from the environment"},
		{`pw="[^"]*\$\(openssl rand -hex \d+\)[^"]*"`, "makes the sa password in the step"},
		{`echo "::add-mask::\$pw"`, "masks the sa password in the job's log"},
		{`export PGVIGIL_MSSQL_TEST_DSN="sqlserver://sa:\$pw@localhost:1433\?`, "gives the SQL Server live tests their DSN"},
		// the fleet scale test seeds millions of rows and times the Azure window function: this step leaves it out by
		// name (TestCIScaleTestRuns reads where it runs)
		{`go test -p 1 -json -count=1 -timeout \d+m \./\.\.\. -skip '\^TestAzureDBFleetScaleOnAStore\$'`, "leaves the fleet scale test out by name"},
		{`go run \./scripts/storetests -find PGVIGIL_MSSQL_TEST_DSN \./internal/mssql > "\$RUNNER_TEMP/sqlserver-tests\.txt"`, "lists the tests that reach SQL Server from their source"},
		// the agent door's guard row makes a cluster of its own: the runner's own PostgreSQL binaries, found and named,
		// or the step stops in words
		{`export PGVIGIL_TEST_PG_BINDIR=`, "gives the guard row a PostgreSQL bin folder of the runner's (PGVIGIL_TEST_PG_BINDIR)"},
		{`no initdb under /usr/lib/postgresql`, "stops in words when the runner has no initdb"},
		{`-sqlserver "\$RUNNER_TEMP/sqlserver-tests\.txt" -sqlserver-floor \d+`, "holds the tests that ran against SQL Server to a floor"},
	} {
		if !regexp.MustCompile(c.re).MatchString(step) {
			t.Errorf("the go test step %s - it does not:\n%s", c.says, step)
		}
	}
	if m := regexp.MustCompile(`go test -p 1 -json -count=1 -timeout (\d+)m`).FindStringSubmatch(step); m != nil {
		if n, _ := strconv.Atoi(m[1]); n < 30 {
			t.Errorf("the go test step's -timeout %sm is under 30 minutes: internal/repo whole took 655 to 779 s on a 16-core machine, and a runner's 4 cores are slower", m[1])
		}
	}
	// the SQL Server floor is the count a full run measured: 10 of the tests that reach SQL Server pass against
	// SQL Server 2022 on each PostgreSQL of the matrix (the other six skip in words of their own: an availability
	// group, Query Store on a replica, replication and many sessions); a lower floor lets the live tests thin unseen
	if m := regexp.MustCompile(`-sqlserver-floor (\d+)`).FindStringSubmatch(step); m != nil {
		if n, _ := strconv.Atoi(m[1]); n < sqlServerFloor {
			t.Errorf("the go test step holds the tests that ran against SQL Server to %s, under the %d a full run measured", m[1], sqlServerFloor)
		}
	}
	// no SQL Server password written in the public file: only the step's own $pw
	if m := regexp.MustCompile(`(MSSQL_SA_PASSWORD[:=]\s*"?[^\s$"]|sqlserver://sa:[^$])`).FindString(ciRepoFile(t, ".github/workflows/ci.yml")); m != "" {
		t.Errorf("ci.yml writes a SQL Server password as a literal (%q): it is made in the step and masked", m)
	}
	if i, j := strings.Index(step, "pgvigil migrate"), strings.Index(step, "go test -p 1 -json"); i >= 0 && j >= 0 && i > j {
		t.Errorf("the go test step migrates after the tests: the database is migrated first")
	}
	for _, pg := range regexp.MustCompile(`"(\d+)"`).FindAllStringSubmatch(regexp.MustCompile(`(?m)^\s+pg:\s*\[([^\]]*)\]`).FindString(build), -1) {
		if !regexp.MustCompile(`(?m)^\s+` + pg[1] + `\)\s*F=`).MatchString(step) {
			t.Errorf("the go test step pins no floor for PostgreSQL %s (a '%s) F=...' line)", pg[1], pg[1])
		}
	}
}

// TestCIScaleTestRuns: the fleet scale test runs in no step of ci.yml on this tree. Its two timing rows read the
// Azure window function, which on this tree reads its month leaf of minutes whole for a window's edges - a cost a
// red run of the step would only show again - so the store step leaves it out by name, no step switches it on, and
// the comment at the store step's -skip says that it runs outside this workflow and until when.
func TestCIScaleTestRuns(t *testing.T) {
	wf := ciRepoFile(t, ".github/workflows/ci.yml")
	store := ciStep(ciJob(wf, "build"), "go test, with the repository-backed tests")
	if store == "" {
		t.Fatal("ci.yml's build job has no step 'go test, with the repository-backed tests'")
	}
	if !regexp.MustCompile(`go test [^\n|]*\./\.\.\. -skip '\^TestAzureDBFleetScaleOnAStore\$'`).MatchString(store) {
		t.Errorf("ci.yml's store step does not leave the fleet scale test out by its -skip:\n%s", store)
	}
	if strings.Contains(wf, "PGVIGIL_SCALE_TEST") || strings.Contains(wf, "-run '^TestAzureDBFleetScaleOnAStore$'") {
		t.Error("ci.yml switches the fleet scale test on or runs it: on this tree its timing rows read the window function's whole-leaf edge reads, a cost a red run would only show again")
	}
	if !strings.Contains(store, "# the fleet scale test runs outside this workflow") || !strings.Contains(store, "until the Azure window function") {
		t.Error("ci.yml's store step does not say beside its -skip that the fleet scale test runs outside this workflow, and until when")
	}
}

// ciStep: one step of a job, from its '- name: <name>' line to the next step's '- ' line
func ciStep(job, name string) string {
	lines := strings.Split(job, "\n")
	start, indent := -1, ""
	for i, l := range lines {
		t := strings.TrimLeft(l, " ")
		if start < 0 && strings.HasPrefix(t, "- name: "+name) {
			start, indent = i, l[:len(l)-len(t)]
			continue
		}
		if start >= 0 && strings.HasPrefix(l, indent+"- ") {
			return strings.Join(lines[start:i], "\n")
		}
	}
	if start < 0 {
		return ""
	}
	return strings.Join(lines[start:], "\n")
}

// sqlServerFloor: the tests that reach SQL Server and passed against SQL Server 2022 in a full run of the store step
// on PostgreSQL 13, 16 and 18 (10 of the 16 its find lists).
const sqlServerFloor = 10

// TestCIGuardBinsFound runs the store step's own lines that find the guard row's PostgreSQL binaries, under bash -eo
// pipefail as 'shell: bash' does, with /usr/lib/postgresql swapped for a folder of the test's: a runner with no
// initdb gets the step's words and exit 1 (never a bare exit of a failed ls), and a client-only folder newer than
// the server's is passed over for the newest folder that holds an initdb.
func TestCIGuardBinsFound(t *testing.T) {
	step := ciStep(ciJob(ciRepoFile(t, ".github/workflows/ci.yml"), "build"), "go test, with the repository-backed tests")
	lines := strings.Split(step, "\n")
	start, end := -1, -1
	for i, l := range lines {
		s := strings.TrimSpace(l)
		if start < 0 && strings.HasPrefix(s, "bindir=") {
			start = i
		}
		if start >= 0 && strings.Contains(s, "export PGVIGIL_TEST_PG_BINDIR=") {
			end = i
			break
		}
	}
	if start < 0 || end < 0 {
		t.Fatalf("the store step has no 'bindir=' ... 'export PGVIGIL_TEST_PG_BINDIR=' lines:\n%s", step)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("no bash on this runner: the step's lines cannot be run")
		}
		t.Skip("no bash here")
	}
	for _, c := range []struct {
		name  string
		bins  map[string]bool // a version's bin folder, and whether it holds an initdb
		code  int
		words string
	}{
		{"no folder at all", nil, 1, "no initdb under <the folder> on this runner"},
		{"folders without an initdb", map[string]bool{"17": false, "16": false}, 1, "no initdb under <the folder> on this runner"},
		{"a client-only 17 beside a server 16", map[string]bool{"17": false, "16": true}, 0, "/16/bin"},
		{"9.6 and 13 by version, not by text", map[string]bool{"9.6": true, "13": true}, 0, "/13/bin"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for v, has := range c.bins {
				bin := filepath.Join(root, v, "bin")
				if err := os.MkdirAll(bin, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(bin, "psql"), []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				if has {
					if err := os.WriteFile(filepath.Join(bin, "initdb"), []byte("#!/bin/sh\n"), 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}
			script := strings.ReplaceAll(strings.Join(lines[start:end+1], "\n"), "/usr/lib/postgresql", root) + "\necho \"BINDIR=$PGVIGIL_TEST_PG_BINDIR\"\n"
			out, err := exec.Command(bash, "--noprofile", "--norc", "-eo", "pipefail", "-c", script).CombinedOutput()
			code := 0
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			words := strings.ReplaceAll(c.words, "<the folder>", root) // the lines name the folder they were given
			if code != c.code || !strings.Contains(string(out), words) {
				t.Errorf("the step's lines: exit %d with %q, want exit %d with %q", code, out, c.code, words)
			}
			if c.code == 0 && !strings.Contains(string(out), "BINDIR="+filepath.Join(root, strings.TrimPrefix(strings.TrimSuffix(c.words, "/bin"), "/"), "bin")) {
				t.Errorf("the step's lines exported %q, want the folder %s", out, c.words)
			}
		})
	}
}
