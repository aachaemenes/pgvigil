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

// TestExportTextByPolicyOnAStore (PGVIGIL_REPO_DSN, migrated here; skipped without it): the export road, form (a). A
// statement, a PostgreSQL job's message and a SQL Server job's history template, each stored while its instance
// stood under full; then the export, with the text carry, under each instance's policy as it stands now: under none
// every one of them leaves as the words 'withheld: ...', under normalized the statement leaves normalized by its
// engine and the two messages as the words. Read back from the export's own files; no cell of the instance's rows
// holds the stored text. Its red is a mutant's (the call that applies the rule cut): the Config field it sets came with
// the rule.
func TestExportTextByPolicyOnAStore(t *testing.T) {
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
	sfx := time.Now().UnixNano() % 1000000000
	pgName, msName := fmt.Sprintf("pgv-t-expg-%d", sfx), fmt.Sprintf("pgv-t-exms-%d", sfx)
	// the export reads as a login that cannot write (open refuses a superuser): a login role in pgvigil_reader alone, on
	// the same host and database, with a password of its own (a store that trusts its clients asks for none)
	exec(`DROP ROLE IF EXISTS pgv_t_export`)
	exec(`CREATE ROLE pgv_t_export LOGIN PASSWORD 'pgv_t_export' IN ROLE pgvigil_reader`)
	defer func() { _, _ = pool.Exec(context.Background(), `DROP ROLE IF EXISTS pgv_t_export`) }()
	cc := pool.Config().ConnConfig
	readerDSN := fmt.Sprintf("host=%s port=%d user=pgv_t_export password=pgv_t_export dbname=%s sslmode=disable", cc.Host, cc.Port, cc.Database)
	var pg, ms int
	if err := pool.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', '17.0', 170000, false, '{}'::text[], 'postgres')`, pgName).Scan(&pg); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, 'sqlserver', '16.0', 160000, false, '{}'::text[], 'sqlserver')`, msName).Scan(&ms); err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, q := range []string{`DELETE FROM pgvigil.statement_text WHERE instance_id = ANY($1)`, `DELETE FROM pgvigil.job_runs WHERE instance_id = ANY($1)`,
			`DELETE FROM pgvigil.mssql_job_runs WHERE instance_id = ANY($1)`, `DELETE FROM pgvigil.instances WHERE instance_id = ANY($1)`} {
			_, _ = pool.Exec(c, q, []int{pg, ms})
		}
	}()
	// the last whole hour of the repository's clock, the rows ten minutes into it
	var from time.Time
	if err := pool.QueryRow(ctx, `SELECT date_trunc('hour', now()) - interval '1 hour'`).Scan(&from); err != nil {
		t.Fatal(err)
	}
	at := from.Add(10 * time.Minute)
	const stmt = "SELECT name FROM customers WHERE email = 'ann.lee@example.com'"
	exec(`INSERT INTO pgvigil.statement_text (instance_id, queryid, first_seen, last_seen, query) VALUES ($1, 4242, $2, $2, $3)`, pg, at, stmt)
	exec(`INSERT INTO pgvigil.job_runs (instance_id, scheduler, job_id, run_id, status, start_time, end_time, duration_secs, snapshot_at, return_message)
	      VALUES ($1, 'pg_cron', 7, 1, 'failed', $2, $2::timestamptz + interval '1 second', 1, $2, 'ERROR: role ann.lee@example.com cannot log in')`, pg, at)
	exec(`SELECT pgvigil.ensure_month_partition('mssql_job_runs', $1::timestamptz)`, at)
	exec(`INSERT INTO pgvigil.mssql_job_runs (instance_id, snapshot_at, history_id, job_id, job_name, step_id, step_name, run_status, duration_s, retries, message)
	      VALUES ($1, $2, 1, 'j1', 'j1', 1, 'one', 0, 2, 0, 'Login failed for user ''ann.lee@example.com''. [SQLSTATE 28000]')`, ms, at)
	// query_text holds no instance_id (a statement stored once by its hash): it takes the strictest policy of the store
	hash := 7700000000000 + sfx
	exec(`INSERT INTO pgvigil.query_text (query_hash, first_seen, last_seen, query) VALUES ($1, $2, $2, $3)`, hash, at, stmt)
	defer func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM pgvigil.query_text WHERE query_hash = $1`, hash)
	}()
	tables := []string{"statement_text", "job_runs", "mssql_job_runs", "query_text"}
	export := func(policy string) map[string][]string {
		t.Helper()
		dir := t.TempDir()
		c := Config{Name: "t", DSN: readerDSN, StateDir: filepath.Join(dir, "state"), Dest: NewFolder(filepath.Join(dir, "out")),
			Settle: time.Minute, MaxAge: 48 * time.Hour, FinalAfter: 24 * time.Hour, PerRun: 10, MaxBytes: 1 << 30, Timeout: time.Minute,
			Carry: []string{CarryText}, NoRecord: true, Version: "test", Out: io.Discard, Err: io.Discard,
			TextPolicy: func(name string) string {
				if name == pgName || name == msName {
					return policy
				}
				return "full"
			}}
		if err := RunWindows(ctx, c, from, from.Add(time.Hour), tables); err != nil {
			t.Fatalf("EXPORTSTORE: the export under %s: %v", policy, err)
		}
		cells := map[string][]string{}
		_ = filepath.Walk(filepath.Join(dir, "out"), func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(p, ".parquet") {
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
			table := strings.SplitN(filepath.Base(p), "__", 2)[0] // fileBase: <table>__<window><mark>

			for _, g := range pf.RowGroups() {
				rr := g.Rows()
				buf := make([]parquet.Row, 64)
				for {
					k, err := rr.ReadRows(buf)
					for _, row := range buf[:k] {
						for _, v := range row {
							if !v.IsNull() && v.Kind() == parquet.ByteArray {
								cells[table] = append(cells[table], v.String())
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
		return cells
	}
	has := func(cells []string, s string) bool {
		for _, c := range cells {
			if strings.Contains(c, s) {
				return true
			}
		}
		return false
	}
	for _, policy := range []string{"none", "normalized"} {
		cells := export(policy)
		for _, tbl := range tables {
			if len(cells[tbl]) == 0 {
				t.Fatalf("EXPORTSTORE: under %s the export wrote no text cell of %s (no text read)", policy, tbl)
			}
			if has(cells[tbl], "ann.lee") {
				t.Errorf("EXPORTSTORE: red - under %s %s's file holds the stored text: %v", policy, tbl, cells[tbl])
			}
		}
		want := "withheld: this instance's query_text policy is " + policy
		for _, tbl := range []string{"job_runs", "mssql_job_runs"} {
			if !has(cells[tbl], want) {
				t.Errorf("EXPORTSTORE: red - under %s %s's message does not say %q: %v", policy, tbl, want, cells[tbl])
			}
		}
		for _, tbl := range []string{"statement_text", "query_text"} {
			// query_text holds live sessions' statements: kept under full alone
			if (policy == "none" || tbl == "query_text") && !has(cells[tbl], want) {
				t.Errorf("EXPORTSTORE: red - under %s %s's statement does not say %q: %v", policy, tbl, want, cells[tbl])
			}
			if policy == "normalized" && tbl != "query_text" && !has(cells[tbl], "FROM customers WHERE email") {
				t.Errorf("EXPORTSTORE: red - under normalized %s's statement is not its normalized form: %v", tbl, cells[tbl])
			}
		}
	}
}

// TestExportNoInstanceMidRunOnAStore (PGVIGIL_REPO_DSN, migrated here; skipped without it): an instance registered
// between the first table's read and query_text's read (two transactions of the same session, no sleep) whose policy
// is none while every older instance is full must withhold query_text's statement.
func TestExportNoInstanceMidRunOnAStore(t *testing.T) {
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
	sfx := time.Now().UnixNano() % 1000000000
	oldName := fmt.Sprintf("pgv-t-exmid-old-%d", sfx)
	newName := fmt.Sprintf("pgv-t-exmid-new-%d", sfx)
	exec(`DROP ROLE IF EXISTS pgv_t_export_mid`)
	exec(`CREATE ROLE pgv_t_export_mid LOGIN PASSWORD 'pgv_t_export_mid' IN ROLE pgvigil_reader`)
	defer func() { _, _ = pool.Exec(context.Background(), `DROP ROLE IF EXISTS pgv_t_export_mid`) }()
	cc := pool.Config().ConnConfig
	readerDSN := fmt.Sprintf("host=%s port=%d user=pgv_t_export_mid password=pgv_t_export_mid dbname=%s sslmode=disable", cc.Host, cc.Port, cc.Database)

	var oldID, newID int
	if err := pool.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', '17.0', 170000, false, '{}'::text[], 'postgres')`, oldName).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	hashNew := 7900000000000 + sfx
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_, _ = pool.Exec(c, `DELETE FROM pgvigil.query_text WHERE query_hash = $1`, hashNew)
		ids := []int{oldID}
		if newID != 0 {
			ids = append(ids, newID)
		}
		_, _ = pool.Exec(c, `DELETE FROM pgvigil.statement_text WHERE instance_id = ANY($1)`, ids)
		_, _ = pool.Exec(c, `DELETE FROM pgvigil.instances WHERE instance_id = ANY($1)`, ids)
	}()

	var from time.Time
	if err := pool.QueryRow(ctx, `SELECT date_trunc('hour', now()) - interval '1 hour'`).Scan(&from); err != nil {
		t.Fatal(err)
	}
	from = from.UTC()
	w := Hour{From: from, To: from.Add(time.Hour)}
	at := from.Add(10 * time.Minute)
	const oldStmt = "SELECT name FROM customers WHERE email = 'old.user@example.com'"
	const newStmt = "SELECT name FROM customers WHERE email = 'late.secret@example.com'"
	exec(`INSERT INTO pgvigil.statement_text (instance_id, queryid, first_seen, last_seen, query) VALUES ($1, 5151, $2, $2, $3)`, oldID, at, oldStmt)

	dir := t.TempDir()
	tmp := filepath.Join(dir, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	c := Config{
		Name: "t", DSN: readerDSN, StateDir: filepath.Join(dir, "state"), Dest: NewFolder(filepath.Join(dir, "out")),
		Settle: time.Minute, MaxAge: 48 * time.Hour, FinalAfter: 24 * time.Hour, PerRun: 10, MaxBytes: 1 << 30, Timeout: time.Minute,
		Carry: []string{CarryText}, NoRecord: true, Version: "test", Out: io.Discard, Err: io.Discard,
		TextPolicy: func(name string) string {
			if name == newName {
				return "none"
			}
			return "full"
		},
	}
	s, err := open(ctx, c)
	if err != nil {
		t.Fatalf("EXPORTSTORE: open: %v", err)
	}
	defer s.close()
	var stmtTbl, qtTbl *Resolved
	for i := range s.tables {
		switch s.tables[i].Name {
		case "statement_text":
			stmtTbl = &s.tables[i]
		case "query_text":
			qtTbl = &s.tables[i]
		}
	}
	if stmtTbl == nil || qtTbl == nil {
		t.Fatalf("EXPORTSTORE: resolved tables missing statement_text (%v) or query_text (%v)", stmtTbl != nil, qtTbl != nil)
	}

	// Transaction 1: first text table's read.
	if _, _, err := s.exportTable(ctx, stmtTbl, w, "", tmp); err != nil {
		t.Fatalf("EXPORTSTORE: exportTable statement_text: %v", err)
	}
	// And query_text once before the new instance registers, into its own folder: a store policy a session kept from
	// this read (a cache in readStorePolicy) would then be set, so the read after the registration below fails on it.
	tmp1 := filepath.Join(dir, "tmp1")
	if err := os.MkdirAll(tmp1, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.exportTable(ctx, qtTbl, w, "", tmp1); err != nil {
		t.Fatalf("EXPORTSTORE: exportTable query_text before the registration: %v", err)
	}

	// Between the two transactions (no sleep): a new instance at policy none registers and writes a query_text row.
	if err := pool.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, 'onprem', '17.0', 170000, false, '{}'::text[], 'postgres')`, newName).Scan(&newID); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO pgvigil.query_text (query_hash, first_seen, last_seen, query) VALUES ($1, now(), now(), $2)`, hashNew, newStmt)

	// Transaction 2: query_text's read in the same export session.
	_, files, err := s.exportTable(ctx, qtTbl, w, "", tmp)
	if err != nil {
		t.Fatalf("EXPORTSTORE: exportTable query_text: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("EXPORTSTORE: query_text export wrote no file")
	}
	const want = "withheld: this instance's query_text policy is none"
	sawHash := false
	gotNew := ""
	var allText []string
	for _, of := range files {
		f, err := os.Open(of.local)
		if err != nil {
			t.Fatal(err)
		}
		pf, err := parquet.OpenFile(f, of.ByteSize)
		if err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		hashCol, queryCol := -1, -1
		for i, col := range pf.Schema().Columns() {
			if len(col) == 1 {
				switch col[0] {
				case "query_hash":
					hashCol = i
				case "query":
					queryCol = i
				}
			}
		}
		for _, g := range pf.RowGroups() {
			rr := g.Rows()
			buf := make([]parquet.Row, 64)
			for {
				k, rerr := rr.ReadRows(buf)
				for _, row := range buf[:k] {
					isNew := false
					var qtext string
					for _, v := range row {
						if v.IsNull() {
							continue
						}
						if v.Column() == hashCol && v.Kind() == parquet.Int64 && v.Int64() == hashNew {
							isNew = true
						}
						if v.Column() == queryCol && v.Kind() == parquet.ByteArray {
							qtext = v.String()
							allText = append(allText, qtext)
						}
					}
					if isNew {
						sawHash = true
						gotNew = qtext
					}
				}
				if rerr != nil {
					break
				}
			}
			_ = rr.Close()
		}
		_ = f.Close()
	}
	if !sawHash {
		t.Fatalf("EXPORTSTORE: query_text file did not contain the new row (query_hash=%d)", hashNew)
	}
	if strings.Contains(gotNew, "late.secret") {
		t.Errorf("EXPORTSTORE: red - mid-run instance's query_text statement left as stored: %q", gotNew)
	}
	if gotNew != want {
		t.Errorf("EXPORTSTORE: red - mid-run instance's query_text statement left as %q, want %q", gotNew, want)
	}
	for _, c := range allText {
		if strings.Contains(c, "late.secret") {
			t.Errorf("EXPORTSTORE: red - query_text file holds stored statement %q", c)
		}
	}
}
