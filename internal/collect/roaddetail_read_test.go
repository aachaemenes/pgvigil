package collect

import "testing"

// TestRoadDetailAtReadIdempotent: the web's read rule reads a road kind's stored detail by RoadDetailAtRead. A detail
// stored under full (the line as read) reads as the capture's form; a detail stored under normalized or none is a form
// already and must read as itself, or a page would blank or change what the capture kept. A line no sentence takes
// reads as no detail.
func TestRoadDetailAtReadIdempotent(t *testing.T) {
	for _, c := range []struct {
		stored, want string
		ok           bool
	}{
		{"role with OID 16999 does not exist", "role with OID 16999 does not exist", true},
		{"invalid page in block 7 of relation base/16384/16385", "invalid page in block 7 of relation base/16384/16385", true},
		{"invalid page in block 7 of relation /srv/customers/smith.dat", "invalid page in block 7 of relation <path>", true},
		{`index "orders_pkey" contains corrupted page at block 9`, `index "<relation>" contains corrupted page at block 9`, true},
		{"role with OID 16999 does not exist\nDETAIL:  more words", "role with OID 16999 does not exist", true},
		{`password authentication failed for user "S3cret-typed-as-user"`, "", false},
		{"", "", false},
	} {
		got, ok := RoadDetailAtRead(c.stored, false)
		if ok != c.ok || got != c.want {
			t.Errorf("ROADDETAIL: red - %q read as %q, %v; want %q, %v", c.stored, got, ok, c.want, c.ok)
			continue
		}
		if !ok {
			continue
		}
		// the capture's form, marked, reads as itself
		if again, ok2 := RoadDetailAtRead(got, true); !ok2 || again != got {
			t.Errorf("ROADDETAIL: red - the form %q read again as %q, %v: not idempotent", got, again, ok2)
		}
	}
}
