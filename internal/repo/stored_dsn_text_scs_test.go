package repo

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// On a database whose standard_conforming_strings is off, a backslash in an ordinary string literal is an escape: the
// sixth arm's '\(' would open a group the pattern never closes, and the eighth's words, which open with '\1', would
// open with a control character. Migrate runs each file in a transaction of its own; the file sets the setting for its
// own transaction, so it reads its literals as written there too. The row sets the setting off in a transaction before
// the file, as such a database's session would, and wants each arm's rewrite as it is under the setting on.
func TestStoredDSNTextUnderNonStandardStrings(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		storedDSNSkip(t, "PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
	r, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	id, err := r.EnsureInstance(ctx, "storeddsnscs-"+key, "postgres", "16", 160000, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	})
	places := []struct{ collection, stored, want string }{
		// the sixth arm (its pattern holds '\(SQLSTATE ')
		{"schema", "schema:postgres: connect: failed to connect to `user=u database=app`: /var/run/postgresql/.s.PGSQL.5432 (/var/run/postgresql): server error: FATAL: invalid value for parameter \"client_min_messages\": \"Ws6mark\" (SQLSTATE 22023)", "schema:postgres: connect: " + storedDSNNameWords},
		// the eighth arm (its words open with '\1', the ': ' its cut matched)
		{"roles", "roles: connect: provider Ws8mark not found", "roles: connect: " + storedDSNProviderWords},
	}
	at := time.Now().UTC()
	for _, p := range places {
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.collection_log (instance_id, collection, snapshot_at, duration_ms, status, note)
VALUES ($1, $2, $3, 1, 'error', $4)`, id, p.collection, at, p.stored); err != nil {
			t.Fatal(err)
		}
	}
	body, err := migrations.ReadFile("sql/" + storedDSNTextFile)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// the rewrite is read inside the transaction and rolled back: the shared store's other rows are not touched
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SET LOCAL standard_conforming_strings = off`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(body)); err != nil {
		t.Fatalf("the file under standard_conforming_strings off: %v", err)
	}
	for _, p := range places {
		var got string
		if err := tx.QueryRow(ctx, `SELECT note FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = $2`, id, p.collection).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != p.want {
			t.Errorf("%s under standard_conforming_strings off:\n got %q\nwant %q", p.collection, got, p.want)
		}
	}
}
