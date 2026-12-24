package web

import "testing"

// TestJobMessageByPolicyNow: a job's message column (role jobmsg) follows its instance's statement-text policy as it
// stands NOW: under none and under normalized every road's cell says in words why no message shows - a SQL Server
// history message too, which a row captured while its instance stood under full holds filled, and normalized never
// shows a filled text (until the store marks a template at capture, a template is withheld too); under full every
// message as stored. The road and a place-only instance column are dropped from the
// reply.
func TestJobMessageByPolicyNow(t *testing.T) {
	tr := &textRule{byID: map[int]string{1: "none", 2: "normalized", 3: "full"}, engineOf: map[int]string{}, def: "full"}
	tb := &table{Columns: []string{"job", "message@jobmsg", "@jobroad", "@inst"}, Rows: [][]any{
		{"none run", "a run's output", "run", 1},
		{"none history", "a history message", "history", 1},
		{"none empty", nil, "run", 1},
		{"normalized run", "a run's output", "run", 2},
		{"normalized history", "Login failed for user '%.*ls'.", "history", 2},
		{"normalized no road", "a job's last message", nil, 2},
		{"full run", "a run's output", "run", 3},
		{"full history", "a history message", "history", 3},
	}}
	tr.table(tb, 0, false)
	if len(tb.Columns) != 2 || tb.Columns[0] != "job" || tb.Columns[1] != "message" {
		t.Fatalf("JOBMSG: red - the reply's columns %v, want [job message]", tb.Columns)
	}
	none, normalized := `(not kept: this instance's query_text policy is "none")`, `(not kept: this instance's query_text policy is "normalized")`
	want := map[string]any{
		"none run":           none,
		"none history":       none,
		"none empty":         none,
		"normalized run":     normalized,
		"normalized history": normalized,
		"normalized no road": normalized,
		"full run":           "a run's output",
		"full history":       "a history message",
	}
	for _, row := range tb.Rows {
		name, _ := row[0].(string)
		if len(row) != 2 || row[1] != want[name] {
			t.Errorf("JOBMSG: red - %s: the row reads %v, want [%s %v]", name, row, name, want[name])
		}
	}
}
