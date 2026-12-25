package advisor

import "testing"

// TestQualstatsVersionGate: the index advisor's run by pg_qualstats' version. Older than 2.1, by its first two parts'
// leading digits, the run is refused before any call, in words naming the version read and the one cure; 2.1, 2.10 and
// a version that does not read so get no refusal - the call is then made under the fixed path, where a pg_qualstats
// older than 2.1 can only fail with the server's own error.
func TestQualstatsVersionGate(t *testing.T) {
	const cure = ": DROP EXTENSION pg_qualstats, then CREATE EXTENSION pg_qualstats with the server's pg_qualstats package at 2.1 or later - ALTER EXTENSION UPDATE from 2.0 leaves its advisor broken"
	const tail = "; the advisor needs 2.1 or later" + cure
	for v, want := range map[string]string{
		"2.0":   "this pg_qualstats is 2.0" + tail,
		"2":     "",
		"2.0.9": "this pg_qualstats is 2.0.9" + tail,
		"2.0.4": "this pg_qualstats is 2.0.4" + tail,
		"1.0.9": "this pg_qualstats is 1.0.9" + tail,
		"2.1":   "",
		"2.10":  "",
		"2.1.4": "",
		"":      "",
		"x":     "",
	} {
		if got := qualstatsRefusal(v, true); got != want {
			t.Errorf("qualstatsRefusal(%q, true) = %q, want %q", v, got, want)
		}
	}
	// without the type adv_quals: a 2.1 is refused in words of its own, an older one in the version's words, and a
	// later one - whose advisor may need no such type - not at all
	for v, want := range map[string]string{
		"2.1":   "this pg_qualstats is 2.1 without its type adv_quals, as an update from 2.0 leaves it; its advisor cannot run" + cure,
		"2.1.4": "this pg_qualstats is 2.1.4 without its type adv_quals, as an update from 2.0 leaves it; its advisor cannot run" + cure,
		"2.0.4": "this pg_qualstats is 2.0.4" + tail,
		"2.2":   "",
		"2.10":  "",
		"3.1":   "",
		"x":     "",
	} {
		if got := qualstatsRefusal(v, false); got != want {
			t.Errorf("qualstatsRefusal(%q, false) = %q, want %q", v, got, want)
		}
	}
}
