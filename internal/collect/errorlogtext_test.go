package collect

import (
	"testing"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestErrorLogTextByPolicy: a SQL Server error log line (a row with a line_key) by the instance's statement-text
// policy at capture. Under none no message is stored; time, number, severity, class and the matched strings stay.
// Under normalized: a line the instance's own strings found (custom) stores nothing whatever its class, read first; a
// deadlock graph's line (trace flags 1204 and 1222, marked by the read) nothing; a numbered line from 1 to 49999 the
// server's own template for its number (read beside it from sys.messages) and nothing when there is none; a number
// of 50000 or more nothing (a user-defined message is the application's text); a line with no number of the broad
// class (general) nothing; a line of the server's own classes its shape (logparse.MessageShape). Under full the
// message as read. The template and the deadlock mark never reach the repository.
func TestErrorLogTextByPolicy(t *testing.T) {
	type line struct {
		name   string
		number any
		class  string
		custom bool
		dl     bool
		tmpl   string
		msg    string
	}
	corrupt := "Attempt to fetch logical page (1:4711) in database 6 failed. It belongs to allocation unit 72057594045661184 not to 72057594045726720."
	lines := []line{
		{"numbered, a template", int64(2627), "general", false, false, "Violation of %ls constraint '%.*ls'. Cannot insert duplicate key in object '%.*ls'. The duplicate key value is %ls.",
			"Violation of PRIMARY KEY constraint 'PK_cust'. Cannot insert duplicate key in object 'dbo.cust'. The duplicate key value is (ann.lee@example.com)."},
		{"numbered, no template", int64(8645), "memory", false, false, "", "A timeout occurred while waiting for memory resources to execute the query in resource pool 'default' (2)."},
		{"user-defined", int64(50000), "general", false, false, "", "order 7 for Smith failed"},
		{"custom first", nil, "corruption", true, false, "", "corrupt: the nightly feed for Smith"},
		{"deadlock line", nil, "startup", false, true, "", "UPDATE dbo.cust SET note = 'detected at the door' WHERE name = 'Smith';"},
		{"general, no number", nil, "general", false, false, "", "The CLR wrote: failed for Smith"},
		{"a server class, no number", nil, "corruption", false, false, "", corrupt},
	}
	rows := func() []Row {
		var out []Row
		for _, l := range lines {
			r := Row{"kind": "line", "line_key": "k-" + l.name, "error_number": l.number, "class": l.class, "custom": l.custom,
				"matched": []string{"x"}, "message": l.msg}
			if l.tmpl != "" {
				r["message_template"] = l.tmpl
			}
			if l.dl {
				r["deadlock"] = true
			}
			out = append(out, r)
		}
		return out
	}
	want := map[string]map[string]any{
		"none": {"numbered, a template": nil, "numbered, no template": nil, "user-defined": nil, "custom first": nil,
			"deadlock line": nil, "general, no number": nil, "a server class, no number": nil},
		"normalized": {"numbered, a template": lines[0].tmpl, "numbered, no template": nil, "user-defined": nil, "custom first": nil,
			"deadlock line": nil, "general, no number": nil, "a server class, no number": logparse.MessageShape(corrupt)},
		"full": {"numbered, a template": lines[0].msg, "numbered, no template": lines[1].msg, "user-defined": lines[2].msg,
			"custom first": lines[3].msg, "deadlock line": lines[4].msg, "general, no number": lines[5].msg, "a server class, no number": corrupt},
	}
	for _, mode := range []string{"none", "normalized", "full"} {
		rs := rows()
		ApplyTextPolicy(rs, mode, "sqlserver")
		for i, r := range rs {
			name := lines[i].name
			if got := r["message"]; got != want[mode][name] {
				t.Errorf("ERRLOGTEXT %s %s: red - the message %q, want %q", mode, name, got, want[mode][name])
			}
			for _, k := range []string{"message_template", "deadlock"} {
				if _, has := r[k]; has {
					t.Errorf("ERRLOGTEXT %s %s: red - the row still carries %s", mode, name, k)
				}
			}
			if r["class"] != lines[i].class || r["error_number"] != lines[i].number {
				t.Errorf("ERRLOGTEXT %s %s: red - the class or the number changed: %v %v", mode, name, r["class"], r["error_number"])
			}
		}
	}
}
