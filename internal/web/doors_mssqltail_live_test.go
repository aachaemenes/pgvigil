package web

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// The live reply of Admin > Instances' connection test for a SQL Server key=value string whose password was written
// with a ';' as it is, its tail giving database= or user id= again with a mark of the row's own, against a real SQL
// Server (PGVIGIL_MSSQL_TEST_DSN, whose login and password the row writes; skipped without it): the answer the page
// shows holds the key-twice words and not the mark.
func TestServeSQLServerTailsLive(t *testing.T) {
	msDSN := os.Getenv("PGVIGIL_MSSQL_TEST_DSN")
	if msDSN == "" {
		t.Skip("PGVIGIL_MSSQL_TEST_DSN not set")
	}
	cfg, err := msdsn.Parse(msDSN)
	if err != nil {
		t.Fatal("PGVIGIL_MSSQL_TEST_DSN does not parse")
	}
	if strings.ContainsAny(cfg.User+cfg.Password, `;"`) {
		t.Fatal("PGVIGIL_MSSQL_TEST_DSN: the row writes its login and password as they are: a ';' or a '\"' in them is not taken")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	base := fmt.Sprintf("server=%s;port=%d;TrustServerCertificate=true", cfg.Host, cfg.Port)
	for _, c := range []struct{ label, dsn, mark, key string }{
		{"a database in the password's tail", base + ";user id=" + cfg.User + ";database=master;password=" + cfg.Password + ";database=W0db" + key, "W0db" + key, "database"},
		{"a user in the password's tail", base + ";user id=" + cfg.User + ";password=" + cfg.Password + ";user id=W0us" + key, "W0us" + key, "user id"},
	} {
		ok, detail := testConnection(ctx, config.EngineSQLServer, c.dsn)
		t.Logf("%s: the connection test's reply (ok %v): %q", c.label, ok, detail)
		if ok {
			t.Errorf("%s: the connection test connected", c.label)
		}
		if strings.Contains(strings.ToLower(detail), strings.ToLower(c.mark)) {
			t.Errorf("%s: the reply holds the password's tail %s: %q", c.label, c.mark, detail)
		}
		if words := "gives the key " + c.key + " twice"; !strings.Contains(detail, words) {
			t.Errorf("%s: %q does not give the words %q", c.label, detail, words)
		}
	}
}
