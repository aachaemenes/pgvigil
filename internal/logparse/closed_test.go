package logparse

import "testing"

// TestClosedWordLists: a CLOSED-WORD slot (F4 (b), S3.2) stores its value only when the value stands on its type's own
// list, read from the server's source at REL_13_STABLE to REL_18_STABLE (the backend types, the lock modes, the
// checkpoint flags) and from glibc 2.39 (a signal's description, the operating system's error text); any other value,
// and any kind the lists do not hold, is no closed word (its slot then stores the type's token).
func TestClosedWordLists(t *testing.T) {
	for _, c := range []struct {
		kind, value string
		want        bool
	}{
		{"backend type", "client backend", true}, {"backend type", "autovacuum worker", true},
		{"backend type", "io worker", true}, {"backend type", "stats collector", true},
		{"backend type", "client backend ", false}, {"backend type", "ann.lee", false},
		{"lock mode", "AccessExclusiveLock", true}, {"lock mode", "AccessExclusiveLocks", false},
		{"checkpoint flag", "immediate", true}, {"checkpoint flag", "flush-all", true}, {"checkpoint flag", "fast", false},
		{"signal", "Killed", true}, {"signal", "Segmentation fault", true}, {"signal", "Kill", false},
		{"os error", "No space left on device", true}, {"os error", "Permission denied", true},
		{"os error", "No space left on the device", false},
		{"relation", "client backend", false},
	} {
		if got := ClosedWord(c.kind, c.value); got != c.want {
			t.Errorf("CLOSEDWORD: red - %s %q reads %v, want %v", c.kind, c.value, got, c.want)
		}
	}
}
