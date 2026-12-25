package collect

import "testing"

// TestJobTextSettingMark: each pg_cron and pgAgent job row leaves the collector with the query_text setting its read
// stored the command under (text_setting, for job_versions: what the version track and the diff grid compare by),
// under every setting - an empty or unknown one is full, as the policy reads it; a run row and another collector's row
// carry none.
func TestJobTextSettingMark(t *testing.T) {
	for _, c := range []struct{ mode, want string }{{"full", "full"}, {"", "full"}, {"normalized", "normalized"}, {"none", "none"}, {"bogus", "full"}} {
		rows := []Row{
			{"kind": "job", "scheduler": "pg_cron", "job_id": int64(1), "command": "SELECT 1"},
			{"kind": "job", "scheduler": "pgagent", "job_id": int64(2), "definition": map[string]any{"steps": map[string]any{}}},
			{"kind": "run", "scheduler": "pg_cron", "job_id": int64(1), "run_id": int64(9), "command": "SELECT 1"},
			{"kind": "job", "command": "SET work_mem"},
		}
		applyJobTextPolicy(rows, c.mode)
		if rows[0]["text_setting"] != c.want || rows[1]["text_setting"] != c.want {
			t.Errorf("JOBSETTING: red - under %q the job rows carry %v and %v, want %q", c.mode, rows[0]["text_setting"], rows[1]["text_setting"], c.want)
		}
		_, run := rows[2]["text_setting"]
		_, other := rows[3]["text_setting"]
		if run || other {
			t.Errorf("JOBSETTING: red - under %q a run row (%v) or another collector's row (%v) carries a setting", c.mode, run, other)
		}
		if JobTextSetting(c.mode) != c.want {
			t.Errorf("JOBSETTING: red - JobTextSetting(%q) = %q, want %q", c.mode, JobTextSetting(c.mode), c.want)
		}
	}
}
