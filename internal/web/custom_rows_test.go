package web

import (
	"fmt"
	"strings"
	"testing"
)

// TestCustomRowsFullOnlyNow: a custom check's rows and a status check's info are kept under full only (B4 of the
// personal data mask; collect/custom.go and mssql/custom.go keep them so at capture) - and so at read, by the
// instance's policy now: rows captured under full read under normalized or none show no rows, rows_kept false and the
// capture's own words in the note; under full every cell as stored. The queries that send them carry the tags.
func TestCustomRowsFullOnlyNow(t *testing.T) {
	tr := &textRule{byID: map[int]string{1: "none", 2: "normalized", 3: "full"}, engineOf: map[int]string{}, def: "full"}
	tb := &table{Columns: []string{"check_name", "rows@fullonly", "rows_kept@fullkept", "note@keptnote", "@inst"}, Rows: [][]any{
		{"c none", [][]any{{"ann.lee@example.com"}}, true, nil, 1},
		{"c normalized", [][]any{{"ann.lee@example.com"}}, true, "the first 100 of 120 rows kept", 2},
		{"c full", [][]any{{"ann.lee@example.com"}}, true, nil, 3},
	}}
	tr.table(tb, 0, false)
	want := map[string][]any{
		"c none":       {"c none", nil, false, "rows not kept: query_text is none"},
		"c normalized": {"c normalized", nil, false, "rows not kept: query_text is normalized"},
		"c full":       {"c full", [][]any{{"ann.lee@example.com"}}, true, nil},
	}
	for _, row := range tb.Rows {
		name, _ := row[0].(string)
		if fmt.Sprint(row) != fmt.Sprint(want[name]) {
			t.Errorf("CUSTOMNOW: red - %s reads %v, want %v", name, row, want[name])
		}
	}
	st := &table{Columns: []string{"test", "context", "info@fullonly"}, Rows: [][]any{{"login", "app", "ann.lee@example.com"}}}
	tr.table(st, 2, true)
	if st.Rows[0][2] != nil {
		t.Errorf("CUSTOMNOW: red - a status row's info under normalized reads %v, want none", st.Rows[0][2])
	}
	for _, c := range []struct{ name, sql, want string }{
		{"sqlCustomChecks", sqlCustomChecks, `AS "rows@fullonly"`},
		{"sqlCustomChecks", sqlCustomChecks, `AS "rows_kept@fullkept"`},
		{"sqlCustomChecks", sqlCustomChecks, `AS "note@keptnote"`},
		{"sqlCustomStatusRows", sqlCustomStatusRows, `AS "info@fullonly"`},
	} {
		if !strings.Contains(c.sql, c.want) {
			t.Errorf("CUSTOMNOW: red - %s carries no %s", c.name, c.want)
		}
	}
}
