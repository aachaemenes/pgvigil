package platform

import (
	"regexp"
	"testing"
)

// TestDetectSQLHoldsNoBackslashInAPlainLiteral: the platform read's LIKE patterns escape '_' with a backslash, written
// E'...' with the backslash doubled, which the server reads the same with standard_conforming_strings on or off.
func TestDetectSQLHoldsNoBackslashInAPlainLiteral(t *testing.T) {
	plain := regexp.MustCompile(`(^|[^A-Za-z0-9_])'[^']*\\[^']*'`)
	if m := plain.FindAllString(detectSQL, -1); len(m) > 0 {
		t.Errorf("PLAINBS detectSQL: red - %d plain literal(s) hold a backslash: %q", len(m), m)
	}
}
