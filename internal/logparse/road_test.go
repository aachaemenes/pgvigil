package logparse

import "testing"

// TestRoadForm: under the query-text policies normalized and none a server message keeps its words only when it is a
// whole sentence of the list, and then it is stored with each slot by its type - a number as written, a path as written
// only when it is one of the data directory's own forms, a name its type's token. A message that opens like a sentence
// and goes on with words of its own matches nothing and keeps no word, and so does one that is on no list.
func TestRoadForm(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"invalid page in block 7 of relation base/16384/16385", "invalid page in block 7 of relation base/16384/16385", true},
		{"invalid page in block 7 of relation /srv/customers/smith.dat", "invalid page in block 7 of relation <path>", true},
		{`index "orders_pkey" contains corrupted page at block 9`, `index "<relation>" contains corrupted page at block 9`, true},
		{"MultiXactId 77 has not been created yet -- apparent wraparound", "MultiXactId 77 has not been created yet -- apparent wraparound", true},
		// a path slot at the end takes the rest of the line, so the words after it go with the path to the token
		{"invalid page in block 7 of relation base/1/2 for customer Smith", "invalid page in block 7 of relation <path>", true},
		{"MultiXactId 77 has not been created yet -- apparent wraparound, customer Smith", "", false},
		{"MultiXactId Smith has not been created yet -- apparent wraparound", "", false},
		{"deadlock detected for customer Smith", "", false},
		{"Duplicate user ID: Smith", "", false},
	}
	for _, c := range cases {
		got, ok := RoadForm(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("ROADFORM: red - %q: got %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
	for _, s := range roadList {
		if err := roadCompile(s); err != nil {
			t.Errorf("ROADFORM: red - the entry %q: %v", s.Format, err)
		}
		if len(s.Source) == 0 {
			t.Errorf("ROADFORM: red - the entry %q names no line of the server's source", s.Format)
		}
	}
}

// TestRoadCutIsItsOwnShape: a message stored under full is MessageShape's output, so it is its own shape;
// the cut mark keeps that property: it holds no quote, no digit and no @, so MessageShape (and its SQL twin,
// pgvigil.log_message_shape) gives the mark back whole. A mark with an apostrophe would be read as an unclosed quote and
// masked from there to its end by any step that shapes a stored message again.
func TestRoadCutIsItsOwnShape(t *testing.T) {
	if got := MessageShape(RoadCut); got != RoadCut {
		t.Errorf("ROADCUT: red - the cut mark %q has the shape %q", RoadCut, got)
	}
}

// TestRoadPlainSentences: the sentences with no slot that the readers' patterns take whole (the counting tool's list
// mode over the reader's patterns at REL_13 to REL_18) are stored as written under normalized and none, each its own
// entry; the same sentence with words of its own after it keeps none.
func TestRoadPlainSentences(t *testing.T) {
	for _, s := range []string{
		"all server processes terminated; reinitializing",
		"canceling autovacuum task",
		"canceling statement due to conflict with recovery",
		"canceling statement due to lock timeout",
		"canceling statement due to statement timeout",
		"canceling statement due to user request",
		"could not serialize access due to concurrent update",
		"could not serialize access due to read/write dependencies among transactions",
		"deadlock detected",
		"out of memory",
		"remaining connection slots are reserved for non-replication superuser connections",
		"sorry, too many clients already",
		"terminating any other active server processes",
		"unexpected EOF on client connection with an open transaction",
	} {
		if got, ok := RoadForm(s); !ok || got != s {
			t.Errorf("ROADPLAIN: red - %q: stored as %q, %v; want the sentence as written", s, got, ok)
		}
		if got, ok := RoadForm(s + " for customer Smith"); ok {
			t.Errorf("ROADPLAIN: red - %q with words after it: stored as %q, want none", s, got)
		}
	}
}

// TestRoadCrashSentences: the three sentences of a crash and its recovery that a server writes at every session's end
// or refusal while it restarts (the lab census's off-list lines at 13 to 18), each with no placeholder, are stored as
// written under normalized and none, so a crash read under those settings shows the crash, the refusals and the
// recovery in the server's words; words of their own after a sentence keep none.
func TestRoadCrashSentences(t *testing.T) {
	for _, s := range []string{
		"terminating connection because of crash of another server process",
		"the database system is in recovery mode",
		"the database system is not yet accepting connections",
	} {
		if got, ok := RoadForm(s); !ok || got != s {
			t.Errorf("ROADCRASH: red - %q: stored as %q, %v; want the sentence as written", s, got, ok)
		}
		if got, ok := RoadForm(s + " for customer Smith"); ok {
			t.Errorf("ROADCRASH: red - %q with words after it: stored as %q, want none", s, got)
		}
	}
}

// TestRoadNumberSentences: the sentences whose every slot is a number the server computes (a count, a time, an exit
// code, an OID, a WAL position) are stored as written under normalized and none, each its own entry - the checkpoint
// and restartpoint lines in each version's form; a number slot that holds a word, or words of its own after the
// sentence, keep none.
func TestRoadNumberSentences(t *testing.T) {
	const ck14 = "complete: wrote 3 buffers (0.0%); 0 WAL file(s) added, 0 removed, 1 recycled; write=0.302 s, sync=0.002 s, " +
		"total=0.313 s; sync files=2, longest=0.001 s, average=0.001 s; distance=16384 kB, estimate=16384 kB"
	const lsn = "; lsn=0/1949E30, redo lsn=0/1949DF8"
	const ck18 = "complete: wrote 3 buffers (0.0%), wrote 2 SLRU buffers; 0 WAL file(s) added, 0 removed, 1 recycled; " +
		"write=0.302 s, sync=0.002 s, total=0.313 s; sync files=2, longest=0.001 s, average=0.001 s; distance=16384 kB, " +
		"estimate=16384 kB" + lsn
	for _, s := range []string{
		"archive command failed with exit code 1",
		"checkpoint " + ck14,
		"checkpoint " + ck14 + lsn,
		"checkpoint " + ck18,
		"restartpoint " + ck14,
		"restartpoint " + ck14 + lsn,
		"restartpoint " + ck18,
		"checkpoints are occurring too frequently (1 second apart)",
		"checkpoints are occurring too frequently (25 seconds apart)",
		"database is not accepting commands that assign new MultiXactIds to avoid wraparound data loss in database with OID 16384",
		"database is not accepting commands that assign new transaction IDs to avoid wraparound data loss in database with OID 16384",
		"database is not accepting commands that generate new MultiXactIds to avoid wraparound data loss in database with OID 16384",
		"database is not accepting commands to avoid wraparound data loss in database with OID 16384",
		"database with OID 16384 must be vacuumed before 1000 more MultiXactIds are used",
		"database with OID 16384 must be vacuumed within 9999999 transactions",
		"role with OID 16999 does not exist",
	} {
		if got, ok := RoadForm(s); !ok || got != s {
			t.Errorf("ROADNUM: red - %q: stored as %q, %v; want the sentence as written", s, got, ok)
		}
		if got, ok := RoadForm(s + " for customer Smith"); ok {
			t.Errorf("ROADNUM: red - %q with words after it: stored as %q, want none", s, got)
		}
	}
	for _, s := range []string{
		"archive command failed with exit code Smith",
		"role with OID Smith does not exist",
		"checkpoints are occurring too frequently (Smith seconds apart)",
	} {
		if got, ok := RoadForm(s); ok {
			t.Errorf("ROADNUM: red - %q, a word in a number slot: stored as %q, want none", s, got)
		}
	}
}
