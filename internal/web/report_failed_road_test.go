package web

import (
	"strings"
	"testing"
)

// TestReportFailedLoginsCarryTheRoadMark: the Failed logins report reads a PostgreSQL failed login's detail by the
// log events' read rule, so it carries the row's road_stored mark ("@logroad") as every other log event reader does;
// the Detail also carries the row's writer (level, pid, session), and the grouped forms the mark of every row of the
// group (bool_and), with no writer (a group of many rows has none: it reads fail closed). With no mark every row
// reads as unmarked; no failed-login sentence on the list is bound today, so this row guards the wiring and shows
// no page difference on its own.
func TestReportFailedLoginsCarryTheRoadMark(t *testing.T) {
	if !strings.Contains(repFailedCTE, "l.road_stored") || !strings.Contains(repFailedCTE, "NULL::boolean AS road_stored") {
		t.Errorf("the failed logins' CTE carries no road_stored for both engines")
	}
	for _, want := range []string{`AS "@logroad"`, `AS "@loglevel"`, `AS "@logpid"`, `AS "@logsession"`} {
		if !strings.Contains(sqlRepFailedDetail, want) {
			t.Errorf("the Detail does not select %s", want)
		}
	}
	if g := sqlRepFailedBy("reason"); !strings.Contains(g, `bool_and(coalesce(road_stored, false)) AS "@logroad"`) {
		t.Errorf("the grouped form does not carry the group's mark")
	}
}
