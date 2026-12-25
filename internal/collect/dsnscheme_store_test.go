//go:build !windows

package collect

// A string that reads as a URL without the exact prefix (an upper-case scheme, a space or a byte-order mark before
// it, another scheme) on a server that lets the default login in with no password in the string - PGHOST, PGPORT,
// PGUSER and PGPASSWORD set to the row's server, as a site's environment, a passfile or peer authentication can let
// it. The driver would read such a string as keyword=value text, connect to that default server and send the text
// before the first '=' - the password's part with it - as a setting's name; the server's error repeats the name.
// Each is refused in its words before any connect: the pooler's state row, collection_log and collection_dates (the
// pooler's road, into a repository), the instance's own connect error and the collector's log hold the words and
// none of the marks. Needs PGVIGIL_REPO_DSN and PGVIGIL_DSNWORDS_SERVER_DSN.

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/jackc/pgx/v5"
)

func TestSchemeDSNWordsStored(t *testing.T) {
	r, conn, repoDSN := dsnWordsRepo(t)
	server := dsnWordsServer(t)
	sc, err := pgx.ParseConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	// the default server a keyword=value reading connects to: the row's server, its login and password
	t.Setenv("PGHOST", sc.Host)
	t.Setenv("PGPORT", strconv.Itoa(int(sc.Port)))
	t.Setenv("PGUSER", sc.User)
	t.Setenv("PGPASSWORD", sc.Password)
	t.Setenv("PGDATABASE", sc.Database)

	ctx := context.Background()
	key := dsnWordsKey()
	up, sp, bo, ps := "Up6mark"+key, "Sp5mark"+key, "Bo4mark"+key, "Ps8mark"+key
	marks := []string{up, sp, bo, ps}
	envName := "PGVIGIL_DSNSCHEME_" + key
	t.Setenv(envName, " postgres://app:"+sp+"@db1.example.invalid:5432/app?sslmode=require")
	bomFile := filepath.Join(t.TempDir(), "pooler.dsn")
	if err := os.WriteFile(bomFile, []byte(string(rune(0xFEFF))+"postgres://app:"+bo+"@db1.example.invalid:5432/app?sslmode=require\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))
	for i, f := range []struct{ form, raw string }{
		{"an upper-case scheme", "Postgres://app:" + up + "@db1.example.invalid:5432/app?sslmode=require"},
		{"a space before it, in an env: value", "env:" + envName},
		{"a byte-order mark before it, in a file: value", "file:" + bomFile},
		{"another scheme", "postgresql+psycopg2://app:" + ps + "@db1.example.invalid:5432/app?sslmode=require"},
	} {
		name := "dsnscheme-" + strconv.Itoa(i+1) + "-" + key
		dsnWordsDropInstance(t, conn, name)
		// the pooler's road: the monitored instance is the store's own server, only the pooler's dsn is the form
		res := RunOnce(ctx, log, r, config.Instance{Name: name, DSNRaw: repoDSN, PgBouncerDSNRaw: f.raw}, "pgbouncer")
		if res.Err != nil {
			t.Errorf("%s: RunOnce: %v", f.form, res.Err)
			continue
		}
		id := dsnWordsInstance(t, conn, name)
		words := config.DSNSchemeWords("the pgbouncer DSN")
		var reason, lnote, dnote string
		if err := conn.QueryRow(ctx, `SELECT coalesce(reason, '') FROM pgvigil.pooler_state WHERE instance_id = $1`, id).Scan(&reason); err != nil {
			t.Fatalf("%s: pooler_state: %v", f.form, err)
		}
		if !strings.Contains(reason, words) {
			// what the server answered in its place, for the record
			t.Logf("%s: pooler_state.reason as stored: %q", f.form, reason)
		}
		wantNoMark(t, f.form+" pooler_state.reason", reason, words, marks...)
		if err := conn.QueryRow(ctx, `SELECT coalesce(note, '') FROM pgvigil.collection_log
 WHERE instance_id = $1 AND collection = 'pgbouncer' ORDER BY log_id DESC LIMIT 1`, id).Scan(&lnote); err != nil {
			t.Fatalf("%s: collection_log: %v", f.form, err)
		}
		wantNoMark(t, f.form+" collection_log.note", lnote, words, marks...)
		if err := conn.QueryRow(ctx, `SELECT coalesce(note, '') FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'pgbouncer'`, id).Scan(&dnote); err != nil {
			t.Fatalf("%s: collection_dates: %v", f.form, err)
		}
		wantNoMark(t, f.form+" collection_dates.note", dnote, words, marks...)

		// the instance's own connect: its error is what the scheduler logs each interval
		c, err := Connect(ctx, config.Instance{Name: name, DSNRaw: f.raw})
		if c != nil {
			_ = c.Close(context.Background())
		}
		if err == nil {
			t.Errorf("%s: the instance's connect gave no error", f.form)
			continue
		}
		if !strings.Contains(err.Error(), config.DSNSchemeWords("the instance's dsn")) {
			t.Logf("%s: the instance's connect error: %q", f.form, err.Error())
		}
		wantNoMark(t, f.form+" the instance's connect error", err.Error(), config.DSNSchemeWords("the instance's dsn"), marks...)
	}
	// A guard, not shown red: RunOnce writes a failed collection to the repository and logs no error text, so this
	// log held no part on the tree before the fix either. The text the scheduler logs is the instance's connect
	// error, checked above.
	for _, m := range marks {
		if strings.Contains(logBuf.String(), m) {
			t.Errorf("the collector's log holds the password's part %q", m)
		}
	}
	if got := storeMarks(t, conn, marks...); len(got) > 0 {
		t.Errorf("the repository holds the password's part in %v", got)
	}
}
