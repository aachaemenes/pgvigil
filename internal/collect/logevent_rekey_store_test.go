package collect

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/jackc/pgx/v5"
)

// rekeyMark is the value every covered setting the re-key rows plant holds.
const rekeyMark = "Lk1rekey"

// rekeyEvent is one stored log event of the re-key rows: its kind, its statement and detail as the entry was read, and
// whether migrate's rewrite must make its key again (the mask changes its stored text).
type rekeyEvent struct {
	name, kind, stmt, det string
	rekey                 bool
}

// rekeyEvents are the stored events of every mode. A stored error kind's first line is the server's own sentence and
// quotes no statement (logparse puts a STATEMENT line in statement), so the error rows hold the value in the statement
// and on a DETAIL continuation line.
func rekeyEvents() []rekeyEvent {
	set := "SET app.api_token = '" + rekeyMark + "'"
	return []rekeyEvent{
		{"slow, the value on its first line", "slow", set, "", true},
		{"slow, the value on a continuation line", "slow", "SELECT 1;\n" + set, "", true},
		{"timeout, the value in its statement", "timeout", set, "canceling statement due to statement timeout", true},
		{"crash, the value on a DETAIL continuation line", "crash", "", "server process (PID 7) was terminated by signal 9: Killed\nFailed process was running: " + set, true},
		{"lock wait, the value in its statement", "lock_wait", set, "process 7 still waiting for ShareLock on transaction 9 after 1000.123 ms", true},
		{"slow, set_config's name and value bound as parameters", "slow", "select set_config($1, $2, false)", "parameters: $1 = 'app.api_token', $2 = '" + rekeyMark + "'", true},
		// under normalized the normalizer writes each of the next three's literals as '?', so the stored text holds no
		// head and only the mode tells migrate that the raw first line may have held the value
		{"slow, set_config with constants", "slow", "SELECT set_config('app.api_token', '" + rekeyMark + "', false)", "", true},
		{"slow, a DO body that sets a covered name", "slow", "DO $$ BEGIN SET LOCAL app.api_token = '" + rekeyMark + "'; END $$", "", true},
		{"slow, a dblink_exec string that sets a covered name", "slow", "SELECT dblink_exec('d', 'SET app.api_token = ''" + rekeyMark + "''')", "", true},
		{"slow, no covered setting", "slow", "SELECT 2", "", false},
	}
}

// rekeyWanted is whether migrate must make a stored event's key again: where the mask changes its text, and wherever
// the event stores a statement, whatever the instance's query_text setting (a key read over the raw first line is a
// digest of the unmasked line, and has no place beside a masked text).
func rekeyWanted(e rekeyEvent, _ string, storedStmt any) bool {
	return e.rekey || storedStmt != nil
}

// seedRekeyRow stores one log event of the instance as v0.3.0 stored it: the texts under the mode's policy, and the key
// the reader made over the raw first line (here a fixed stand-in, since the store keeps no first line).
func seedRekeyRow(ctx context.Context, t *testing.T, conn *pgx.Conn, id, pid int, at time.Time, kind string, stmt, det any, key string) {
	t.Helper()
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key, statement, detail)
	  VALUES ($1, $2, $3, $4, 'serverlog:f', $5, $6, $7)`, id, at, kind, pid, key, stmt, det); err != nil {
		t.Fatalf("seed %s: %v", kind, err)
	}
}

// storedRekey reads one stored event of the instance by its pid: its key and its two texts.
func storedRekey(ctx context.Context, t *testing.T, conn *pgx.Conn, id, pid int) (key, text string) {
	t.Helper()
	var s, d string
	if err := conn.QueryRow(ctx, `SELECT event_key, coalesce(statement, ''), coalesce(detail, '') FROM pgvigil.log_events WHERE instance_id = $1 AND pid = $2`,
		id, pid).Scan(&key, &s, &d); err != nil {
		t.Fatalf("read pid %d: %v", pid, err)
	}
	return key, s + "\n" + d
}

// TestStoredLogEventKeysRemadeWhereTheTextChanged (PGVIGIL_REPO_DSN): a log event's key is md5 over the entry's first
// line as read, and the store keeps no first line, so migrate cannot tell whether that line held a covered value. Under
// mask_settings on the rewrite makes the key again for every row whose statement or detail the mask changes - wherever
// in the text the value stands, a parameter list beside set_config included - for every row that stores a statement,
// whatever the instance's query_text setting (a raw-line key is a digest of the unmasked line) - and, at the
// instance's first rewrite under on (no record of its settings, or one that says off), for every row that stores
// neither text (stored under query_text none). No stored key is then a digest of a raw line. A row that stores only a
// detail the mask leaves keeps its key, a second call changes nothing, and a textless row stored after the record says
// on keeps its key.
func TestStoredLogEventKeysRemadeWhereTheTextChanged(t *testing.T) {
	for _, mode := range []string{"full", "normalized"} {
		t.Run(mode, func(t *testing.T) {
			ctx, _, conn, id := storeForRows(t, "rekey-"+mode)
			at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
			if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
			evs := rekeyEvents()
			want := make([]bool, len(evs))
			for i, e := range evs {
				r := Row{"kind_of": e.kind, "statement": nilIfEmpty(e.stmt), "detail": nilIfEmpty(e.det)}
				applyTextPolicy([]Row{r}, mode)
				want[i] = rekeyWanted(e, mode, r["statement"])
				seedRekeyRow(ctx, t, conn, id, 100+i, at, e.kind, r["statement"], r["detail"], "raw-"+strconv.Itoa(100+i))
			}
			if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: mode, MaskSettings: "on"}); err != nil {
				t.Fatalf("REKEY: red - the rewrite failed: %v", err)
			}
			for i, e := range evs {
				key, text := storedRekey(ctx, t, conn, id, 100+i)
				t.Logf("REKEY %s %s: key %s", mode, e.name, key)
				switch {
				case want[i] && key == "raw-"+strconv.Itoa(100+i):
					t.Errorf("REKEY: red - %s, %s: the key read over the raw first line stays", mode, e.name)
				case !want[i] && key != "raw-"+strconv.Itoa(100+i):
					t.Errorf("REKEY: red - %s, %s: its key changed (%s), and the mask had nothing to change", mode, e.name, key)
				}
				if strings.Contains(text, rekeyMark) {
					t.Errorf("REKEY: red - %s, %s: the stored text still holds the value: %q", mode, e.name, text)
				}
			}
			again, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: mode, MaskSettings: "on"})
			if err != nil || again.LogEvents != 0 {
				t.Errorf("REKEY: red - %s: the second call changed %d log events (err %v), want 0", mode, again.LogEvents, err)
			}
		})
	}
	t.Run("none", func(t *testing.T) {
		ctx, _, conn, id := storeForRows(t, "rekey-none")
		at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
		seedRekeyRow(ctx, t, conn, id, 201, at, "slow", nil, nil, "raw-201")
		seedRekeyRow(ctx, t, conn, id, 202, at, "crash", nil, nil, "raw-202")
		if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "none", MaskSettings: "on"}); err != nil {
			t.Fatalf("REKEY: red - the rewrite failed: %v", err)
		}
		for _, pid := range []int{201, 202} {
			if key, _ := storedRekey(ctx, t, conn, id, pid); key == "raw-"+strconv.Itoa(pid) {
				t.Errorf("REKEY: red - none, pid %d: a row that stores no text keeps the key read over its raw first line at the instance's first rewrite", pid)
			}
		}
		again, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "none", MaskSettings: "on"})
		if err != nil || again.LogEvents != 0 {
			t.Errorf("REKEY: red - none: the second call changed %d log events (err %v), want 0", again.LogEvents, err)
		}
		// the record migrate writes last: from then on the reader makes every key over the masked line
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by)
		  VALUES ($1, 'none', 'on', 'migrate')`, id); err != nil {
			t.Fatal(err)
		}
		seedRekeyRow(ctx, t, conn, id, 203, at.Add(time.Minute), "slow", nil, nil, "reader-203")
		if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "none", MaskSettings: "on"}); err != nil {
			t.Fatal(err)
		}
		if key, _ := storedRekey(ctx, t, conn, id, 203); key != "reader-203" {
			t.Errorf("REKEY: red - none: a row stored after the record says on had its key changed (%s)", key)
		}
	})
	t.Run("normalized texts, the file now full or none", func(t *testing.T) {
		// the three texts the normalizer stores with no head: the raw first line held the value, and nothing in the
		// stored row says so - only the record (none, or one that says off) tells migrate the rewrite is the first
		var normalizedOnly []rekeyEvent
		for _, e := range rekeyEvents() {
			if strings.HasPrefix(e.name, "slow, set_config with constants") || strings.HasPrefix(e.name, "slow, a DO body") ||
				strings.HasPrefix(e.name, "slow, a dblink_exec string") {
				normalizedOnly = append(normalizedOnly, e)
			}
		}
		for _, rec := range []string{"no record", "a record of normalized and off"} {
			for _, file := range []string{"full", "none"} {
				name := rec + ", the file " + file
				t.Run(name, func(t *testing.T) {
					ctx, _, conn, id := storeForRows(t, "rekey-norm-"+strconv.Itoa(len(rec))+"-"+file)
					at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
					if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
					if rec != "no record" {
						if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by)
						  VALUES ($1, 'normalized', 'off', 'migrate')`, id); err != nil {
							t.Fatal(err)
						}
					}
					for i, e := range normalizedOnly {
						r := Row{"kind_of": e.kind, "statement": nilIfEmpty(e.stmt), "detail": nilIfEmpty(e.det)}
						applyTextPolicy([]Row{r}, "normalized")
						seedRekeyRow(ctx, t, conn, id, 400+i, at, e.kind, r["statement"], r["detail"], "raw-"+strconv.Itoa(400+i))
					}
					if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: file, MaskSettings: "on"}); err != nil {
						t.Fatalf("REKEYREC: red - the rewrite failed: %v", err)
					}
					for i, e := range normalizedOnly {
						key, text := storedRekey(ctx, t, conn, id, 400+i)
						t.Logf("REKEYREC %s, %s: stored %q, key %s", name, e.name, text, key)
						if key == "raw-"+strconv.Itoa(400+i) {
							t.Errorf("REKEYREC: red - %s, %s: stored under normalized, it keeps the key read over its raw first line", name, e.name)
						}
					}
				})
			}
		}
	})
	t.Run("normalized, the record on", func(t *testing.T) {
		// under query_text normalized every stored event that holds a statement takes the new key at every migrate, the
		// first or not: a collector older than this release, still running after the record says on, stores a key read
		// over the raw first line beside a text that cannot show whether that line held a value
		ctx, _, conn, id := storeForRows(t, "rekey-norm-on")
		at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by)
		  VALUES ($1, 'normalized', 'on', 'migrate')`, id); err != nil {
			t.Fatal(err)
		}
		r := Row{"kind_of": "slow", "statement": "SELECT set_config('app.api_token', '" + rekeyMark + "', false)"}
		applyTextPolicy([]Row{r}, "normalized")
		seedRekeyRow(ctx, t, conn, id, 501, at, "slow", r["statement"], nil, "raw-501")
		if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "normalized", MaskSettings: "on"}); err != nil {
			t.Fatalf("REKEYREC: red - the rewrite failed: %v", err)
		}
		if key, text := storedRekey(ctx, t, conn, id, 501); key == "raw-501" {
			t.Errorf("REKEYREC: red - normalized, the record on: %q keeps the key read over its raw first line", text)
		}
	})
	t.Run("full, the collector's own rows under on", func(t *testing.T) {
		// NO re-key: rows a collector of this release stored under full with mask_settings on, as the file reader stores
		// them (parsed, logEventRow, applySettingsMask, imported) - their keys are already over the masked first line, so
		// migrate changes none, and the entry whose first line held the value carries the key over its masked line
		ctx, r, conn, id := storeForRows(t, "rekey-own")
		now := time.Now().UTC().Truncate(time.Second)
		if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, now); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by)
		  VALUES ($1, 'full', 'on', 'collector')`, id); err != nil {
			t.Fatal(err)
		}
		sec := now.Add(-time.Minute).Format("2006-01-02 15:04:05")
		line := func(pid, level, msg string) string {
			return sec + " UTC:[local]:app@shop:[" + pid + "]:" + level + ":  " + msg + "\n"
		}
		firstLine := "duration: 150.2 ms  statement: SET app.api_token = '" + rekeyMark + "'"
		text := line("601", "LOG", firstLine) +
			line("602", "LOG", "process 602 still waiting for ShareLock on transaction 5 after 1000.123 ms") +
			line("602", "STATEMENT", "SET app.api_token = '"+rekeyMark+"'; UPDATE t SET a = 1") +
			line("603", "LOG", "duration: 12.0 ms  statement: SELECT 3")
		parsed, err := logparse.ParseIn(strings.NewReader(text), time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		var rows []Row
		var maskedKey, rawKey string
		for _, p := range parsed {
			row := logEventRow(p, "serverlog", "f")
			if p.PID == 601 {
				rawKey, _ = row["event_key"].(string)
				m, _ := maskCoveredSettings(p.Key)
				maskedKey = logEventKey(string(p.Kind), "f", m)
			}
			rows = append(rows, row)
		}
		applySettingsMask(rows, "on")
		if err := r.Import(ctx, id, "serverlog", now, rows); err != nil {
			t.Fatal(err)
		}
		before := map[int]string{}
		for _, pid := range []int{601, 602, 603} {
			before[pid], _ = storedRekey(ctx, t, conn, id, pid)
		}
		if before[601] != maskedKey || before[601] == rawKey {
			t.Errorf("REKEYOWN: red - the collector stored pid 601 under the key %s, want the key over its masked first line %s (the raw line's: %s)",
				before[601], maskedKey, rawKey)
		}
		w, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"})
		if err != nil {
			t.Fatalf("REKEYOWN: red - the rewrite failed: %v", err)
		}
		if w.LogEvents != 0 {
			t.Errorf("REKEYOWN: red - migrate changed %d of the collector's own rows, want 0", w.LogEvents)
		}
		for _, pid := range []int{601, 602, 603} {
			if key, _ := storedRekey(ctx, t, conn, id, pid); key != before[pid] {
				t.Errorf("REKEYOWN: red - pid %d: its key changed from %s to %s", pid, before[pid], key)
			}
		}
		t.Logf("REKEYOWN: 0 changed; pid 601 keyed over its masked first line (%s)", before[601])
	})
	t.Run("off then on", func(t *testing.T) {
		ctx, _, conn, id := storeForRows(t, "rekey-offon")
		at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id) })
		// under off the reader keeps the key over the raw line; turning on rewrites what off stored
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by)
		  VALUES ($1, 'none', 'off', 'migrate')`, id); err != nil {
			t.Fatal(err)
		}
		seedRekeyRow(ctx, t, conn, id, 301, at, "slow", nil, nil, "raw-301")
		if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "none", MaskSettings: "on"}); err != nil {
			t.Fatalf("REKEY: red - the rewrite failed: %v", err)
		}
		if key, _ := storedRekey(ctx, t, conn, id, 301); key == "raw-301" {
			t.Errorf("REKEY: red - off then on: a row that stores no text, stored under off, keeps the key read over its raw first line")
		}
	})
}
