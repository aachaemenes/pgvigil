package web

import (
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestMessageDetailReadUnderEverySetting: a server message kind's detail (logparse.DetailIsMessage) stored while its
// instance stood under full is the line as the server wrote it with its DETAIL, HINT and CONTEXT lines - a relation, a
// role, a database, an archive command in it. Read while the instance stands under normalized or none, the reply shows
// what the capture stores there (the road, collect's roadText): the form of the detail's first line when a listed
// sentence takes it whole, else no detail - never a DETAIL, HINT or CONTEXT line, never the typed name. Under full the
// detail as stored. One case per class whose stored detail can carry a client's or an application's text.
func TestMessageDetailReadUnderEverySetting(t *testing.T) {
	cases := []struct {
		class, kind, detail string
		typed               []string
	}{
		{"vacuum_skipped", "vacuum_skipped", `skipping vacuum of "salaries_2026" --- lock not available`, []string{"salaries_2026"}},
		{"connection_limit, a role's", "connection_limit", `too many connections for role "ann.lee"`, []string{"ann.lee"}},
		{"connection_limit, a database's", "connection_limit", `too many connections for database "payroll"`, []string{"payroll"}},
		{"wraparound", "wraparound", "database \"payroll\" must be vacuumed within 9000000 transactions\n" +
			"HINT: To avoid a database shutdown, execute a database-wide VACUUM in that database.", []string{"payroll"}},
		{"autovacuum_cancel", "autovacuum_cancel", "canceling autovacuum task\n" +
			`CONTEXT: automatic vacuum of table "payroll.public.salaries"`, []string{"payroll", "salaries"}},
		{"archive_failed", "archive_failed", "archive command failed with exit code 1\n" +
			"DETAIL: The failed archive command was: cp pg_wal/000000010000000000000001 /mnt/acme-payroll/wal/000000010000000000000001",
			[]string{"acme-payroll", "cp pg_wal"}},
		{"corruption", "corruption", "invalid page in block 7 of relation base/16384/16385\n" +
			`CONTEXT: while scanning block 7 of relation "public.salaries"`, []string{"salaries"}},
	}
	for _, c := range cases {
		first, _, _ := strings.Cut(c.detail, "\n")
		var want any
		// stored under full it carries no road mark: read with no writer at hand (TestRoadMarkAtRead)
		if f, ok := logparse.RoadFormUnchecked(first); ok {
			want = f
		}
		for _, pol := range []string{"full", "normalized", "none"} {
			tr := &textRule{byID: map[int]string{1: pol}, engineOf: map[int]string{}, def: pol}
			got := tr.row(1, []string{"logdetail", "logkind"}, []any{c.detail, c.kind})[0]
			if pol == "full" {
				if got != c.detail {
					t.Errorf("MSGDETAIL: red - %s under full: %q, want the detail as stored", c.class, got)
				}
				continue
			}
			s, _ := got.(string)
			for _, w := range c.typed {
				if strings.Contains(s, w) {
					t.Errorf("MSGDETAIL: red - %s stored under full, read under %s: carries %q: %q", c.class, pol, w, s)
				}
			}
			if got != want {
				t.Errorf("MSGDETAIL: red - %s stored under full, read under %s: %q, want the capture's %v", c.class, pol, got, want)
			}
		}
	}
}
