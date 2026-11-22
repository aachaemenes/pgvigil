package main

import (
	"regexp"
	"strings"
	"testing"
)

// TestCILintRunsOnlyItsOwnLines: ci.yml's lint and app jobs run golangci-lint only in their own run lines (the root
// module on both targets; app/ on both targets), with the pinned golangci-lint they install themselves, as the vuln
// job installs govulncheck. golangci/golangci-lint-action runs its own 'golangci-lint run' at the repository's root
// whatever its inputs (its README), so it is refused anywhere in ci.yml; and the two jobs' only actions are
// actions/checkout@v4 and actions/setup-go@v5, so it cannot come back under another name (a local composite action,
// a reusable workflow, a fork).
func TestCILintRunsOnlyItsOwnLines(t *testing.T) {
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	if strings.Contains(ci, "golangci/golangci-lint-action") {
		t.Errorf("ci.yml uses golangci/golangci-lint-action, which runs its own lint at the repository's root before the job's own lines")
	}
	pin := regexp.MustCompile(`go install github\.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2\.15\.0\b`)
	uses := regexp.MustCompile(`(?m)^\s*(?:-\s+)?uses:\s*['"]?([^'"\s#]+)`)
	allowed := map[string]bool{"actions/checkout@v4": true, "actions/setup-go@v5": true}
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
		for _, m := range uses.FindAllStringSubmatch(body, -1) {
			if !allowed[m[1]] {
				t.Errorf("ci.yml's %s job uses %q: its only actions are actions/checkout@v4 and actions/setup-go@v5", job, m[1])
			}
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
