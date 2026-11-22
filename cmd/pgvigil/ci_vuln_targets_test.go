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
	for _, f := range scanLineFaults(vuln) {
		if l, ok := strings.CutPrefix(f, "unread: "); ok {
			t.Errorf("ci.yml's vuln job: %q is a scan line this rule cannot read: write it as one command that starts with CGO_ENABLED=0", l)
			continue
		}
		t.Errorf("ci.yml: %q scans with cgo as the runner has it, not with CGO_ENABLED=0 as the release builds", strings.TrimPrefix(f, "cgo: "))
	}
	// the rule held to a fixture: a bare line, a GOOS=darwin one and one called by its path are named for cgo; a line it
	// cannot read as one scan command ('&&', a continued line) is named as unread; a step's name, a whole-line comment
	// and the 'go install' line are not read
	fixture := "      - name: a step's name may name govulncheck ./...\n        run: |\n          set -euo pipefail\n" +
		"          govulncheck ./...\n          CGO_ENABLED=0 GOOS=windows govulncheck ./...\n" +
		"      # a comment may name govulncheck ./...\n          GOOS=darwin govulncheck ./...\n" +
		"          $(go env GOPATH)/bin/govulncheck ./...\n" +
		"          CGO_ENABLED=0 go vet ./... && govulncheck ./...\n" +
		"          CGO_ENABLED=0 govulncheck \\\n            ./...\n" +
		"      - run: go install golang.org/x/vuln/cmd/govulncheck@v1.9.0   # pinned\n"
	want := []string{"cgo: govulncheck ./...", "cgo: GOOS=darwin govulncheck ./...", "cgo: $(go env GOPATH)/bin/govulncheck ./...",
		"unread: CGO_ENABLED=0 go vet ./... && govulncheck ./...", "unread: CGO_ENABLED=0 govulncheck \\"}
	if got := scanLineFaults(fixture); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the scan rule on its fixture named %q; want %q", got, want)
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

// scanLineFaults reads every line of a workflow job's text that holds the word govulncheck, except a step's name, a
// whole-line comment and the 'go install ...govulncheck@<version>' line, as ONE scan command of the form
// '[VAR=value ...] [<path>/]govulncheck ./...' (the path may be '$(go env GOPATH)/bin/'). It names 'cgo: <line>' for such
// a command that does not start with CGO_ENABLED=0, and 'unread: <line>' for a line not of that form - flags in between,
// a pipe or a trailing comment, 'go run', a continued line, '&&', a one-line '- run:' - so the row fails closed on a
// shape it cannot read rather than passing it.
func scanLineFaults(text string) []string {
	form := regexp.MustCompile(`^((?:[A-Z_][A-Z0-9_]*=\S+ )*)(?:\$\(go env GOPATH\)/bin/|[^\s$]*/)?govulncheck \./\.\.\.$`)
	install := regexp.MustCompile(`^(?:- )?run: go install \S*govulncheck@\S+(?:\s+#.*)?$`)
	var faults []string
	for _, raw := range strings.Split(text, "\n") {
		l := strings.TrimSpace(raw)
		if !strings.Contains(l, "govulncheck") || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "- name:") ||
			strings.HasPrefix(l, "name:") || install.MatchString(l) {
			continue
		}
		m := form.FindStringSubmatch(l)
		switch {
		case m == nil:
			faults = append(faults, "unread: "+l)
		case !strings.HasPrefix(m[1], "CGO_ENABLED=0 "):
			faults = append(faults, "cgo: "+l)
		}
	}
	return faults
}
