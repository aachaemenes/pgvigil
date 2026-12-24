package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestExportTextPolicySource (PGVIGIL_REPO_DSN, migrated here; skipped without it): the export's policy source, read as
// serve's doors read it. A page instance (Admin > Instances) set to none and left out by MergeNotes - whether disabled
// or enabled with a refused field (bad tag) - keeps none in the export under a file whose root is full, so its history
// stays withheld as on the pages (pageDoors). A login that cannot read
// the page's list gives none to every instance the file does not name, said in one line. The exporter role's right to
// the two functions the list is read through is logged (the review's could-not-verify (3)).
func TestExportTextPolicySource(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	r.Close()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	var inv, set bool
	if err := pool.QueryRow(ctx, `SELECT has_function_privilege('pgvigil_exporter', 'pgvigil.admin_inventory()', 'EXECUTE'),
		has_function_privilege('pgvigil_exporter', 'pgvigil.admin_instance_settings()', 'EXECUTE')`).Scan(&inv, &set); err != nil {
		t.Fatal(err)
	}
	t.Logf("EXPORTPOLICY: pgvigil_exporter may execute admin_inventory() %v, admin_instance_settings() %v", inv, set)

	sfx := time.Now().UnixNano() % 1000000000
	name, name2, user := fmt.Sprintf("pgv-t-expol-%d", sfx), fmt.Sprintf("pgv-t-expol-ref-%d", sfx), fmt.Sprintf("pgv-t-expol-user-%d", sfx)
	exec(`DROP ROLE IF EXISTS pgv_t_expol`)
	exec(`DROP ROLE IF EXISTS pgv_t_expol_none`)
	exec(`CREATE ROLE pgv_t_expol LOGIN PASSWORD 'pgv_t_expol' IN ROLE pgvigil_exporter`)
	exec(`CREATE ROLE pgv_t_expol_none LOGIN PASSWORD 'pgv_t_expol_none'`)
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_, _ = pool.Exec(c, `DELETE FROM pgvigil.admin_instances WHERE name = ANY($1)`, []string{name, name2})
		_, _ = pool.Exec(c, `DROP ROLE IF EXISTS pgv_t_expol`)
		_, _ = pool.Exec(c, `DROP ROLE IF EXISTS pgv_t_expol_none`)
	}()
	exec(`INSERT INTO pgvigil.admin_instances (name, engine, dsn_ref, auth, host, created_by, updated_by, disabled, settings)
	      VALUES ($1, 'postgres', 'file:/nonexistent/expol', 'password', '192.0.2.8', $2, $2, true, '{"query_text": "none"}'::jsonb)`, name, user)
	// enabled row that MergeNotes refuses (bad tag: admin_instances.tags has no CHECK constraint, ParseTag rejects empty value)
	exec(`INSERT INTO pgvigil.admin_instances (name, engine, dsn_ref, auth, host, created_by, updated_by, disabled, tags, settings)
	      VALUES ($1, 'postgres', 'file:/nonexistent/expol', 'password', '192.0.2.8', $2, $2, false, ARRAY['bad:'], '{"query_text": "none"}'::jsonb)`, name2, user)
	cc := pool.Config().ConnConfig
	login := func(role string) string {
		return fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", cc.Host, cc.Port, role, role, cc.Database)
	}
	cfg := &config.Config{QueryText: "full"}

	var errw bytes.Buffer
	policy := exportTextPolicy(ctx, cfg, login("pgv_t_expol"), &errw)
	if got := policy(name); got != "none" {
		t.Errorf("EXPORTPOLICY: red - a disabled page instance set to none reads %q in the export, want none (its own setting, as the pages read it)", got)
	}
	if got := policy(name2); got != "none" {
		t.Errorf("EXPORTPOLICY: red - an enabled refused page instance set to none reads %q in the export, want none (its own setting, as the pages read it)", got)
	}
	if errw.Len() != 0 {
		t.Errorf("EXPORTPOLICY: the exporter's read of the page's list said: %s", errw.String())
	}

	errw.Reset()
	policy = exportTextPolicy(ctx, cfg, login("pgv_t_expol_none"), &errw)
	if got := policy(name); got != "none" {
		t.Errorf("EXPORTPOLICY: red - with the page's list unreadable an instance the file does not name reads %q, want none", got)
	}
	if !strings.Contains(errw.String(), "could not be read") {
		t.Errorf("EXPORTPOLICY: red - with the page's list unreadable no line said so: %q", errw.String())
	}
}
