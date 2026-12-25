package web

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestReplicationTabSubscriptionState: the instance's Replication tab (GET /api/replication: its 'latest' and
// 'checks' parts) on a store holding a read whose subscription row has no enabled flag: 'latest' gives the state
// 'not known' with no active value (pages.ts draws both as read: the word, and an empty cell), beside a row with its
// flag that keeps 'disabled'; 'checks' lists neither - no all-clear and no 'disabled' finding. PGVIGIL_REPO_DSN names
// a PostgreSQL to run against; skipped without it.
func TestReplicationTabSubscriptionState(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set: nothing of this test ran")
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
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	id, err := r.EnsureInstance(ctx, "subsstateweb-"+key, "postgres", "13.23", 130023, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	})
	one, two, db := "pcs_one_"+key, "pcs_two_"+key, "psa_"+key
	note := "the database is not known: PostgreSQL 13 lets this login match a subscription to its database by its name alone, and 2 databases hold a subscription named " + one
	payload, err := json.Marshal([]map[string]any{
		{"kind": "subscription", "subid": 16401, "subname": one, "datname": nil, "enabled": nil, "publications": nil, "note": note},
		// the other database's subscription of that name: one key, its own subid - the tab lists both rows
		{"kind": "subscription", "subid": 16404, "subname": one, "datname": nil, "enabled": nil, "publications": nil, "note": note},
		{"kind": "subscription", "subid": 16402, "subname": two, "datname": db, "enabled": false, "publications": "p"},
	})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	if _, err := conn.Exec(ctx, `SELECT pgvigil.import_replication($1, $2, $3::jsonb)`, id, at, string(payload)); err != nil {
		t.Fatalf("the import: %v", err)
	}

	got := map[string][]string{} // every row kept: a part that merged the two rows of one key shows as one
	rows, err := conn.Query(ctx, sqlReplLatest, id)
	if err != nil {
		t.Fatalf("the tab's 'latest' part: %v", err)
	}
	for rows.Next() {
		var kind, k string
		var state *string
		var lagBytes *int64
		var lagSecs *float64
		var active *bool
		var snap time.Time
		var detail []byte
		if err := rows.Scan(&kind, &k, &state, &lagBytes, &lagSecs, &active, &snap, &detail); err != nil {
			t.Fatalf("the tab's 'latest' part: %v", err)
		}
		if kind != "subscription" {
			continue
		}
		s, a := "<nil>", "<nil>"
		if state != nil {
			s = *state
		}
		if active != nil {
			a = fmt.Sprint(*active)
		}
		got[k] = append(got[k], s+" / "+a)
		t.Logf("latest %s: state %q, active %s", k, s, a)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("the tab's 'latest' part: %v", err)
	}
	for k, w := range map[string][]string{":" + one: {"not known / <nil>", "not known / <nil>"}, db + ":" + two: {"disabled / false"}} {
		if fmt.Sprint(got[k]) != fmt.Sprint(w) {
			t.Errorf("latest %s: %q, want %q", k, got[k], w)
		}
	}

	var checks []string
	crows, err := conn.Query(ctx, sqlReplChecks, id)
	if err != nil {
		t.Fatalf("the tab's 'checks' part: %v", err)
	}
	for crows.Next() {
		vals, err := crows.Values()
		if err != nil {
			t.Fatalf("the tab's 'checks' part: %v", err)
		}
		checks = append(checks, fmt.Sprint(vals...))
	}
	if err := crows.Err(); err != nil {
		t.Fatalf("the tab's 'checks' part: %v", err)
	}
	t.Logf("checks of the instance: %d row(s)", len(checks))
	for _, c := range checks {
		if strings.Contains(c, key) {
			t.Errorf("checks lists a subscription of this read: %s", c)
		}
	}
}
