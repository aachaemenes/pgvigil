package repo

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestOlderWriterRefused: the repository's refusal, wrapped or not, and nothing that only looks like it.
func TestOlderWriterRefused(t *testing.T) {
	words := "a pgvigil collector older than this repository may not write to it (the repository's newest migration is x, the collector's is y)"
	refusal := &pgconn.PgError{Code: "P0001", Message: words}
	for _, c := range []struct {
		label string
		err   error
		want  bool
	}{
		{"the refusal", refusal, true},
		{"wrapped", fmt.Errorf("ensure_instance x: %w", refusal), true},
		{"none", nil, false},
		{"another code with its words", &pgconn.PgError{Code: "XX000", Message: words}, false},
		{"another exception", &pgconn.PgError{Code: "P0001", Message: "already stored as engine sqlserver"}, false},
		{"its words, no server error", errors.New(words), false},
	} {
		if got := OlderWriterRefused(c.err); got != c.want {
			t.Errorf("%s: %v; want %v", c.label, got, c.want)
		}
	}
}

// TestImportCall: the two imports that carry a server's text through serve name this binary's newest migration, every
// other import is the call it always was.
func TestImportCall(t *testing.T) {
	latest, err := LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	for _, c := range []struct {
		collection, sql string
		args            []any
	}{
		{"activity", `SELECT pgvigil.import_activity($1, $2, $3::jsonb)`, []any{7, at, "[]"}},
		{"plans", `SELECT pgvigil.import_plans($1, $2, $3::jsonb, $4::text)`, []any{7, at, "[]", latest}},
		{"actions_log", `SELECT pgvigil.import_actions_log($1, $2, $3::jsonb, $4::text)`, []any{7, at, "[]", latest}},
	} {
		sql, args, err := ImportCall(c.collection, 7, at, "[]")
		if err != nil || sql != c.sql || fmt.Sprint(args) != fmt.Sprint(c.args) {
			t.Errorf("%s: %q %v, %v; want %q %v", c.collection, sql, args, err, c.sql, c.args)
		}
	}
}
