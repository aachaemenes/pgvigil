package collect

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// roadBatch is a CloudWatch batch of one stream: a listed sentence followed by a DETAIL line of its own, a listed
// sentence that goes on with words of its own after its last literal (a sentence that ends in a path slot takes the
// rest of the line as the path), a listed sentence whose path is outside the data directory, an error no
// sentence takes, a WARNING and an ERROR of one pid in one second, two slow statements of one pid in one second with
// different durations, and a second listed sentence. The word Smith stands for a customer's word wherever it is.
func roadBatch() []cwEvent {
	lines := []string{
		"2026-12-15 10:00:01 UTC:10.0.0.5(5001):app@shop:[4242]:ERROR:  invalid page in block 7 of relation base/16384/16385",
		"2026-12-15 10:00:01 UTC:10.0.0.5(5001):app@shop:[4242]:DETAIL:  customer Smith",
		"2026-12-15 10:00:02 UTC:10.0.0.5(5001):app@shop:[4242]:ERROR:  MultiXactId 78 has not been created yet -- apparent wraparound, exporting Smith",
		"2026-12-15 10:00:02 UTC:10.0.0.5(5001):app@shop:[4242]:DETAIL:  customer Smith",
		"2026-12-15 10:00:03 UTC:10.0.0.5(5001):app@shop:[4242]:ERROR:  invalid page in block 9 of relation /srv/Smith/orders",
		"2026-12-15 10:00:04 UTC:10.0.0.5(5001):app@shop:[4242]:ERROR:  Duplicate user ID: Smith",
		"2026-12-15 10:00:05 UTC:10.0.0.5(5002):app@shop:[4243]:WARNING:  customer Smith flagged",
		"2026-12-15 10:00:05 UTC:10.0.0.5(5002):app@shop:[4243]:ERROR:  customer Smith refused",
		"2026-12-15 10:00:06 UTC:10.0.0.5(5003):app@shop:[4244]:LOG:  duration: 12.500 ms  statement: select 1",
		"2026-12-15 10:00:06 UTC:10.0.0.5(5003):app@shop:[4244]:LOG:  duration: 13.500 ms  statement: select 1",
		"2026-12-15 10:00:07 UTC:10.0.0.5(5001):app@shop:[4242]:ERROR:  MultiXactId 77 has not been created yet -- apparent wraparound",
	}
	base := time.Date(2026, 12, 15, 10, 0, 1, 0, time.UTC)
	evs := make([]cwEvent, 0, len(lines))
	for i, l := range lines {
		evs = append(evs, cwEvent{Stream: "s", Time: base.Add(time.Duration(i) * 100 * time.Millisecond), Message: l})
	}
	return evs
}

// roadRows is the batch's rows as the collector stores them under mode.
func roadRows(mode string) []Row {
	from := time.Date(2026, 12, 15, 9, 59, 0, 0, time.UTC)
	rows := logRows(roadBatch(), "cloudwatch:/g", from, time.UTC, false)
	applyTextPolicy(rows, mode)
	return rows
}

// roadEvents is the event rows of rows, in order.
func roadEvents(rows []Row) []Row {
	var out []Row
	for _, r := range rows {
		if r["kind"] == "event" {
			out = append(out, r)
		}
	}
	return out
}

// roadKeyOf is the 'road' key over a stored row's own columns: what the key must be under normalized and none.
func roadKeyOf(t *testing.T, r Row) string {
	t.Helper()
	kind, _ := r["kind_of"].(string)
	source, _ := r["source"].(string)
	at, _ := r["at"].(time.Time)
	var pid *int
	if p, ok := r["pid"].(int); ok {
		pid = &p
	}
	level, _ := r["level"].(string)
	var dur *float64
	if d, ok := r["duration_ms"].(float64); ok {
		dur = &d
	}
	form, _ := r["message"].(string)
	return logparse.RoadKey(logparse.RoadTag, kind, source, at, pid, level, dur, form)
}

// TestRoadStoreStep: under normalized and none a PostgreSQL log event keeps its words only as a whole sentence of the
// road's list - the message is the sentence's stored form, the detail of a kind whose detail is the message is that
// form alone (no DETAIL line of its own), any other message is the cut mark with no detail - its time is stored to the
// microsecond, and its key is the 'road' key over its stored columns. Every event keeps its kind and its count, two
// events that differ only in level or duration stay two rows, and a re-read makes the same keys. Under full nothing
// changes. The matcher's form rides no row to the repository under any setting.
func TestRoadStoreStep(t *testing.T) {
	red := func(f string, a ...any) { t.Errorf("ROADSTORE: red - "+f, a...) }

	full := roadEvents(roadRows("full"))
	raw := roadEvents(logRows(roadBatch(), "cloudwatch:/g", time.Date(2026, 12, 15, 9, 59, 0, 0, time.UTC), time.UTC, false))
	if len(full) != 9 || len(raw) != len(full) {
		t.Fatalf("the batch gives %d events under full and %d as read, want 9 each", len(full), len(raw))
	}
	for i, r := range full {
		if _, has := r["road_form"]; has {
			red("full: event %d carries the matcher's form to the repository", i)
		}
		if r["event_key"] != raw[i]["event_key"] || r["message"] != raw[i]["message"] {
			red("full: event %d changed (key %v, message %v; as read %v, %v)", i, r["event_key"], r["message"], raw[i]["event_key"], raw[i]["message"])
		}
	}

	for _, mode := range []string{"normalized", "none"} {
		evs := roadEvents(roadRows(mode))
		if fmt.Sprint(kinds(roadRows(mode))) != fmt.Sprint(kinds(roadRows("full"))) || len(evs) != len(full) {
			red("%s: kinds %v, want %v (no event dropped, none changes its kind)", mode, kinds(roadRows(mode)), kinds(roadRows("full")))
			continue
		}
		keys := map[string]int{}
		for i, r := range evs {
			if _, has := r["road_form"]; has {
				red("%s: event %d carries the matcher's form to the repository", mode, i)
			}
			for k, v := range r {
				if s, ok := v.(string); ok && strings.Contains(s, "Smith") {
					red("%s: event %d stores a customer's word in %s: %q", mode, i, k, s)
				}
			}
			if at, ok := r["at"].(time.Time); !ok || !at.Equal(logparse.RoadAt(at)) || at.Location() != time.UTC {
				red("%s: event %d's time %v is not stored in UTC to the microsecond", mode, i, r["at"])
			}
			if want := roadKeyOf(t, r); r["event_key"] != want {
				red("%s: event %d's key %v, want the 'road' key over its stored columns %s", mode, i, r["event_key"], want)
			}
			if k, _ := r["event_key"].(string); k != "" {
				keys[k]++
			}
		}
		if len(keys) != len(evs) {
			red("%s: %d keys for %d events (two levels or two durations of one pid in one second are two rows)", mode, len(keys), len(evs))
		}
		want := []struct{ kind, message, detail string }{
			{"corruption", "invalid page in block 7 of relation base/16384/16385", "invalid page in block 7 of relation base/16384/16385"},
			{"corruption", logparse.RoadCut, ""},
			{"corruption", "invalid page in block 9 of relation <path>", "invalid page in block 9 of relation <path>"},
			{"error", logparse.RoadCut, ""},
			{"error", logparse.RoadCut, ""},
			{"error", logparse.RoadCut, ""},
			{"slow", "", ""},
			{"slow", "", ""},
			{"corruption", "MultiXactId 77 has not been created yet -- apparent wraparound", "MultiXactId 77 has not been created yet -- apparent wraparound"},
		}
		for i, w := range want {
			r := evs[i]
			msg, _ := r["message"].(string)
			det, _ := r["detail"].(string)
			if r["kind_of"] != w.kind || msg != w.message || det != w.detail {
				red("%s: event %d is %v %q with detail %q, want %s %q with detail %q", mode, i, r["kind_of"], msg, det, w.kind, w.message, w.detail)
			}
		}
		again := roadEvents(roadRows(mode))
		for i := range evs {
			if again[i]["event_key"] != evs[i]["event_key"] {
				red("%s: event %d's key changed on a re-read", mode, i)
			}
		}
	}

	// the server-log reader stores through the same step
	lp, err := compilePrefix("%m [%p] %q%u@%d ")
	if err != nil {
		t.Fatal(err)
	}
	line := "2026-12-15 02:00:01.123 PST [4242] app@shop ERROR:  invalid page in block 7 of relation base/16384/16385\n"
	end := time.Date(2026, 12, 15, 2, 0, 1, 123e6, pst)
	d := &memDir{files: map[string]string{"a.log": line}, mod: map[string]time.Time{"a.log": end}}
	rows, err := serverlogRows(context.Background(), d, lp, fixedZone(pst), "serverlog:log", end.Add(-time.Minute), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	applyTextPolicy(rows, "none")
	sevs := roadEvents(rows)
	if len(sevs) != 1 {
		t.Fatalf("the server log gives %d events, want 1", len(sevs))
	}
	if r := sevs[0]; r["message"] != "invalid page in block 7 of relation base/16384/16385" || r["source"] != "serverlog:log:a.log" ||
		r["event_key"] != roadKeyOf(t, r) {
		red("the server log under none: message %v, source %v, key %v (want the 'road' key %s)", r["message"], r["source"], r["event_key"], roadKeyOf(t, r))
	}
}
