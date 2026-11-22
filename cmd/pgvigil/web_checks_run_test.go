//go:build linux || darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestWebChecksLeavesTheTreeAsItWas: scripts/web-checks.sh run by bash in a stand-in tree (tsc, esbuild and node that
// pass, an npm whose 'run build' rewrites internal/web/dist and then waits). Interrupted during that build, as Ctrl-C
// or a cancelled job does it, the run ends and the committed dist is back as it was; with no web/src/*.test.mjs at all,
// it fails with its own words for that, not as a test file named '*'.
func TestWebChecksLeavesTheTreeAsItWas(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash here")
	}
	script := readRepoFile(t, "scripts/web-checks.sh")
	tree := func(t *testing.T, tests bool) string {
		dir := t.TempDir()
		files := map[string]string{
			"scripts/web-checks.sh":         script,
			"web/node_modules/.bin/tsc":     "#!/bin/sh\nexit 0\n",
			"web/node_modules/.bin/esbuild": "#!/bin/sh\nexit 0\n",
			"internal/web/dist/index.html":  "committed\n",
			"internal/web/dist/pev2/a.js":   "committed pev2\n",
			"bin/node":                      "#!/bin/sh\nexit 0\n",
			// a stand-in build: the dist rewritten in place (pev2/ gone, index.html new), then a wait
			"bin/npm": "#!/bin/sh\nrm -rf ../internal/web/dist/pev2\necho rebuilt > ../internal/web/dist/index.html\ntouch \"$BUILD_MARK\"\nsleep \"${BUILD_WAIT:-0}\"\n",
		}
		if tests {
			files["web/src/x.ts"] = "export const x = 1\n"
			files["web/src/x.test.mjs"] = "// a stand-in\n"
		}
		for rel, body := range files {
			p := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	run := func(dir string, wait string) *exec.Cmd {
		cmd := exec.Command(bash, filepath.Join(dir, "scripts", "web-checks.sh"))
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
			"BUILD_MARK="+filepath.Join(dir, "build.mark"), "BUILD_WAIT="+wait)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return cmd
	}
	t.Run("interrupted during the build", func(t *testing.T) {
		dir := tree(t, true)
		cmd := run(dir, "30")
		var out strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		deadline := time.Now().Add(20 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(dir, "build.mark")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				t.Fatalf("the stand-in build never started: %s", out.String())
			}
			time.Sleep(50 * time.Millisecond)
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT) // the whole group, as a terminal's Ctrl-C
		select {
		case err := <-done:
			if err == nil {
				t.Error("the interrupted run ended exit 0")
			}
		case <-time.After(20 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			t.Fatal("the interrupted run did not end within 20 s")
		}
		idx, _ := os.ReadFile(filepath.Join(dir, "internal", "web", "dist", "index.html"))
		_, pevErr := os.Stat(filepath.Join(dir, "internal", "web", "dist", "pev2", "a.js"))
		if string(idx) != "committed\n" || pevErr != nil {
			t.Errorf("after the interrupt internal/web/dist is not the committed one: index.html %q, pev2/a.js present %v: %s", idx, pevErr == nil, out.String())
		}
	})
	t.Run("no test files", func(t *testing.T) {
		dir := tree(t, false)
		out, err := run(dir, "0").CombinedOutput()
		if err == nil {
			t.Errorf("a run with no web/src/*.test.mjs ended exit 0: %s", out)
		}
		if !strings.Contains(string(out), "FAIL no web/src/*.test.mjs found") || strings.Contains(string(out), "1 of 1") {
			t.Errorf("a run with no web/src/*.test.mjs does not say so in its own words: %s", out)
		}
	})
}
