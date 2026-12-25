//go:build !windows

package web

// Store rows of the connection-string words on the pages: what the Schema and Indexes tabs send after the readers
// met a dsn that does not parse, and what a Cancel and a Terminate press answer, audit and log when the monitoring
// or the actions dsn does not parse. PGVIGIL_REPO_DSN is a repository; PGVIGIL_DSNWORDS_SERVER_DSN a superuser's
// keyword-form dsn (its password in it where the server asks one), where the rows make a database and a login and
// drop them. Every mark carries the run's key, so a mark another test left in a shared store is never this row's.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/actions"
	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// dsnWordsWebSkip skips the row, or fails it where the run says the connection-string rows must run: CI's test step
// sets PGVIGIL_DSNWORDS_REQUIRED beside the stores they need, and without -v a skipped row prints ok, so a store taken
// out of that step would leave the rows unrun and the step green. (Other runs of go test - the release's, the FIPS
// proof's - have no store and leave the flag unset.)
func dsnWordsWebSkip(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("PGVIGIL_DSNWORDS_REQUIRED") != "" {
		t.Fatal(why + ": PGVIGIL_DSNWORDS_REQUIRED is set, so this row must run here")
	}
	t.Skip(why)
}

func dsnWordsWebStore(t *testing.T) (*repo.Repo, *pgxpool.Pool, string, string) {
	t.Helper()
	repoDSN, server := os.Getenv("PGVIGIL_REPO_DSN"), os.Getenv("PGVIGIL_DSNWORDS_SERVER_DSN")
	if repoDSN == "" || server == "" {
		dsnWordsWebSkip(t, "PGVIGIL_REPO_DSN and PGVIGIL_DSNWORDS_SERVER_DSN not set")
	}
	if strings.Contains(server, "://") {
		t.Fatal("PGVIGIL_DSNWORDS_SERVER_DSN: the keyword form is wanted (the row appends a key to it)")
	}
	ctx := context.Background()
	r, err := repo.Open(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	// registered first, so it closes after every row's own cleanup
	t.Cleanup(pool.Close)
	return r, pool, repoDSN, server
}

func dsnWordsWebKey() string { return fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000) }

// webFewDatabases stops the row when the server already holds 49 databases or more: the readers read the current
// database and 49 others, so past that their cap's own row, not a reader's error, would be the state's note.
func webFewDatabases(t *testing.T, sc *pgx.Conn) {
	t.Helper()
	rows, err := sc.Query(context.Background(), `SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY 1`)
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

// webDSNFIFO answers each open of its path with the good dsn while goodLeft lasts, then with the bad one.
type webDSNFIFO struct {
	path      string
	good, bad string
	mu        sync.Mutex
	goodLeft  int
	timeouts  atomic.Int32
	stop      atomic.Bool
	done      chan struct{}
}

// newWebDSNFIFO needs /proc/self/fd (Linux): the writer reads it to hand each answer to exactly one reader.
func newWebDSNFIFO(t *testing.T, good, bad string) *webDSNFIFO {
	t.Helper()
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		dsnWordsWebSkip(t, fmt.Sprintf("no /proc/self/fd here (%v): the FIFO's writer cannot see its reader, so the row would race", err))
	}
	f := &webDSNFIFO{path: filepath.Join(t.TempDir(), "dsn.fifo"), good: good, bad: bad, done: make(chan struct{})}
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
	// readerOpen waits until a descriptor of this process other than skip (the writer's own) names the FIFO (want)
	// or none does: the writer waits for the reader's descriptor before it writes (its open can return before that
	// descriptor is in the table) and for its close before it opens again, so the next answer never goes into the
	// same pipe; a wait that runs out its 5 s is counted, and the row fails on it at its end
	readerOpen := func(want bool, skip string) {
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
				if p, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && p == resolved {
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
	go func() {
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
			readerOpen(true, strconv.Itoa(int(w.Fd())))
			f.mu.Lock()
			s := f.bad
			if f.goodLeft > 0 {
				s, f.goodLeft = f.good, f.goodLeft-1
			}
			f.mu.Unlock()
			_, _ = w.WriteString(s)
			_ = w.Close()
			readerOpen(false, "")
		}
	}()
	t.Cleanup(func() {
		f.stop.Store(true)
		// a reader's open lets a writer blocked in its own open go on, see stop and return; its waits are counted
		// after it has stopped, so a wait still running when the row ends is counted too. These checks of the
		// writer's stop and its waits are a guard, not shown red: no run has made the writer hang.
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
	})
	return f
}

func (f *webDSNFIFO) next(good int) {
	f.mu.Lock()
	f.goodLeft = good
	f.mu.Unlock()
}

// wantNoWebMark: the text holds none of the marks and holds the words; the words a call needs are never empty.
func wantNoWebMark(t *testing.T, label, got, words string, marks ...string) {
	t.Helper()
	if words == "" {
		t.Fatalf("%s: the words the row wants are empty", label)
	}
	wantNoWebMarkOnly(t, label, got, marks...)
	if !strings.Contains(got, words) {
		t.Errorf("%s: %q does not hold the words %q", label, got, words)
	}
}

// wantNoWebMarkOnly: the text holds none of the marks (a whole reply, where the words stand in one part of it).
func wantNoWebMarkOnly(t *testing.T, label, got string, marks ...string) {
	t.Helper()
	for _, m := range marks {
		if strings.Contains(got, m) {
			t.Errorf("%s: holds the password's part %q: %q", label, m, got)
		}
	}
}

// The Schema and Indexes tabs after their collections met a dsn that changed inside the run: the reply (its
// 'state' note and every other part) holds the words and no part of the password.
func TestSchemaIndexesDSNWords(t *testing.T) {
	r, pool, _, server := dsnWordsWebStore(t)
	ctx := context.Background()
	key := dsnWordsWebKey()
	sc, err := pgx.Connect(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	db := "dsnwt" + key
	t.Cleanup(func() {
		if _, err := sc.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{db}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Errorf("DROP DATABASE %s: %v", db, err)
		}
		_ = sc.Close(context.Background())
	})
	webFewDatabases(t, sc)
	if _, err := sc.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{db}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	rs, rq := "Rs6mark"+key, "Rq3"+key
	marks := []string{rs, rq}
	fifo := newWebDSNFIFO(t, server, server+" password="+rq+" "+rs)
	name := "dsnwords-tabs-" + key
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE name = $1`, name)
	})
	in := config.Instance{Name: name, DSNRaw: "file:" + fifo.path}
	for _, c := range []string{"schema", "indexes"} {
		fifo.next(1)
		if res := collect.RunOnce(ctx, discardLog(), r, in, c); res.Err != nil {
			t.Fatalf("%s: RunOnce: %v", c, res.Err)
		}
	}
	var id int
	if err := pool.QueryRow(ctx, `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	s := &Server{pool: pool, log: discardLog()}
	tail := strings.TrimPrefix(config.DSNParseWords("X"), "X")
	for _, tab := range []struct {
		name string
		h    http.HandlerFunc
	}{{"schema", s.Schema}, {"indexes", s.Indexes}} {
		rec := httptest.NewRecorder()
		tab.h(rec, httptest.NewRequest(http.MethodGet, "/api/"+tab.name+"?instance="+strconv.Itoa(id), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/%s: http %d: %s", tab.name, rec.Code, rec.Body.String())
		}
		var reply struct {
			State table `json:"state"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			t.Fatalf("GET /api/%s: %v", tab.name, err)
		}
		cell := func(col string) string {
			for i, c := range reply.State.Columns {
				if c == col && len(reply.State.Rows) == 1 && i < len(reply.State.Rows[0]) {
					v, _ := reply.State.Rows[0][i].(string)
					return v
				}
			}
			return ""
		}
		if cell("status") != "partial" {
			t.Fatalf("GET /api/%s: state %+v, want the collection's partial run", tab.name, reply.State)
		}
		wantNoWebMark(t, "GET /api/"+tab.name+" state note", cell("note"), tail, marks...)
		wantNoWebMarkOnly(t, "GET /api/"+tab.name+" reply", rec.Body.String(), marks...)
	}
}

// A Cancel and a Terminate press through the real handler, each once with a monitoring dsn that does not parse
// (refused before the target is checked) and once with an actions dsn that does not parse (failed after the checks
// pass): the reply, the audit row and serve's own log line of each press hold the words and no part of the
// password. The page offers no button while the monitoring dsn does not parse (the Log route says why, read here
// too), so that press comes from a direct request to the API.
func TestActionsDSNWordsStored(t *testing.T) {
	r, pool, repoDSN, server := dsnWordsWebStore(t)
	ctx := context.Background()
	key := dsnWordsWebKey()

	// the target: a session of a login of this row's own (no superuser, a password of its own) sleeping on the server
	role := "dsnw_tgt_" + key
	pwb := make([]byte, 16)
	if _, err := rand.Read(pwb); err != nil {
		t.Fatal(err)
	}
	pw := hex.EncodeToString(pwb)
	sc, err := pgx.Connect(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = sc.Exec(context.Background(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = $1`, role)
		// the DROP's error is a guard, not shown red: no run has made the drop fail
		if _, err := sc.Exec(context.Background(), "DROP ROLE IF EXISTS "+pgx.Identifier{role}.Sanitize()); err != nil {
			t.Errorf("DROP ROLE %s: %v", role, err)
		}
		_ = sc.Close(context.Background())
	})
	if _, err := sc.Exec(ctx, "CREATE ROLE "+pgx.Identifier{role}.Sanitize()+" LOGIN PASSWORD '"+pw+"'"); err != nil {
		t.Fatal(err)
	}
	tcfg, err := pgx.ParseConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	tcfg.User, tcfg.Password = role, pw
	tc, err := pgx.ConnectConfig(ctx, tcfg)
	if err != nil {
		t.Fatalf("the target login: %v", err)
	}
	var pid int
	var bs time.Time
	if err := tc.QueryRow(ctx, `SELECT pid, backend_start FROM pg_stat_activity WHERE pid = pg_backend_pid()`).Scan(&pid, &bs); err != nil {
		t.Fatal(err)
	}
	sctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	// the sleeper's Exec ends before the connection is closed: a pgx.Conn is not for two goroutines at once
	t.Cleanup(func() { stop(); <-done; _ = tc.Close(context.Background()) })
	go func() { defer close(done); _, _ = tc.Exec(sctx, `SELECT pg_sleep(120)`) }()
	time.Sleep(time.Second)

	monName, actName := "dsnwords-mon-"+key, "dsnwords-act-"+key
	for _, n := range []string{monName, actName} {
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM pgvigil.actions_log WHERE instance_name = $1`, n)
			_, _ = pool.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE name = $1`, n)
		})
		if _, err := r.EnsureInstance(ctx, n, "postgres", "16", 160000, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	// serve's own log: the attempt line of each press, read for the marks and the words
	var logBuf bytes.Buffer
	s := &Server{pool: pool, log: slog.New(slog.NewTextHandler(&logBuf, nil))}
	s.auth = newAuth(func(context.Context, string) (string, error) { return "h", nil }, false, time.Hour)
	tok, err := s.auth.issue("dsnwords-user", "h")
	if err != nil {
		t.Fatal(err)
	}
	mn, mk, ac, ak := "Mn4mark"+key, "Mk3"+key, "Ac5mark"+key, "Ak3"+key
	a, err := s.NewActions(ctx, &ActionsConfig{LogDSN: repoDSN, Doors: map[string]actions.Door{
		monName: {Monitor: server + " password=" + mk + " " + mn, Actions: server, Configured: true},
		actName: {Monitor: server, Actions: server + " password=" + ak + " " + ac, Configured: true}}})
	if err != nil {
		t.Fatalf("NewActions: %v", err)
	}
	defer a.Close()
	marks := []string{mn, mk, ac, ak}
	words := config.DSNParseWords("its dsn")
	iid := map[string]int{}
	for _, n := range []string{monName, actName} {
		var id int
		if err := pool.QueryRow(ctx, `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, n).Scan(&id); err != nil {
			t.Fatal(err)
		}
		iid[n] = id
	}
	// what the page reads: the monitoring name's buttons are off, its reason in the words
	{
		req := httptest.NewRequest(http.MethodGet, "/api/actions/log?instance="+strconv.Itoa(iid[monName]), nil)
		rec := httptest.NewRecorder()
		a.Log(rec, req)
		var out struct {
			Enabled bool   `json:"enabled"`
			Reason  string `json:"reason"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("GET /api/actions/log: http %d: %v: %s", rec.Code, err, rec.Body.String())
		}
		if out.Enabled {
			t.Errorf("GET /api/actions/log %s: enabled, want the buttons off while the monitoring dsn does not parse", monName)
		}
		wantNoWebMark(t, "GET /api/actions/log "+monName+" reason", out.Reason, config.DSNParseWords("the monitoring dsn"), marks...)
		wantNoWebMarkOnly(t, "GET /api/actions/log "+monName+" reply", rec.Body.String(), marks...)
	}
	// a Cancel press goes through the same checks and the same two connects as a Terminate press
	for _, kind := range []struct {
		action string
		h      http.HandlerFunc
	}{{"cancel", a.Cancel}, {"terminate", a.Terminate}} {
		for _, c := range []struct {
			name, outcome string
			code          int
		}{{monName, "refused", http.StatusConflict}, {actName, "failed", http.StatusBadGateway}} {
			label := kind.action + " " + c.name
			b, _ := json.Marshal(map[string]any{"instance_id": iid[c.name], "pid": pid, "backend_start": bs.Format(time.RFC3339Nano),
				"reason": "the connection-string words", "confirm": strconv.Itoa(pid)})
			req := httptest.NewRequest(http.MethodPost, "/api/actions/"+kind.action, bytes.NewReader(b))
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
			req.Header.Set(loginHeader, "1")
			rec := httptest.NewRecorder()
			kind.h(rec, req)
			var out map[string]string
			_ = json.Unmarshal(rec.Body.Bytes(), &out)
			if rec.Code != c.code || out["outcome"] != c.outcome {
				t.Errorf("%s: http %d outcome %q, want %d %q: %s", label, rec.Code, out["outcome"], c.code, c.outcome, rec.Body.String())
			}
			wantNoWebMark(t, label+" reply", rec.Body.String(), words, marks...)
			var outcome, detail string
			if err := pool.QueryRow(ctx, `SELECT outcome, coalesce(detail, '') FROM pgvigil.actions_log
 WHERE instance_name = $1 AND action = $2 ORDER BY action_id DESC LIMIT 1`, c.name, kind.action).Scan(&outcome, &detail); err != nil {
				t.Errorf("%s: actions_log: %v", label, err)
				continue
			}
			if outcome != c.outcome {
				t.Errorf("%s: actions_log outcome %q, want %q", label, outcome, c.outcome)
			}
			wantNoWebMark(t, label+" actions_log.detail", detail, words, marks...)
		}
	}
	logged := logBuf.String()
	if n := strings.Count(logged, "actions: attempt"); n != 4 {
		t.Errorf("serve's log holds %d attempt lines, want 4 (two presses of each kind): %q", n, logged)
	}
	wantNoWebMark(t, "serve's log", logged, words, marks...)
}
