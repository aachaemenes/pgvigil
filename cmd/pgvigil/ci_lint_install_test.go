package main

import (
	"regexp"
	"strings"
	"testing"
)

// TestCILintRunsOnlyItsOwnLines: ci.yml's lint and app jobs run golangci-lint only in their own run lines (the root
// module on both targets; app/ on both targets). golangci/golangci-lint-action@v8 has no input that installs without
// running - its README's inputs are version, install-mode (binary, goinstall or none), working-directory, args and the
// cache ones - so a 'uses:' of it with 'install-only: true' ran its own 'golangci-lint run' at the repository's root in
// both jobs (run 44948461529: "Unexpected input(s) 'install-only'", and the app job went red on a cmd/pgvigil file). The
// jobs install the pinned golangci-lint themselves, as the vuln job installs govulncheck.
func TestCILintRunsOnlyItsOwnLines(t *testing.T) {
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	if strings.Contains(ci, "golangci/golangci-lint-action") {
		t.Errorf("ci.yml uses golangci/golangci-lint-action, which runs its own lint at the repository's root before the job's own lines")
	}
	if strings.Contains(ci, "install-only") {
		t.Errorf("ci.yml passes 'install-only', an input golangci/golangci-lint-action@v8 does not have")
	}
	pin := regexp.MustCompile(`go install github\.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2\.15\.0\b`)
	for _, job := range []string{"lint", "app"} {
		body := ciJob(ci, job)
		if body == "" {
			t.Fatalf("ci.yml has no job %q", job)
		}
		if !pin.MatchString(body) {
			t.Errorf("ci.yml's %s job does not install golangci-lint v2.15.0 itself (go install ...@v2.15.0)", job)
		}
		if strings.Count(body, "golangci-lint run ./...") != 2 {
			t.Errorf("ci.yml's %s job: %d 'golangci-lint run ./...' lines, want 2 (both targets)", job, strings.Count(body, "golangci-lint run ./..."))
		}
	}
}

// ciJob: the text of one job of ci.yml, from its '  <name>:' line to the next job's
func ciJob(ci, name string) string {
	lines := strings.Split(ci, "\n")
	head := regexp.MustCompile(`^  [A-Za-z0-9_-]+:\s*$`)
	start := -1
	for i, l := range lines {
		if start < 0 && l == "  "+name+":" {
			start = i
			continue
		}
		if start >= 0 && head.MatchString(l) {
			return strings.Join(lines[start:i], "\n")
		}
	}
	if start < 0 {
		return ""
	}
	return strings.Join(lines[start:], "\n")
}
