package dbadash

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
)

// A strict (TDS 8) connect to one SQL Server, made twice in the same seconds: without the read's dialer, as the read
// opened before it had one (sql.Open("sqlserver", ...) and db.Conn - the driver's own dialer), and with it (the
// connector the read builds, readDialer on it). Each connect's own error is printed whole, the driver's text as it
// stands (the test's own string, written by the job: no password of a site). The row fails only where the two differ
// in kind - the open without the dialer connects and the one with it does not: that is the dialer's fault. Both
// failing the same way is the server's or the rig's, read from the lines. PGVIGIL_MSSQL_STRICT_DSN names the string;
// skipped without it.
func TestReadStrictWithAndWithoutTheDialerLive(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_MSSQL_STRICT_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_MSSQL_STRICT_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// without the dialer: the read's open before it had one
	without := func() error {
		c, cc := context.WithTimeout(ctx, ReadTimeout)
		defer cc()
		db, err := sql.Open("sqlserver", withAppName(dsn))
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		db.SetMaxOpenConns(1)
		conn, err := db.Conn(c)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	// with the dialer: the connector the read builds
	with := func() error {
		c, cc := context.WithTimeout(ctx, ReadTimeout)
		defer cc()
		p, err := msdsn.Parse(withAppName(dsn))
		if err != nil {
			return err
		}
		until, _ := c.Deadline()
		ka := p.KeepAlive
		if ka == 0 {
			ka = 30 * time.Second
		}
		connector := mssql.NewConnectorConfig(p)
		connector.Dialer = readDialer{until: until, keepAlive: ka}
		db := sql.OpenDB(connector)
		defer func() { _ = db.Close() }()
		db.SetMaxOpenConns(1)
		conn, err := db.Conn(c)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	show := func(err error) string {
		if err == nil {
			return "connected"
		}
		return err.Error()
	}
	e1 := without()
	t.Logf("STRICT WITHOUT the dialer: %s", show(e1))
	e2 := with()
	t.Logf("STRICT WITH the dialer: %s", show(e2))
	_, e3 := Read(ctx, dsn)
	t.Logf("STRICT the read's words: %s", show(e3))
	if e1 == nil && e2 != nil {
		t.Errorf("strict connects without the dialer and not with it: %s", show(e2))
	}
}
