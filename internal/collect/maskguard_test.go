package collect

import (
	"fmt"
	"strings"
	"testing"
)

// TestMaskSQLFitsItsReads: maskSQL's text holds no percent sign - the DDL log's and pg_cron's reads pass their SQL
// through a format string, where a '%' is read as a verb (a LIKE '=%' in the mask broke the DDL log's read,
// 'syntax error at or near "("') - and no two dollar signs side by side (a read may stand inside a dollar-quoted
// body). The DDL log's read and pg_cron's two reads, formatted as their callers format them, hold no format error.
func TestMaskSQLFitsItsReads(t *testing.T) {
	m := maskSQL("x")
	if strings.Contains(m, "%") {
		i := strings.Index(m, "%")
		t.Errorf("MASKSQL: red - a percent sign at %d: %q", i, m[max(0, i-40):min(len(m), i+20)])
	}
	if strings.Contains(m, "$$") {
		t.Errorf("MASKSQL: red - two dollar signs side by side")
	}
	for name, q := range map[string]string{
		"the DDL log":          fmt.Sprintf(schemaDDLReadSQLFor(maskSQL), "public.pgvigil_ddl_log", 100),
		"cron.job":             fmt.Sprintf(cronJobsSQLFor(maskSQL), "j.jobname"),
		"cron.job_run_details": cronRunsSQLFor(maskSQL),
	} {
		if strings.Contains(q, "%!") {
			t.Errorf("MASKSQL %s: red - a format error in the read: %q", name, q[strings.Index(q, "%!"):min(len(q), strings.Index(q, "%!")+40)])
		}
	}
}
