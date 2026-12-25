package pgdsn

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// answeringServer answers one startup with the given error response and closes. It returns the address.
func answeringServer(t *testing.T, e pgproto3.ErrorResponse) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		be := pgproto3.NewBackend(c, c)
		if _, err := be.ReceiveStartupMessage(); err != nil {
			return
		}
		e.Severity, e.SeverityUnlocalized = "FATAL", "FATAL"
		be.Send(&e)
		_ = be.Flush()
	}()
	return ln.Addr().String()
}

// A server's words at the connect are kept only under a listed code (a wrong password, a refused sign-in or host
// rule, a database that does not exist, too many connections, a server starting up or shutting down) and only when no
// field of the error holds a piece of the string pgvigil sent other than its user, database and host: the password,
// a setting's value, a name that is no standard key (in any case). Every other answer gives the words with the
// SQLSTATE. Wx1Pw9mark is the password, Tn12mark=Tv12mark the tail a space in it made.
func TestConnectKeepsOnlyListedCodes(t *testing.T) {
	for _, c := range []struct {
		name string
		e    pgproto3.ErrorResponse
		keep bool
	}{
		{"a wrong password", pgproto3.ErrorResponse{Code: "28P01", Message: `password authentication failed for user "u"`}, true},
		{"a host rule", pgproto3.ErrorResponse{Code: "28000", Message: `no pg_hba.conf entry for host "10.0.0.9", user "u", database "d", no encryption`}, true},
		{"a database that does not exist", pgproto3.ErrorResponse{Code: "3D000", Message: `database "d" does not exist`}, true},
		{"too many connections", pgproto3.ErrorResponse{Code: "53300", Message: "sorry, too many clients already"}, true},
		{"a server starting up", pgproto3.ErrorResponse{Code: "57P03", Message: "the database system is starting up"}, true},
		// a listed code whose text holds a piece of the string
		{"a listed code holding the tail's value", pgproto3.ErrorResponse{Code: "28P01", Message: `password authentication failed for user "Tv12mark"`}, false},
		{"a listed code holding the tail's name in another case", pgproto3.ErrorResponse{Code: "28000", Message: `role "tn12MARK" does not exist`}, false},
		{"a listed code holding the password", pgproto3.ErrorResponse{Code: "3D000", Message: `database "Wx1Pw9mark" does not exist`}, false},
		{"a listed code with the value in its detail", pgproto3.ErrorResponse{Code: "53300", Message: "sorry, too many clients already", Detail: "asked by Tv12mark"}, false},
		{"a listed code with the name in its hint", pgproto3.ErrorResponse{Code: "57P03", Message: "the database system is shutting down", Hint: "see Tn12mark"}, false},
		// codes not on the list, whatever their text
		{"a library a setting names", pgproto3.ErrorResponse{Code: "58P01", Message: `could not access file "$libdir/plugins/x": No such file or directory`}, false},
		{"a command-line argument", pgproto3.ErrorResponse{Code: "42601", Message: "invalid command-line argument for server process: x"}, false},
		{"an unsupported protocol", pgproto3.ErrorResponse{Code: "0A000", Message: "unsupported frontend protocol 3.9"}, false},
		{"a protocol violation", pgproto3.ErrorResponse{Code: "08P01", Message: "invalid length of startup packet"}, false},
		{"an internal error", pgproto3.ErrorResponse{Code: "XX000", Message: "cache lookup failed"}, false},
		{"a database not accepting connections", pgproto3.ErrorResponse{Code: "55000", Message: `database "d" is not currently accepting connections`}, false},
		{"a database the login may not connect to", pgproto3.ErrorResponse{Code: "42501", Message: `permission denied for database "d"`}, false},
		{"a code no list names", pgproto3.ErrorResponse{Code: "ZZ999", Message: "something else"}, false},
	} {
		addr := answeringServer(t, c.e)
		host, port, _ := net.SplitHostPort(addr)
		cfg, err := Parse("host="+host+" port="+port+" user=u dbname=d sslmode=disable password=Wx1Pw9mark Tn12mark=Tv12mark", "the row's dsn")
		if err != nil {
			t.Fatalf("%s: parse: %v", c.name, err)
		}
		conn, err := Connect(context.Background(), cfg)
		if conn != nil {
			_ = conn.Close(context.Background())
		}
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		got := err.Error()
		if c.keep {
			if !strings.Contains(got, c.e.Message) || !strings.Contains(got, "(SQLSTATE "+c.e.Code+")") {
				t.Errorf("%s: %q, want the server's words %q kept with its SQLSTATE", c.name, got, c.e.Message)
			}
			continue
		}
		if want := config.DSNConnectWords(c.e.Code); got != want {
			t.Errorf("%s: %q, want the words %q", c.name, got, want)
		}
		for _, part := range []string{"Wx1Pw9mark", "Tv12mark", "tn12mark", "Tn12mark"} {
			if strings.Contains(got, part) {
				t.Errorf("%s: the error holds %q: %q", c.name, part, got)
			}
		}
	}
}

// The pieces are what the server is sent - the password, every setting's name and value in the startup packet but the
// user's and the database's - and the client key's passphrase, a secret never sent: a connection-only key's value
// (connect_timeout=10, sslmode, a file's path) and the port are not pieces, so a kept answer that happens to hold
// them keeps its words; the passphrase is one, so a kept answer holding it does not.
func TestConnectPiecesAreWhatTheServerIsSent(t *testing.T) {
	for _, c := range []struct {
		name, tail string
		e          pgproto3.ErrorResponse
		keep       bool
	}{
		{"a host rule naming a client host that holds the connect timeout's value", "connect_timeout=10",
			pgproto3.ErrorResponse{Code: "28000", Message: `no pg_hba.conf entry for host "10.20.0.5", user "u", database "d", no encryption`}, true},
		{"a refused sign-in naming a user that holds the target's value", "target_session_attrs=any",
			pgproto3.ErrorResponse{Code: "28000", Message: `role "anyone" does not exist`}, true},
		{"a kept code holding the client key's passphrase", "sslpassword=Sp7mark",
			pgproto3.ErrorResponse{Code: "3D000", Message: `database "Sp7mark" does not exist`}, false},
	} {
		addr := answeringServer(t, c.e)
		host, port, _ := net.SplitHostPort(addr)
		cfg, err := Parse("host="+host+" port="+port+" user=u dbname=d sslmode=disable password=Wx1Pw9mark "+c.tail, "the row's dsn")
		if err != nil {
			t.Fatalf("%s: parse: %v", c.name, err)
		}
		conn, err := Connect(context.Background(), cfg)
		if conn != nil {
			_ = conn.Close(context.Background())
		}
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		got := err.Error()
		if c.keep {
			if !strings.Contains(got, c.e.Message) || !strings.Contains(got, "(SQLSTATE "+c.e.Code+")") {
				t.Errorf("%s: %q, want the server's words %q kept with its SQLSTATE", c.name, got, c.e.Message)
			}
			continue
		}
		if want := config.DSNConnectWords(c.e.Code); got != want {
			t.Errorf("%s: %q, want the words %q", c.name, got, want)
		}
		if strings.Contains(got, "Sp7mark") {
			t.Errorf("%s: the error holds the passphrase: %q", c.name, got)
		}
	}
}

// A pool key's name and value (pool_max_conn_lifetime=4h13m, which the pool's parse takes out of the settings the
// server is sent) are pieces too, in the keyword form and in a URL's query: in the keyword form they can be a
// password's part after an unquoted space, so a kept answer holding either does not keep its words.
func TestPoolKeysArePieces(t *testing.T) {
	for _, c := range []struct{ name, form, msg string }{
		{"the name, keyword form", "kw", `database "pool_max_conn_lifetime" does not exist`},
		{"the value, keyword form", "kw", `database "4h13m" does not exist`},
		{"the name, a URL's query", "url", `database "pool_max_conn_lifetime" does not exist`},
		{"the value, a URL's query", "url", `database "4h13m" does not exist`},
	} {
		addr := answeringServer(t, pgproto3.ErrorResponse{Code: "3D000", Message: c.msg})
		host, port, _ := net.SplitHostPort(addr)
		dsn := "host=" + host + " port=" + port + " user=u dbname=d sslmode=disable password=Wx1 pool_max_conn_lifetime=4h13m"
		if c.form == "url" {
			dsn = "postgres://u:Wx1@" + addr + "/d?sslmode=disable&pool_max_conn_lifetime=4h13m"
		}
		cfg, err := ParsePool(dsn, "the row's dsn")
		if err != nil {
			t.Fatalf("%s: parse: %v", c.name, err)
		}
		if cfg.MaxConnLifetime.String() != "4h13m0s" {
			t.Fatalf("%s: the pool's lifetime %v, want 4h13m0s (the pool took the key)", c.name, cfg.MaxConnLifetime)
		}
		pool, err := NewPool(context.Background(), cfg)
		if pool != nil {
			pool.Close()
		}
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		if got, want := err.Error(), config.DSNConnectWords("3D000"); got != want {
			t.Errorf("%s: %q, want the words %q - a kept answer holding a pool key's name or value is no kept answer", c.name, got, want)
		}
	}
}

// A config that did not come from Parse or ParsePool (a copy of one) keeps no server's words at the connect, a kept
// code's included: its string is not known, so nothing can be compared with it.
func TestConnectOfAConfigNotFromParseKeepsNothing(t *testing.T) {
	addr := answeringServer(t, pgproto3.ErrorResponse{Code: "28P01", Message: `password authentication failed for user "u"`})
	host, port, _ := net.SplitHostPort(addr)
	cfg, err := Parse("host="+host+" port="+port+" user=u dbname=d sslmode=disable password=Wx1", "the row's dsn")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	conn, err := Connect(context.Background(), cfg.Copy())
	if conn != nil {
		_ = conn.Close(context.Background())
	}
	if err == nil {
		t.Fatal("no error")
	}
	if got, want := err.Error(), config.DSNConnectWords("28P01"); got != want {
		t.Errorf("a copy's connect refused with a kept code: %q, want the words %q", got, want)
	}
}
