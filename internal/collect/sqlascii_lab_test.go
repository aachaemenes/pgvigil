package collect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestCollectorSQLASCIIText (PGVIGIL_SQLASCII_DSNS: one DSN a lab server with pg_stat_statements preloaded, '|'
// between, each naming dbname=postgres; PGVIGIL_REPO_DSN: a repository; skipped without either): the collector's own
// connect and statements collection against a database in SQL_ASCII, as shipped - no client_encoding named anywhere.
// Two word-holding statements run there, each with a 4-byte character whose first byte is byte 2,048 or byte 16,384 (the
// bound on a word-holding text and the statements read's own cap, both counted in bytes on SQL_ASCII). It logs what
// SHOW client_encoding reads in the collector's session, the collection's outcome with its SQLSTATE, and what the
// repository then holds of the two statements (valid UTF-8 or not, the planted value held or not). Facts, logged; it
// fails only when its setup fails. It uses nothing the v0.3.1 tag lacks, so it runs there too (the 16,384 cut alone).
func TestCollectorSQLASCIIText(t *testing.T) {
	dsns, repoDSN := os.Getenv("PGVIGIL_SQLASCII_DSNS"), os.Getenv("PGVIGIL_REPO_DSN")
	if dsns == "" || repoDSN == "" {
		t.Skip("PGVIGIL_SQLASCII_DSNS or PGVIGIL_REPO_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	r, err := repo.Open(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	rc, err := pgx.Connect(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close(ctx) }()
	const emoji = "\U0001F600"
	// a statement whose bytes put the 4-byte character's first byte at byte cut (1-based)
	stmt := func(tag string, cut int) string {
		head := "ALTER ROLE pgv_sa_r PASSWORD 'Psa" + tag + "secret' VALID UNTIL 'infinity' /* "
		return head + strings.Repeat("x", cut-1-len(head)) + emoji + strings.Repeat("y", 40) + " */"
	}
	for i, dsn := range strings.Split(dsns, "|") {
		admin, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		var ver string
		_ = admin.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&ver)
		ver = ver[:2]
		for _, q := range []string{`DROP DATABASE IF EXISTS pgv_sa`, `CREATE DATABASE pgv_sa WITH ENCODING 'SQL_ASCII' LC_COLLATE 'C' LC_CTYPE 'C' TEMPLATE template0`,
			`DROP ROLE IF EXISTS pgv_sa_r`, `CREATE ROLE pgv_sa_r`} {
			if _, err := admin.Exec(ctx, q); err != nil {
				t.Fatalf("SQLASCII %s: %s: %v", ver, q, err)
			}
		}
		_ = admin.Close(ctx)
		saDSN := strings.Replace(dsn, "dbname=postgres", "dbname=pgv_sa", 1)
		if saDSN == dsn {
			t.Fatalf("SQLASCII %s: the DSN names no dbname=postgres to turn into pgv_sa", ver)
		}
		in := config.Instance{Name: fmt.Sprintf("pgv-sqlascii-%d-%s", i, time.Now().UTC().Format("150405.000")), DSNRaw: saDSN, QueryText: "full"}
		cc, err := Connect(ctx, in)
		if err != nil {
			t.Fatalf("SQLASCII %s: the collector's connect: %v", ver, err)
		}
		var ce, se string
		_ = cc.QueryRow(ctx, `SELECT current_setting('client_encoding'), current_setting('server_encoding')`).Scan(&ce, &se)
		t.Logf("SQLASCII %s FACT: the collector's own session reads client_encoding %s, server_encoding %s", ver, ce, se)
		_ = cc.Close(ctx)
		w, err := pgx.Connect(ctx, saDSN)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{`CREATE EXTENSION IF NOT EXISTS pg_stat_statements`, `SELECT pg_stat_statements_reset()`} {
			if _, err := w.Exec(ctx, q); err != nil {
				t.Fatalf("SQLASCII %s: %s: %v", ver, q, err)
			}
		}
		for _, s := range []struct {
			tag string
			cut int
		}{{"2048", 2048}, {"16384", 16384}} {
			if _, err := w.Exec(ctx, stmt(s.tag, s.cut)); err != nil {
				t.Logf("SQLASCII %s: the statement across byte %d: %v", ver, s.cut, err)
			}
		}
		_ = w.Close(ctx)
		res := RunOnce(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), r, in, "statements")
		code := ""
		var pe *pgconn.PgError
		if errors.As(res.Err, &pe) {
			code = pe.Code
		}
		t.Logf("SQLASCII %s: the statements collection: %d rows, error %v (SQLSTATE %q)", ver, res.Rows, res.Err, code)
		rows, err := rc.Query(ctx, `SELECT t.query FROM pgvigil.statement_text t JOIN pgvigil.instances i USING (instance_id)
		  WHERE i.name = $1 AND strpos(t.query, 'pgv_sa_r') > 0`, in.Name)
		if err != nil {
			t.Fatal(err)
		}
		held := 0
		for rows.Next() {
			var q string
			if err := rows.Scan(&q); err != nil {
				t.Fatal(err)
			}
			held++
			t.Logf("SQLASCII %s: stored %d bytes, valid UTF-8 %v, the planted value held %v, ending %q", ver, len(q), utf8.ValidString(q),
				strings.Contains(q, "secret'"), q[max(0, len(q)-24):])
		}
		rows.Close()
		t.Logf("SQLASCII %s: %d of the 2 statements stored", ver, held)
	}
}
