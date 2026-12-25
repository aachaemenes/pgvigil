package web

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestPolicyPartReadsTheStore (PGVIGIL_REPO_DSN): a serve whose file names no instance (a host that only serves the UI)
// states each instance's query_text and mask_settings as the store records them, and 'not known' where no row records
// them - never the defaults full and on in place of the collector's settings.
func TestPolicyPartReadsTheStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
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
	id, err := r.EnsureInstance(ctx, "policy-part-"+time.Now().UTC().Format("150405.000"), "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id) }()
	s := &Server{pool: pool} // no plans configuration: the serve's file names no instance
	read := func() (qt, ms string) {
		p := s.policyPart(id)
		if err := pool.QueryRow(ctx, p.sql, p.args...).Scan(&qt, &ms); err != nil {
			t.Fatalf("POLICYPART: the part's statement: %v", err)
		}
		return qt, ms
	}
	if qt, ms := read(); qt != "not known" || ms != "not known" {
		t.Errorf("POLICYPART: red - with no recorded settings the part reads query_text %q and mask_settings %q, want 'not known' and 'not known'", qt, ms)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by)
	       VALUES ($1, 'normalized', 'off', 'collector')`, id); err != nil {
		t.Fatalf("POLICYPART: the recorded settings: %v", err)
	}
	if qt, ms := read(); qt != "normalized" || ms != "off" {
		t.Errorf("POLICYPART: red - with normalized and off recorded the part reads %q and %q", qt, ms)
	}
}
