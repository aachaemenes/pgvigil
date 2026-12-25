package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// The Admin Test of a SQL Server string the opener refuses gives the opener's own words - the cure they name - and
// never 'does not parse' for a string that parses; the Connection Test gives them once, not after a second 'the
// connection string: '. Neither holds the password's tail.
func TestAdminTestGivesTheOpenersOwnWords(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dsn := "server=127.0.0.1;user id=u;database=master;password=Ab3;database=W0mark"
	words := config.MSSQLDSNKeyTwiceWords("the connection string", "database")
	ok, detail := testFileConnection(ctx, config.EngineSQLServer, dsn)
	t.Logf("a file instance's test: %v %q", ok, detail)
	if ok || !strings.Contains(detail, words) || strings.Contains(detail, "W0mark") || strings.Contains(detail, "Ab3") {
		t.Errorf("a file instance's test: %v %q, want the words %q and no part of the password", ok, detail, words)
	}
	res := testConnectionList(ctx, config.EngineSQLServer, dsn, nil, config.Instance{Name: "w1"}, nil)
	t.Logf("the connection test: %q", res.detail)
	if strings.Count(res.detail, "the connection string") != 1 || !strings.Contains(res.detail, words) || strings.Contains(res.detail, "W0mark") {
		t.Errorf("the connection test: %q, want the words %q once and no part of the password", res.detail, words)
	}
}

// On a migrated store (PGVIGIL_REPO_TEST_DSN) and a real SQL Server (PGVIGIL_MSSQL_TEST_DSN, whose login and password
// the row writes), skipped without both: the Admin Test of a file instance whose key=value string carries a password's
// tail - an authenticator the driver does not have, a fedauth value, a port after the server's own port, a protocol
// after the server's own tcp: prefix - gives, in its reply and in the text import_admin_file_test stores, the
// opener's words and nothing of the tail's mark. Without the opener's checks the driver would answer the
// authenticator after the dial ('provider <it> not found') and dial the tail's port (the dial error names the host
// and that port).
func TestFileTestHoldsNoMarkLive(t *testing.T) {
	repoDSN, msDSN := os.Getenv("PGVIGIL_REPO_TEST_DSN"), os.Getenv("PGVIGIL_MSSQL_TEST_DSN")
	if repoDSN == "" || msDSN == "" {
		t.Skip("PGVIGIL_REPO_TEST_DSN / PGVIGIL_MSSQL_TEST_DSN not set")
	}
	cfg, err := msdsn.Parse(msDSN)
	if err != nil {
		t.Fatal("PGVIGIL_MSSQL_TEST_DSN does not parse")
	}
	if strings.ContainsAny(cfg.User+cfg.Password, `;"`) {
		t.Fatal("PGVIGIL_MSSQL_TEST_DSN: the row writes its login and password as they are: a ';' or a '\"' in them is not taken")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tag := time.Now().UnixNano() % 1000000000
	name := func(s string) string { return fmt.Sprintf("ftm-%s-%d", s, tag) }
	user := fmt.Sprintf("ftm-user-%d", tag)
	defer func() {
		if _, err := pool.Exec(context.Background(), `DELETE FROM pgvigil.admin_file_tests WHERE name LIKE $1`, fmt.Sprintf("ftm-%%-%d", tag)); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(context.Background(), `DELETE FROM pgvigil.admin_audit WHERE ui_user = $1`, user); err != nil {
			t.Error(err)
		}
	}()
	login := ";user id=" + cfg.User + ";password=" + cfg.Password
	tls := ";TrustServerCertificate=true"
	// the mark port's digits stand nowhere in the tag, which names the instances and the user: else a place that names
	// them would hold the mark though it gives the words
	p := 40000 + tag%20000
	for strings.Contains(fmt.Sprint(tag), fmt.Sprint(p)) {
		p = 40000 + (p-40000+1)%20000
	}
	port := fmt.Sprint(p)
	// a certificate's host name only the password's tail gives, with encrypt=true and no trust: the driver's TLS error
	// names it; no words are asked of the places, only that none holds the name
	tlsName := fmt.Sprintf("W0hn%d", tag)
	cases := []struct{ label, name, dsn, mark, words string }{
		{"an authenticator the driver lacks", name("auth"), fmt.Sprintf("server=%s;port=%d%s%s;authenticator=W0au%d", cfg.Host, cfg.Port, tls, login, tag), fmt.Sprintf("W0au%d", tag), config.MSSQLDSNAuthenticatorWords("the connection string")},
		{"a fedauth value", name("fed"), fmt.Sprintf("server=%s;port=%d%s%s;fedauth=W0fe%d", cfg.Host, cfg.Port, tls, login, tag), fmt.Sprintf("W0fe%d", tag), "not one pgvigil opens"},
		{"a port after the server's own", name("port"), fmt.Sprintf("server=%s,%d%s%s;port=%s", cfg.Host, cfg.Port, tls, login, port), port, config.MSSQLDSNKeyTwiceWords("the connection string", "port")},
		{"a protocol after the server's own tcp:", name("prot"), fmt.Sprintf("server=tcp:%s,%d%s%s;protocol=admin", cfg.Host, cfg.Port, tls, login), "", config.MSSQLDSNKeyTwiceWords("the connection string", "protocol")},
		// a port only the password's tail gives, and a plain string's own port, nothing listening on either: the
		// network words name the server value's host and never the port
		{"a port only the password's tail gives", name("tport"), fmt.Sprintf("server=%s%s%s;port=%s", cfg.Host, tls, login, port), port, config.MSSQLNetWords(cfg.Host, "connection refused")},
		{"a plain string's own port, nothing listening", name("plain"), fmt.Sprintf("server=%s,%s%s%s", cfg.Host, port, tls, login), port, config.MSSQLNetWords(cfg.Host, "connection refused")},
		// a server only the password's tail gives (the string writes none of its own), a name the resolver does not
		// hold: the network words name no host; a failover partner only the tail gives, after a sign-in the server
		// refuses: the partner's words, naming neither host
		{"a server only the password's tail gives", name("thost"), fmt.Sprintf("encrypt=disable%s;server=W0h%d", login, tag), fmt.Sprintf("W0h%d", tag), "the connect to the server failed on the network"},
		{"a failover partner only the password's tail gives", name("tfo"), fmt.Sprintf("server=%s;port=%d;encrypt=disable;user id=%s;password=Wr0ng%d;failover partner=W0fo%d", cfg.Host, cfg.Port, cfg.User, tag, tag), fmt.Sprintf("W0fo%d", tag), "the connect to the failover partner the connection string names failed on the network"},
		{"a certificate's host name only the password's tail gives", name("tlsname"), fmt.Sprintf("server=%s;port=%d;encrypt=true%s;host name in certificate=%s", cfg.Host, cfg.Port, login, tlsName), tlsName, ""},
	}
	// the row reads the TLS form only where the driver's own answer, with no opener between, names the mark: a server
	// whose certificate stops the handshake before the name check (SQL Server 2017's negative serial number) gives no
	// such text, and the row says so and leaves the form out there
	if db, err := sql.Open("sqlserver", cases[len(cases)-1].dsn); err != nil {
		t.Fatalf("the driver's own open: %v", err)
	} else {
		perr := db.PingContext(ctx)
		_ = db.Close()
		t.Logf("the driver's own answer: %v", perr)
		if perr == nil || !strings.Contains(strings.ToLower(perr.Error()), strings.ToLower(tlsName)) {
			t.Logf("NOT READ on this server: the driver's own answer holds no %s", tlsName)
			cases = cases[:len(cases)-1]
		}
	}
	var file []config.Instance
	for _, c := range cases {
		file = append(file, config.Instance{Name: c.name, Engine: config.EngineSQLServer, DSNRaw: c.dsn})
	}
	s := &Server{pool: pool, log: discardLog(), actions: &Actions{audit: pool}}
	s.SetInstancesAdmin(InstancesAdmin{File: file})
	for _, c := range cases {
		rec := httptest.NewRecorder()
		if !s.fileInstanceTest(rec, httptest.NewRequest(http.MethodPost, "/api/admin/instances", nil), user, map[string]any{"op": "test", "name": c.name}) {
			t.Errorf("%s: not answered as a file instance's test", c.label)
			continue
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: the answer: %v: %s", c.label, err, rec.Body.String())
		}
		var stored string
		if err := pool.QueryRow(ctx, `SELECT coalesce(tested_detail, '') FROM pgvigil.admin_file_tests WHERE name = $1`, c.name).Scan(&stored); err != nil {
			t.Errorf("%s: the stored test: %v", c.label, err)
		}
		for _, p := range []struct{ place, got string }{{"the reply", fmt.Sprint(body["detail"])}, {"the stored text", stored}} {
			t.Logf("%s, %s: %q", c.label, p.place, p.got)
			if c.mark != "" && strings.Contains(strings.ToLower(p.got), strings.ToLower(c.mark)) {
				t.Errorf("%s, %s: holds the password's tail %s: %q", c.label, p.place, c.mark, p.got)
			}
			if !strings.Contains(p.got, c.words) {
				t.Errorf("%s, %s: %q does not give the words %q", c.label, p.place, p.got, c.words)
			}
		}
	}
}
