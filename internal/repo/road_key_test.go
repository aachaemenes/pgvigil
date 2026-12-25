package repo

import (
	"context"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/jackc/pgx/v5"
)

// TestRoadKeyTwinOnAStore (PGVIGIL_REPO_DSN, migrated here; skipped without it): the road's event key has one Go
// maker (logparse.RoadKey, which the collectors call) and one SQL maker (pgvigil.road_event_key, which migrate's
// re-key and the import's claim call over a row's stored columns), and the two give one key. Each case is stored the
// way the collector stores it - the time through RoadAt, as the text the collector's payload carries, in a table
// with log_events' own columns - and the SQL maker reads the row's columns, so the key's time and the stored time
// are the same value. The first case's key is pinned to the md5 of its bytes as the design spells them (0x1F between
// fields; computed from those bytes by md5sum). The cases: a whole second, a fraction that ends in zeros, no pid, no
// level and no duration, nanoseconds the store cannot keep, two ties of the microsecond rounding, a name with a
// character past ASCII, and an auth_fail of a role the repository holds - its 'road' key over the token and its
// 'road-rekeyed' key over the message as stored, which must differ, with the SQL maker over the stored row giving
// the re-keyed one.
func TestRoadKeyTwinOnAStore(t *testing.T) {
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
	if _, err := conn.Exec(ctx, `CREATE TEMP TABLE road_key_rows (LIKE pgvigil.log_events)`); err != nil {
		t.Fatal(err)
	}
	ip := func(n int) *int { return &n }
	fp := func(f float64) *float64 { return &f }
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	e := string(rune(0xe9))
	const (
		srvlog = "serverlog:/var/log/postgresql:postgresql-18-main.log"
		cwlog  = "cloudwatch:/aws/rds/instance/db1/postgresql:db1.log.2026-12-15-12"
		pin1   = "5d10dc4096e47fea9925e2bda71e02f8"
	)
	type rc struct {
		id, kind, source, raw string
		pid                   *int
		level                 string
		dur                   *float64
		msg                   string // the message as stored: the form, held names in place
	}
	cases := []rc{
		{"whole second", "error", srvlog, "2026-12-15T12:00:00Z", ip(4242), "ERROR", nil, `relation "<relation>" does not exist`},
		{"fraction ending in zeros", "slow", srvlog, "2026-12-15T12:00:00.12Z", ip(4242), "LOG", fp(1234.5678), "checkpoint complete"},
		{"no pid, level or duration", "error", cwlog, "2026-12-15T12:00:00.5Z", nil, "", nil, "server closed the connection unexpectedly"},
		{"nanoseconds", "slow", srvlog, "2026-12-15T12:00:00.123456789Z", ip(7), "LOG", fp(12.25), "checkpoint starting"},
		{"tie rounds down", "slow", srvlog, "2026-12-15T12:00:01Z", ip(8), "LOG", fp(0.0625), "checkpoint complete"},
		{"tie rounds up", "slow", srvlog, "2026-12-15T12:00:02Z", ip(9), "LOG", fp(0.1875), "checkpoint complete"},
		{"past ascii", "error", srvlog, "2026-12-15T12:00:03.000001Z", ip(10), "ERROR", nil, `relation "caf` + e + `" does not exist`},
		{"held role", "auth_fail", cwlog, "2026-12-15T12:00:04.5Z", ip(77), "FATAL", nil, `password authentication failed for user "app_owner"`},
	}
	for _, c := range cases {
		stored := logparse.RoadAt(at(c.raw))
		if _, err := conn.Exec(ctx, `INSERT INTO road_key_rows (instance_id, snapshot_at, kind, pid, level, duration_ms, message, source, event_key)
		                             VALUES (1, $1::text::timestamptz, $2, $3, NULLIF($4, ''), $5, $6, $7, $8)`,
			stored.Format(time.RFC3339Nano), c.kind, c.pid, c.level, c.dur, c.msg, c.source, c.id); err != nil {
			t.Fatalf("ROADKEY: storing %s: %v", c.id, err)
		}
	}
	hex32 := regexp.MustCompile(`^[0-9a-f]{32}$`)
	sqlKey := func(id, tag string, form *string) string {
		var k string
		if err := conn.QueryRow(ctx, `SELECT pgvigil.road_event_key($2, kind, source, snapshot_at, pid, level, duration_ms, coalesce($3, message))
		                               FROM road_key_rows WHERE event_key = $1`, id, tag, form).Scan(&k); err != nil {
			t.Fatalf("ROADKEY: the SQL maker on %s: %v", id, err)
		}
		return k
	}
	for _, c := range cases {
		raw := at(c.raw)
		var back time.Time
		if err := conn.QueryRow(ctx, `SELECT snapshot_at FROM road_key_rows WHERE event_key = $1`, c.id).Scan(&back); err != nil {
			t.Fatal(err)
		}
		if want := raw.UTC().Truncate(time.Microsecond); !back.Equal(want) {
			t.Errorf("ROADKEY: red - %s: the stored time %s, want the microsecond the key reads, %s", c.id,
				back.UTC().Format(time.RFC3339Nano), want.Format(time.RFC3339Nano))
		}
		g := logparse.RoadKey(logparse.RoadTag, c.kind, c.source, raw, c.pid, c.level, c.dur, c.msg)
		s := sqlKey(c.id, logparse.RoadTag, nil)
		if !hex32.MatchString(g) {
			t.Errorf("ROADKEY: red - %s: the Go key %q is no md5", c.id, g)
		}
		if g != s {
			t.Errorf("ROADKEY: red - %s: the Go key %q, the SQL key over the stored row %q", c.id, g, s)
		}
	}
	if g := logparse.RoadKey(logparse.RoadTag, "error", srvlog, at("2026-12-15T12:00:00Z"), ip(4242), "ERROR", nil,
		`relation "<relation>" does not exist`); g != pin1 {
		t.Errorf("ROADKEY: red - the whole second's key %q, want the md5 of its spelled bytes %s", g, pin1)
	}
	// the held role: the collector keys the entry 'road' over the token; migrate re-keys the stored row
	// 'road-rekeyed' over the message as stored, which is all the stored columns hold
	token := `password authentication failed for user "<role>"`
	held := cases[len(cases)-1]
	road := logparse.RoadKey(logparse.RoadTag, held.kind, held.source, at(held.raw), held.pid, held.level, held.dur, token)
	rekeyed := logparse.RoadKey(logparse.RoadRekeyedTag, held.kind, held.source, at(held.raw), held.pid, held.level, held.dur, held.msg)
	if road == rekeyed {
		t.Errorf("ROADKEY: red - the held role's 'road' key and its 'road-rekeyed' key are one, %q", road)
	}
	if s := sqlKey(held.id, logparse.RoadTag, &token); s != road {
		t.Errorf("ROADKEY: red - the held role's 'road' key over the token: Go %q, SQL %q", road, s)
	}
	if s := sqlKey(held.id, logparse.RoadRekeyedTag, nil); s != rekeyed {
		t.Errorf("ROADKEY: red - the held role's 'road-rekeyed' key over the stored row: SQL %q, Go over the stored message %q", s, rekeyed)
	}
}
