package mssql

import (
	"os"
	"strings"
	"testing"
)

// TestJobTextSettingMarkWhereReadReadsTheSource: SQL Server's jobs read marks each job row with the query_text setting
// its steps' commands were kept under (collect.JobTextSetting of Info.QueryText), for import_mssql_jobs to hand to the
// version track, before the rows leave RunFrom. It reads the source text, not the code's run: a comment holding the
// same words would pass it (RunFrom needs a live server).
func TestJobTextSettingMarkWhereReadReadsTheSource(t *testing.T) {
	b, err := os.ReadFile("jobs.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	mark, out := strings.Index(src, `j["text_setting"] = collect.JobTextSetting(info.QueryText)`), strings.Index(src, "rows = append(rows, steps...)")
	if mark < 0 || out < mark {
		t.Errorf("JOBSETTING: red - RunFrom marks the job rows at %d, the rows leave at %d: want the mark first", mark, out)
	}
}
