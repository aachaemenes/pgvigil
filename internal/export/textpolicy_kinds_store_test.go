package export

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestExportWithheldColumnKinds (PGVIGIL_REPO_DSN, migrated here; skipped without it): every column the text rule can
// withhold (a statement or any other text: roleStmt, roleText) is text or JSON on the migrated store - a text column
// (text, character varying, character) or a json or jsonb one - so its withheld words leave in its own form
// (exportCell). An array or another type would leave the words as a list of one null or as plain words in a JSON
// column's place: the rule must learn that form before such a column is carried.
func TestExportWithheldColumnKinds(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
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
	rs, err := Resolve(ctx, pool, Options{Carry: []string{CarryText, CarryAudit}})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, x := range rs {
		for _, c := range x.Columns {
			role := textRole(x.Name, c.Name, x.Text)
			if role != roleStmt && role != roleText {
				continue
			}
			n++
			typ := c.Type
			if i := strings.IndexByte(typ, '('); i > 0 && strings.HasSuffix(typ, ")") {
				typ = typ[:i] // character varying(20): the type without its modifier (an array keeps its [] and fails)
			}
			switch typ {
			case "text", "json", "jsonb", "character varying", "character":
			default:
				t.Errorf("EXPORTKIND: red - %s.%s can be withheld and is %s, neither text nor JSON: its words would not leave in its own form", x.Name, c.Name, c.Type)
			}
		}
	}
	if n < 40 {
		t.Errorf("EXPORTKIND: only %d withheld columns read on the store: the read is wrong", n)
	}
	t.Logf("EXPORTKIND: %d withheld columns read, kinds checked", n)
}
