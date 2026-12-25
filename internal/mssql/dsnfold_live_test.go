package mssql

import (
	"bytes"
	"context"
	"database/sql"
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

// A SQL Server instance's key=value string whose password was written with a ';' as it is, its tail naming what the
// opener refuses - an authenticator the driver does not have, a fedauth value, a port after the server's own port, a
// protocol after the server's own tcp: prefix - or a port only the tail gives, which no check can tell from a port
// the string means (the connect goes to it; the network words then name no port), or a certificate's host name only
// the tail gives (encrypt=true and no trust: the TLS error names it) - against a real SQL Server
// (PGVIGIL_MSSQL_TEST_DSN, whose login and
// password the row writes) and a repository (PGVIGIL_REPO_DSN); skipped without both. The collector's three places -
// the stored note, RunOnce's error (the scheduler's 'collection failed' line) and the collection's own log lines -
// hold none of the tail's mark, and the note and the error give the opener's words. Without the opener's checks the
// driver answers the authenticator after the dial ('provider <it> not found'), quotes the fedauth value, and dials the
// tail's port. The instances are the row's own, removed at its end.
func TestMSSQLFoldFormsStoredLoggedLive(t *testing.T) {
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
	key := time.Now().UnixNano() % 1_000_000_000
	login := ";user id=" + cfg.User + ";password=" + cfg.Password
	tls := ";TrustServerCertificate=true"
	// the mark port's digits stand nowhere in the key, which names the instances: else a place that names the instance
	// would hold the mark though it gives the words
	p := 40000 + key%20000
	for strings.Contains(fmt.Sprint(key), fmt.Sprint(p)) {
		p = 40000 + (p-40000+1)%20000
	}
	port := fmt.Sprint(p)
	// a certificate's host name only the password's tail gives, with encrypt=true and no trust: the driver checks the
	// server's certificate against that name, and its TLS error names it (go-mssqldb v1.11.2 tds.go's 'TLS Handshake
	// failed: ', Go's x509 host name check); no words are asked of the places, only that none holds the name
	tlsName := fmt.Sprintf("W0hn%d", key)
	tlsDSN := fmt.Sprintf("server=%s;port=%d;encrypt=true%s;host name in certificate=%s", cfg.Host, cfg.Port, login, tlsName)
	for _, c := range []struct{ label, short, dsn, mark, words string }{
		{"an authenticator the driver lacks", "auth", fmt.Sprintf("server=%s;port=%d%s%s;authenticator=W0au%d", cfg.Host, cfg.Port, tls, login, key), fmt.Sprintf("W0au%d", key), config.MSSQLDSNAuthenticatorWords("the connection string")},
		{"a fedauth value", "fed", fmt.Sprintf("server=%s;port=%d%s%s;fedauth=W0fe%d", cfg.Host, cfg.Port, tls, login, key), fmt.Sprintf("W0fe%d", key), "not one pgvigil opens"},
		{"a port after the server's own", "port", fmt.Sprintf("server=%s,%d%s%s;port=%s", cfg.Host, cfg.Port, tls, login, port), port, "gives the key port twice"},
		{"a protocol after the server's own tcp:", "prot", fmt.Sprintf("server=tcp:%s,%d%s%s;protocol=admin", cfg.Host, cfg.Port, tls, login), "", "gives the key protocol twice"},
		// a port only the password's tail gives (no key twice): the connect goes to it, nothing listens there, and the
		// network words name the server value's host and never that port
		{"a port only the password's tail gives", "tport", fmt.Sprintf("server=%s%s%s;port=%s", cfg.Host, tls, login, port), port, config.MSSQLNetWords(cfg.Host, "connection refused")},
		// a plain string's own port in its server value, nothing listening: its host is still named, the port not
		{"a plain string's own port, nothing listening", "plain", fmt.Sprintf("server=%s,%s%s%s", cfg.Host, port, tls, login), port, config.MSSQLNetWords(cfg.Host, "connection refused")},
		{"a certificate's host name only the password's tail gives", "tlsname", tlsDSN, tlsName, ""},
		// a server only the password's tail gives (the string writes none of its own), a name the resolver does not
		// hold: the network words name no host; a failover partner only the tail gives, after a sign-in the server
		// refuses: the partner's words, naming neither host
		{"a server only the password's tail gives", "thost", fmt.Sprintf("encrypt=disable%s;server=W0h%d", login, key), fmt.Sprintf("W0h%d", key), "the connect to the server failed on the network"},
		{"a failover partner only the password's tail gives", "tfo", fmt.Sprintf("server=%s;port=%d;encrypt=disable;user id=%s;password=Wr0ng%d;failover partner=W0fo%d", cfg.Host, cfg.Port, cfg.User, key, key), fmt.Sprintf("W0fo%d", key), "the connect to the failover partner the connection string names failed on the network"},
	} {
		if c.short == "tlsname" && !rawAnswerHolds(ctx, t, c.dsn, c.mark) {
			continue
		}
		name := fmt.Sprintf("dsnfold-ms-%s-%d", c.short, key)
		t.Cleanup(func() {
			_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.instances WHERE name = $1`, name)
		})
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		res := RunOnce(ctx, log, r, config.Instance{Name: name, Engine: config.EngineSQLServer, DSNRaw: c.dsn}, Prefix+"instance")
		if res.Err == nil {
			t.Errorf("%s: RunOnce gave no error", c.label)
			continue
		}
		var note string
		if err := conn.QueryRow(ctx, `SELECT coalesce(l.note, '') FROM pgvigil.collection_log l JOIN pgvigil.instances i USING (instance_id)
WHERE i.name = $1 AND l.collection = $2 ORDER BY l.log_id DESC LIMIT 1`, name, Prefix+"instance").Scan(&note); err != nil {
			t.Errorf("%s: the stored note: %v", c.label, err)
		}
		for _, p := range []struct {
			place, got string
			words      bool // the place gives the words (the collection's own lines may hold none)
		}{
			{"the stored note (collection_log)", note, true},
			{"the service's log (RunOnce's error, the scheduler's 'collection failed' line)", res.Err.Error(), true},
			{"the service's log (the collection's own lines)", buf.String(), false},
		} {
			t.Logf("%s, %s: %q", c.label, p.place, p.got)
			if c.mark != "" && strings.Contains(strings.ToLower(p.got), strings.ToLower(c.mark)) {
				t.Errorf("%s, %s: holds the password's tail %s: %q", c.label, p.place, c.mark, p.got)
			}
			if p.words && !strings.Contains(p.got, c.words) {
				t.Errorf("%s, %s: %q does not give the words %q", c.label, p.place, p.got, c.words)
			}
		}
	}
}

// rawAnswerHolds reports whether the driver's own answer to dsn, with no opener between, holds mark, and logs it: a
// server whose certificate stops the handshake before the name check (SQL Server 2017's negative serial number) gives
// no text that names the mark, and the row reads nothing there and says so.
func rawAnswerHolds(ctx context.Context, t *testing.T, dsn, mark string) bool {
	t.Helper()
	db, err := sql.Open("sqlserver", dsn)
	if err != nil {
		t.Fatalf("the driver's own open: %v", err)
	}
	defer func() { _ = db.Close() }()
	err = db.PingContext(ctx)
	t.Logf("the driver's own answer: %v", err)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(mark)) {
		t.Logf("NOT READ on this server: the driver's own answer holds no %s", mark)
		return false
	}
	return true
}
