package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// TestPev2BundleSetsNoPlanAsHTML reads the plan viewer's bundle as it ships (the embedded dist/pev2): no place sets a
// plan's source as HTML bare - pev2's error view ("Couldn't parse plan") is built to set it as text - and exactly one
// place sets it as HTML through the highlighter (the raw tab, highlight.js's own escaped output). A third place, in a
// later pev2, fails the row until it is read.
func TestPev2BundleSetsNoPlanAsHTML(t *testing.T) {
	bare := regexp.MustCompile(`innerHTML:\s*[\w$]+\.planSource\b`)
	highlighted := regexp.MustCompile(`innerHTML:\s*[\w$]+\([\w$]+\)\([\w$]+\.planSource\)`)
	every := regexp.MustCompile(`innerHTML:[^,}]*planSource`)
	text := regexp.MustCompile(`textContent:\s*[\w$]+\.planSource\b`)
	var nBare, nHigh, nAny, nText int
	err := fs.WalkDir(dist, "dist/pev2", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".js") {
			return err
		}
		b, err := fs.ReadFile(dist, p)
		if err != nil {
			return err
		}
		s := string(b)
		nBare += len(bare.FindAllString(s, -1))
		nHigh += len(highlighted.FindAllString(s, -1))
		nAny += len(every.FindAllString(s, -1))
		nText += len(text.FindAllString(s, -1))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("PEV2BUNDLE bare=%d highlighted=%d any=%d text=%d", nBare, nHigh, nAny, nText)
	if nBare != 0 {
		t.Errorf("PEV2BUNDLE: red - %d places set a plan's source as HTML bare (pev2's error view)", nBare)
	}
	if nHigh != 1 || nAny != 1 {
		t.Errorf("PEV2BUNDLE: red - %d places set a plan's source as HTML through the highlighter and %d in all, want 1 and 1", nHigh, nAny)
	}
	if nText != 1 {
		t.Errorf("PEV2BUNDLE: red - %d places set a plan's source as text, want 1 (the error view)", nText)
	}
}
