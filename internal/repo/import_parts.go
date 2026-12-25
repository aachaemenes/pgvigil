package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

// ImportPartMaxJSON is the most JSON text one part of a server log read may hold when it is handed to its import.
// PostgreSQL stores a jsonb array's elements in at most 268,435,455 bytes (JENTRY_OFFLENMASK 0x0FFFFFFF,
// src/include/utils/jsonb.h, the same in 13's source and the newest): a payload past it is refused whole. A server log
// event row measured as jsonb is about 1.17 times its JSON text (315.6 against 269.9 bytes a row for the shortest lines
// the reader keeps, measured by the store on 13 and 18), so 128 MiB of text is about 157 MB as jsonb - the margin left
// under the limit covers a row whose jsonb form is under twice its text (twice 128 MiB is one byte over the limit, and
// the store also counts each element's entry and the array's header).
const ImportPartMaxJSON = 128 << 20

// importLogReadParts hands a log reader's read to its import in parts (logParts under maxJSON). Each part is one call
// of the collection's import function, so each part is its own transaction: a part refused or failed leaves the parts
// before it stored and the cursor - in the last part alone - where it was, and the next run reads the same lines again
// from that cursor; import_logs stores a line it already holds once, by its time and event key, and fills a stored
// line's statement or detail in when the re-read carries longer text. It returns the parts the store took.
func (r *Repo) importLogReadParts(ctx context.Context, instanceID int, collection string, snapshotAt time.Time, rows []map[string]any, maxJSON int) (int, error) {
	parts, err := logParts(oneRowPerKey(rows), maxJSON)
	if err != nil {
		return 0, err
	}
	for i, p := range parts {
		if err := r.importCall(ctx, instanceID, collection, snapshotAt, p); err != nil {
			if len(parts) > 1 {
				return i, partError(i, len(parts), err)
			}
			return i, err
		}
	}
	return len(parts), nil
}

// partError says what is known of the read when part i (from 0) of n failed. The parts before it are stored, each its
// own committed transaction. A part before the last leaves the cursor unmoved: the cursor rides the last part. The last
// part refused by the server - an error of severity ERROR, which answers the statement - stored none of its rows; any
// other error on the last part - the server's FATAL or PANIC (an administrator's shutdown, a crash), a connection lost,
// a context ended - can come after the server committed it, so whether it and the cursor were stored is not known from
// here (the next run reads from the cursor the store holds, and stores a line once). The severity is read unlocalized
// where the server sends it (9.6 and later), else as sent.
func partError(i, n int, err error) error {
	var pe *pgconn.PgError
	switch {
	case i < n-1:
		return fmt.Errorf("part %d of %d of the read (the parts before it stored, the cursor unmoved): %w", i+1, n, err)
	case errors.As(err, &pe) && pgSeverity(pe) == "ERROR":
		return fmt.Errorf("part %d of %d of the read, the last, refused (the parts before it stored, the cursor unmoved): %w", i+1, n, err)
	default:
		return fmt.Errorf("part %d of %d of the read, the last (the parts before it stored; whether this part and the cursor it carries were stored is not known): %w", i+1, n, err)
	}
}

// pgSeverity is a server error's severity, unlocalized where the server sent that field.
func pgSeverity(pe *pgconn.PgError) string {
	if pe.SeverityUnlocalized != "" {
		return pe.SeverityUnlocalized
	}
	return pe.Severity
}

// oneRowPerKey keeps one event row of a time and an event key, as import_logs keeps one in a call (its DISTINCT ON
// over the payload: the row with the longest statement and detail together), at the place of the first; every other
// row as it is. A line read twice in one read (the readers' overlap, a split entry read whole) then never reaches two
// parts: two parts would store the first copy and fill its statement and its detail separately from the second, a mix
// of the two that one call never stores. Equal lengths keep the first.
func oneRowPerKey(rows []map[string]any) []map[string]any {
	type key struct{ at, eventKey string }
	at := make(map[key]int)
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		if r["kind"] != "event" {
			out = append(out, r)
			continue
		}
		t, _ := json.Marshal(r["at"]) // the payload's own text of the time, as the one call reads r->>'at'
		k := key{string(t), fmt.Sprint(r["event_key"])}
		if i, seen := at[k]; seen {
			if textChars(r) > textChars(out[i]) {
				out[i] = r
			}
			continue
		}
		at[k] = len(out)
		out = append(out, r)
	}
	return out
}

// textChars is a row's statement and detail together in characters, as PostgreSQL's length() counts them.
func textChars(r map[string]any) int {
	s, _ := r["statement"].(string)
	d, _ := r["detail"].(string)
	return utf8.RuneCountInString(s) + utf8.RuneCountInString(d)
}

// logParts splits a log read's rows into the parts its import takes, in the rows' order: the event rows, as many to a
// part as its marshalled JSON keeps at or under maxJSON; every other row (the cursor, a collector's error, anything
// that is not an event) in the LAST part alone, so a part refused or failed before it leaves the cursor where it was.
// An event row whose JSON alone passes the bound is a part of its own, never refused here: the store, which took the
// whole read in one call before parts, takes or refuses that row as it would have then, so every part is a subset of
// the read's rows and a read the one call took is taken in parts too. (The server log reader cuts a row's statement and
// detail at 16,384 bytes each, so its rows stay far under the bound; the rule is the subset's, not a path it takes.)
// An empty read is one part that marshals as [], as the one call sent it.
func logParts(rows []map[string]any, maxJSON int) ([][]map[string]any, error) {
	var events, rest []map[string]any
	var sizes []int
	for _, r := range rows {
		if r["kind"] != "event" {
			rest = append(rest, r)
			continue
		}
		b, err := json.Marshal(r)
		if err != nil {
			return nil, fmt.Errorf("a log row could not be marshalled: %w", err)
		}
		events = append(events, r)
		sizes = append(sizes, len(b))
	}
	restSize := 0
	for _, r := range rest {
		b, err := json.Marshal(r)
		if err != nil {
			return nil, fmt.Errorf("a log row could not be marshalled: %w", err)
		}
		restSize += len(b) + 1
	}
	// a part's JSON is '[' + its rows joined by ',' + ']'
	var parts [][]map[string]any
	var cur []map[string]any
	size := 2
	for i, r := range events {
		add := sizes[i]
		if len(cur) > 0 {
			add++
		}
		if len(cur) > 0 && size+add > maxJSON {
			parts = append(parts, cur)
			cur, size, add = nil, 2, sizes[i]
		}
		cur = append(cur, r)
		size += add
	}
	if len(rest) > 0 {
		if len(cur) > 0 && size+restSize > maxJSON {
			parts = append(parts, cur)
			cur = nil
		}
		cur = append(cur, rest...)
	}
	if len(cur) > 0 {
		parts = append(parts, cur)
	}
	if len(parts) == 0 {
		parts = append(parts, []map[string]any{})
	}
	return parts, nil
}
