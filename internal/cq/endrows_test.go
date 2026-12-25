package cq

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// TestWithheldEndSendsNoCount: a run whose result was withheld ends with "rows": null, so 0200 stores rows_out NULL
// ('not shown'), never a 0 that reads as a run that found nothing; a run that is not withheld keeps its count.
func TestWithheldEndSendsNoCount(t *testing.T) {
	b := endBody(End{State: "done", Withheld: true}, 0, "read")
	if v, ok := b["rows"]; !ok || v != nil {
		t.Errorf("ENDROWS: red - a withheld run's end sends rows %v (key present: %v), want null", v, ok)
	}
	if b = endBody(End{State: "done", Rows: 37}, 0, "read"); b["rows"] != 37 {
		t.Errorf("ENDROWS: red - a run that is not withheld sends rows %v, want 37", b["rows"])
	}
}

// TestWithheldEndOnAStore (PGVIGIL_REPO_TEST_DSN, skipped without it): two runs end through the worker on a migrated
// store, each with an audit row that holds the run's real count (37). The withheld one's request stores rows_out NULL
// and its asker reads 'rows' null; the other stores and reads 37; both audit rows read 37 unchanged.
func TestWithheldEndOnAStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	sfx := time.Now().UnixNano() % 1000000000
	inst := fmt.Sprintf("cq-wr-%d", sfx)
	w := &Worker{log: slog.New(slog.DiscardHandler), pool: pool, id: fmt.Sprintf("cq-wr-%d", sfx), host: "test-host",
		cfg:  &config.Config{CQ: config.CQ{Enabled: true, Workers: 2, ResultKeep: "read"}},
		held: map[string]config.Instance{inst: {Name: inst, Engine: config.EnginePostgres}}, running: map[int64]*run{},
		byInst: map[string]int{}, wake: make(chan struct{}, 1)}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM pgvigil.action_requests WHERE instance = $1`, inst)
		_, _ = pool.Exec(c, `DELETE FROM pgvigil.cq_workers WHERE collector_id = $1`, w.id)
		_, _ = pool.Exec(c, `DELETE FROM pgvigil.custom_report_log WHERE instance = $1`, inst)
	})
	registerForTest(t, "admin_test", standIn{fn: func(_ context.Context, _ *Env, r Request) End {
		audit := func(ctx context.Context, tx pgx.Tx) error {
			b, err := json.Marshal(map[string]any{"op": "community_run", "ui_user": r.UIUser, "client": "test", "tool": "t-wr",
				"instance": inst, "outcome": "done", "rows": 37, "params": map[string]any{"request_id": r.ID}})
			if err != nil {
				return err
			}
			var lid int64
			return tx.QueryRow(ctx, `SELECT pgvigil.import_custom_report_run($1, $2::jsonb)`, time.Now(), string(b)).Scan(&lid)
		}
		if r.UIUser == "wrhide" {
			return End{State: "done", Outcome: "withheld", Withheld: true, Audit: audit}
		}
		return End{State: "done", Outcome: "shown", Rows: 37, Audit: audit}
	}})
	w.beat(ctx)
	if err := publishDoors(ctx, pool, w.id, doorRows(w.env(config.Instance{}), w.held)); err != nil {
		t.Fatal(err)
	}
	end := func(user string) int64 {
		t.Helper()
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT pgvigil.import_action_request($1::jsonb)::text`,
			fmt.Sprintf(`{"kind": "admin_test", "instance": %q, "ui_user": %q, "args": {}}`, inst, user)).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var id int64
		if err := pool.QueryRow(ctx, `SELECT request_id FROM pgvigil.import_action_claim($1, 1, 0, '{}'::jsonb)`, w.id).Scan(&id); err != nil {
			t.Fatalf("the claim: %v (%s)", err, raw)
		}
		w.start(ctx, Request{ID: id, Kind: "admin_test", Instance: inst, UIUser: user, Remaining: time.Minute}, []byte(`{}`))
		w.runs.Wait()
		return id
	}
	for _, c := range []struct {
		user string
		want any // rows_out and the asker's 'rows': nil = NULL
	}{{"wrhide", nil}, {"wrshow", float64(37)}} {
		id := end(c.user)
		var state string
		var rowsOut *int
		if err := pool.QueryRow(ctx, `SELECT state, rows_out FROM pgvigil.action_requests WHERE request_id = $1`, id).Scan(&state, &rowsOut); err != nil {
			t.Fatal(err)
		}
		var got any
		if rowsOut != nil {
			got = float64(*rowsOut)
		}
		if state != "done" || got != c.want {
			t.Errorf("ENDROWS: red - %s's request %d: state %s, rows_out %v, want done and %v", c.user, id, state, got, c.want)
		}
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT pgvigil.ui_action_result($1, $2)::text`, id, c.user).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		m := map[string]any{}
		_ = json.Unmarshal(raw, &m)
		if v, ok := m["rows"]; !ok || v != c.want {
			t.Errorf("ENDROWS: red - %s's asker reads rows %v (key present: %v), want %v", c.user, v, ok, c.want)
		}
		var audit int
		if err := pool.QueryRow(ctx, `SELECT rows FROM pgvigil.custom_report_log WHERE instance = $1 AND payload->>'request_id' = $2`,
			inst, fmt.Sprint(id)).Scan(&audit); err != nil || audit != 37 {
			t.Errorf("ENDROWS: red - %s's audit row reads rows %d (%v), want the real count 37", c.user, audit, err)
		}
	}
}
