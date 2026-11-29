package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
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
	_ = ln.Close() // a closed port: the connect is refused at once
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

// refusedAuditPool is an audit pool on a closed local port under a made-up login and database, with the port's text.
func refusedAuditPool(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()
	cfg, err := pgxpool.ParseConfig("host=localhost port=" + port + " user=pgvl_audit_login dbname=pgvl_repo_db connect_timeout=2 sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.MinConns = 0
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, port
}

// TestAuditRunNamesNoConnection: when a run's audit row cannot be written, auditRun's words - which every caller puts
// into its answer (the plan read, the Community tools runs and their help, a custom report's run, a refused run, the
// histogram) - name no login, database, address or host; the cause is in serve's log alone. The refused run's answer
// is read whole as one road's end.
func TestAuditRunNamesNoConnection(t *testing.T) {
	pool, port := refusedAuditPool(t)
	var logged bytes.Buffer
	s := &Server{log: slog.New(slog.NewTextHandler(&logged, nil)), actions: &Actions{audit: pool}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.auditRun(ctx, map[string]any{"op": "custom_report_run", "outcome": "ok"})
	if err == nil {
		t.Fatal("auditRun on a refused connection: nil, want its failure")
	}
	names := []string{"pgvl_audit_login", "pgvl_repo_db", "localhost", port}
	for _, w := range names {
		if strings.Contains(err.Error(), w) {
			t.Errorf("auditRun's words name %q: %q - every caller answers with them, the cause belongs in serve's log", w, err.Error())
		}
	}
	if !strings.Contains(logged.String(), "pgvl_repo_db") {
		t.Errorf("serve's log holds no cause of the failed write: %q", logged.String())
	}
	rec := httptest.NewRecorder()
	s.refuseRunStatus(rec, httptest.NewRequest(http.MethodPost, "/api/customreports/run", nil), map[string]any{"op": "custom_report_run"}, errors.New("a refused value"), http.StatusBadRequest)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("a refusal whose audit row was not written: status %d, want 500", rec.Code)
	}
	for _, w := range names {
		if strings.Contains(rec.Body.String(), w) {
			t.Errorf("a refused run's answer names %q: %s", w, rec.Body.String())
		}
	}
}
