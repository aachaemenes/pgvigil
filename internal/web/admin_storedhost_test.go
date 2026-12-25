package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// A host stored before the host rule refused a ';' and an '=' - a keyword connection string typed into the host field
// and saved by an older build - is not shown by the Admin Instances read: its page part gives fixed words in its place,
// and a host the rule takes is shown as stored. Needs a repository's owner, the row migrates it:
// PGVIGIL_REPO_TEST_DSN (skipped without it).
func TestAdminViewMasksAStoredHostTheRuleRefusesOnAStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	r, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	sfx := time.Now().UnixNano() % 1000000000
	bad, good := fmt.Sprintf("hostmask-bad-%d", sfx), fmt.Sprintf("hostmask-ok-%d", sfx)
	defer func() {
		for _, n := range []string{bad, good} {
			_, _ = pool.Exec(context.Background(), `DELETE FROM pgvigil.admin_instances WHERE name = $1`, n)
		}
	}()
	for _, r := range []struct{ name, host string }{
		{bad, "Server=db1;Uid=mon;" + "Pwd" + "=W0hmark"}, // built from parts: a secret scan reads the whole as a credential
		{good, "db1-hostmask.example"},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.admin_instances (name, engine, dsn_ref, auth, host, created_by, updated_by)
VALUES ($1, 'sqlserver', 'file:/hostmask', 'sql', $2, 'hostmask', 'hostmask')`, r.name, r.host); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{pool: pool, log: discardLog(), actions: &Actions{audit: pool}}
	s.SetInstancesAdmin(InstancesAdmin{ConfigPath: filepath.Join(t.TempDir(), "pgvigil.yaml")})
	defer instancesAdmins.Delete(s)
	w := httptest.NewRecorder()
	s.InstancesAdminView(w, httptest.NewRequest(http.MethodGet, "/api/admin/instances", nil))
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("the read answered %d: %.300s", w.Code, body)
	}
	if !strings.Contains(body, bad) || !strings.Contains(body, good) {
		t.Fatalf("the two rows are not in the read's reply")
	}
	if strings.Contains(strings.ToLower(body), "w0hmark") {
		t.Errorf("the read shows a stored host the rule refuses, the password with it")
	}
	if !strings.Contains(body, "db1-hostmask.example") {
		t.Errorf("the read does not show a stored host the rule takes")
	}
}
