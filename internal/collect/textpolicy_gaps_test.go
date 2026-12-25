package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/plans"
)

// A '..' literal with a quote inside it or at its end that an odd run of backslashes stands before reads two ways:
// under standard_conforming_strings on the backslash is a character and the quote ends (or doubles) as written, under
// off the backslash escapes the quote and the literal runs on. The normalizer cannot know which the server read, so it
// replaces that literal and everything after it with one ?: nothing of either reading is left. It fails closed - a
// value that ends in a backslash under on ('C:\') loses the rest of the text. An E'..' literal (its escapes are known),
// an even run ('C:\\': a backslash either way) and a literal with no backslash before a quote are read as before.
func TestNormalizeSQLBackslashBeforeQuote(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`SELECT a FROM t WHERE b = 'O\'Brien' AND c = 1`, "SELECT a FROM t WHERE b = ?"},
		{`SELECT a FROM t WHERE b = 'O\'Brien' AND d = 'D\'Arcy'`, "SELECT a FROM t WHERE b = ?"},
		{`UPDATE t SET note = 'it\''s zq-lit' WHERE id = 5`, "UPDATE t SET note = ?"},
		{`SELECT a FROM t WHERE p = 'C:\' AND x = 1`, "SELECT a FROM t WHERE p = ?"},
		{`SELECT a FROM t WHERE b = N'O\'Brien' AND c = 1`, "SELECT a FROM t WHERE b = ?"},
		{`SELECT a FROM t WHERE p = 'C:\\' AND x = 1`, "SELECT a FROM t WHERE p = ? AND x = ?"},
		{`SELECT a FROM t WHERE b = E'O\'Brien' AND c = 1`, "SELECT a FROM t WHERE b = ? AND c = ?"},
		{`SELECT a FROM t WHERE b = 'it''s' AND c = 1`, "SELECT a FROM t WHERE b = ? AND c = ?"},
		{`SELECT a FROM t WHERE b = 'a\b' AND c = 1`, "SELECT a FROM t WHERE b = ? AND c = ?"},
	} {
		got := normalizeSQL(c.in)
		if got != c.want {
			t.Errorf("normalizeSQL(%s) = %q, want %q", c.in, got, c.want)
		}
		if again := normalizeSQL(got); again != got {
			t.Errorf("normalizeSQL(%s) is not stable: %q, then %q", c.in, got, again)
		}
	}
}

// applyTextPolicy under normalized stores the masked text and keys it by that text's hash.
func TestApplyTextPolicyBackslashBeforeQuote(t *testing.T) {
	rows := []Row{{"query": `SELECT a FROM t WHERE b = 'O\'Brien' AND c = 1`, "query_hash": int64(42)}}
	applyTextPolicy(rows, "normalized")
	want := "SELECT a FROM t WHERE b = ?"
	if rows[0]["query"] != want {
		t.Errorf("the stored text is %q, want %q", rows[0]["query"], want)
	}
	if rows[0]["query_hash"] != textHash(want) {
		t.Errorf("the text's key is %v, want the masked text's hash %d", rows[0]["query_hash"], textHash(want))
	}
}

// A text plan the parser cannot read (no node line carries (cost=...) or (actual ...): a message cut short, a form
// ParseText does not know) whose query runs over two lines: under normalized neither the log reader's plan row nor MaskPlan keeps it; under
// full the log reader keeps it whole.
func TestNoUnparsedTextPlanUnderNormalized(t *testing.T) {
	text := "Query Text: SELECT a FROM t\n  WHERE b = 'zq-lit'\nSeq Scan on t\n  Filter: (b = 'zq-lit'::text)"
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	rows := []Row{{"kind": "event", "kind_of": string(logparse.Plan), "at": at, "duration_ms": 12.5, "datname": "db", "usename": "app", "statement": text}}
	if out := planRowsFromLog("serverlog", rows, "normalized"); len(out) != 0 {
		t.Errorf("the log reader kept %d plan row(s) under normalized: %v", len(out), out[0]["plan_text"])
	}
	if out := planRowsFromLog("serverlog", rows, "full"); len(out) != 1 || !strings.Contains(out[0]["plan_text"].(string), "zq-lit") {
		t.Errorf("under full the log reader must keep the plan whole, got %v", out)
	}
	r := plans.Build(plans.AutoExplain, at, "", "db", "", text)
	if r.Plan != nil {
		t.Fatal("the text parsed: the row's premise does not hold")
	}
	if MaskPlan(&r, "normalized") {
		t.Errorf("MaskPlan kept the plan under normalized: %q", r.PlanText)
	}
}
