package collect

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// The Performance Insights read takes whichever RDS instance aws.db_instance names, and
// a SQL Server instance named there would bring its T-SQL statements in as kind 'sql' rows - text the v0.3
// normalizer reads as PostgreSQL's. The describe answer's engine is the door: an instance whose engine is not
// PostgreSQL (postgres, aurora-postgresql) is refused before any Performance Insights call, with words that name it;
// a PostgreSQL one is read as before.
func TestPIRefusesAnInstanceNotPostgreSQL(t *testing.T) {
	api := newRecordedPI(t, true)
	api.db.Engine = aws.String("sqlserver-se")
	now := piRecordedNow(t, api)
	api.floor = now.Add(-7 * 24 * 3600 * 1e9)
	rows, err := piRows(context.Background(), api, "k", "proof-pi-1", now, piOpts{wantText: true})
	if err == nil || !strings.Contains(err.Error(), "sqlserver-se") {
		t.Errorf("a SQL Server instance named by aws.db_instance: the error is %v, want one naming its engine", err)
	}
	if len(api.rmCalls) != 0 || len(rowsOfKind(rows, "sql")) != 0 {
		t.Errorf("a SQL Server instance: %d Performance Insights call(s) and %d statement row(s), want none", len(api.rmCalls), len(rowsOfKind(rows, "sql")))
	}
	pg := newRecordedPI(t, true)
	pg.db.Engine = aws.String("aurora-postgresql")
	now = piRecordedNow(t, pg)
	pg.floor = now.Add(-7 * 24 * 3600 * 1e9)
	if _, err := piRows(context.Background(), pg, "k", "proof-pi-1", now, piOpts{wantText: true}); err != nil {
		t.Errorf("an Aurora PostgreSQL instance was refused: %v", err)
	}
}
