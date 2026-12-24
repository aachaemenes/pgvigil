package collect

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// TestJobCommandByPolicy (D2 and F7 of the personal data mask): a job's and a step's command as the instance's
// query_text setting stores it - under full (and an empty setting) as read; under normalized a SQL command's shape
// (pg_cron's command and a run's, a pgAgent SQL step's) and no command of a step that is not SQL (a pgAgent batch
// step); under none no command. A command that is not stored is NULL, the job's script is made again from the cut row
// with pgvigil's words in the command's place, and the command exclusions matched before the cut stay as matched.
func TestJobCommandByPolicy(t *testing.T) {
	const plant = "ann.lee@example.com"
	cronCmd := "SELECT purge_customer('" + plant + "', 4242)"
	sqlStep := "DELETE FROM customers WHERE email = '" + plant + "' AND id = 4242"
	batchStep := "/usr/local/bin/export.sh --to " + plant
	mk := func() []Row {
		rows := []Row{
			{"kind": "job", "scheduler": "pg_cron", "job_id": int64(1), "job_name": "purge", "schedule": "0 3 * * *", "command": cronCmd,
				"datname": "app", "run_as": "postgres", "active": true, "command_exclusions": []int64{7}},
			{"kind": "run", "scheduler": "pg_cron", "job_id": int64(1), "run_id": int64(9), "command": cronCmd, "command_exclusions": []int64{7}},
			{"kind": "job", "scheduler": "pgagent", "job_id": int64(2), "job_name": "export", "command": nil, "command_exclusions": nil,
				"definition": map[string]any{"name": "export", "enabled": true, "schedules": map[string]any{},
					"steps": map[string]any{
						"delete #1": map[string]any{"enabled": true, "kind": "SQL", "on error": "fail", "command": sqlStep},
						"export #2": map[string]any{"enabled": true, "kind": "batch", "on error": "fail", "command": batchStep},
					}}},
		}
		for _, r := range rows {
			if r["kind"] == "job" {
				r["script"] = jobScript(r, "full")
			}
		}
		return rows
	}
	step := func(r Row, key string) (any, bool) {
		def, _ := r["definition"].(map[string]any)
		steps, _ := def["steps"].(map[string]any)
		s, _ := steps[key].(map[string]any)
		v, has := s["command"]
		return v, has
	}
	for _, mode := range []string{"full", ""} {
		rows, asRead := mk(), mk()
		applyJobTextPolicy(rows, mode)
		for _, r := range rows {
			delete(r, "text_setting") // the setting mark (0741 4d) is TestJobTextSettingMark's; no other field moves
		}
		if !reflect.DeepEqual(rows, asRead) {
			t.Errorf("JOBCMD: red - %q changed a job row: %v", mode, rows)
		}
	}
	rows := mk()
	applyJobTextPolicy(rows, "normalized")
	if c, _ := rows[0]["command"].(string); c != normalizeSQL(cronCmd) || strings.Contains(c, plant) {
		t.Errorf("JOBCMD: red - normalized, pg_cron's command is %q, want its shape %q", c, normalizeSQL(cronCmd))
	}
	if c, _ := rows[1]["command"].(string); c != normalizeSQL(cronCmd) {
		t.Errorf("JOBCMD: red - normalized, a pg_cron run's command is %q, want its shape", c)
	}
	if c, _ := step(rows[2], "delete #1"); c != normalizeSQL(sqlStep) {
		t.Errorf("JOBCMD: red - normalized, a pgAgent SQL step's command is %v, want its shape %q", c, normalizeSQL(sqlStep))
	}
	if c, has := step(rows[2], "export #2"); c != nil || !has {
		t.Errorf("JOBCMD: red - normalized, a pgAgent batch step's command is %v (kept: %v), want NULL", c, has)
	}
	for _, i := range []int{0, 2} {
		s, _ := rows[i]["script"].(string)
		if strings.Contains(s, plant) || strings.Contains(s, "export.sh") {
			t.Errorf("JOBCMD: red - normalized, %v's script still carries the command read:\n%s", rows[i]["scheduler"], s)
		}
		if !strings.Contains(s, "-- "+JobCommandShape+"\n") {
			t.Errorf("JOBCMD: red - normalized, %v's script does not say its command is a shape:\n%s", rows[i]["scheduler"], s)
		}
	}
	if s, _ := rows[2]["script"].(string); strings.Count(s, "-- "+JobCommandNotStoredStep+"\n") != 1 {
		t.Errorf("JOBCMD: red - normalized, the pgAgent script's words for its batch step:\n%s", s)
	}
	rows = mk()
	applyJobTextPolicy(rows, "none")
	if rows[0]["command"] != nil || rows[1]["command"] != nil {
		t.Errorf("JOBCMD: red - none, pg_cron's command %v and a run's %v, want NULL", rows[0]["command"], rows[1]["command"])
	}
	for _, key := range []string{"delete #1", "export #2"} {
		if c, has := step(rows[2], key); c != nil || !has {
			t.Errorf("JOBCMD: red - none, the pgAgent step %s's command is %v (kept: %v), want NULL", key, c, has)
		}
	}
	for i, n := range map[int]int{0: 1, 2: 2} {
		s, _ := rows[i]["script"].(string)
		if strings.Contains(s, plant) || strings.Count(s, "-- "+JobCommandNotStoredNone+"\n") != n {
			t.Errorf("JOBCMD: red - none, %v's script, want no command and the words %d time(s):\n%s", rows[i]["scheduler"], n, s)
		}
	}
	for _, mode := range []string{"normalized", "none"} {
		rows := mk()
		applyJobTextPolicy(rows, mode)
		for i, r := range rows {
			if want := mk()[i]["command_exclusions"]; !reflect.DeepEqual(r["command_exclusions"], want) {
				t.Errorf("JOBCMD: red - %s, row %d's command exclusions %v, want %v as matched before the cut", mode, i+1, r["command_exclusions"], want)
			}
		}
	}
}

// TestJobCommandCutAfterTheMatchReadsTheSource: RunOnce matches a job's command against the command exclusions as
// read and only then cuts it by the setting: matchJobCommands, then applyJobTextPolicy. It reads the source text, not
// the code's run: a comment holding the same words would pass it (RunOnce needs a live server and a repository).
func TestJobCommandCutAfterTheMatchReadsTheSource(t *testing.T) {
	b, err := os.ReadFile("collect.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	match, cut := strings.Index(src, "matchJobCommands(rows, ex)"), strings.Index(src, "applyJobTextPolicy(rows, in.QueryText)")
	if match < 0 || cut < match {
		t.Errorf("JOBCMD: red - RunOnce's order: the match at %d, the cut at %d (want the cut, after the match)", match, cut)
	}
}
