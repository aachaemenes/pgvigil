package mssql

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// A SQL Server instance's key=value string whose password was written with a ';' as it is, its tail giving a key the
// string already gave - database= or user id=, each with a mark of the row's own - against a real SQL Server
// (PGVIGIL_MSSQL_TEST_DSN, whose login and password the row writes) and a repository (PGVIGIL_REPO_DSN); skipped
// without both. Read the collector's three places: the stored note (collection_log's note of the failed connect), the
// service's log (the collection's own lines, and RunOnce's error, which the scheduler logs as 'collection failed')
// - none holds the mark, and each holds the key-twice words. The instance is the row's own, removed at its end.
func TestMSSQLTailsStoredLoggedLive(t *testing.T) {
	msDSN, repoDSN := os.Getenv("PGVIGIL_MSSQL_TEST_DSN"), os.Getenv("PGVIGIL_REPO_DSN")
	if msDSN == "" || repoDSN == "" {
		t.Skip("PGVIGIL_MSSQL_TEST_DSN / PGVIGIL_REPO_DSN not set")
	}
	cfg, err := msdsn.Parse(msDSN)
	if err != nil {
		t.Fatal("PGVIGIL_MSSQL_TEST_DSN does not parse")
	}
	if strings.ContainsAny(cfg.User+cfg.Password, `;"`) {
		t.Fatal("PGVIGIL_MSSQL_TEST_DSN: the row writes its login and password as they are: a ';' or a '\"' in them is not taken")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	r, err := repo.Open(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	base := fmt.Sprintf("server=%s;port=%d;TrustServerCertificate=true", cfg.Host, cfg.Port)
	for _, c := range []struct{ label, mark, key string }{
		{"a database in the password's tail", "W0db" + key, "database"},
		{"a user in the password's tail", "W0us" + key, "user id"},
	} {
		dsn := base + ";user id=" + cfg.User + ";database=master;password=" + cfg.Password + ";database=" + c.mark
		if c.key == "user id" {
			dsn = base + ";user id=" + cfg.User + ";password=" + cfg.Password + ";user id=" + c.mark
		}
		name := "dsntail-ms-" + strings.ReplaceAll(c.key, " ", "") + "-" + key
		t.Cleanup(func() {
			_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE name = $1`, name)
		})
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		res := RunOnce(ctx, log, r, config.Instance{Name: name, Engine: config.EngineSQLServer, DSNRaw: dsn}, Prefix+"instance")
		if res.Err == nil {
			t.Errorf("%s: RunOnce gave no error", c.label)
			continue
		}
		var note string
		if err := conn.QueryRow(ctx, `SELECT coalesce(l.note, '') FROM pgvigil.collection_log l JOIN pgvigil.instances i USING (instance_id)
WHERE i.name = $1 AND l.collection = $2 ORDER BY l.log_id DESC LIMIT 1`, name, Prefix+"instance").Scan(&note); err != nil {
			t.Errorf("%s: the stored note: %v", c.label, err)
		}
		words := "gives the key " + c.key + " twice"
		for _, p := range []struct {
			place, got string
			words      bool // the place gives the words (the collection's own lines may hold none)
		}{
			{"the stored note (collection_log)", note, true},
			{"the service's log (RunOnce's error, the scheduler's 'collection failed' line)", res.Err.Error(), true},
			{"the service's log (the collection's own lines)", buf.String(), false},
		} {
			t.Logf("%s, %s: %q", c.label, p.place, p.got)
			if strings.Contains(strings.ToLower(p.got), strings.ToLower(c.mark)) {
				t.Errorf("%s, %s: holds the password's tail %s: %q", c.label, p.place, c.mark, p.got)
			}
			if p.words && !strings.Contains(p.got, words) {
				t.Errorf("%s, %s: %q does not give the words %q", c.label, p.place, p.got, words)
			}
		}
	}
}
