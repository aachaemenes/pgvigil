package main

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestCIVulnScansWhatTheReleaseShips: ci.yml's vuln job scans each module the way release.yml builds it - with cgo off
// (CGO_ENABLED=0 on every govulncheck line, as on every release build: Go turns cgo on by itself where a C compiler
// is found, and os/user, for one, then links other code) and for every GOOS release.yml builds the root module for
// (each 'for t in <os>/<arch> ...' list) - and 'go mod verify' runs over both modules, the app's go.sum being its own.
func TestCIVulnScansWhatTheReleaseShips(t *testing.T) {
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	rel := readRepoFile(t, ".github/workflows/release.yml")
	vuln := ciJob(ci, "vuln")
	if vuln == "" {
		t.Fatal(`ci.yml has no job "vuln"`)
	}
	for _, l := range cgoScanFaults(ci) {
		t.Errorf("ci.yml: %q scans with cgo as the runner has it, not with CGO_ENABLED=0 as the release builds", l)
	}
	// the rule held to a fixture: a bare line beside the CGO_ENABLED=0 ones is named, a comment line is not read
	fixture := "        run: |\n          set -euo pipefail\n          govulncheck ./...\n          CGO_ENABLED=0 GOOS=windows govulncheck ./...\n" +
		"      # a comment may name govulncheck ./...\n          GOOS=darwin govulncheck ./...\n"
	if got := cgoScanFaults(fixture); strings.Join(got, "|") != "govulncheck ./...|GOOS=darwin govulncheck ./..." {
		t.Errorf("the cgo rule on its fixture named %q; want the bare line and the GOOS=darwin line, not the comment", got)
	}
	oses := map[string]bool{}
	for _, m := range regexp.MustCompile(`for t in ((?:[a-z0-9]+/[a-z0-9]+ ?)+); do`).FindAllStringSubmatch(rel, -1) {
		for _, tg := range strings.Fields(m[1]) {
			oses[strings.SplitN(tg, "/", 2)[0]] = true
		}
	}
	if len(oses) == 0 {
		t.Fatal("release.yml: no 'for t in <os>/<arch> ...' target list read")
	}
	var root, app string
	for _, s := range regexp.MustCompile(`(?m)^      - `).Split(vuln, -1) {
		if !strings.Contains(s, "govulncheck ./...") {
			continue
		}
		if strings.Contains(s, "working-directory: app") {
			app += s
		} else {
			root += s
		}
	}
	var names []string
	for goos := range oses {
		names = append(names, goos)
	}
	sort.Strings(names)
	for _, goos := range names {
		want := []string{"CGO_ENABLED=0 GOOS=" + goos + " govulncheck ./..."}
		if goos == "linux" { // the runner's own GOOS
			want = append(want, "CGO_ENABLED=0 govulncheck ./...")
		}
		found := false
		for _, w := range want {
			found = found || strings.Contains(root, w)
		}
		if !found {
			t.Errorf("ci.yml's vuln job: no root-module scan for GOOS=%s (release.yml builds the root module for it): want %q", goos, want[0])
		}
	}
	for _, w := range []string{"go mod verify", "CGO_ENABLED=0 govulncheck ./...", "CGO_ENABLED=0 GOOS=windows govulncheck ./..."} {
		if !strings.Contains(app, w) {
			t.Errorf("ci.yml's vuln job: the app module's step (working-directory: app) does not run %q", w)
		}
	}
	if !regexp.MustCompile(`(?m)^      - run: go mod verify\s*$`).MatchString(vuln) {
		t.Error("ci.yml's vuln job: no 'go mod verify' over the root module")
	}
}

// cgoScanFaults: each govulncheck line of a workflow text that does not start with CGO_ENABLED=0 - a bare one too; a
// comment line is not read
func cgoScanFaults(text string) []string {
	var faults []string
	for _, m := range regexp.MustCompile(`(?m)^[ \t]*((?:[^#\s][^\n]*?[ \t])?govulncheck \./\.\.\.)[ \t]*$`).FindAllStringSubmatch(text, -1) {
		if !strings.HasPrefix(m[1], "CGO_ENABLED=0 ") {
			faults = append(faults, m[1])
		}
	}
	return faults
}
