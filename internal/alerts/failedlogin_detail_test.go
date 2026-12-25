package alerts

import "testing"

// TestFailedLoginDetailShownBy: the pass puts a failed sign-ins finding's names back (pgaudit_detail_shown) only for an
// audit rule's finding of the pgaudit source with an instance, and calls it full only where the instance's policy is
// known to be full - a pass that holds no policy sends the marks.
func TestFailedLoginDetailShownBy(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("FAILEDDETAIL: red - "+f, a...) }
	defer textPolicy.Store(textPolicy.Load())

	textPolicy.Store(nil)
	if fullAt("pg1") {
		red("with no policy loaded an instance reads full")
	}
	SetTextPolicy(PolicyOfConfig("normalized", map[string]string{"pg1": "full"}))
	if !fullAt("pg1") || fullAt("pg2") {
		red("pg1 under full reads %v, pg2 under normalized reads %v", fullAt("pg1"), fullAt("pg2"))
	}

	one := 7
	for _, c := range []struct {
		a    Alert
		want bool
	}{
		{Alert{Source: "pgvigil pgaudit", Setting: "audit rule: failed sign-ins", InstanceID: &one}, true},
		{Alert{Source: "pgvigil pgaudit", Setting: "audit rule: role changes", InstanceID: &one}, true},
		{Alert{Source: "pgvigil pgaudit", Setting: "pgaudit.log", InstanceID: &one}, false},
		{Alert{Source: "pgvigil", Setting: "audit rule: failed sign-ins", InstanceID: &one}, false},
		{Alert{Source: "pgvigil pgaudit", Setting: "audit rule: failed sign-ins"}, false},
	} {
		if got := auditRuleFinding(c.a); got != c.want {
			red("%q / %q (instance %v): rendered %v, want %v", c.a.Source, c.a.Setting, c.a.InstanceID != nil, got, c.want)
		}
	}
}
