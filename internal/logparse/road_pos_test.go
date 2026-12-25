package logparse

import "testing"

// TestRoadErrorPosition: the server writes an error's position after its message on the same log line - elog.c's
// send_message_to_server_log appends ' at character %d' from the error's cursor or internal position (REL_13_STABLE
// src/backend/utils/error/elog.c L2888-2893, REL_18_STABLE L3241-3246) - so a listed sentence logged with a position
// ('canceling statement due to lock timeout at character 50': a lock timeout met while a statement's relations are
// locked at its parse) is that sentence and a number the server computed: it is stored as written. The suffix is read only at the line's very end and only once; a
// message that is a sentence with the suffix read as part of a slot and also one without it is stored as the reading
// without it, the position kept after the sentence's form (that reading's slots are of their types, and the position is
// the server's own number); words after the suffix, or a suffix with no number, keep none.
func TestRoadErrorPosition(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"canceling statement due to lock timeout at character 50", "canceling statement due to lock timeout at character 50", true},
		{"deadlock detected at character 12", "deadlock detected at character 12", true},
		{"archive command failed with exit code 1 at character 4", "archive command failed with exit code 1 at character 4", true},
		{"MultiXactId 77 has not been created yet -- apparent wraparound at character 9",
			"MultiXactId 77 has not been created yet -- apparent wraparound at character 9", true},
		// a path slot at the line's end reads the suffix into the path one way and not the other: the reading without it
		{"invalid page in block 7 of relation base/16384/16385 at character 3", "invalid page in block 7 of relation base/16384/16385 at character 3", true},
		{"canceling statement due to lock timeout at character", "", false},
		{"canceling statement due to lock timeout at character 50 for customer Smith", "", false},
		{"canceling statement due to lock timeout at character 5 at character 6", "", false},
		{"canceling statement due to lock timeout at character -5", "", false},
		{"Duplicate user ID: Smith at character 3", "", false},
	}
	for _, c := range cases {
		got, ok := RoadForm(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("ROADPOS: red - %q: got %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
	// RoadStored keeps the suffix with the sentence, and cuts what RoadForm cuts
	if got := RoadStored("canceling statement due to lock timeout at character 50"); got != "canceling statement due to lock timeout at character 50" {
		t.Errorf("ROADPOS: red - RoadStored of the lab's lock timeout gave %q", got)
	}
}
