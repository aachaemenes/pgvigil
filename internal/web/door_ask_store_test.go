package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/actions"
	"github.com/aachaemenes/pgvigil/internal/plans"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// doorRefusalWords is the head of the repository's refusal of an older web process's actions-log write (0062, 0763).
const doorRefusalWords = "a pgvigil web process (serve) older than this repository may not write the actions log"

// dask7Plan is a plan with one index suggestion: a filtered sequential scan.
const dask7Plan = `{"Plan": {"Node Type": "Seq Scan", "Relation Name": "orders", "Alias": "orders", "Startup Cost": 0.00, "Total Cost": 180.00, "Plan Rows": 10, "Plan Width": 8, "Filter": "(customer_id = 42)"}}`

// TestDoorAskStopsAnOlderWriter (DASK1-DASK8, PGVIGIL_REPO_DSN): before an action runs, the door asks the repository
// whether it may write the actions log - the four-argument import_actions_log with an empty payload, which writes
// nothing. The older-writer refusal, and that alone, stops the action before anything is done on the monitored
// instance, its words on the page and in the log; any other failure of the ask lets the action run as before and says
// so - a kill in an incident is never held by the ask. A plan the repository refuses is logged in the words the page
// shows (F2).
func TestDoorAskStopsAnOlderWriter(t *testing.T) {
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
	name := "door-ask-" + time.Now().UTC().Format("150405.000")
	id, err := r.EnsureInstance(ctx, name, "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id) }()
	latest, err := repo.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s := &Server{pool: pool, log: slog.New(slog.NewTextHandler(&logs, nil))}
	s.auth = newAuth(func(context.Context, string) (string, error) { return "h", nil }, false, time.Hour)
	tok, err := s.auth.issue("ask-user", "h")
	if err != nil {
		t.Fatal(err)
	}
	runs := 0
	door := func(writer string) *Actions {
		return &Actions{s: s, audit: pool, writer: writer, doors: map[string]actions.Door{name: {Monitor: "x", Actions: "y"}},
			run: func(context.Context, actions.Door, actions.Request) actions.Result {
				runs++
				return actions.Result{Outcome: actions.Done, Detail: "the stand-in action was sent"}
			}, suCache: map[string]suEntry{}}
	}
	post := func(h http.HandlerFunc, body map[string]any) (int, string) {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/actions/x", bytes.NewReader(b))
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
		req.Header.Set(loginHeader, "1")
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec.Code, rec.Body.String()
	}
	terminate := map[string]any{"instance_id": id, "pid": 4242, "backend_start": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
		"reason": "a runaway report", "confirm": "4242"}
	rows := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pgvigil.actions_log WHERE instance_id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	of := func(action string) int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pgvigil.actions_log WHERE instance_id = $1 AND action = $2`, id, action).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// DASK1 an older writer at the terminate door: refused before the action - the stand-in run 0 times, 409, the
	// refusal's words on the page and in the log, no row
	runs, logs = 0, bytes.Buffer{}
	code, body := post(door("0001_older.sql").Terminate, terminate)
	if code != http.StatusConflict || !strings.Contains(body, doorRefusalWords) || runs != 0 {
		t.Errorf("DASK1: red - %d %s, the stand-in run %d time(s); want 409 with %q and the action run 0 times", code, strings.TrimSpace(body), runs, doorRefusalWords)
	}
	if !strings.Contains(logs.String(), "level=ERROR") || !strings.Contains(logs.String(), doorRefusalWords) {
		t.Errorf("DASK1: red - the log %q; want an ERROR line with %q", logs.String(), doorRefusalWords)
	}
	if n := rows(); n != 0 {
		t.Errorf("DASK1: red - %d actions-log row(s); want 0", n)
	}

	// DASK2 an older writer at the EXPLAIN ANALYZE door, its gate on and its monitoring and explain logins at a listener
	// this test owns: refused before anything is run - the listener accepts no connection - 409 with the words, no row
	// (DASK2b below shows the listener counts a run's connections)
	var accepts atomic.Int64
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			_ = c.Close()
		}
	}()
	fake := fmt.Sprintf("host=127.0.0.1 port=%d user=dask dbname=dask sslmode=disable connect_timeout=2", ln.Addr().(*net.TCPAddr).Port)
	s.SetPlans(PlansConfig{DefaultQueryText: "full", Gates: map[string]actions.ExplainGate{name: {Enabled: true, DSN: fake, Configured: true}},
		Hypo: map[string]bool{name: true}})
	explainDoor := func(writer string) *Actions {
		a := door(writer)
		a.doors[name] = actions.Door{Monitor: fake, Actions: "y", Configured: true}
		return a
	}
	analyze := map[string]any{"instance_id": id, "datname": "app", "statement": "SELECT 1", "reason": "a slow statement", "confirm": "analyze"}
	logs = bytes.Buffer{}
	code, body = post(explainDoor("0001_older.sql").ExplainAnalyze, analyze)
	if code != http.StatusConflict || !strings.Contains(body, doorRefusalWords) || accepts.Load() != 0 {
		t.Errorf("DASK2: red - %d %s, the instance's listener accepted %d connection(s); want 409 with %q and none", code, strings.TrimSpace(body),
			accepts.Load(), doorRefusalWords)
	}
	if n := rows(); n != 0 {
		t.Errorf("DASK2: red - %d actions-log row(s); want 0", n)
	}

	// DASK3 this release's own writer: the ask passes, the action runs once, its row is written (a guard)
	runs = 0
	if code, body := post(door(latest).Terminate, terminate); code != http.StatusOK || runs != 1 || rows() != 1 {
		t.Errorf("DASK3: red - %d %s, run %d time(s), %d row(s); want 200, 1, 1", code, strings.TrimSpace(body), runs, rows())
	}

	// DASK4 the ask's connection failure: the action runs as before, once, and the page and the log say the ask failed
	runs, logs = 0, bytes.Buffer{}
	a := door(latest)
	a.ask = func(context.Context, int) error {
		return errors.New("failed to connect to the repository: dial tcp: i/o timeout")
	}
	code, body = post(a.Terminate, terminate)
	if code != http.StatusOK || runs != 1 || !strings.Contains(body, "the repository's writer check could not be made") || !strings.Contains(body, "i/o timeout") {
		t.Errorf("DASK4: red - %d %s, run %d time(s); want 200, the action run once, and the page saying the writer check could not be made (i/o timeout)",
			code, strings.TrimSpace(body), runs)
	}
	if !strings.Contains(logs.String(), "the repository's writer check could not be made") {
		t.Errorf("DASK4: red - the log %q; want the failed check named", logs.String())
	}

	// DASK5 (F2) a plan the repository refuses: the error the page shows is logged at ERROR in the same words
	logs = bytes.Buffer{}
	older := door("0001_older.sql")
	_, _, perr := older.storePlan(ctx, older.doorsNow(), id, name, plans.Row{PlanKey: "dask5", Source: plans.Source("explain"), CapturedAt: time.Now(),
		Format: "text", PlanText: "Result  (cost=0.00..0.01 rows=1 width=4)"})
	if perr == nil || !strings.Contains(perr.Error(), "older than this repository may not write a plan") {
		t.Fatalf("DASK5: the older writer's plan: %v; want the refusal", perr)
	}
	if !strings.Contains(logs.String(), "level=ERROR") || !strings.Contains(logs.String(), fmt.Sprint(strings.SplitN(perr.Error(), " (", 2)[0])) {
		t.Errorf("DASK5: red - the log %q; want an ERROR line with the page's words %q", logs.String(), perr.Error())
	}

	// DASK2b the same door under this release's own writer: the run is made, and the listener counts its connection -
	// so DASK2's 0 is the ask holding the run, not a listener that counts nothing
	if code, body := post(explainDoor(latest).ExplainAnalyze, analyze); accepts.Load() < 1 {
		t.Errorf("DASK2b: red - %d %s, the listener accepted %d connection(s); want 1 or more (the run tried the instance)", code, strings.TrimSpace(body), accepts.Load())
	} else if code == http.StatusInternalServerError || of("explain_analyze") != 1 {
		t.Errorf("DASK2b: red - %d %s, %d explain_analyze row(s); want the attempt audited in one row", code, strings.TrimSpace(body), of("explain_analyze"))
	}

	// DASK7 the hypothetical-index door, on a stored plan with one suggestion: an older writer is refused before the
	// instance is asked - no connection, no row; this release's own writer tries the instance and its attempt has a row
	planID, note, perr := door(latest).storePlan(ctx, door(latest).doorsNow(), id, name, plans.Row{PlanKey: "dask7", Source: plans.Source("explain"),
		CapturedAt: time.Now(), Datname: "app", Query: "SELECT * FROM orders WHERE customer_id = 42", Format: "json", PlanText: dask7Plan, Plan: json.RawMessage(dask7Plan)})
	if perr != nil || planID == 0 {
		t.Fatalf("DASK7: this binary's plan: id %d, %q, %v; want it stored", planID, note, perr)
	}
	hypo := map[string]any{"plan_id": planID, "n": 0, "reason": "a slow statement"}
	hypoDoor := func(writer string) http.HandlerFunc {
		a := explainDoor(writer)
		s.actions = a // the button asks the server's own door
		return a.HypoIndex
	}
	defer func() { s.actions = nil }()
	before := accepts.Load()
	code, body = post(hypoDoor("0001_older.sql"), hypo)
	if code != http.StatusConflict || !strings.Contains(body, doorRefusalWords) || accepts.Load() != before || of("hypo_index") != 0 {
		t.Errorf("DASK7: red - %d %s, %d connection(s), %d row(s); want 409 with %q, none and none", code, strings.TrimSpace(body),
			accepts.Load()-before, of("hypo_index"), doorRefusalWords)
	}
	code, body = post(hypoDoor(latest), hypo)
	if code == http.StatusInternalServerError || accepts.Load() == before || of("hypo_index") != 1 {
		t.Errorf("DASK7b: red - %d %s, %d connection(s), %d row(s); want the instance tried and the attempt in one row", code, strings.TrimSpace(body),
			accepts.Load()-before, of("hypo_index"))
	}

	// DASK8 the door serve itself builds names this binary's migration: its action is made and its row written
	built, err := s.NewActions(ctx, &ActionsConfig{LogDSN: dsn, Doors: map[string]actions.Door{name: {Monitor: "x", Actions: "y"}}})
	if err != nil {
		t.Fatalf("DASK8: %v", err)
	}
	defer built.Close()
	built.run = door(latest).run
	runs = 0
	had := of("terminate")
	if code, body := post(built.Terminate, terminate); code != http.StatusOK || runs != 1 || of("terminate") != had+1 || strings.Contains(body, "writer_check") {
		t.Errorf("DASK8: red - %d %s, run %d time(s), %d new row(s); want 200, 1, 1 and no note of a failed check", code, strings.TrimSpace(body), runs, of("terminate")-had)
	}

	// DASK6 which errors hold an action: the repository's refusal alone - P0001 with its words, wrapped or not. A real
	// ask under a second session holding ACCESS EXCLUSIVE on actions_log fails on the audit pool's lock_timeout (55P03)
	// and the action is made; so are stand-in asks failing with 57014 and with XX000 that quotes the refusal's words
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "2000" // as NewActions sets the audit pool's
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "5000"
	auditPool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer auditPool.Close()
	lk, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lk.Exec(ctx, `LOCK TABLE pgvigil.actions_log IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	locked := door(latest)
	locked.audit = auditPool
	runs = 0
	code, body = post(locked.Terminate, terminate)
	_ = lk.Rollback(ctx)
	if runs != 1 || !strings.Contains(body, "writer check could not be made") || !strings.Contains(body, "55P03") {
		t.Errorf("DASK6 lock timeout: red - %d %s, run %d time(s); want the action made once and the answer naming the failed check (55P03)",
			code, strings.TrimSpace(body), runs)
	}
	refusal := door("0001_older.sql").askStore(ctx, id)
	if !repo.OlderWriterRefused(refusal) {
		t.Fatalf("DASK6: the real refusal %v is not told as one", refusal)
	}
	for _, c := range []struct {
		label string
		err   error
		held  bool
	}{
		{"57014", &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}, false},
		{"XX000 quoting the words", &pgconn.PgError{Code: "XX000", Message: "internal: " + doorRefusalWords}, false},
		{"a wrapped refusal", fmt.Errorf("the ask: %w", refusal), true},
	} {
		a := door(latest)
		a.ask = func(context.Context, int) error { return c.err }
		runs = 0
		code, body := post(a.Terminate, terminate)
		switch {
		case c.held && (code != http.StatusConflict || runs != 0):
			t.Errorf("DASK6 %s: red - %d %s, run %d time(s); want held: 409, run 0 times", c.label, code, strings.TrimSpace(body), runs)
		case !c.held && (code == http.StatusConflict || runs != 1):
			t.Errorf("DASK6 %s: red - %d %s, run %d time(s); want the action made once", c.label, code, strings.TrimSpace(body), runs)
		}
	}
}
