package collect

import (
	"strings"
	"testing"
	"time"
)

// TestJobCommandMatch: F8's M4 - the collector's match of a command exclusion is ILIKE's, as job_pattern_like's SQL is
// (0102: an ILIKE over the pattern made LIKE's): no case, '*' any text across line ends, '?' one character, a
// backslash, '%' and '_' plain characters; a NULL command takes nothing. The fold is Unicode simple folding (not
// ILIKE's on a C-locale repository for a non-ASCII letter: the docs say so). The match reads at most JobCommandMax
// characters of a command, and a longer one is 'not matched', said; a long many-star pattern against a long command
// ends inside a stated time (RE2 is linear).
func TestJobCommandMatch(t *testing.T) {
	str := func(s string) *string { return &s }
	for _, c := range []struct {
		name, pattern string
		command       *string
		want          bool
	}{
		{"an upper-case command under a lower-case pattern", "*vacuum*", str("VACUUM ANALYZE public.orders"), true},
		{"a command over three lines under '*VACUUM*'", "*VACUUM*", str("SELECT 1;\nvacuum (verbose) t;\nSELECT 2"), true},
		{"'%' taken as itself", "100%*", str("100% done"), true},
		{"'%' is no wildcard", "100%", str("100 percent"), false},
		{"'_' taken as itself", "a_b", str("a_b"), true},
		{"'_' is no wildcard", "a_b", str("axb"), false},
		{"a backslash taken as itself", `c:\jobs\*`, str(`C:\JOBS\nightly.sql`), true},
		{"'?' one character", "vac?um", str("vacXum"), true},
		{"'?' not zero characters", "vac?um", str("vacum"), false},
		{"a non-ASCII letter in either case", "*café*", str("CAFÉ report"), true},
		{"a pattern with no star takes the exact command alone", "vacuum", str("vacuum t"), false},
		{"a pattern with no star takes the exact command, any case", "vacuum", str("VACUUM"), true},
		{"a NULL command takes nothing", "*", nil, false},
	} {
		if got, why := JobCommandMatch(c.pattern, c.command); got != c.want || why != "" {
			t.Errorf("JOBMATCH: red - %s: %q over %v reads %v %q, want %v", c.name, c.pattern, c.command, got, why, c.want)
		}
	}
	long := strings.Repeat("x", JobCommandMax+1)
	if got, why := JobCommandMatch("*", &long); got || !strings.Contains(why, "not matched") {
		t.Errorf("JOBMATCH: red - a command over %d characters reads %v %q, want 'not matched' said", JobCommandMax, got, why)
	}
	cmd := strings.Repeat("ab", JobCommandMax/2)
	// 300 characters, the most a pattern holds (0102's CHECK); anchored, so it opens on the command's first 'a' and
	// closes on a star, which lets the command end in 'b'
	pat := "a" + strings.Repeat("*a", 149) + "*"
	start := time.Now()
	if got, _ := JobCommandMatch(pat, &cmd); !got {
		t.Errorf("JOBMATCH: red - a 300-character pattern of many stars does not take a command that holds it")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("JOBMATCH: red - the long match took %v, want under 2 s (RE2's linear match)", d)
	}
}
