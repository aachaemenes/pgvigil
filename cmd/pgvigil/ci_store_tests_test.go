package main

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestCIStoreTestsRun: ci.yml's build job runs the repository-backed tests on each PostgreSQL of its matrix. Its go
// test step sets PGVIGIL_REPO_TEST_DSN (the store tests skip without it, so a green job said nothing of them), migrates
// that database first, runs 'go test -json' under a -timeout long enough for internal/repo whole, and pipes it to
// scripts/storetests with a floor for every PostgreSQL version of the matrix, in a bash shell that fails on a
// pipeline's first failure - so a skip that names the variable, a count under its floor or a package cut by the limit
// fails the job instead of thinning it.
func TestCIStoreTestsRun(t *testing.T) {
	build := ciJob(readRepoFile(t, ".github/workflows/ci.yml"), "build")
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
		{`go test -json -timeout (\d+)m \./\.\.\.`, "runs 'go test -json -timeout <n>m ./...'"},
		{`\| go run \./scripts/storetests -floor `, "pipes the events to scripts/storetests with its floors"},
		// the SQL Server live tests run too: SQL Server 2022 started in the step from its image by digest, its sa
		// password made there and masked (never a literal in this public file), the scale test switched on, and the
		// count of the tests that reach SQL Server (found in their source) held to a floor
		{`docker run -d --name mssql -e ACCEPT_EULA=Y -e MSSQL_SA_PASSWORD -p 127\.0\.0\.1:1433:1433 mcr\.microsoft\.com/mssql/server@sha256:[0-9a-f]{64}`, "starts SQL Server from its image pinned by digest, the licence accepted as the lab's containers do and the sa password from the environment"},
		{`pw="[^"]*\$\(openssl rand -hex \d+\)[^"]*"`, "makes the sa password in the step"},
		{`echo "::add-mask::\$pw"`, "masks the sa password in the job's log"},
		{`export PGVIGIL_MSSQL_TEST_DSN="sqlserver://sa:\$pw@localhost:1433\?`, "gives the SQL Server live tests their DSN"},
		// the fleet scale test seeds millions of rows: it runs in a step of its own after this one, so its load never
		// meets the other packages' migrations in the same PostgreSQL; this step leaves it out by name
		{`go test -json -timeout \d+m \./\.\.\. -skip '\^TestAzureDBFleetScaleOnAStore\$'`, "leaves the fleet scale test out by name (it has a step of its own)"},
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
	if m := regexp.MustCompile(`go test -json -timeout (\d+)m`).FindStringSubmatch(step); m != nil {
		if n, _ := strconv.Atoi(m[1]); n < 30 {
			t.Errorf("the go test step's -timeout %sm is under 30 minutes: internal/repo whole took 655 to 779 s on a 16-core machine, and a runner's 4 cores are slower", m[1])
		}
	}
	// no SQL Server password written in the public file: only the step's own $pw
	if m := regexp.MustCompile(`(MSSQL_SA_PASSWORD[:=]\s*"?[^\s$"]|sqlserver://sa:[^$])`).FindString(readRepoFile(t, ".github/workflows/ci.yml")); m != "" {
		t.Errorf("ci.yml writes a SQL Server password as a literal (%q): it is made in the step and masked", m)
	}
	if i, j := strings.Index(step, "pgvigil migrate"), strings.Index(step, "go test -json"); i >= 0 && j >= 0 && i > j {
		t.Errorf("the go test step migrates after the tests: the database is migrated first")
	}
	for _, pg := range regexp.MustCompile(`"(\d+)"`).FindAllStringSubmatch(regexp.MustCompile(`(?m)^\s+pg:\s*\[([^\]]*)\]`).FindString(build), -1) {
		if !regexp.MustCompile(`(?m)^\s+` + pg[1] + `\)\s*F=`).MatchString(step) {
			t.Errorf("the go test step pins no floor for PostgreSQL %s (a '%s) F=...' line)", pg[1], pg[1])
		}
	}
}

// TestCIScaleTestRuns: the fleet scale test runs in the build job's own step after the store step - switched on,
// on the store tests' database, read by storetests with a floor of one test in internal/web, so a skip or a cut of it
// fails the job as the store step's do.
func TestCIScaleTestRuns(t *testing.T) {
	build := ciJob(readRepoFile(t, ".github/workflows/ci.yml"), "build")
	step := ciStep(build, "the fleet scale test")
	if step == "" {
		t.Fatal("ci.yml's build job has no step 'the fleet scale test'")
	}
	for _, c := range []struct{ re, says string }{
		{`(?m)^\s+PGVIGIL_SCALE_TEST:\s*"?1"?\s*$`, "switches the scale test on (PGVIGIL_SCALE_TEST: 1)"},
		{`(?m)^\s+PGVIGIL_REPO_TEST_DSN:\s*host=\S+( \S+=\S+)* dbname=pgvigil_test( \S+=\S+)*\s*$`, "reads the store tests' database in the keyword form"},
		{`(?m)^\s+shell:\s*bash\s*$`, "runs in 'shell: bash'"},
		{`go test -json -timeout \d+m -run '\^TestAzureDBFleetScaleOnAStore\$' \./internal/web \| go run \./scripts/storetests -floor 'internal/web=1'`, "runs the one test and reads it with a floor of one"},
	} {
		if !regexp.MustCompile(c.re).MatchString(step) {
			t.Errorf("the fleet scale test step %s - it does not:\n%s", c.says, step)
		}
	}
	if s, sc := strings.Index(build, "- name: go test, with the repository-backed tests"), strings.Index(build, "- name: the fleet scale test"); s < 0 || sc < s {
		t.Error("the fleet scale test step does not come after the store step (it reads the database that step made and migrated)")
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
