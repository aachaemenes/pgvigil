package collect

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestServerlogAnchorNameImports (PGVIGIL_REPO_DSN names a throwaway repository; skipped without it): a failed
// login whose database name holds a whole prefix anchor and an '@', read from the server's own file under full,
// imports through import_serverlog - the cursor's import is not stopped by a NUL the store's jsonb cast refuses -
// and the stored row holds the name whole.
func TestServerlogAnchorNameImports(t *testing.T) {
	red := func(f string, a ...any) { t.Helper(); t.Errorf("PSEDGE: red - "+f, a...) }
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
	const line = `2026-12-16 10:00:00 UTC [4201]: user=app,db=d:[1]:FATAL:  e@f FATAL:  password authentication failed for user "app"`
	rows := viaPrefix(t, "%t [%p]: user=%u,db=%d ", line, nil, "full")
	name := "anchor-name-" + time.Now().UTC().Format("150405.000")
	id, err := r.EnsureInstance(ctx, name, "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Import(ctx, id, "serverlog", time.Now().UTC(), rows); err != nil {
		red("import_serverlog of a failed login whose database holds an anchor: %v", err)
		return
	}
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	var n int
	var db string
	if err := c.QueryRow(ctx, `SELECT count(*), coalesce(min(datname), '') FROM pgvigil.log_events WHERE instance_id = $1`, id).Scan(&n, &db); err != nil {
		t.Fatal(err)
	}
	if n != 1 || db != "d:[1]:FATAL:  e@f" {
		red("the store holds %d rows, database %q, want 1 row on %q", n, db, "d:[1]:FATAL:  e@f")
	}
}
