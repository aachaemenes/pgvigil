package collect

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestSettingMaskCensus prints every text of the repository's own corpora the settings mask changes - the normalizer's
// shapes and their pairs (TestNormalizeTwiceIsByteEqual's texts), every line of the log fixtures and the text row's
// cases - one 'CENSUS changed' line each, sorted, and their count. Run at two commits, the lines one has and the other
// has not are the forms the change masks anew: each read by hand as a covered value or an over-mask. It never fails.
func TestSettingMaskCensus(t *testing.T) {
	texts := append([]string{}, normalizeShapes...)
	for _, a := range normalizeShapes {
		for _, b := range normalizeShapes {
			for _, j := range []string{"", " ", "\n", "/**/"} {
				texts = append(texts, a+j+b)
			}
		}
	}
	for _, glob := range []string{"../logparse/testdata/*.log", "testdata/slow/*.log"} {
		files, _ := filepath.Glob(glob)
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			texts = append(texts, strings.Split(string(b), "\n")...)
		}
	}
	for _, c := range setTextCases() {
		texts = append(texts, c.in)
	}
	var changed []string
	for _, s := range texts {
		if m, did := maskCoveredSettings(s); did {
			changed = append(changed, strings.ReplaceAll(s, "\n", `\n`)+" => "+strings.ReplaceAll(m, "\n", `\n`))
		}
	}
	sort.Strings(changed)
	for _, c := range changed {
		t.Logf("CENSUS changed %s", c)
	}
	t.Logf("CENSUS %d of %d texts changed", len(changed), len(texts))
}

// TestTextPlanCensus prints, for each text plan of the plans package's fixtures (real EXPLAIN output), what the rule for
// a text plan beside a touched statement leaves of it (withholdPlanText): the plan withheld whole or not, and its lines
// kept whole, kept with their label and the mark, and masked whole - each line masked whole named, so the fail-closed
// rules' over-mask on real plans is read line by line. It never fails.
func TestTextPlanCensus(t *testing.T) {
	files, _ := filepath.Glob("../plans/testdata/*.txt")
	var plansN, whole, kept, labelled, masked int
	for _, f := range files {
		if filepath.Base(f) == "shapes.txt" { // the fixtures' own list of statements, no plan
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := strings.TrimSpace(string(b))
		if s == "" {
			continue
		}
		plansN++
		out := withholdPlanText(s)
		if out == maskedSetting {
			whole++
			t.Logf("CENSUSPLAN %s: withheld whole", filepath.Base(f))
			continue
		}
		in, o := strings.Split(s, "\n"), strings.Split(out, "\n")
		for i := range o {
			switch {
			case i >= len(in) || o[i] == in[i]:
				kept++
			case strings.TrimSpace(o[i]) == maskedSetting:
				masked++
				t.Logf("CENSUSPLAN %s: masked whole: %q", filepath.Base(f), in[i])
			default:
				labelled++
			}
		}
	}
	t.Logf("CENSUSPLAN %d text plans: %d withheld whole; of the others' lines %d kept whole, %d kept with their label and the mark, %d masked whole",
		plansN, whole, kept, labelled, masked)
}
