package export

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/parquet-go/parquet-go"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestExportHeldNamesOnAStore (PGVIGIL_REPO_DSN, migrated here; skipped without it): a held failed sign-ins finding
// keeps the names of its lines in alert_held.held_users and held_dbs, as the sign-ins were typed. The export never
// writes them, whatever the carry and whatever the instance's query_text policy: Resolve over the migrated store lists
// both columns in alert_held's Dropped, and the day's first window, read back from the export's own files with the
// text and audit carries on and the instance moved to normalized after the hold, holds no cell with the typed name.
func TestExportHeldNamesOnAStore(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	r, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	r.Close()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}

	// Resolve: both columns are dropped, with every carry on
	rs, err := Resolve(ctx, pool, Options{Carry: []string{CarryText, CarryAudit}})
	if err != nil {
		t.Fatal(err)
	}
	dropped := map[string]bool{}
	found := false
	for _, x := range rs {
		if x.Name != "alert_held" {
			continue
		}
		found = true
		for _, d := range x.Dropped {
			dropped[d.Column] = true
		}
		for _, c := range x.Columns {
			if c.Name == "held_users" || c.Name == "held_dbs" {
				t.Errorf("HELDNAMES: red - alert_held.%s is an exported column under every carry", c.Name)
			}
		}
	}
	if !found {
		t.Fatal("HELDNAMES: alert_held is not a table of the migrated store")
	}
	for _, c := range []string{"held_users", "held_dbs"} {
		if !dropped[c] {
			t.Errorf("HELDNAMES: red - Resolve does not list alert_held.%s in Dropped", c)
		}
	}

	sfx := time.Now().UnixNano() % 1000000000
	name := fmt.Sprintf("pgv-t-exheld-%d", sfx)
	exec(`DROP ROLE IF EXISTS pgv_t_export`)
	exec(`CREATE ROLE pgv_t_export LOGIN PASSWORD 'pgv_t_export' IN ROLE pgvigil_reader`)
	defer func() { _, _ = pool.Exec(context.Background(), `DROP ROLE IF EXISTS pgv_t_export`) }()
	cc := pool.Config().ConnConfig
	readerDSN := fmt.Sprintf("host=%s port=%d user=pgv_t_export password=pgv_t_export dbname=%s sslmode=disable", cc.Host, cc.Port, cc.Database)
	var id int
	if err := pool.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', '17.0', 170000, false, '{}'::text[], 'postgres')`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	holdID := int64(900000000 + sfx%1000000)
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_, _ = pool.Exec(c, `DELETE FROM pgvigil.alert_held WHERE hold_kind = 'digest' AND hold_id = $1`, holdID)
		_, _ = pool.Exec(c, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id)
	}()
	// the hold, as alert_mark writes it while the instance stood under full: the detail with the marks, the names apart
	exec(`INSERT INTO pgvigil.alert_held (hold_kind, hold_id, channel, finding_key, instance_id, instance_name, severity, source,
	        setting, value, detail, first_at, last_at, passes, held_users, held_dbs)
	      VALUES ('digest', $1, 'pgv-t-exheld', 'pgv-t-exheld|k', $2, $3, 'warning', 'pgvigil pgaudit', 'audit rule: failed',
	        'failed sign-ins: 1', '<role>@<database> from 10.0.0.9', now(), now(), 1, ARRAY['S3cret-typed-as-user'], ARRAY['S3cretdb'])`,
		holdID, id, name)
	// the day's first window of yesterday (UTC): a state table is exported there and nowhere else
	var from time.Time
	if err := pool.QueryRow(ctx, `SELECT date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' - interval '1 day'`).Scan(&from); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	c := Config{Name: "t", DSN: readerDSN, StateDir: filepath.Join(dir, "state"), Dest: NewFolder(filepath.Join(dir, "out")),
		Settle: time.Minute, MaxAge: 72 * time.Hour, FinalAfter: 24 * time.Hour, PerRun: 10, MaxBytes: 1 << 30, Timeout: time.Minute,
		Carry: []string{CarryText, CarryAudit}, NoRecord: true, Version: "test", Out: io.Discard, Err: io.Discard,
		TextPolicy: func(n string) string {
			if n == name {
				return "normalized"
			}
			return "full"
		}}
	if err := RunWindows(ctx, c, from, from.Add(time.Hour), []string{"alert_held"}); err != nil {
		t.Fatalf("HELDNAMES: the export: %v", err)
	}
	read := 0
	_ = filepath.Walk(filepath.Join(dir, "out"), func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".parquet") || !strings.HasPrefix(filepath.Base(p), "alert_held__") {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer func() { _ = f.Close() }()
		pf, err := parquet.OpenFile(f, info.Size())
		if err != nil {
			return nil
		}
		for _, g := range pf.RowGroups() {
			rr := g.Rows()
			buf := make([]parquet.Row, 64)
			for {
				k, err := rr.ReadRows(buf)
				for _, row := range buf[:k] {
					read++
					for _, v := range row {
						if !v.IsNull() && v.Kind() == parquet.ByteArray && strings.Contains(v.String(), "S3cret") {
							t.Errorf("HELDNAMES: red - the export's alert_held file holds a typed name: %q", v.String())
						}
					}
				}
				if err != nil {
					break
				}
			}
			_ = rr.Close()
		}
		return nil
	})
	if read == 0 {
		t.Fatal("HELDNAMES: the export wrote no alert_held row (nothing read)")
	}
}
