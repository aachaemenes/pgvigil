package repo

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/jackc/pgx/v5"
)

// TestLogMessageShapeTwinOnAStore (PGVIGIL_REPO_DSN, migrated here; skipped without it): the message shape's two makers
// give one shape - logparse.MessageShape, which the collectors store, and pgvigil.log_message_shape, which the log
// groups read for an event stored before 0079 - on the paired runs' cases and on F5's unclosed quote (design 5: an
// unclosed quote masks to the end of the message, in Go and in the SQL twin). Each maker is read against the same
// want, so a maker that lacks the rule goes red on its own lines. The unclosed cases are logparse's
// shapeUnclosedCases, copied.
func TestLogMessageShapeTwinOnAStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	r, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	e, nb := string(rune(0xe9)), string(rune(0xa0))
	cases := []struct{ in, want string }{
		// the paired runs and the other rules, as before
		{`relation "orders_typo" does not exist`, `relation "..." does not exist`},
		{`relation "nosuch_a" does not exist at character 15`, `relation "..." does not exist`},
		{`invalid input syntax for type integer: 'x''y'`, `invalid input syntax for type integer: '...'`},
		{`process 2001 still waiting for ExclusiveLock on tuple (0,5) of relation 16384 of database 5 after 1000.071 ms`,
			`process ... still waiting for ExclusiveLock on tuple (...) of relation ... of database ... after ... ms`},
		{"  two\t spaces  ", `two spaces`},
		{`column "x" of relation "y" does not exist`, `column "..." does not exist`},
		{`malformed array literal: "{"secret1","secret2"}"`, `malformed array literal: "..."`},
		{"caf" + e + " 1" + nb + "x", "caf" + e + " ..." + nb + "x"},
		// F5: an unclosed quote
		{`invalid input syntax for type integer: "abc`, `invalid input syntax for type integer: "...`},
		{`role "ann.lee@example.com does not exist`, `role "...`},
		{`unterminated quoted string at or near "'ann.lee"`, `unterminated quoted string at or near "..."`},
		{`value 'abc`, `value '...`},
		{`don't do that`, `don'...`},
		{"first line \"abc\nsecond \"x\" line", `first line "...`},
		{"line one \"a\" ok\nline two \"b", `line one "..." ok line two "...`},
		{`quote 'x' then "y`, `quote '...' then "...`},
		{`a "b" c 'd`, `a "..." c '...`},
		{`token 5 "x`, `token ... "...`},
	}
	for _, c := range cases {
		var sql string
		if err := conn.QueryRow(ctx, `SELECT pgvigil.log_message_shape($1)`, c.in).Scan(&sql); err != nil {
			t.Fatalf("SHAPETWIN: the SQL twin on %q: %v", c.in, err)
		}
		if sql != c.want {
			t.Errorf("SHAPETWIN: red - the SQL twin on %q = %q, want %q", c.in, sql, c.want)
		}
		if g := logparse.MessageShape(c.in); g != c.want {
			t.Errorf("SHAPETWIN: red - MessageShape on %q = %q, want %q", c.in, g, c.want)
		}
	}
}
