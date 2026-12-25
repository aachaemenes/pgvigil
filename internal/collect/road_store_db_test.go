package collect

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// fixtureBatch is every line of the parser's recorded logs (logparse/testdata, one stream a file, so an entry's lines
// stay together) and the road's own batch (roadBatch, its own stream): one or more events of every kind the readers
// emit.
func fixtureBatch(t *testing.T) []cwEvent {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "logparse", "testdata", "*.log"))
	if err != nil || len(files) == 0 {
		t.Fatalf("the parser's recorded logs: %v (%d files)", err, len(files))
	}
	sort.Strings(files)
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	var evs []cwEvent
	n := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		stream := strings.TrimSuffix(filepath.Base(f), ".log")
		for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
			evs = append(evs, cwEvent{Stream: stream, Time: base.Add(time.Duration(n) * time.Millisecond), Message: l})
			n++
		}
	}
	return append(evs, roadBatch()...)
}

// TestRoadOnAStore (PGVIGIL_REPO_DSN, migrated here; skipped without it): what the repository holds after the road,
// through the collector's own rows (logRows, the text policy) and the repository's import, with nothing seeded by hand.
//   - GUARD (it cannot be red on a product that keys the raw line): every kind the readers emit, from the parser's
//     recorded logs and the road's own batch (roadBatch), is stored under normalized and none, each kind with no more rows than under full and no fewer
//     than full's rows told apart by the columns the key reads whatever the message (source, time, pid, level,
//     duration) - the road governs which words are stored; two events alike in all of those and in their stored
//     message are one row, its stated limit.
//   - [M1]: under none two slow statements of one pid in one whole second with different durations are two rows, and a
//     WARNING and an ERROR of one pid in one second, both stored as the cut mark, are two rows; no column of the
//     instance holds the batch's customer's word.
//   - A LOSS, the road's stated limit as a row: under none 'permission denied for table orders' and 'permission denied
//     for table invoices' from one pid in one second are one row, its message the cut mark (on a product that keys the
//     raw line they are two rows).
func TestRoadOnAStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	red := func(f string, a ...any) { t.Errorf("ROADDB: red - "+f, a...) }
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	r, err := repo.Open(ctx, dsn)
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
	defer func() { _ = conn.Close(context.Background()) }()
	stamp := time.Now().UnixNano() % 1000000000
	var ids []int
	defer func() {
		bg := context.Background()
		for _, id := range ids {
			_, _ = conn.Exec(bg, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id)
			_, _ = conn.Exec(bg, `DELETE FROM pgvigil.log_cursor WHERE instance_id = $1`, id)
			_, _ = conn.Exec(bg, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
		}
	}()
	store := func(name string, rows []Row) int {
		t.Helper()
		id, err := r.EnsureInstance(ctx, fmt.Sprintf("pgv-t-road-%s-%d", name, stamp), "rds", "17.0", 170000, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		if err := r.Import(ctx, id, "logs", time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC), rows); err != nil {
			t.Fatalf("%s: import_logs: %v", name, err)
		}
		return id
	}
	kinds := func(id int) map[string]int {
		t.Helper()
		rs, err := conn.Query(ctx, `SELECT kind, count(*) FROM pgvigil.log_events WHERE instance_id = $1 GROUP BY kind`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rs.Close()
		out := map[string]int{}
		for rs.Next() {
			var k string
			var n int
			if err := rs.Scan(&k, &n); err != nil {
				t.Fatal(err)
			}
			out[k] = n
		}
		if err := rs.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	count := func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
	}

	// GUARD: the same kinds under each setting, each between its two bounds
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	byMode := map[string]map[string]int{}
	gid := map[string]int{}
	for _, mode := range []string{"full", "normalized", "none"} {
		rows := logRows(fixtureBatch(t), "cloudwatch:/g", from, time.UTC, false)
		applyTextPolicy(rows, mode)
		gid[mode] = store("g"+mode, rows)
		byMode[mode] = kinds(gid[mode])
	}
	t.Logf("GUARD: rows by kind under full %v", byMode["full"])
	for _, k := range logparse.AllKinds() {
		if byMode["full"][string(k)] == 0 {
			red("GUARD: no recorded line gives a %s event, want one event of each kind", k)
		}
	}
	for k, n := range byMode["full"] {
		// apart: full's rows of the kind that differ in a column the key reads under normalized and none whatever the
		// message; under those two settings no two of them can share a key
		apart := count(`SELECT count(*) FROM (SELECT DISTINCT source, snapshot_at, pid, level, duration_ms
		                  FROM pgvigil.log_events WHERE instance_id = $1 AND kind = $2) d`, gid["full"], k)
		if apart < n {
			t.Logf("GUARD: kind %s is %d rows under full, %d of them told apart by the columns alone", k, n, apart)
		}
		for _, mode := range []string{"normalized", "none"} {
			if m := byMode[mode][k]; m < apart || m > n {
				red("GUARD: under %s kind %s is %d rows, want %d to %d (full's rows told apart by the columns alone, full's rows)", mode, k, m, apart, n)
			}
		}
	}
	for _, mode := range []string{"normalized", "none"} {
		for k, n := range byMode[mode] {
			if _, ok := byMode["full"][k]; !ok {
				red("GUARD: under %s kind %s is %d rows, under full none", mode, k, n)
			}
		}
	}

	// [M1]: two rows each, and no customer's word
	m1 := store("m1", roadRows("none"))
	if n := count(`SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND kind = 'slow' AND pid = 4244`, m1); n != 2 {
		red("[M1]: under none two slow statements of one pid in one second with different durations are %d rows, want 2", n)
	}
	if n := count(`SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND kind = 'error' AND pid = 4243`, m1); n != 2 {
		red("[M1]: under none a WARNING and an ERROR of one pid in one second are %d rows, want 2", n)
	}
	if n := count(`SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND pid = 4243 AND message IS DISTINCT FROM $2`, m1, logparse.RoadCut); n != 0 {
		red("[M1]: under none %d of the WARNING and the ERROR are not stored as the cut mark", n)
	}
	if n := count(`SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1
	                 AND concat_ws(' ', message, detail, statement, usename, datname) ILIKE '%smith%'`, m1); n != 0 {
		red("[M1]: under none %d rows hold the batch's customer's word", n)
	}

	// A LOSS: one row
	loss := []cwEvent{
		{Stream: "s", Time: time.Date(2026, 12, 15, 10, 0, 9, 0, time.UTC), Message: "2026-12-15 10:00:09 UTC:10.0.0.5(5009):app@shop:[4250]:ERROR:  permission denied for table orders"},
		{Stream: "s", Time: time.Date(2026, 12, 15, 10, 0, 9, 100000000, time.UTC), Message: "2026-12-15 10:00:09 UTC:10.0.0.5(5009):app@shop:[4250]:ERROR:  permission denied for table invoices"},
	}
	lrows := logRows(loss, "cloudwatch:/g", time.Date(2026, 12, 15, 9, 59, 0, 0, time.UTC), time.UTC, false)
	applyTextPolicy(lrows, "none")
	ls := store("loss", lrows)
	if n := count(`SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND pid = 4250`, ls); n != 1 {
		red("A LOSS: under none two denials of one pid in one second are %d rows, want 1 (the road's stated limit)", n)
	}
	if n := count(`SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND pid = 4250 AND message = $2`, ls, logparse.RoadCut); n != 1 {
		red("A LOSS: the row's message is not the cut mark (%d rows hold it)", n)
	}
}
