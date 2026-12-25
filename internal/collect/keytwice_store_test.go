//go:build !windows

package collect

// A keyword=value string that gives a key twice - here 'password=Ab3 dbname=<mark>', a password written with an
// unquoted space whose text after it the driver reads as a second dbname - is refused before any connect, on every
// server: the pooler's road (pooler_state, collection_log and collection_dates), the instance's own connect (its
// error is what the scheduler logs, sched.go's 'collection failed') and the collection's own log hold pgvigil's
// words and neither value. That instance's refusal is its own: another instance's collection right after it reads
// and stores as before. Needs PGVIGIL_REPO_DSN and PGVIGIL_DSNWORDS_SERVER_DSN.

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/jackc/pgx/v5"
)

func TestKeyTwiceRefusedStoredAndOthersRead(t *testing.T) {
	r, conn, repoDSN := dsnWordsRepo(t)
	server := dsnWordsServer(t)
	sc, err := pgx.ParseConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := dsnWordsKey()
	first, second := "Kd0mark"+key, "Kd1mark"+key
	twice := fmt.Sprintf("host=%s port=%d user=%s dbname=%s password=Ab3 dbname=%s", sc.Host, sc.Port, sc.User, first, second)
	words := config.DSNKeyTwiceWords("the pgbouncer DSN", "dbname")
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))

	a := "dsntwice-a-" + key
	dsnWordsDropInstance(t, conn, a)
	if res := RunOnce(ctx, log, r, config.Instance{Name: a, DSNRaw: repoDSN, PgBouncerDSNRaw: twice}, "pgbouncer"); res.Err != nil {
		t.Fatalf("the pooler's road: RunOnce: %v", res.Err)
	}
	id := dsnWordsInstance(t, conn, a)
	for _, q := range []struct{ label, sql string }{
		{"pooler_state.reason", `SELECT coalesce(reason, '') FROM pgvigil.pooler_state WHERE instance_id = $1`},
		{"collection_log.note", `SELECT coalesce(note, '') FROM pgvigil.collection_log WHERE instance_id = $1 AND collection = 'pgbouncer' ORDER BY log_id DESC LIMIT 1`},
		{"collection_dates.note", `SELECT coalesce(note, '') FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'pgbouncer'`},
	} {
		var got string
		if err := conn.QueryRow(ctx, q.sql, id).Scan(&got); err != nil {
			t.Fatalf("%s: %v", q.label, err)
		}
		// a collection's note is stored through the credential mask of every stored text, which writes the words' own
		// example password='...' as password='<masked>'; the pooler's reason is stored as written
		want := words
		if q.label != "pooler_state.reason" {
			want = MaskCredentials(words)
		}
		wantNoMark(t, q.label, got, want, first, second, "Ab3")
	}

	// the instance's own connect: the error the scheduler logs
	cn, err := Connect(ctx, config.Instance{Name: a, DSNRaw: twice})
	if cn != nil {
		_ = cn.Close(context.Background())
	}
	if err == nil {
		t.Fatal("the instance's connect gave no error")
	}
	wantNoMark(t, "the instance's connect error", err.Error(), "gives the key dbname twice", first, second, "Ab3")
	res := RunOnce(ctx, log, r, config.Instance{Name: a + "-own", DSNRaw: twice}, "roles")
	if res.Err == nil {
		t.Fatal("RunOnce on the refused string gave no error")
	}
	wantNoMark(t, "RunOnce's error (the scheduler's 'collection failed' line)", res.Err.Error(), "gives the key dbname twice", first, second, "Ab3")

	// another instance right after it reads and stores as before
	b := "dsntwice-b-" + key
	dsnWordsDropInstance(t, conn, b)
	if res := RunOnce(ctx, log, r, config.Instance{Name: b, DSNRaw: repoDSN}, "roles"); res.Err != nil {
		t.Fatalf("another instance after the refusal: RunOnce: %v", res.Err)
	}
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'roles'`, dsnWordsInstance(t, conn, b)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("another instance after the refusal: %d roles rows in collection_dates, want 1", n)
	}

	// the collection's own log
	for _, m := range []string{first, second, "Ab3"} {
		if strings.Contains(buf.String(), m) {
			t.Errorf("the collection's log holds %q", m)
		}
	}
	t.Logf("log lines read: %d", strings.Count(buf.String(), "\n"))
}
