package repo

// CI's test step is where the connection-string rows find their stores. Without -v a skipped row prints ok, so a step
// that lost PGVIGIL_DSNWORDS_REQUIRED - or lost it together with one of the two connection strings - would leave those
// rows unrun and the step green. This row needs no store: it reads the workflow file and fails unless every step that
// carries both connection strings also sets the flag to "1", and one such step runs the module's whole go test ./...
// from its root. It runs in every go test of the module, the release job's too, so the flag cannot leave the file
// unseen.

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type ciWorkflowEnv struct {
	Env  map[string]string `yaml:"env"`
	Jobs map[string]struct {
		Env   map[string]string `yaml:"env"`
		Steps []struct {
			Name             string            `yaml:"name"`
			Run              string            `yaml:"run"`
			WorkingDirectory string            `yaml:"working-directory"`
			Env              map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// ciModuleRoot is the folder that holds the module's go.mod, found from the test's own folder upward.
func ciModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod in the test's folder or above it")
		}
		dir = parent
	}
}

// ciRunsWholeModule says whether a step's run holds a go test of ./... (the whole module from the step's folder).
func ciRunsWholeModule(run string) bool {
	for _, line := range strings.Split(run, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "go" || f[1] != "test" {
			continue
		}
		for _, a := range f[2:] {
			if a == "./..." {
				return true
			}
		}
	}
	return false
}

func TestCIStepRequiresTheConnectionStringRows(t *testing.T) {
	path := filepath.Join(ciModuleRoot(t), ".github", "workflows", "ci.yml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the workflow file: %v", err)
	}
	var wf ciWorkflowEnv
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	jobs := make([]string, 0, len(wf.Jobs))
	for name := range wf.Jobs {
		jobs = append(jobs, name)
	}
	sort.Strings(jobs)
	carriers, whole := 0, 0
	for _, name := range jobs {
		job := wf.Jobs[name]
		for i, s := range job.Steps {
			// A step sees the workflow's env, then its job's, then its own, the later one winning.
			env := map[string]string{}
			for _, m := range []map[string]string{wf.Env, job.Env, s.Env} {
				for k, v := range m {
					env[k] = v
				}
			}
			if env["PGVIGIL_REPO_DSN"] == "" || env["PGVIGIL_DSNWORDS_SERVER_DSN"] == "" {
				continue
			}
			carriers++
			label := s.Name
			if label == "" {
				label = strings.TrimSpace(s.Run)
			}
			if flag := env["PGVIGIL_DSNWORDS_REQUIRED"]; flag != "1" {
				t.Errorf("ci.yml job %s step %d (%s): it carries PGVIGIL_REPO_DSN and PGVIGIL_DSNWORDS_SERVER_DSN but sets PGVIGIL_DSNWORDS_REQUIRED to %q, want \"1\": without it a connection-string row that cannot reach its store skips there and the step stays green", name, i+1, label, flag)
				continue
			}
			if (s.WorkingDirectory == "" || s.WorkingDirectory == ".") && ciRunsWholeModule(s.Run) {
				whole++
			}
		}
	}
	if carriers == 0 {
		t.Fatalf("ci.yml: no step carries both PGVIGIL_REPO_DSN and PGVIGIL_DSNWORDS_SERVER_DSN, so the connection-string rows have no store in CI and skip there")
	}
	if whole == 0 {
		t.Errorf("ci.yml: no step that carries both connection strings and PGVIGIL_DSNWORDS_REQUIRED \"1\" runs go test ./... from the module's root, so the connection-string rows are not all run there")
	}
}
