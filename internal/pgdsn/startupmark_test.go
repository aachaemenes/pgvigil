package pgdsn

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestPgvigilSettingsListed: every startup parameter pgvigil's own code sets on a config (an assignment of
// RuntimeParams["<name>"] or rp["<name>"] in a Go file of internal/ or cmd/, tests and testdata left out) is in
// pgvigilSettings, so a pooler's refusal of it is named; a name the code no longer sets may stay.
func TestPgvigilSettingsListed(t *testing.T) {
	re := regexp.MustCompile(`(?:RuntimeParams|\brp)\["([A-Za-z_]+)"\]\s*=[^=]`)
	seen := 0
	for _, dir := range []string{"internal", "cmd", "app"} {
		err := filepath.WalkDir(filepath.Join("..", "..", dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				seen++
				if pgvigilSetting(m[1]) == "" {
					t.Errorf("%s sets the startup parameter %s, which pgvigilSettings does not list", p, m[1])
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen == 0 {
		t.Fatal("no startup parameter set anywhere: the walk read nothing")
	}
	t.Logf("%d assignments read", seen)
}

// TestOptionKeys: the keys of an options parameter, read as PgBouncer reads them - '-c' then the next token, '-c<key>=',
// '--<key>=', a backslash taking the next byte, a token in no such form left out; tokens split on C's isspace bytes alone
// (space, tab, newline, vertical tab, form feed, carriage return: client.c L829, L895-898), so a non-ASCII space or a
// byte that is no UTF-8 stays inside its token.
func TestOptionKeys(t *testing.T) {
	got := optionKeys(`-c a=1 -cb=2  --c=3 -c x\ y=4 junk -c novalue`)
	if want := []string{"a", "b", "c", "x y"}; !slices.Equal(got, want) {
		t.Errorf("optionKeys = %q, want %q", got, want)
	}
	got = optionKeys("-c d=1\v-c e=2\f--f\x85=3\r-c\tg=4\n--\xffh=5")
	if want := []string{" d", "e", "f\x85", "g", "\xffh"}; !slices.Equal(got, want) {
		t.Errorf("optionKeys with other spaces = %q, want %q", got, want)
	}
}
