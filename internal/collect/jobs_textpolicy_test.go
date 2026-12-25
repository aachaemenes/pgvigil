package collect

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestPgCronTextFollowsThePolicy: pg_cron's text - a job's command, a run's command and a run's return_message - follows
// the instance's query_text through the two policy steps RunOnce runs (applyTextPolicy, then applyJobTextPolicy). A
// command is statement text; a run's message is pg_cron's copy of the server's whole error (its DETAIL included) or of
// a NOTICE, so it can quote a row's value and is not stored under normalized. Planted: an e-mail address and a plain
// name with no digit, quote or @. Under full both stay; under normalized the commands are normalized and the message
// is not stored; under none none of the three. A pgAgent row and a row whose 'command' is a SET verb (sessionsets) are
// not touched.
// TestPgCronTextAfterADollarQuote: a pg_cron command with a number and a second dollar-quoted text written right after
// a dollar quote's end keeps neither under normalized (the collector's step).
func TestPgCronTextAfterADollarQuote(t *testing.T) {
	for _, cmd := range []string{"SELECT app.log($$a$$123456)", "SELECT $$a$$$b$secret body$b$"} {
		rows := []Row{{"kind": "job", "scheduler": "pg_cron", "job_id": 1, "command": cmd}}
		applyJobTextPolicy(rows, "normalized")
		got, _ := rows[0]["command"].(string)
		if strings.Contains(got, "123456") || strings.Contains(got, "secret body") {
			t.Errorf("PGCRONSHAPE: red - %q is stored as %q under normalized", cmd, got)
		}
	}
}

func TestPgCronTextFollowsThePolicy(t *testing.T) {
	const email, name = "ann.lee@example.com", "Smith"
	cmd := "UPDATE customers SET email = '" + email + "' WHERE name = '" + name + "'"
	msg := "ERROR:  duplicate key value violates unique constraint \"customers_email\"\nDETAIL:  Key (email)=(" + email + ") already exists.\nCONTEXT:  the customer " + name
	build := func() []Row {
		return []Row{
			{"kind": "job", "scheduler": "pg_cron", "job_id": 1, "command": cmd},
			{"kind": "run", "scheduler": "pg_cron", "job_id": 1, "run_id": 7, "status": "failed", "command": cmd, "return_message": msg},
			{"kind": "run", "scheduler": "pgagent", "job_id": 2, "run_id": 8, "status": "failed", "command": nil, "return_message": "step output"},
			{"kind": "set", "command": "SET", "setting": "work_mem"},
		}
	}
	for _, mode := range []string{"full", "normalized", "none"} {
		rows := build()
		applyTextPolicy(rows, mode)
		applyJobTextPolicy(rows, mode)
		cron := rows[:2]
		b, _ := json.Marshal(cron)
		switch mode {
		case "full":
			if rows[0]["command"] != cmd || rows[1]["return_message"] != msg {
				t.Errorf("PGCRONTEXT full: red - the text changed: %s", b)
			}
		case "normalized":
			if strings.Contains(string(b), email) || strings.Contains(string(b), name) {
				t.Errorf("PGCRONTEXT normalized: red - a planted value is stored: %s", b)
			}
			if rows[0]["command"] != normalizeSQL(cmd) || rows[1]["command"] != normalizeSQL(cmd) {
				t.Errorf("PGCRONTEXT normalized: red - the commands are not the normalized text: %v / %v", rows[0]["command"], rows[1]["command"])
			}
			if rows[1]["return_message"] != nil {
				t.Errorf("PGCRONTEXT normalized: red - the run's message is stored: %v", rows[1]["return_message"])
			}
		case "none":
			if rows[0]["command"] != nil || rows[1]["command"] != nil || rows[1]["return_message"] != nil {
				t.Errorf("PGCRONTEXT none: red - a text is stored: %s", b)
			}
		}
		// a pgAgent step's output is a message too: kept under full alone (jobText)
		if kept := rows[2]["return_message"] == "step output"; kept != (mode == "full") {
			t.Errorf("PGCRONTEXT %s: red - the pgAgent run's output reads %v", mode, rows[2]["return_message"])
		}
		if rows[3]["command"] != "SET" {
			t.Errorf("PGCRONTEXT %s: red - a row whose command is a SET verb was touched: %v", mode, rows[3])
		}
	}
}
