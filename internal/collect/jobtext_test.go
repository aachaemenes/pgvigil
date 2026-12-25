package collect

import "testing"

// TestJobTextByPolicy (B2 of the personal data mask): a job run's output and a job's last message are a step's or a
// server's text, never a statement. Under normalized a SQL Server history row keeps the server's own template for its
// number (message_template, read beside it) and nothing else - a row with no template (a number of 50000 or more, an
// ad hoc RAISERROR, an outcome line, DBA Dash's import) keeps none; pg_cron's return_message, pgAgent's output and SQL
// Server's last_message keep none. Under none none of them. Under full the text whole. The template key never reaches
// the import.
func TestJobTextByPolicy(t *testing.T) {
	const plant = "Violation of PRIMARY KEY constraint 'PK_c'. The duplicate key value is (ann.lee@example.com)."
	const tmpl = "Violation of %ls constraint '%.*ls'. Cannot insert duplicate key in object '%.*ls'. The duplicate key value is %ls."
	mk := func() []Row {
		return []Row{
			{"kind": "run", "history_id": 1, "sql_message_id": 2627, "message": plant, "message_template": tmpl},
			{"kind": "run", "history_id": 2, "sql_message_id": 50000, "message": "order 7 for ann.lee@example.com failed"},
			{"history_id": 3, "sql_message_id": 2627, "message": plant},
			{"kind": "run", "scheduler": "pg_cron", "return_message": "ERROR: duplicate key DETAIL: Key (email)=(ann.lee@example.com)"},
			{"kind": "job", "last_message": "The job failed. ann.lee@example.com"},
		}
	}
	rows := mk()
	ApplyTextPolicy(rows, "normalized", "sqlserver")
	want := []any{tmpl, nil, nil, nil, nil}
	keys := []string{"message", "message", "message", "return_message", "last_message"}
	for i, r := range rows {
		if r[keys[i]] != want[i] {
			t.Errorf("JOBTEXT: red - normalized, row %d: %s = %v, want %v", i+1, keys[i], r[keys[i]], want[i])
		}
		if _, has := r["message_template"]; has {
			t.Errorf("JOBTEXT: red - normalized, row %d still carries message_template to the import", i+1)
		}
	}
	rows = mk()
	ApplyTextPolicy(rows, "none", "sqlserver")
	for i, r := range rows {
		if r[keys[i]] != nil {
			t.Errorf("JOBTEXT: red - none, row %d: %s = %v, want none", i+1, keys[i], r[keys[i]])
		}
	}
	rows = mk()
	ApplyTextPolicy(rows, "full", "sqlserver")
	if rows[0]["message"] != plant || rows[3]["return_message"] == nil {
		t.Errorf("JOBTEXT: red - full keeps the text whole: %v, %v", rows[0]["message"], rows[3]["return_message"])
	}
	if _, has := rows[0]["message_template"]; has {
		t.Errorf("JOBTEXT: red - full, the template key still reaches the import")
	}
}
