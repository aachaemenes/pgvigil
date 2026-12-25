package plans

import "testing"

// TestNodeLineWithCostsOff: explain writes two spaces before a node's cost group and ONE before its actual or
// 'never executed' group (explain.c at REL_13_STABLE L1533 and L1575, REL_16_STABLE L1618 and L1660, REL_18_STABLE
// L1796 and L1836). A plan with costs off and ANALYZE on prints the node line with one space, so it is a node line,
// and the parser makes the children of such a plan.
func TestNodeLineWithCostsOff(t *testing.T) {
	for _, l := range []string{
		"Seq Scan on t (actual time=0.010..0.012 rows=1 loops=1)",
		"->  Seq Scan on t (actual time=0.010..0.012 rows=1.00 loops=1)",
		"->  Index Scan using u_pkey on u (actual rows=1 loops=1)",
		"->  Seq Scan on v (never executed)",
	} {
		if !NodeLine(l) {
			t.Errorf("NODELINE: red - %q is not read as a node line", l)
		}
	}
	plan := "Nested Loop (actual time=0.100..0.200 rows=1 loops=1)\n" +
		"  ->  Seq Scan on t (actual time=0.010..0.012 rows=1 loops=1)\n" +
		"  ->  Index Scan using u_pkey on u (actual time=0.010..0.012 rows=1 loops=1)\n" +
		"        Index Cond: (id = t.id)"
	obj, err := ParseText(plan)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := obj["Plan"].(map[string]any)
	kids, _ := root["Plans"].([]any)
	if len(kids) != 2 {
		t.Errorf("NODELINE: red - the costs-off plan's root has %d children, want 2: %v", len(kids), obj)
	}
}

// TestCTEHeaderAnyLetters: explain writes a CTE's name unquoted after 'CTE ', so a name of letters outside ASCII is a
// subplan's header as an ASCII one is, and its plan is the CTE's (Subplan Name), not an ordinary child.
func TestCTEHeaderAnyLetters(t *testing.T) {
	if !SubplanHeader("CTE données") || !SubplanHeader("CTE x$1") {
		t.Errorf("CTEHEADER: red - a CTE header named with letters outside ASCII or a '$' is not read")
	}
	plan := "CTE Scan on données  (cost=0.01..0.03 rows=1 width=4)\n" +
		"  CTE données\n" +
		"    ->  Result  (cost=0.00..0.01 rows=1 width=4)"
	obj, err := ParseText(plan)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := obj["Plan"].(map[string]any)
	kids, _ := root["Plans"].([]any)
	if len(kids) != 1 {
		t.Fatalf("CTEHEADER: red - the root has %d children, want 1: %v", len(kids), obj)
	}
	if k, _ := kids[0].(map[string]any); k["Subplan Name"] != "CTE données" {
		t.Errorf("CTEHEADER: red - the CTE's plan reads Subplan Name %v, want \"CTE données\"", k["Subplan Name"])
	}
}
