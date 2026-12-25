//go:build !windows

package collect

// Store rows of the connection-string words: a dsn that does not parse, run through RunOnce into a repository
// (PGVIGIL_REPO_DSN), leaves no part of its password in any table. The readers' row also needs
// PGVIGIL_DSNWORDS_SERVER_DSN: a superuser's keyword-form dsn (its password in it where the server asks one), where
// the row makes and drops a database. The instance's dsn there is a file: dsn on a FIFO, so it can change inside
// one run: the run's own connect reads the good dsn, every later read the bad one (the case a file: or env: dsn
// edited while a collection runs). Every mark carries the run's key, so a mark another test or an earlier run left
// in a shared store is never this row's.

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
	"github.com/jackc/pgx/v5"
)

// dsnWordsSkip skips the row, or fails it where the run says the connection-string rows must run: CI's test step
// sets PGVIGIL_DSNWORDS_REQUIRED beside the stores they need, and without -v a skipped row prints ok, so a store taken
// out of that step would leave the rows unrun and the step green. (Other runs of go test - the release's, the FIPS
// proof's - have no store and leave the flag unset.)
func dsnWordsSkip(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("PGVIGIL_DSNWORDS_REQUIRED") != "" {
		t.Fatal(why + ": PGVIGIL_DSNWORDS_REQUIRED is set, so this row must run here")
	}
	t.Skip(why)
}

func dsnWordsRepo(t *testing.T) (*repo.Repo, *pgx.Conn, string) {
	t.Helper()
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		dsnWordsSkip(t, "PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
	r, err := repo.Open(ctx, dsn)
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
	// registered before any instance's delete: cleanups run last-in first-out, so the deletes run first
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return r, conn, dsn
}

func dsnWordsServer(t *testing.T) string {
	t.Helper()
	s := os.Getenv("PGVIGIL_DSNWORDS_SERVER_DSN")
	if s == "" {
		dsnWordsSkip(t, "PGVIGIL_DSNWORDS_SERVER_DSN not set (a superuser's dsn on a server the run may make databases on)")
	}
	if strings.Contains(s, "://") {
		t.Fatal("PGVIGIL_DSNWORDS_SERVER_DSN: the keyword form is wanted (the row appends a key to it)")
	}
	return s
}

// dsnWordsFewDatabases stops the row when the server already holds 49 databases or more: the readers read the
// current database and 49 others, so past that their cap's own row, not a reader's error, would be the note.
func dsnWordsFewDatabases(t *testing.T, server string) {
	t.Helper()
	ctx := context.Background()
	sc, err := pgx.Connect(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sc.Close(context.Background()) }()
	rows, err := sc.Query(ctx, `SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if len(names) >= 49 {
		t.Fatalf("the server holds %d databases (49 or more: the readers' cap would be met): drop the leftovers first: %v", len(names), names)
	}
}

var dsnWordsLog = slog.New(slog.NewTextHandler(io.Discard, nil))

func dsnWordsKey() string { return fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000) }

// dsnWordsDropInstance removes the instance and its rows at the test's end; registered when the name is made, so a
// run that fails half way leaves nothing behind either.
func dsnWordsDropInstance(t *testing.T, conn *pgx.Conn, name string) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE name = $1`, name)
	})
}

// dsnWordsInstance finds the instance RunOnce made.
func dsnWordsInstance(t *testing.T, conn *pgx.Conn, name string) int {
	t.Helper()
	var id int
	if err := conn.QueryRow(context.Background(), `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, name).Scan(&id); err != nil {
		t.Fatalf("instance %s: %v", name, err)
	}
	return id
}

// dsnWordsDatabases makes databases on the server and drops them at the test's end; a drop that fails is an error
// of the row.
func dsnWordsDatabases(t *testing.T, server string, names ...string) {
	t.Helper()
	ctx := context.Background()
	sc, err := pgx.Connect(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, n := range names {
			if _, err := sc.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{n}.Sanitize()+" WITH (FORCE)"); err != nil {
				t.Errorf("DROP DATABASE %s: %v", n, err)
			}
		}
		_ = sc.Close(context.Background())
	})
	for _, n := range names {
		if _, err := sc.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{n}.Sanitize()); err != nil {
			t.Fatalf("CREATE DATABASE %s: %v", n, err)
		}
	}
}

// dsnFIFO answers each open of its path with the good dsn while goodLeft lasts, then with the bad one.
type dsnFIFO struct {
	path, real  string
	good, bad   string
	mu          sync.Mutex
	goodLeft    int
	nGood, nBad int
	timeouts    atomic.Int32
	stop        atomic.Bool
	done        chan struct{}
}

// newDSNFIFO needs /proc/self/fd (Linux): the writer reads it to hand each answer to exactly one reader.
func newDSNFIFO(t *testing.T, good, bad string) *dsnFIFO {
	t.Helper()
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		dsnWordsSkip(t, fmt.Sprintf("no /proc/self/fd here (%v): the FIFO's writer cannot see its reader, so the row would race", err))
	}
	f := &dsnFIFO{path: filepath.Join(t.TempDir(), "dsn.fifo"), good: good, bad: bad, done: make(chan struct{})}
	if err := syscall.Mkfifo(f.path, 0o600); err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs(f.path)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		t.Fatal(err)
	}
	f.real = resolved
	go f.serve()
	t.Cleanup(func() { f.close(t) })
	return f
}

func (f *dsnFIFO) serve() {
	defer close(f.done)
	for {
		w, err := os.OpenFile(f.path, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		if f.stop.Load() {
			_ = w.Close()
			return
		}
		// the reader's descriptor is there before the answer goes: it waits in its read until then
		f.readerOpen(true, strconv.Itoa(int(w.Fd())))
		f.mu.Lock()
		s := f.bad
		if f.goodLeft > 0 {
			s = f.good
			f.goodLeft--
			f.nGood++
		} else {
			f.nBad++
		}
		f.mu.Unlock()
		_, _ = w.WriteString(s)
		_ = w.Close()
		// and gone before the next open: it read to its end and closed
		f.readerOpen(false, "")
	}
}

// readerOpen waits until a descriptor of this process other than skip (the writer's own) names the FIFO (want) or
// none does (!want); the collector runs in the test's own process, so its reader's descriptor is in /proc/self/fd.
// The writer's open returns when a reader's open has begun, which can be before that reader's descriptor is in the
// table: so the writer waits for it before it writes, and for its close before it opens again - opened again before
// the reader's close, the next answer would go into the same pipe and the reader would read the two as one string.
// A wait that runs out its 5 s is counted: the row fails on it at its end.
func (f *dsnFIFO) readerOpen(want bool, skip string) {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		ents, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			f.timeouts.Add(1)
			return
		}
		open := false
		for _, e := range ents {
			if e.Name() == skip {
				continue
			}
			if p, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && p == f.real {
				open = true
				break
			}
		}
		if open == want {
			return
		}
	}
	f.timeouts.Add(1)
}

func (f *dsnFIFO) next(good int) {
	f.mu.Lock()
	f.goodLeft = good
	f.mu.Unlock()
}

func (f *dsnFIFO) counts() (good, bad int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nGood, f.nBad
}

func (f *dsnFIFO) close(t *testing.T) {
	f.stop.Store(true)
	// a reader's open lets a writer blocked in its own open go on, see stop and return; its waits are counted after
	// it has stopped, so a wait still running when the row ends is counted too. These checks of the writer's stop
	// and its waits are a guard, not shown red: no run has made the writer hang.
	fd, err := syscall.Open(f.path, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Errorf("the FIFO could not be opened to stop its writer: %v", err)
	} else {
		select {
		case <-f.done:
		case <-time.After(5 * time.Second):
			t.Errorf("the FIFO's writer did not stop within 5 s")
		}
		_ = syscall.Close(fd)
	}
	if n := f.timeouts.Load(); n > 0 {
		t.Errorf("the FIFO's writer waited out its 5 s %d times: an answer may have gone to the wrong reader", n)
	}
}

// storeMarks counts, for each column of the repository's tables (every type, read as text), the rows that hold any
// of the marks; the columns a leak lands in must be among those read.
func storeMarks(t *testing.T, conn *pgx.Conn, marks ...string) map[string]int {
	t.Helper()
	ctx := context.Background()
	rows, err := conn.Query(ctx, `
SELECT c.relname, a.attname
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
 WHERE n.nspname = 'pgvigil' AND c.relkind IN ('r', 'p') AND NOT c.relispartition
 ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	type col struct{ table, column string }
	var cols []col
	read := map[string]bool{}
	for rows.Next() {
		var c col
		if err := rows.Scan(&c.table, &c.column); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
		read[c.table+"."+c.column] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, need := range []string{"collection_log.note", "collection_dates.note", "pooler_state.reason"} {
		if !read[need] {
			t.Fatalf("the scan does not read %s: it would miss the place a leak lands in", need)
		}
	}
	got := map[string]int{}
	for _, c := range cols {
		q := fmt.Sprintf(`SELECT count(*) FROM %s WHERE EXISTS (SELECT 1 FROM unnest($1::text[]) m WHERE strpos(%s::text, m) > 0)`,
			pgx.Identifier{"pgvigil", c.table}.Sanitize(), pgx.Identifier{c.column}.Sanitize())
		var n int
		if err := conn.QueryRow(ctx, q, marks).Scan(&n); err != nil {
			t.Fatalf("%s.%s: %v", c.table, c.column, err)
		}
		if n > 0 {
			got[c.table+"."+c.column] = n
		}
	}
	return got
}

// wantNoMark: the stored text holds none of the marks and holds the words. The words a call needs are never empty:
// empty words would let the row pass on a text that says nothing.
func wantNoMark(t *testing.T, label, got, words string, marks ...string) {
	t.Helper()
	if words == "" {
		t.Fatalf("%s: the words the row wants are empty", label)
	}
	for _, m := range marks {
		if strings.Contains(got, m) {
			t.Errorf("%s: the stored text holds the password's part %q: %q", label, m, got)
		}
	}
	if !strings.Contains(got, words) {
		t.Errorf("%s: %q does not hold the words %q", label, got, words)
	}
}

// The pooler's dsn: collection_log, collection_dates and pooler_state (the Pooler tab's reason) after the
// pgbouncer collection, in the keyword and the URL form.
func TestPgBouncerDSNWordsStored(t *testing.T) {
	r, conn, repoDSN := dsnWordsRepo(t)
	ctx := context.Background()
	key := dsnWordsKey()
	zq, uq, pk := "Zq9mark"+key, "Uq7mark"+key, "Pk3"+key
	marks := []string{zq, uq, pk}
	for _, f := range []struct{ form, dsn string }{
		{"keyword", "host=127.0.0.1 port=1 user=u password=" + pk + " " + zq + " dbname=pgbouncer"},
		{"URL", "postgres://u@127.0.0.1:1/pgbouncer?password=" + pk + "&" + uq},
	} {
		name := "dsnwords-pooler-" + f.form + "-" + key
		dsnWordsDropInstance(t, conn, name)
		// the monitored instance is the store's own server; only the pooler's dsn does not parse
		res := RunOnce(ctx, dsnWordsLog, r, config.Instance{Name: name, DSNRaw: repoDSN, PgBouncerDSNRaw: f.dsn}, "pgbouncer")
		if res.Err != nil {
			t.Errorf("%s: RunOnce: %v", f.form, res.Err)
			continue
		}
		id := dsnWordsInstance(t, conn, name)
		words := config.DSNParseWords("the pgbouncer DSN")
		var status, reason string
		if err := conn.QueryRow(ctx, `SELECT status, coalesce(reason, '') FROM pgvigil.pooler_state WHERE instance_id = $1`, id).Scan(&status, &reason); err != nil {
			t.Fatalf("%s: pooler_state: %v", f.form, err)
		}
		if status != "error" {
			t.Errorf("%s: pooler_state status %q, want error", f.form, status)
		}
		wantNoMark(t, f.form+" pooler_state.reason", reason, words, marks...)
		var lstatus, lnote, dnote string
		if err := conn.QueryRow(ctx, `SELECT status, coalesce(note, '') FROM pgvigil.collection_log
 WHERE instance_id = $1 AND collection = 'pgbouncer' ORDER BY log_id DESC LIMIT 1`, id).Scan(&lstatus, &lnote); err != nil {
			t.Fatalf("%s: collection_log: %v", f.form, err)
		}
		if lstatus != "partial" || lnote == "" {
			t.Errorf("%s: collection_log %q %q, want partial with the pooler's error", f.form, lstatus, lnote)
		}
		wantNoMark(t, f.form+" collection_log.note", lnote, words, marks...)
		if err := conn.QueryRow(ctx, `SELECT coalesce(note, '') FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'pgbouncer'`, id).Scan(&dnote); err != nil {
			t.Fatalf("%s: collection_dates: %v", f.form, err)
		}
		wantNoMark(t, f.form+" collection_dates.note", dnote, words, marks...)
	}
	if got := storeMarks(t, conn, marks...); len(got) > 0 {
		t.Errorf("the repository holds the password's part in %v", got)
	}
}

// the words' tail, whatever string they name
func dsnWordsTail() string { return strings.TrimPrefix(config.DSNParseWords("X"), "X") }

// The seven readers that open each database on a connection of their own read the instance's dsn again: a dsn
// that changes inside the run reaches them, and their error is what collection_log keeps as the run's note.
func TestReadOtherDSNWordsStored(t *testing.T) {
	r, conn, _ := dsnWordsRepo(t)
	server := dsnWordsServer(t)
	dsnWordsFewDatabases(t, server)
	ctx := context.Background()
	key := dsnWordsKey()
	dsnWordsDatabases(t, server, "dsnw"+key)
	rd, rk := "Rd7mark"+key, "Rk3"+key
	marks := []string{rd, rk}
	fifo := newDSNFIFO(t, server, server+" password="+rk+" "+rd)
	name := "dsnwords-readers-" + key
	dsnWordsDropInstance(t, conn, name)
	in := config.Instance{Name: name, DSNRaw: "file:" + fifo.path,
		Schedules: map[string]config.Duration{"amcheck": {Duration: 24 * time.Hour}}}
	collections := []string{"amcheck", "extensions", "indexes", "roles", "schema", "tables", "vacuum_tables"}
	id := 0
	for _, c := range collections {
		fifo.next(1)
		_, before := fifo.counts()
		res := RunOnce(ctx, dsnWordsLog, r, in, c)
		if _, after := fifo.counts(); after == before {
			t.Errorf("%s: no reader read the dsn again: the row reads nothing", c)
		}
		if res.Err != nil {
			t.Errorf("%s: RunOnce: %v", c, res.Err)
			continue
		}
		if id == 0 {
			id = dsnWordsInstance(t, conn, name)
		}
		var status, note string
		if err := conn.QueryRow(ctx, `SELECT status, coalesce(note, '') FROM pgvigil.collection_log
 WHERE instance_id = $1 AND collection = $2 ORDER BY log_id DESC LIMIT 1`, id, c).Scan(&status, &note); err != nil {
			t.Errorf("%s: collection_log: %v", c, err)
			continue
		}
		// partial with a reader's error: the note names the database the reader read again, so the run reached a
		// reader of another database and the row can fail
		if status != "partial" || !strings.Contains(note, "read again for database") {
			t.Errorf("%s: collection_log %q %q, want partial with a reader's error ('read again for database')", c, status, note)
		}
		wantNoMark(t, c+" collection_log.note", note, dsnWordsTail(), marks...)
	}
	if good, _ := fifo.counts(); good != len(collections) {
		t.Errorf("the good dsn was read %d times, want %d (each run's own connect)", good, len(collections))
	}
	if got := storeMarks(t, conn, marks...); len(got) > 0 {
		t.Errorf("the repository holds the password's part in %v", got)
	}
}
