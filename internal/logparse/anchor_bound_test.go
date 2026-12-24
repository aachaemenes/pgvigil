package logparse

import (
	"runtime"
	"strings"
	"testing"
)

// TestManyAnchorsReadInOnePass: a logged statement may quote the prefix's anchor many times (an application's own
// text, or one typed to make the read slow). The server cuts a typed user and database to 63 bytes each, so only an
// anchor within 127 bytes of the names' start can lie inside a name; the line is read at those alone, and a line of
// ten thousand anchors costs about what one reading of it costs, never a copy of its rest per anchor.
func TestManyAnchorsReadInOnePass(t *testing.T) {
	const pre = "2026-12-16 10:00:00 UTC:10.0.0.5(51000):app@orders:[5001]:"
	quoted := strings.Repeat(":[1]:LOG:  ", 10000)
	log := pre + `ERROR:  invalid input syntax for type integer: "` + quoted + `"` + "\n" +
		pre + `STATEMENT:  SELECT '` + quoted + `'::int` + "\n"
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	evs, err := Parse(strings.NewReader(log))
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	const budget = 64 << 20 // the two lines are about 220 kB; a copy of each line's rest per anchor is over 1 GB
	if got := after.TotalAlloc - before.TotalAlloc; got > budget {
		t.Errorf("ANCHORS: red - %d bytes allocated to read two lines of 10000 anchors each, want under %d", got, budget)
	}
	if len(evs) == 0 {
		t.Errorf("ANCHORS: red - no event read from an error line whose message quotes anchors")
	}
}

// TestDoubtContinuationJoins: a STATEMENT line of the entry's own pid whose text quotes a log line in the anchor's
// shape is that entry's statement - it joins it, and no false event is read at the quoted anchor - while none of its
// readings is a failed login.
func TestDoubtContinuationJoins(t *testing.T) {
	const pre = "2026-12-16 10:00:00 UTC:10.0.0.5(51000):app@orders:[4300]:"
	const insert = "INSERT INTO app_log VALUES ('2026-12-16 10:00:00 UTC::@:[77]:ERROR:  could not open file')"
	evs, err := Parse(strings.NewReader(pre + `ERROR:  relation "app_log" does not exist` + "\n" + pre + "STATEMENT:  " + insert + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Statement != insert {
		var got []string
		for _, e := range evs {
			got = append(got, string(e.Kind)+" "+e.Statement)
		}
		t.Errorf("ANCHORS: red - an error and its quoting STATEMENT read as %d events %q, want one error with the INSERT", len(evs), got)
	}
}
