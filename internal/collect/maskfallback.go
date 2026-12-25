package collect

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The password mask's fallback: a read that sends maskSQL and fails
// on a time-out (SQLSTATE 57014) or a regular-expression error (2201B) is made once more with its text column the
// constant pwNotRead - no mask SQL is sent and the text is not fetched, so the second read cannot fail on the same
// text and no unmasked text reaches the collector. Any other error, and a second read that fails too, is the read's
// failure as before: nothing is stored from it. The collection's note names how many rows took the constant.

// pwNotRead is what a text column holds when the read that masks it could not.
const pwNotRead = "<masked: not read>"

// notReadSQL is the text column of the second read: the constant, whatever expression the first read masked.
func notReadSQL(string) string { return `'` + pwNotRead + `'::text` }

// maskFailForTest, set by a test alone, makes maskSQL an expression the server refuses with 2201B (a pattern whose
// parentheses do not balance), so each read's fallback is read with a stored row: no text makes the server's patterns
// raise that error, and a time-out on a text the activity read cuts at track_activity_query_size cannot be planted.
var maskFailForTest bool

// maskReadFailed: the errors the fallback answers - a time-out (or a cancel) and a regular-expression error.
func maskReadFailed(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "57014" || pe.Code == "2201B")
}

type notReadKey struct{}

// notReadTally counts, for one collection, the rows read the second time and where.
type notReadTally struct {
	mu    sync.Mutex
	n     int
	where []string
}

// withNotRead gives a collection's context its tally.
func withNotRead(ctx context.Context) (context.Context, *notReadTally) {
	t := &notReadTally{}
	return context.WithValue(ctx, notReadKey{}, t), t
}

func (t *notReadTally) add(where string, n int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.n += n
	if !slices.Contains(t.where, where) { // a read of several pages or databases is named once
		t.where = append(t.where, where)
	}
}

// note is the collection note's words for the tally ("" when no read fell back).
func (t *notReadTally) note() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.where) == 0 {
		return ""
	}
	return fmt.Sprintf("the password mask failed on %s (a time-out or a regular-expression error): %d rows stored with their text as '%s'",
		strings.Join(t.where, ", "), t.n, pwNotRead)
}

// notReadFrom is the tally a collection's context carries (nil outside a collection).
func notReadFrom(ctx context.Context) *notReadTally {
	t, _ := ctx.Value(notReadKey{}).(*notReadTally)
	return t
}

// mark gives a collection's status and note the tally: 'partial', its words joined to any note already there.
func (t *notReadTally) mark(status, note string) (string, string) {
	n := t.note()
	switch {
	case n == "":
		return status, note
	case note == "":
		return "partial", n
	}
	return "partial", note + "; " + n
}

// maskJITOffSQL is sent first in the transaction of each read that sends maskSQL, on the monitored server and, for
// migrate's stored pg_cron text, on the repository. The server compiles a statement with its JIT when the statement's
// planned cost is over jit_above_cost, decided when it plans (PostgreSQL's 'When to JIT?' page), and maskSQL's
// expression plans far over it: compiled, inlined and optimized each time, a read took about 9 to 13 s on PostgreSQL 13
// and 18 whatever its rows held, where with jit off its rows took under a millisecond each. JIT never changes what a
// statement returns. It is SET LOCAL in its function form: the setting ends with the read's transaction, so the session
// keeps the server's own jit for every other read; and the WHERE makes it nothing on a server with no jit setting
// (PostgreSQL 10), where SET would fail. The oldest server pgvigil reads is PostgreSQL 10, and the two-argument form
// is there: its page (https://www.postgresql.org/docs/10/functions-admin.html) lists
// 'current_setting(setting_name [, missing_ok ])' and says 'If there is no setting named setting_name, current_setting
// throws an error unless missing_ok is supplied and is true.' A test sets another text to make it fail.
var maskJITOffSQL = `SELECT set_config('jit', 'off', true) WHERE current_setting('jit', true) IS NOT NULL`

// queryMasked runs q in its own transaction after maskJITOffSQL and returns its rows. The transaction keeps the
// session's defaults (the collector's read-only default and statement_timeout). A failed SET is the read's error, in
// words that name it; the transaction is rolled back on every path, so the connection is never left inside one.
func queryMasked(ctx context.Context, conn *pgx.Conn, q string, args ...any) ([]Row, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("the masked read's transaction: %w", err)
	}
	defer rollbackQuietly(ctx, tx)
	if _, err := tx.Exec(ctx, maskJITOffSQL); err != nil {
		return nil, fmt.Errorf("turning the server's JIT off for the masked read: %w", err)
	}
	r, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return rowsToMaps(r)
}

// rollbackQuietly ends tx (nothing after a commit), with a context of its own so a read whose context has ended still
// gives its connection back outside a transaction.
func rollbackQuietly(ctx context.Context, tx pgx.Tx) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = tx.Rollback(rctx)
}

// readMasked runs q (a read that sends maskSQL) with the server's JIT off (queryMasked) and, on maskReadFailed,
// qNotRead once (the same read built with notReadSQL, which sends no mask); the rows of whichever read stood. On any
// other error, or when the second read fails too, it returns the first read's error.
func readMasked(ctx context.Context, conn *pgx.Conn, where, q, qNotRead string, args ...any) ([]Row, error) {
	out, err := queryMasked(ctx, conn, q, args...)
	if err == nil || !maskReadFailed(err) {
		return out, err
	}
	r2, err2 := conn.Query(ctx, qNotRead, args...)
	if err2 != nil {
		return nil, err
	}
	out, err2 = rowsToMaps(r2)
	if err2 != nil {
		return nil, err
	}
	notReadFrom(ctx).add(where, len(out))
	return out, nil
}
