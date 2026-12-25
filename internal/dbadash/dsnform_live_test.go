package dbadash

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// A DBA Dash repository dsn whose password was written with a ';' as it is, against a real SQL Server
// (PGVIGIL_MSSQL_TEST_DSN, whose login and password the row writes) and a repository (PGVIGIL_REPO_DSN); skipped
// without both. Its tail gives a port after the server's own port, an authenticator the driver lacks, a protocol
// after the server's own tcp: prefix, a server where the string writes none, or a failover partner, or the password
// stands inside the server's value with the ';' before it left out; and a plain string
// names a database that does not exist (the server's 4063). Read through the door's ReadOne, the three places the read's reason reaches -
// dbadash_repositories.reason, what the DBA Dash pages read (pgvigil.dbadash_repositories(), the query of their
// reply) and the service's log ('dbadash repository not read') - hold none of the tail's mark and give the refusal's
// words. Without the read's checks the driver dials the tail's port (its error names it) and answers the
// authenticator after the dial ('provider <it> not found'). The repositories are the row's own, removed at its end.
func TestReadTailsStoredLoggedLive(t *testing.T) {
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
	st, err := OpenStore(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	key := time.Now().UnixNano() % 1_000_000_000
	login := ";user id=" + cfg.User + ";password=" + cfg.Password
	tls := ";TrustServerCertificate=true"
	// the mark port's digits stand nowhere in the key, which names the repositories: else a place that names the
	// repository would hold the mark though it gives the words
	p := 40000 + key%20000
	for strings.Contains(fmt.Sprint(key), fmt.Sprint(p)) {
		p = 40000 + (p-40000+1)%20000
	}
	port := fmt.Sprint(p)
	for _, c := range []struct{ label, short, dsn, mark, words string }{
		// the words' opening: the log's text handler quotes the reason and escapes the '"' the full words hold
		{"a port after the server's own", "port", fmt.Sprintf("server=%s,%d%s%s;port=%s", cfg.Host, cfg.Port, tls, login, port), port, readWhich + " is refused: it gives the key port twice"},
		{"an authenticator the driver lacks", "auth", fmt.Sprintf("server=%s,%d%s%s;authenticator=W0au%d", cfg.Host, cfg.Port, tls, login, key), fmt.Sprintf("W0au%d", key), readWhich + " is refused: its authenticator is not one the driver has in this build"},
		{"a protocol after the server's own tcp:", "prot", fmt.Sprintf("server=tcp:%s,%d%s%s;protocol=admin", cfg.Host, cfg.Port, tls, login), "", readWhich + " is refused: it gives the key protocol twice"},
		// a port only the password's tail gives (no key twice), and a plain string's own port, nothing listening on
		// either: the network words name the server value's host and never the port
		{"a port only the password's tail gives", "tport", fmt.Sprintf("server=%s%s%s;port=%s", cfg.Host, tls, login, port), port, "the connect to " + cfg.Host + " failed on the network (connection refused); the port is not shown"},
		// a user only the password's tail gives: the server's refusal names it, and only its number is kept; and a
		// plain wrong password still says it was the sign-in. No TLS on these two (encrypt=disable), so a server's own
		// certificate cannot end the open first.
		{"a user only the password's tail gives", "tuser", fmt.Sprintf("server=%s,%d;encrypt=disable;password=%s;user id=W0us%d", cfg.Host, cfg.Port, cfg.Password, key), fmt.Sprintf("W0us%d", key), "the server refused the sign-in (error 18456); the driver's and the server's text is not shown"},
		{"a plain wrong password", "wrongpw", fmt.Sprintf("server=%s,%d;encrypt=disable;user id=%s;password=Wr0ng%d", cfg.Host, cfg.Port, cfg.User, key), fmt.Sprintf("Wr0ng%d", key), "the server refused the sign-in (error 18456); the driver's and the server's text is not shown"},
		{"a plain string's own port, nothing listening", "plain", fmt.Sprintf("server=%s,%s%s%s", cfg.Host, port, tls, login), port, "the connect to " + cfg.Host + " failed on the network (connection refused); the port is not shown"},
		// a database that does not exist, plainly given: SQL Server 2017 and 2022 answer this driver's login with 4063
		// alone (the SHOWED line below), and the words are the database's, so the operator is sent to the database's
		// name and not to the password
		{"a database that does not exist", "db", fmt.Sprintf("server=%s,%d;encrypt=disable;user id=%s;password=%s;database=W0db%d", cfg.Host, cfg.Port, cfg.User, cfg.Password, key), fmt.Sprintf("W0db%d", key), "the server could not open the database the connection string names (error 4063); the driver's and the server's text is not shown"},
		// a server only the password's tail gives, the string writing none of its own: the driver dials the tail, a
		// name the resolver looks up, and the words name no host
		{"a server only the password's tail gives", "thost", fmt.Sprintf("encrypt=disable;user id=%s;password=%s;server=W0h%d", cfg.User, cfg.Password, key), fmt.Sprintf("W0h%d", key), "the connect to the server failed on the network"},
		// a password written inside the server's value, the ';' before it left out: the driver reads no password and
		// dials the host '<server> password=<it>', a name the resolver looks up, and the words name no host
		{"a password inside the server's value", "srvpw", fmt.Sprintf("server=%s password=W0hs%d;encrypt=disable;user id=%s", cfg.Host, key, cfg.User), fmt.Sprintf("W0hs%d", key), "the connect to the server failed on the network"},
		// a failover partner only the password's tail gives, after a sign-in the server refuses: the driver dials the
		// partner and returns its error alone - the words name neither host and do not call it the server's failure
		{"a failover partner only the password's tail gives", "tfo", fmt.Sprintf("server=%s,%d;encrypt=disable;user id=%s;password=Wr0ng%d;failover partner=W0fo%d", cfg.Host, cfg.Port, cfg.User, key, key), fmt.Sprintf("W0fo%d", key), "the connect to the failover partner the connection string names failed on the network"},
	} {
		name := fmt.Sprintf("dsnform-%s-%d", c.short, key)
		t.Cleanup(func() {
			_, _ = conn.Exec(context.Background(), `DELETE FROM pgvigil.dbadash_repositories WHERE repository = $1`, name)
		})
		// the import marks the repository configured itself (import_dbadash); import_dbadash_configured would unmark
		// every other repository of a shared store
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		if _, err := st.ReadOne(ctx, log, config.DBADashRepo{Name: name, DSNRaw: c.dsn}); err != nil {
			t.Errorf("%s: the store: %v", c.label, err)
			continue
		}
		var stored, page string
		if err := conn.QueryRow(ctx, `SELECT coalesce(reason, '') FROM pgvigil.dbadash_repositories WHERE repository = $1`, name).Scan(&stored); err != nil {
			t.Errorf("%s: the stored reason: %v", c.label, err)
		}
		if err := conn.QueryRow(ctx, `SELECT coalesce(reason, '') FROM pgvigil.dbadash_repositories() WHERE repository = $1`, name).Scan(&page); err != nil {
			t.Errorf("%s: what the pages read: %v", c.label, err)
		}
		for _, p := range []struct{ place, got string }{
			{"dbadash_repositories.reason", stored},
			{"the pages' read (pgvigil.dbadash_repositories())", page},
			{"the service's log", buf.String()},
		} {
			t.Logf("%s, %s: %q", c.label, p.place, p.got)
			if c.mark != "" && strings.Contains(strings.ToLower(p.got), strings.ToLower(c.mark)) {
				t.Errorf("%s, %s: holds the password's tail %s: %q", c.label, p.place, c.mark, p.got)
			}
			if !strings.Contains(p.got, c.words) {
				t.Errorf("%s, %s: %q does not give the words %q", c.label, p.place, p.got, c.words)
			}
		}
	}
	// for the record: the driver's own error for a database that does not exist, by its numbers alone - the Number and
	// each number of All in order (SQL Server 2017 and 2022: Number 4063, All [4063]; the words take 4060 or 4063 from All)
	db, err := sql.Open("sqlserver", fmt.Sprintf("server=%s,%d;encrypt=disable;user id=%s;password=%s;database=W0db%d", cfg.Host, cfg.Port, cfg.User, cfg.Password, key))
	if err != nil {
		t.Fatal("the database leg's string does not parse")
	}
	defer func() { _ = db.Close() }()
	c, cerr := db.Conn(ctx)
	if c != nil {
		_ = c.Close()
	}
	var se mssql.Error
	if !errors.As(cerr, &se) {
		t.Errorf("SHOWED the driver's error for a database that does not exist: not an mssql.Error (%T)", cerr)
		return
	}
	var all []int32
	for _, e := range se.All {
		all = append(all, e.Number)
	}
	t.Logf("SHOWED the driver's error for a database that does not exist: Number %d, All %v", se.Number, all)
}
