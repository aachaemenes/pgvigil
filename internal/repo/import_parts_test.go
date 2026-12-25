package repo

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// logReadRows makes a server log read as the reader writes it: n event rows whose statement is k characters long, in
// time order, then a collector's error row and the read's cursor row.
func logReadRows(n, k int) []map[string]any {
	at := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	rows := make([]map[string]any, 0, n+2)
	for i := range n {
		rows = append(rows, map[string]any{
			"kind": "event", "kind_of": "slow", "at": at.Add(time.Duration(i) * time.Millisecond), "pid": 12345,
			"client": nil, "usename": "app", "datname": "orders", "duration_ms": 0.01,
			"statement": strings.Repeat("x", k), "detail": nil, "source": "serverlog:log:postgresql.log",
			"event_key": fmt.Sprintf("%032x", i),
		})
	}
	rows = append(rows, map[string]any{"kind": "collector_error", "source": "serverlog", "message": "1 log lines skipped"})
	rows = append(rows, map[string]any{"kind": "cursor", "source": "serverlog:log", "read_to": at.Add(time.Duration(n) * time.Millisecond)})
	return rows
}

// TestLogPartsSplitByMarshalledSize: a server log read is split in its order into parts each at or under the bound as
// JSON, every event row once, every other row (the collector's error, the cursor) in the last part alone; a read that
// fits is one part; an empty read is one part that marshals as [], as the one call sent it.
func TestLogPartsSplitByMarshalledSize(t *testing.T) {
	rows := logReadRows(100, 50)
	whole, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	const bound = 2000
	parts, err := logParts(rows, bound)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("LOG PARTS %d rows, %d bytes of JSON, under a bound of %d bytes: %d parts", len(rows), len(whole), bound, len(parts))
	if len(parts) < 2 {
		t.Fatalf("%d part(s); want the read split under the bound", len(parts))
	}
	var events []map[string]any
	for i, p := range parts {
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > bound {
			t.Errorf("part %d of %d is %d bytes of JSON; want at most %d", i+1, len(parts), len(b), bound)
		}
		for _, r := range p {
			if r["kind"] == "event" {
				events = append(events, r)
				continue
			}
			if i != len(parts)-1 {
				t.Errorf("part %d of %d holds a %v row; want every row that is not an event in the last part", i+1, len(parts), r["kind"])
			}
		}
	}
	if len(events) != 100 {
		t.Fatalf("the parts hold %d event rows; want the read's 100, each once", len(events))
	}
	for i, r := range events {
		if r["event_key"] != rows[i]["event_key"] {
			t.Fatalf("event %d of the parts is %v; want %v (the read's order, each once)", i, r["event_key"], rows[i]["event_key"])
		}
	}
	last := parts[len(parts)-1]
	if n := len(last); n < 2 || last[n-2]["kind"] != "collector_error" || last[n-1]["kind"] != "cursor" {
		t.Errorf("the last part ends %v; want the collector's error and the cursor rows", last[max(0, len(last)-2):])
	}
	one, err := logParts(rows, len(whole))
	if err != nil {
		t.Fatal(err)
	}
	if len(one) != 1 || len(one[0]) != len(rows) {
		t.Errorf("a read of %d bytes of JSON under a bound of as many: %d part(s); want one part of its %d rows", len(whole), len(one), len(rows))
	}
	empty, err := logParts(nil, bound)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 1 {
		t.Fatalf("an empty read: %d part(s); want one", len(empty))
	}
	if b, _ := json.Marshal(empty[0]); string(b) != "[]" {
		t.Errorf("an empty read's part marshals as %s; want []", b)
	}
}

// TestLogPartsRowOverTheBoundRidesAlone: an event row whose JSON alone passes the bound is sent, in a part of its own -
// never refused before the store sees it: its JSON can be several times its jsonb form ('<' is written <), and
// the one call that sent the whole read before parts sent that row too.
func TestLogPartsRowOverTheBoundRidesAlone(t *testing.T) {
	rows := logReadRows(10, 50)
	rows[4]["statement"] = strings.Repeat("<", 1000) // 6,000 bytes of JSON, 1,000 as jsonb
	parts, err := logParts(rows, 2000)
	if err != nil {
		t.Fatalf("a read with one row over the bound: %v; want it sent, that row in a part of its own", err)
	}
	found := false
	for i, p := range parts {
		for _, r := range p {
			if r["event_key"] == rows[4]["event_key"] {
				found = true
				if len(p) != 1 {
					t.Errorf("the row over the bound shares part %d of %d with %d other row(s); want it alone", i+1, len(parts), len(p)-1)
				}
			}
		}
	}
	if !found {
		t.Error("the row over the bound is in no part")
	}
}

// TestLogPartsOneRowPerKey: of the event rows that share a time and an event key, the read keeps the one the one call
// keeps (the longest statement and detail together, counted in characters), at the first one's place - a pair whose
// first copy has the longer statement and whose second the longer detail keeps the second whole, never a mix; rows of
// other keys, and the rows that are not events, stay as they are and in their order.
func TestLogPartsOneRowPerKey(t *testing.T) {
	rows := logReadRows(4, 10)
	first, second := rows[1], map[string]any{}
	for k, v := range first {
		second[k] = v
	}
	first["statement"], first["detail"] = strings.Repeat("x", 300), "d"
	second["statement"], second["detail"] = "y", strings.Repeat("é", 400) // 400 characters, 800 bytes
	read := append(append(append([]map[string]any{}, rows[:4]...), second), rows[4:]...)
	got := oneRowPerKey(read)
	var keys []string
	for _, r := range got {
		keys = append(keys, fmt.Sprintf("%v/%v", r["kind"], r["event_key"]))
	}
	t.Logf("LOG PARTS one row a key: %d rows in, %d out: %v", len(read), len(got), keys)
	if len(got) != len(read)-1 {
		t.Fatalf("%d rows kept of %d; want one row fewer (the key read twice once)", len(got), len(read))
	}
	if got[1]["statement"] != "y" || got[1]["detail"] != strings.Repeat("é", 400) {
		t.Errorf("the key read twice keeps statement %.20v / detail %.20v at its first place; want the second copy whole (301 against 401 characters)", got[1]["statement"], got[1]["detail"])
	}
	for i, r := range got {
		want := rows[i] // the copy read twice is dropped, so the rows kept line up with the read's own
		if r["event_key"] != want["event_key"] || r["kind"] != want["kind"] {
			t.Errorf("row %d is %v/%v; want %v/%v (the read's order)", i, r["kind"], r["event_key"], want["kind"], want["event_key"])
		}
	}
}

// TestLogPartsCursorPartAlone: when the read's last events part comes within a few bytes of the bound, the rows that are
// not events (the collector's error, the cursor) do not fit beside it and go in a last part of their own - never past the
// bound, never before an events part.
func TestLogPartsCursorPartAlone(t *testing.T) {
	rows := logReadRows(20, 30)
	events, err := json.Marshal(rows[:20])
	if err != nil {
		t.Fatal(err)
	}
	bound := len(events) + 3
	parts, err := logParts(rows, bound)
	if err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for _, p := range parts {
		b, _ := json.Marshal(p)
		sizes = append(sizes, len(b))
	}
	t.Logf("LOG PARTS the events %d bytes of JSON under a bound of %d: %d parts of %v bytes", len(events), bound, len(parts), sizes)
	if len(parts) != 2 || len(parts[0]) != 20 || len(parts[1]) != 2 {
		t.Fatalf("%d parts; want the 20 events in one part and the error and the cursor in a second of their own", len(parts))
	}
	for _, r := range parts[1] {
		if r["kind"] == "event" {
			t.Errorf("the last part holds an event row; want the error and the cursor alone")
		}
	}
	for i, s := range sizes {
		if s > bound {
			t.Errorf("part %d is %d bytes of JSON; want at most %d", i+1, s, bound)
		}
	}
}

// TestLogPartErrorWords: a failed part's words say what is known - a part before the last leaves the cursor unmoved;
// the last part refused by the server (an error of severity ERROR) stored none of it; any other error on the last
// part - a FATAL or a PANIC from the server, a connection lost - leaves its storing unknown.
func TestLogPartErrorWords(t *testing.T) {
	refused := &pgconn.PgError{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "54000",
		Message: "total size of jsonb array elements exceeds the maximum of 268435455 bytes"}
	// an administrator's shutdown: the server's FATAL can reach the collector after the part's commit
	fatal := &pgconn.PgError{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01",
		Message: "terminating connection due to administrator command"}
	cases := []struct {
		i, n          int
		err           error
		want, notSaid string
	}{
		{1, 3, refused, "part 2 of 3 of the read (the parts before it stored, the cursor unmoved)", "not known"},
		{2, 3, refused, "part 3 of 3 of the read, the last, refused (the parts before it stored, the cursor unmoved)", "not known"},
		{2, 3, errors.New("unexpected EOF"), "part 3 of 3 of the read, the last (the parts before it stored; whether this part and the cursor it carries were stored is not known)", "cursor unmoved"},
		{2, 3, fatal, "part 3 of 3 of the read, the last (the parts before it stored; whether this part and the cursor it carries were stored is not known)", "refused"},
	}
	for _, c := range cases {
		got := partError(c.i, c.n, c.err)
		t.Logf("LOG PARTS part %d of %d, %T: %v", c.i+1, c.n, c.err, got)
		if !strings.HasPrefix(got.Error(), c.want+": ") || strings.Contains(got.Error(), c.notSaid) || !errors.Is(got, c.err) {
			t.Errorf("part %d of %d, %v: the words %q; want them to open %q, not to say %q, and to wrap the error", c.i+1, c.n, c.err, got, c.want, c.notSaid)
		}
	}
}
