package export

import (
	"fmt"
	"testing"
)

// TestExportFailedLoginNames: a failed login's user and database leave the export by the pages' read rule (0759's
// failed_login_shown): under full as stored; under normalized and none the name when the instance holds it, else
// '<role>' / '<database>'; an instance whose names were not read (held nil) or that the session does not know gives the
// marks; a row of another kind keeps its names.
func TestExportFailedLoginNames(t *testing.T) {
	cols := []pcol{{Column: Column{Name: "instance_id"}, kind: kInt64}, {Column: Column{Name: "kind"}, kind: kString},
		{Column: Column{Name: "usename"}, kind: kString}, {Column: Column{Name: "datname"}, kind: kString}}
	pol := map[string]string{"a": "full", "b": "normalized", "c": "none"}
	s := &session{c: Config{TextPolicy: func(n string) string { return pol[n] }},
		instances: map[int64][2]string{1: {"a", "postgres"}, 2: {"b", "postgres"}, 3: {"c", "postgres"}},
		held:      map[int64]map[string]bool{2: {"role|app": true, "database|orders": true}, 3: {"role|app": true}}}
	r := &Resolved{}
	r.Name = "log_events"
	roles, idAt := s.textPlan(r, cols)
	if roles == nil {
		t.Fatal("EXPORTFAILNAME: red - log_events has no text plan")
	}
	for _, c := range []struct {
		id         int64
		kind, u, d string
		want       string
	}{
		{1, "auth_fail", "ann.lee@example.com", "nosuch", "ann.lee@example.com nosuch"},
		{2, "auth_fail", "app", "orders", "app orders"},
		{2, "auth_fail", "ann.lee@example.com", "nosuch", "<role> <database>"},
		{2, "auth_fail", "APP", "orders ", "<role> <database>"},
		{3, "auth_fail", "app", "orders", "app <database>"},
		{3, "auth_fail", "", "", " "},
		{2, "error", "ann.lee@example.com", "nosuch", "ann.lee@example.com nosuch"},
		{9, "auth_fail", "app", "orders", "<role> <database>"},
	} {
		vals := []any{c.id, c.kind, c.u, c.d}
		s.applyText(roles, idAt, cols, vals)
		if got := fmt.Sprintf("%v %v", vals[2], vals[3]); got != c.want {
			t.Errorf("EXPORTFAILNAME: red - instance %d, %s %q@%q left as %q, want %q", c.id, c.kind, c.u, c.d, got, c.want)
		}
	}
	s.held = nil
	vals := []any{int64(2), "auth_fail", "app", "orders"}
	s.applyText(roles, idAt, cols, vals)
	if got := fmt.Sprintf("%v %v", vals[2], vals[3]); got != "<role> <database>" {
		t.Errorf("EXPORTFAILNAME: red - names not read: left as %q, want the marks", got)
	}
}
