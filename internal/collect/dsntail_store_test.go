//go:build !windows

package collect

// A keyword=value string whose password held an unquoted space ('password=Wx1 Tn6mark=1'): the driver reads the
// text after the space as another setting, its name the text before the next '=' and its value the text after it,
// and sends it to the server. A server that lets the login in with no password check (trust, peer) refuses it at
// the connect and its words repeat a part of the password: an unknown name (42704), a value the setting refuses
// (22023), a setting the login may not set (42501) or one set only at the server's start (55P02) - the last two
// name a real setting, which in this form is the password's text too. The pooler's road (pooler_state,
// collection_log and collection_dates, into a repository) and the instance's own connect (its error is what the
// scheduler logs each interval) hold pgvigil's words and not that part. A server that checks the password refuses
// the sign-in before it applies the settings the string sent: for those the row is a guard there (no part in any
// text), which its log says. The startup packet's 'replication' value is read before any sign-in (PostgreSQL 18's
// backend_startup.c, its startup-packet reader) and a bad one is refused with 22023 repeating it, so a tail named
// 'replication' holds the words on a server that checks the password too: that case is never a guard. Needs
// PGVIGIL_REPO_DSN and PGVIGIL_DSNWORDS_SERVER_DSN.

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/jackc/pgx/v5"
)

func TestTailNameWordsStored(t *testing.T) {
	r, conn, repoDSN := dsnWordsRepo(t)
	server := dsnWordsServer(t)
	sc, err := pgx.ParseConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := dsnWordsKey()
	// a login of the row's own with no superuser, for the setting it may not set
	role := "dsntail_" + key
	su, err := pgx.Connect(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// the DROP's error is a guard, not shown red: no run has made the drop fail
		if _, err := su.Exec(context.Background(), "DROP ROLE IF EXISTS "+pgx.Identifier{role}.Sanitize()); err != nil {
			t.Errorf("DROP ROLE %s: %v", role, err)
		}
		_ = su.Close(context.Background())
	})
	if _, err := su.Exec(ctx, "CREATE ROLE "+pgx.Identifier{role}.Sanitize()+" LOGIN"); err != nil {
		t.Fatal(err)
	}
	words := config.DSNSettingWords()
	checked, texts := 0, 0
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for i, c := range []struct {
		form, user, piece, part string
		beforeSignIn            bool // the server reads it before any sign-in: never a guard
	}{
		{"an unknown name", sc.User, "Tn6mark" + key + "=1", "Tn6mark" + key, false},
		{"a value the setting refuses", sc.User, "client_min_messages=Tv4mark" + key, "Tv4mark" + key, false},
		{"a setting set only at the server's start", sc.User, "shared_buffers=Tv5mark" + key, "shared_buffers", false},
		{"a setting the login may not set", role, "log_statement=Tv6mark" + key, "log_statement", false},
		{"a replication value, read before the sign-in", sc.User, "replication=Tr1mark" + key, "Tr1mark" + key, true},
	} {
		tail := fmt.Sprintf("host=%s port=%d user=%s dbname=%s password=Wx1 %s", sc.Host, sc.Port, c.user, sc.Database, c.piece)
		check := func(label, got string) {
			t.Helper()
			texts++
			if c.beforeSignIn && strings.Contains(got, "28P01") {
				t.Errorf("%s, %s: the server refused the sign-in before the replication value, which it reads first: %q", c.form, label, got)
				return
			}
			if strings.Contains(got, "28P01") {
				// the sign-in refused before any setting is read: no part to keep, and none may be there
				t.Logf("%s, %s: the server checks the password, so it never read the setting (a guard here): %q", c.form, label, got)
				if strings.Contains(got, c.part) {
					t.Errorf("%s, %s: the stored text holds the password's part %q: %q", c.form, label, c.part, got)
				}
				return
			}
			checked++
			wantNoMark(t, c.form+", "+label, got, words, c.part)
		}
		name := fmt.Sprintf("dsntail-%d-%s", i+1, key)
		dsnWordsDropInstance(t, conn, name)
		// the pooler's road: the monitored instance is the store's own server, only the pooler's dsn has the tail
		if res := RunOnce(ctx, log, r, config.Instance{Name: name, DSNRaw: repoDSN, PgBouncerDSNRaw: tail}, "pgbouncer"); res.Err != nil {
			t.Fatalf("%s: RunOnce: %v", c.form, res.Err)
		}
		id := dsnWordsInstance(t, conn, name)
		var reason, lnote, dnote string
		if err := conn.QueryRow(ctx, `SELECT coalesce(reason, '') FROM pgvigil.pooler_state WHERE instance_id = $1`, id).Scan(&reason); err != nil {
			t.Fatalf("%s: pooler_state: %v", c.form, err)
		}
		check("pooler_state.reason", reason)
		if err := conn.QueryRow(ctx, `SELECT coalesce(note, '') FROM pgvigil.collection_log
 WHERE instance_id = $1 AND collection = 'pgbouncer' ORDER BY log_id DESC LIMIT 1`, id).Scan(&lnote); err != nil {
			t.Fatalf("%s: collection_log: %v", c.form, err)
		}
		check("collection_log.note", lnote)
		if err := conn.QueryRow(ctx, `SELECT coalesce(note, '') FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'pgbouncer'`, id).Scan(&dnote); err != nil {
			t.Fatalf("%s: collection_dates: %v", c.form, err)
		}
		check("collection_dates.note", dnote)

		// the instance's own connect
		cn, err := Connect(ctx, config.Instance{Name: name, DSNRaw: tail})
		if cn != nil {
			_ = cn.Close(context.Background())
		}
		if err == nil {
			t.Fatalf("%s: the instance's connect gave no error", c.form)
		}
		check("the instance's connect error", err.Error())
	}
	t.Logf("texts read for the words: %d of %d", checked, texts)
}
