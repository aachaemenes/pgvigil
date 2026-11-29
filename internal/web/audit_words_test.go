package web

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestMayAuditNamesNoConnection: when the audit login's read fails, mayAudit's words - which the SQL Server plan pages
// carry to every signed-in user (planReadOff's fetch_off) and the other runs' answers carry to their callers - name no
// login, database, address or host; the cause is in serve's log alone, and the words still end their sentence the way
// planReadOff swaps ('nothing was run').
func TestMayAuditNamesNoConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close() // a closed port: the connect is refused at once
	cfg, err := pgxpool.ParseConfig("host=localhost port=" + port + " user=pgvl_audit_login dbname=pgvl_repo_db connect_timeout=2 sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.MinConns = 0
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var logged bytes.Buffer
	s := &Server{log: slog.New(slog.NewTextHandler(&logged, nil)), actions: &Actions{audit: pool}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = s.mayAudit(ctx)
	if err == nil {
		t.Fatal("mayAudit on a refused connection: nil, want the audit's refusal")
	}
	for _, w := range []string{"pgvl_audit_login", "pgvl_repo_db", "localhost", port} {
		if strings.Contains(err.Error(), w) {
			t.Errorf("mayAudit's words name %q: %q - a page shows them to every viewer, the cause belongs in serve's log", w, err.Error())
		}
	}
	if !strings.HasSuffix(err.Error(), "nothing was run") {
		t.Errorf("mayAudit's words %q do not end in 'nothing was run', which planReadOff swaps for 'no plan is read'", err.Error())
	}
	if !strings.Contains(logged.String(), "pgvl_repo_db") {
		t.Errorf("serve's log holds no cause of the failed read: %q", logged.String())
	}
}
