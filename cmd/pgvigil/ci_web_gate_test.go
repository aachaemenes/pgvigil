package main

import (
	"regexp"
	"strings"
	"testing"
)

// TestCIWebGateOnEveryPlatform: ci.yml's web job runs scripts/web-checks.sh on Linux, Windows and macOS - the binary
// embeds the same page on every platform it is built for - in bash on each (on Windows that is Git for Windows' bash),
// with the checkout holding git's own bytes (the dist compare reads bytes, and a checkout that turns LF into CRLF
// would fail it for a reason that is not the page's) and, on Windows, npm running web's scripts in that bash (npm's
// own default there is cmd.exe, and the build's cp lines are POSIX). web-checks.sh runs the type check and the build
// through npm (npm run check, npm run build), so it runs whichever checker web/package.json names; it never calls a
// checker by its name or its path.
func TestCIWebGateOnEveryPlatform(t *testing.T) {
	web := ciJob(readRepoFile(t, ".github/workflows/ci.yml"), "web")
	if web == "" {
		t.Fatal("ci.yml has no job web")
	}
	for _, plat := range []string{"ubuntu-latest", "windows-latest", "macos-latest"} {
		if !regexp.MustCompile(`(?m)^\s+os:\s*\[[^\]]*\b` + regexp.QuoteMeta(plat) + `\b[^\]]*\]`).MatchString(web) {
			t.Errorf("ci.yml's web job: its matrix 'os: [...]' does not hold %s", plat)
		}
	}
	for _, c := range []struct{ re, says string }{
		{`(?m)^\s+runs-on:\s*\$\{\{\s*matrix\.os\s*\}\}\s*$`, "runs on its matrix's os ('runs-on: ${{ matrix.os }}')"},
		{`(?m)^\s+fail-fast:\s*false\s*$`, "keeps every platform's run when one fails ('fail-fast: false')"},
		{`(?ms)^\s+defaults:\s*\n\s+run:\s*\n\s+shell:\s*bash\s*$`, "runs its steps in bash ('defaults: run: shell: bash')"},
		{`(?m)^\s+if:\s*runner\.os\s*==\s*'Windows'\s*$`, "has a step for Windows alone ('if: runner.os == 'Windows'')"},
		{`npm config set script-shell "\$\(cygpath -w "\$\{BASH%\.exe\}\.exe"\)"`, "sets npm's script-shell on Windows to the bash the step runs in"},
		{`npm config get script-shell`, "reads npm's script-shell back and names it"},
		{`test -x "\$\(cygpath -u "\$\(npm config get script-shell\)"\)"`, "stops in words when the script-shell it set is not a program there"},
		{`(?m)^\s+(- )?run:\s*bash scripts/web-checks\.sh\s*$`, "runs 'bash scripts/web-checks.sh'"},
	} {
		if !regexp.MustCompile(c.re).MatchString(web) {
			t.Errorf("ci.yml's web job: it does not %s", c.says)
		}
	}
	crlf := strings.Index(web, "git config --global core.autocrlf false")
	checkout := strings.Index(web, "uses: actions/checkout@")
	switch {
	case crlf < 0:
		t.Error("ci.yml's web job: no 'git config --global core.autocrlf false' (the checkout must hold git's own bytes)")
	case checkout < 0:
		t.Error("ci.yml's web job: no actions/checkout step")
	case crlf > checkout:
		t.Error("ci.yml's web job: core.autocrlf is set after the checkout, so the checkout has already converted")
	}
	if shell, checks := strings.Index(web, "npm config set script-shell"), strings.Index(web, "bash scripts/web-checks.sh"); shell < 0 || checks < 0 || shell > checks {
		t.Errorf("ci.yml's web job: npm's script-shell is not set before 'bash scripts/web-checks.sh' runs (at %d and %d)", shell, checks)
	}

	script := readRepoFile(t, "scripts/web-checks.sh")
	for _, c := range []struct{ re, says string }{
		{`\(cd web && npm run --silent check\)`, "runs the type check as 'npm run --silent check' in web/"},
		{`\(cd web && npm run --silent build\)`, "runs the build as 'npm run --silent build' in web/"},
	} {
		if !regexp.MustCompile(c.re).MatchString(script) {
			t.Errorf("scripts/web-checks.sh: it does not %s", c.says)
		}
	}
	checker := regexp.MustCompile(`\b(tsc|tsrs)\b`)
	comment := regexp.MustCompile(`(^|\s)#`) // a '#' that starts a comment - never the one in ${#name[@]}
	for i, l := range strings.Split(script, "\n") {
		code := l
		if m := comment.FindStringIndex(l); m != nil {
			code = l[:m[0]]
		}
		if checker.MatchString(code) {
			t.Errorf("scripts/web-checks.sh:%d calls a type checker by its name or its path (npm run check runs the one web/package.json names): %s", i+1, strings.TrimSpace(l))
		}
	}
}
