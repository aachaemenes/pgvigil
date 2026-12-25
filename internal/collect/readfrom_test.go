package collect

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestReadFromWholeSecond: both log readers start a run on a whole second in UTC - the stored cursor less the overlap,
// or the first read's span back from now, cut down to its second - so a stored event's time is read again whenever
// its second is, and each reader's cursor row carries that start as read_from beside read_to (the import's claim of a
// re-read row by its place reads it). A cursor read error stops the run.
func TestReadFromWholeSecond(t *testing.T) {
	red := func(f string, a ...any) { t.Errorf("READFROM: red - "+f, a...) }
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 5, 7, 900e6, time.UTC)
	at := func(ts time.Time) CursorFunc {
		return func(context.Context, string) (time.Time, bool, error) { return ts, true, nil }
	}
	none := func(context.Context, string) (time.Time, bool, error) { return time.Time{}, false, nil }
	for _, c := range []struct {
		name string
		cur  CursorFunc
		want time.Time
	}{
		{"a cursor with a fraction", at(time.Date(2026, 12, 15, 10, 5, 7, 654321e3, time.UTC)), time.Date(2026, 12, 15, 10, 0, 7, 0, time.UTC)},
		{"a cursor on a whole second", at(time.Date(2026, 12, 15, 10, 5, 7, 0, time.UTC)), time.Date(2026, 12, 15, 10, 0, 7, 0, time.UTC)},
		{"a cursor read in another zone", at(time.Date(2026, 12, 15, 2, 5, 7, 5e8, pst)), time.Date(2026, 12, 15, 10, 0, 7, 0, time.UTC)},
		{"no cursor: the first read", none, time.Date(2026, 12, 15, 9, 5, 7, 0, time.UTC)},
	} {
		got, err := readFrom(ctx, c.cur, "cloudwatch:/g", now)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !got.Equal(c.want) || got.Location() != time.UTC {
			red("%s: the read starts at %v, want %v (a whole second in UTC)", c.name, got, c.want)
		}
	}
	bad := func(context.Context, string) (time.Time, bool, error) {
		return time.Time{}, false, errors.New("no store")
	}
	if _, err := readFrom(ctx, bad, "cloudwatch:/g", now); err == nil {
		t.Error("a cursor read error was not returned")
	}

	from := time.Date(2026, 12, 15, 10, 0, 7, 0, time.UTC)
	cursorOf := func(rows []Row) Row {
		for _, r := range rows {
			if r["kind"] == "cursor" {
				return r
			}
		}
		return nil
	}
	if cur := cursorOf(logRows(roadBatch(), "cloudwatch:/g", from, time.UTC, false)); cur == nil {
		t.Fatal("the CloudWatch reader sent no cursor row")
	} else if rf, ok := cur["read_from"].(time.Time); !ok || !rf.Equal(from) {
		red("the CloudWatch reader's cursor row carries read_from %v, want the read's start %v", cur["read_from"], from)
	}
	lp, err := compilePrefix("%m [%p] %q%u@%d ")
	if err != nil {
		t.Fatal(err)
	}
	line := "2026-12-15 02:00:08.123 PST [4242] app@shop ERROR:  invalid page in block 7 of relation base/16384/16385\n"
	end := time.Date(2026, 12, 15, 2, 0, 8, 123e6, pst)
	d := &memDir{files: map[string]string{"a.log": line}, mod: map[string]time.Time{"a.log": end}}
	rows, err := serverlogRows(ctx, d, lp, fixedZone(pst), "serverlog:log", from, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if cur := cursorOf(rows); cur == nil {
		t.Fatal("the server-log reader sent no cursor row")
	} else if rf, ok := cur["read_from"].(time.Time); !ok || !rf.Equal(from) {
		red("the server-log reader's cursor row carries read_from %v, want the read's start %v", cur["read_from"], from)
	}
}
