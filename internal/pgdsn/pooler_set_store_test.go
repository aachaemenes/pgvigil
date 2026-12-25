package pgdsn

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// A keyword string through PgBouncer whose password's tail names a setting PgBouncer tracks from a client's startup
// packet (DateStyle) with a value the server refuses: PgBouncer takes the setting, answers the client's login itself,
// and sets the value on a server connection when it links one for the client's first query; the server refuses it
// there. What pgvigil then holds - the connect's error and the first query's error - must hold no part of the value
// (Tq4mark). A tail naming a setting PgBouncer does not track (lc_monetary) is refused by PgBouncer at the login, in
// pgvigil's words. Each text is logged for the run's grade. PGVIGIL_DSNWORDS_POOLER is host:port of a PgBouncer whose
// database 'app' reaches a server that lets user postgres in; with none set the row skips (no CI step runs a
// PgBouncer: the row runs only where one is set up for it).
func TestPoolerSetRoad(t *testing.T) {
	addr := os.Getenv("PGVIGIL_DSNWORDS_POOLER")
	if addr == "" {
		t.Skip("PGVIGIL_DSNWORDS_POOLER not set")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	base := "host=" + host + " port=" + port + " user=postgres dbname=app sslmode=disable password=Ab3 "
	ctx := context.Background()

	cfg, err := Parse(base+"DateStyle=Tq4mark", "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	conn, err := Connect(ctx, cfg)
	if err != nil {
		t.Logf("tracked setting: the connect: %v", err)
		if strings.Contains(err.Error(), "Tq4mark") {
			t.Errorf("the connect's error holds the value: %q", err.Error())
		}
	} else {
		t.Logf("tracked setting: the connect passed; the DateStyle the pooler reports back: %q", conn.PgConn().ParameterStatus("DateStyle"))
		_, qerr := conn.PgConn().Exec(ctx, "SELECT 1").ReadAll()
		t.Logf("tracked setting: the first query: %v", qerr)
		if qerr != nil && strings.Contains(qerr.Error(), "Tq4mark") {
			t.Errorf("the first query's error holds the value: %q", qerr.Error())
		}
		_ = conn.Close(ctx)
	}

	cfg, err = Parse(base+"lc_monetary=Tq5mark", "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	conn, err = Connect(ctx, cfg)
	if conn != nil {
		_ = conn.Close(ctx)
	}
	t.Logf("untracked setting: the connect: %v", err)
	if err == nil {
		t.Error("untracked setting: the connect passed, want PgBouncer's refusal")
	} else if got, want := err.Error(), config.DSNConnectWords("08P01"); got != want {
		t.Errorf("untracked setting: %q, want the words %q", got, want)
	}
}
