package dbadash

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/microsoft/go-mssqldb/msdsn"
)

// The read signs in and reads through its own dialer (readDialer, read.go): a whole read of a repository shaped as
// DBA Dash's - the four tables the read selects, one instance - against a real SQL Server (PGVIGIL_MSSQL_TEST_DSN,
// whose login the row uses to make the database and to read it; the database is the row's own, dropped at its end).
// This build registers the tcp and admin protocols alone (go-mssqldb v1.11.2 mssql.go L47-48; no named pipe or shared
// memory package is imported), and both dial through the connector's Dialer (protocol.go L69-149, tds.go L994-1025),
// so every connection a read opens is the dialer's. The forms below reach it by different paths: one tcp dial to an
// address; the TLS of the login alone, of none, of the whole session, and TDS 8's TLS before the pre-login (strict,
// where the server's major version is 16 or more: strict checks the server's certificate whatever
// TrustServerCertificate says, msdsn/conn_str.go L352-354, so the row hands the driver the certificate it reads from
// the server itself, serverCertificate; on a server that takes no TLS-first connection the form is said not run, and a
// must where PGVIGIL_MSSQL_TEST_STRICT is set); a host name the driver resolves itself, each address dialled through
// the dialer in parallel (multisubnetfailover, on by default) or one after another (off); the driver's own deadline on every read and write of the connection
// ('connection timeout', net.go timeoutConn), which the dialer holds to the read's; the dial's own time ('dial
// timeout'); a keep-alive the string sets; an instance name with no port, which the driver resolves through the SQL
// Server Browser - a UDP read on port 1434 through the same dialer (tds.go getInstances) - answered here by the row's
// own Browser reply; and the URL and ODBC forms of the same string. Each gives an ok read of the seeded instance.
func TestReadSignsInThroughItsDialerLive(t *testing.T) {
	msDSN := os.Getenv("PGVIGIL_MSSQL_TEST_DSN")
	if msDSN == "" {
		t.Skip("PGVIGIL_MSSQL_TEST_DSN not set")
	}
	cfg, err := msdsn.Parse(msDSN)
	if err != nil {
		t.Fatal("PGVIGIL_MSSQL_TEST_DSN does not parse")
	}
	if strings.ContainsAny(cfg.User+cfg.Password, `;"{}`) {
		t.Fatal("PGVIGIL_MSSQL_TEST_DSN: the row writes its login and password as they are: a ';', '\"' or brace in them is not taken")
	}
	if cfg.Port == 0 {
		t.Fatal("PGVIGIL_MSSQL_TEST_DSN: the row needs the server's port")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	admin, err := sql.Open("sqlserver", msDSN)
	if err != nil {
		t.Fatal("the admin string does not open")
	}
	t.Cleanup(func() { _ = admin.Close() })
	var major int
	if err := admin.QueryRowContext(ctx, `SELECT CAST(PARSENAME(CAST(SERVERPROPERTY('ProductVersion') AS nvarchar(32)), 4) AS int)`).Scan(&major); err != nil {
		t.Fatalf("the server's version: %v", err)
	}
	key := time.Now().UnixNano() % 1_000_000_000
	db := fmt.Sprintf("pgvrd_%d", key)
	inst := fmt.Sprintf("PGVRD-%d", key)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+db); err != nil {
		t.Fatalf("CREATE DATABASE: %v", err)
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), time.Minute)
		defer cc()
		// one batch from master: a pooled connection of the seed still stands in the database (its USE)
		if _, err := admin.ExecContext(c, "USE master; ALTER DATABASE "+db+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+db); err != nil {
			t.Errorf("DROP DATABASE %s: %v", db, err)
		}
	})
	for _, q := range []string{
		`CREATE TABLE dbo.Instances (InstanceID int NOT NULL PRIMARY KEY, Instance nvarchar(128) NOT NULL, ConnectionID nvarchar(128) NULL, IsActive bit NOT NULL)`,
		`CREATE TABLE dbo.DBVersionHistory (Version varchar(30) NOT NULL, DeployDate datetime2 NOT NULL)`,
		`CREATE TABLE dbo.Summary (InstanceID int NOT NULL, RefreshDate datetime2 NULL, FullBackupStatus tinyint NULL)`,
		`CREATE TABLE dbo.CollectionDates (InstanceID int NOT NULL, SnapshotDate datetime2 NOT NULL)`,
		fmt.Sprintf(`INSERT dbo.Instances VALUES (7, N'%s', N'conn-%d', 1)`, inst, key),
		`INSERT dbo.DBVersionHistory VALUES ('4.24.1.1', SYSUTCDATETIME())`,
		`INSERT dbo.Summary VALUES (7, SYSUTCDATETIME(), 1)`,
		`INSERT dbo.CollectionDates VALUES (7, SYSUTCDATETIME())`,
	} {
		if _, err := admin.ExecContext(ctx, "USE "+db+"; "+q); err != nil {
			t.Fatalf("the repository's seed: %v", err)
		}
	}
	host, port := cfg.Host, cfg.Port
	login := fmt.Sprintf("user id=%s;password=%s;database=%s", cfg.User, cfg.Password, db)
	plain := fmt.Sprintf("server=%s,%d;%s", host, port, login)
	addrs, _ := net.LookupIP("localhost")
	t.Logf("SHOWED the server: major %d; localhost resolves to %v", major, addrs)

	u := url.URL{Scheme: "sqlserver", User: url.UserPassword(cfg.User, cfg.Password), Host: fmt.Sprintf("%s:%d", host, port),
		RawQuery: url.Values{"database": {db}, "TrustServerCertificate": {"true"}}.Encode()}
	type form struct{ label, dsn string }
	forms := []form{
		{"one tcp dial to an address, the login's TLS alone (encrypt left as the driver's default)", plain + ";TrustServerCertificate=true"},
		{"no TLS (encrypt=disable)", plain + ";encrypt=disable"},
		{"TLS for the whole session (encrypt=true)", plain + ";encrypt=true;TrustServerCertificate=true"},
		// the driver resolves a name itself (this dialer is no HostDialer) and dials each address through the dialer, in
		// parallel with multisubnetfailover on and one after another with it off (protocol.go L72-140); with one
		// address (the SHOWED line) both take the one-address path
		{"a host name the driver resolves (multisubnetfailover on)", fmt.Sprintf("server=localhost,%d;%s;encrypt=disable", port, login)},
		{"a host name the driver resolves (multisubnetfailover=false)", fmt.Sprintf("server=localhost,%d;%s;encrypt=disable;multisubnetfailover=false", port, login)},
		{"the driver's deadline on every read and write (connection timeout=20)", plain + ";encrypt=disable;connection timeout=20"},
		{"the dial's own time (dial timeout=5)", plain + ";encrypt=disable;dial timeout=5"},
		{"a keep-alive the string sets (keepAlive=15)", plain + ";encrypt=disable;keepAlive=15"},
		{"the URL form", u.String()},
		// the ODBC form splits no 'host,port' in its server value (splitConnectionStringOdbc): its port is a key
		{"the ODBC form", fmt.Sprintf("odbc:server=%s;port=%d;user id=%s;password=%s;database=%s;encrypt=disable", host, port, cfg.User, cfg.Password, db)},
	}

	// TDS 8: the server's own certificate, read by a TLS handshake that opens the connection as strict does. A SQL
	// Server 2022 container on the certificate it makes for itself ends such a connection at once (EOF, read on the
	// box); one given a certificate (mssql-conf network.tlscert and network.tlskey) is the server the strict form is
	// proven on: PGVIGIL_MSSQL_TEST_STRICT set makes the form a must there.
	strict := os.Getenv("PGVIGIL_MSSQL_TEST_STRICT") != ""
	if major >= 16 {
		cert, err := serverCertPEM(ctx, net.JoinHostPort(host, fmt.Sprint(port)), t.TempDir())
		switch {
		case err != nil && strict:
			t.Errorf("encrypt=strict: the server's certificate was not read: %v", err)
		case err != nil:
			t.Logf("NOT RUN encrypt=strict: this server took no TLS-first connection (%v)", err)
		default:
			forms = append(forms, form{"TDS 8's TLS before the pre-login (encrypt=strict)", plain + ";encrypt=strict;serverCertificate=" + cert})
		}
	} else {
		t.Logf("NOT RUN encrypt=strict: SQL Server %d has no TDS 8", major)
	}

	// the instance name's Browser: the row's own reply on 127.0.0.1:1434 (MC-SQLR 2.2.5: 0x05, the length, the text)
	var asked struct {
		sync.Mutex
		n     int
		first string
	}
	browser := false
	if pc, err := net.ListenPacket("udp", "127.0.0.1:1434"); err != nil {
		t.Logf("NOT RUN the instance name's form: UDP 127.0.0.1:1434 is not free here (%v)", err)
	} else {
		t.Cleanup(func() { _ = pc.Close() })
		text := fmt.Sprintf("ServerName;PGVRD;InstanceName;PGVRD%d;IsClustered;No;Version;%d.0;tcp;%d;;", key, major, port)
		reply := append([]byte{5, 0, 0}, text...)
		binary.LittleEndian.PutUint16(reply[1:3], uint16(len(text)))
		go func() {
			buf := make([]byte, 512)
			for {
				n, from, err := pc.ReadFrom(buf)
				if err != nil {
					return
				}
				asked.Lock()
				if asked.n == 0 {
					asked.first = fmt.Sprintf("% x", buf[:n])
				}
				asked.n++
				asked.Unlock()
				_, _ = pc.WriteTo(reply, from)
			}
		}()
		browser = true
		forms = append(forms, form{"an instance name with no port (the Browser's UDP read, then the tcp dial)",
			fmt.Sprintf(`server=127.0.0.1\PGVRD%d;%s;encrypt=disable`, key, login)})
	}

	for _, f := range forms {
		start := time.Now()
		p, err := Read(ctx, f.dsn)
		took := time.Since(start).Round(time.Millisecond)
		if err != nil {
			t.Errorf("%s: the read failed in %v: %v", f.label, took, err)
			continue
		}
		if p.Status != "ok" || len(p.Instances) != 1 || p.Instances[0].Instance != inst || p.Version != "4.24.1.1" ||
			p.Instances[0].Statuses["FullBackupStatus"] != 1 || p.Instances[0].LastCollection == nil || p.RefreshedAt == nil {
			t.Errorf("%s: the read is not the seeded repository: %+v", f.label, p)
			continue
		}
		t.Logf("READ %s: ok in %v, instance %s, version %s", f.label, took, p.Instances[0].Instance, p.Version)
	}
	if browser {
		asked.Lock()
		n, first := asked.n, asked.first
		asked.Unlock()
		if n == 0 {
			t.Error("the instance name's form: the Browser on 127.0.0.1:1434 was never asked")
		} else {
			t.Logf("SHOWED the Browser was asked %d time(s), first: %s", n, first)
		}
	}
	if ctx.Err() != nil {
		t.Error("the row ran out of its 5 minutes")
	}
}

// serverCertPEM opens a TLS connection to addr the way TDS 8 does (TLS first, ALPN tds/8.0), writes the server's own
// certificate to a PEM file under dir and returns its path. It checks nothing of the certificate: the driver then
// compares the server's certificate with this file byte for byte (serverCertificate).
func serverCertPEM(ctx context.Context, addr, dir string) (string, error) {
	// the certificate is read, never trusted here
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"tds/8.0"}}}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", err
	}
	defer func() { _ = c.Close() }()
	certs := c.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", fmt.Errorf("no certificate from %s", addr)
	}
	path := filepath.Join(dir, "server.pem")
	return path, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certs[0].Raw}), 0o600)
}
