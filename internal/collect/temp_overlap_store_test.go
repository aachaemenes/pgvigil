package collect

import (
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestTempFileBytesReadTwiceAcrossTheOverlap (PGVIGIL_REPO_DSN), a fact row: a temporary-file entry whose statement
// sets a covered setting is stored as v0.3.0 stored it (no settings mask, its key over the raw first line). migrate
// gives it a new key (the mask changed its statement). The first read after migrate reads the same entry again inside
// its five-minute overlap and stores it once more, so the hour's logged temporary-file bytes the memory import counts
// are twice the file's size. It fails only if they are not: the README sentence that names this count rests on it.
func TestTempFileBytesReadTwiceAcrossTheOverlap(t *testing.T) {
	ctx, r, conn, id := storeForRows(t, "temp-overlap")
	now := time.Now().UTC().Truncate(time.Second)
	h := now.Truncate(time.Hour).Add(-2 * time.Hour)
	at := h.Add(10 * time.Minute)
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id)
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.temp_sample WHERE instance_id = $1`, id)
	})
	sec := at.Format("2006-01-02 15:04:05")
	text := sec + ` UTC:[local]:app@shop:[4301]:LOG:  temporary file: path "base/pgsql_tmp/pgsql_tmp4301.0", size 1048576` + "\n" +
		sec + ` UTC:[local]:app@shop:[4301]:STATEMENT:  SELECT set_config('app.api_token', 'Lk1temp', false), x FROM t ORDER BY x` + "\n"
	read := func(mask bool) {
		t.Helper()
		parsed, err := logparse.ParseIn(strings.NewReader(text), time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		var rows []Row
		for _, p := range parsed {
			rows = append(rows, logEventRow(p, "serverlog", "f"))
		}
		if mask {
			applySettingsMask(rows, "on")
		}
		if err := r.Import(ctx, id, "serverlog", now, rows); err != nil {
			t.Fatal(err)
		}
	}
	read(false) // v0.3.0's read: no settings mask
	if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"}); err != nil {
		t.Fatalf("TEMPOVERLAP: the rewrite failed: %v", err)
	}
	read(true) // the first read after migrate, inside its overlap
	var events int64
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND kind = 'temp_file'`, id).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SELECT pgvigil.import_temp_files($1, $2, $3::jsonb)`, id, now,
		`[{"kind":"state","data_bytes":10485760,"block_size":8192}]`); err != nil {
		t.Fatalf("TEMPOVERLAP: the memory import failed: %v", err)
	}
	var bytes, files int64
	if err := conn.QueryRow(ctx, `SELECT coalesce(log_bytes, 0)::bigint, coalesce(log_files, 0) FROM pgvigil.temp_sample
	  WHERE instance_id = $1 AND source = 'hour' AND snapshot_at = $2`, id, h).Scan(&bytes, &files); err != nil {
		t.Fatalf("TEMPOVERLAP: the hour's row: %v", err)
	}
	t.Logf("TEMPOVERLAP one temporary file of 1048576 bytes read before migrate and again in the first read's overlap: %d events stored, the hour counts %d files and %d bytes", events, files, bytes)
	if events != 2 || bytes != 2*1048576 {
		t.Errorf("TEMPOVERLAP: %d events and %d bytes, the README sentence says the overlap stores the entry twice and the hour counts 2097152 bytes", events, bytes)
	}
}
