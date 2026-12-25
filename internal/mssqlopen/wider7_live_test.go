package mssqlopen

import (
	"context"
	"os"
	"testing"
	"time"
)

// On a real SQL Server: a connection made under a 1 s context, then 1.5 s of wait, then SELECT 1 on that same
// connection. The connect's deadline the hold put on the driver's connection must be gone once the connect returned;
// a deadline still standing fails the query with the network's timeout.
func TestLiveQueryAfterTheConnectsDeadline(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_MSSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_MSSQL_TEST_DSN not set: no SQL Server for the live row")
	}
	db, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	conn, err := db.Conn(ctx)
	cancel()
	if err != nil {
		t.Fatalf("the connect under a 1 s context: %v (the row needs a connect that ends inside its second)", err)
	}
	defer func() { _ = conn.Close() }()
	time.Sleep(1500 * time.Millisecond)
	var one int
	if err := conn.QueryRowContext(context.Background(), "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Errorf("SELECT 1 on the same connection 1.5 s after its connect's deadline: %d, %v", one, err)
	}
}
