package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// TestMaskPlanSettings: a plan serve's Explain door stores, of a statement that sets a covered setting, keeps no byte of
// the value in its query, its text or its JSON, and its digest key is made from the text as stored; the audit
// statement is masked the same way.
func TestMaskPlanSettings(t *testing.T) {
	at := time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)
	q := "SELECT set_config('app.api_token', 'pgvplanm1', false)"
	r := plans.Row{Source: plans.Explained, CapturedAt: at, Query: q, Format: "json",
		PlanText: "Result\n  Output: set_config('app.api_token'::text, 'pgvplanm1'::text, false)",
		Plan:     []byte(`{"Plan": {"Node Type": "Result", "Output": ["set_config('app.api_token'::text, 'pgvplanm1'::text, false)"]}}`)}
	r.PlanKey = plans.DigestKey(r.Source, "", r.Query, r.PlanText, at)
	before := r.PlanKey
	if !MaskPlanSettings(&r) {
		t.Errorf("PLANSET: red - the plan was not changed")
	}
	for _, s := range []string{r.Query, r.PlanText, string(r.Plan)} {
		if strings.Contains(s, "pgvplanm1") {
			t.Errorf("PLANSET: red - the value stands in the stored plan: %q", s)
		}
	}
	if r.PlanKey == before || r.PlanKey != plans.DigestKey(r.Source, "", r.Query, r.PlanText, at) {
		t.Errorf("PLANSET: red - the plan key %q is not made from the masked text", r.PlanKey)
	}
	if a := MaskSettingsText(q); strings.Contains(a, "pgvplanm1") {
		t.Errorf("PLANSET: red - the audit statement keeps the value: %q", a)
	}
}
