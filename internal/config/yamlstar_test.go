package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A password that begins with '*', written without quotes on its own key, reads as an alias; yaml's error names the
// alias, which is the password. The words that stand for it hold no byte of the name and give the line.
func TestStarErrorHoldsNoNameAndGivesTheLine(t *testing.T) {
	for _, tc := range []struct {
		name, file, mark string
		line             string
	}{
		{"letters and digits", "repository:\n  dsn: *W0starmk\n", "W0starmk", "line 2:"},
		{"with - and _", "repository:\n  dsn: \"x\"\ninstances:\n  - name: a\n    dsn: *W0st-ar_mk9\n", "W0st-ar_mk9", "line 5:"},
		{"after a defined anchor", "a: &ok 1\nb: *ok\nrepository:\n  dsn: *W0starmk\n", "W0starmk", "line 4:"},
		{"a '*' inside a plain value first", "note: a *W0plain value\nrepository:\n  dsn: *W0starmk\n", "W0starmk", "line 3:"},
		{"after a double-quoted value that holds an escaped quote", "note: \"a\\\"b\"\nx: [\"c\\\" *W0no\", *W0starmk]\n", "W0starmk", "line 2:"},
		{"a '*' inside a double-quoted value after an escaped quote", "note: \"a\\\": *W0quoted\"\nrepository:\n  dsn: *W0starmk\n", "W0starmk", "line 3:"},
		{"in a list", "tags: [prod, *W0starmk]\n", "W0starmk", "line 1:"},
	} {
		var c Config
		err := yaml.Unmarshal([]byte(tc.file), &c)
		if err == nil || !strings.Contains(err.Error(), "unknown anchor") {
			t.Fatalf("%s: yaml's own error is not the unknown anchor's: %v", tc.name, err)
		}
		if !strings.Contains(err.Error(), tc.mark) {
			t.Fatalf("%s: yaml's own error does not name the alias (the case this row is for): %v", tc.name, err)
		}
		got := StarError([]byte(tc.file), err).Error()
		if strings.Contains(got, tc.mark) || strings.Contains(got, "W0") {
			t.Errorf("%s: the words hold the value: %q", tc.name, got)
		}
		if !strings.Contains(got, StarWords) || !strings.Contains(got, tc.line) {
			t.Errorf("%s: got %q, want the words at %s", tc.name, got, tc.line)
		}
	}
}

// Through Load: the error a start-up prints holds the file's path and the words, never the value.
func TestLoadStarErrorHoldsNoName(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pgvigil.yaml")
	if err := os.WriteFile(p, []byte("repository:\n  dsn: *W0loadmk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(p)
	if err == nil {
		t.Fatal("Load took a value written after '*' with no anchor")
	}
	got := err.Error()
	if strings.Contains(got, "W0loadmk") {
		t.Errorf("Load's error holds the value: %q", got)
	}
	if !strings.Contains(got, "config "+p+": yaml: line 2: "+StarWords) {
		t.Errorf("Load's error is %q, want the path, line 2 and the words", got)
	}
}

// The case alone: every other error comes back as it came, and a quoted '*' is no alias at all.
func TestStarErrorLeavesEveryOtherError(t *testing.T) {
	var c Config
	err := yaml.Unmarshal([]byte("instances: 5\n"), &c)
	if err == nil {
		t.Fatal("a number for a list was taken")
	}
	if got := StarError([]byte("instances: 5\n"), err); got != err {
		t.Errorf("a type error came back changed: %q, want %q", got, err)
	}
	if got := StarError(nil, nil); got != nil {
		t.Errorf("nil came back as %v", got)
	}
	if err := yaml.Unmarshal([]byte("repository:\n  dsn: \"*W0quoted\"\n"), &c); err != nil {
		t.Errorf("a quoted value that begins with '*' was refused: %v", err)
	}
}

// With no line found (a text the scan cannot read), the words stand alone.
func TestStarErrorWithNoLine(t *testing.T) {
	var c Config
	err := yaml.Unmarshal([]byte("repository:\n  dsn: *W0starmk\n"), &c)
	if err == nil {
		t.Fatal("no error")
	}
	if got := StarError([]byte("nothing here\n"), err).Error(); got != "yaml: "+StarWords {
		t.Errorf("got %q, want the words alone", got)
	}
}
