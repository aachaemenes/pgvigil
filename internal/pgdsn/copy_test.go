package pgdsn

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// A copy made by Copy of a config Parse made judges a server's words at its connect as the config does: a kept code
// with no piece of the string keeps its words, a kept code whose words hold the password gives the words. (A copy made
// by the config's own Copy is not known and keeps nothing: TestConnectOfAConfigNotFromParseKeepsNothing.)
func TestCopyKeepsTheConfigsJudgement(t *testing.T) {
	for _, c := range []struct {
		name, msg string
		keep      bool
	}{
		{"a wrong password, no piece", `password authentication failed for user "u"`, true},
		{"a wrong password whose words hold the password", `password authentication failed for user "Cp5Pw9mark"`, false},
	} {
		addr := answeringServer(t, pgproto3.ErrorResponse{Code: "28P01", Message: c.msg})
		host, port, _ := net.SplitHostPort(addr)
		cfg, err := Parse("host="+host+" port="+port+" user=u dbname=d sslmode=disable password=Cp5Pw9mark", "the row's dsn")
		if err != nil {
			t.Fatalf("%s: parse: %v", c.name, err)
		}
		conn, err := Connect(context.Background(), Copy(cfg))
		if conn != nil {
			_ = conn.Close(context.Background())
		}
		checkJudged(t, c.name, err, "28P01", c.msg, c.keep, "cp5pw9mark")
	}
}

// PoolConfig gives a copy of a pool's configuration that judges a server's words as the pool's own connects do: a
// connect made from it (as serve's lock connection and its import pool are) keeps a kept code's words with no piece of
// the string, and gives the words for one whose words hold the password. The server lets the pool's first connect in
// and refuses every later one.
func TestPoolConfigKeepsThePoolsJudgement(t *testing.T) {
	for _, c := range []struct {
		name, msg string
		keep      bool
	}{
		{"a wrong password, no piece", `password authentication failed for user "u"`, true},
		{"a wrong password whose words hold the password", `password authentication failed for user "Pc6Pw9mark"`, false},
	} {
		addr := acceptThenRefuse(t, "28P01", c.msg)
		host, port, _ := net.SplitHostPort(addr)
		cfg, err := ParsePool("host="+host+" port="+port+" user=u dbname=d sslmode=disable password=Pc6Pw9mark", "the row's dsn")
		if err != nil {
			t.Fatalf("%s: parse: %v", c.name, err)
		}
		ctx := context.Background()
		pool, err := NewPool(ctx, cfg)
		if err != nil {
			t.Fatalf("%s: the pool's first connect: %v", c.name, err)
		}
		conn, err := Connect(ctx, PoolConfig(pool).ConnConfig)
		if conn != nil {
			_ = conn.Close(ctx)
		}
		pool.Close()
		checkJudged(t, c.name, err, "28P01", c.msg, c.keep, "pc6pw9mark")
	}
}

// checkJudged wants err to keep the server's words msg with its SQLSTATE (keep), or to be the words for that code with
// no trace of the password.
func checkJudged(t *testing.T, name string, err error, code, msg string, keep bool, password string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error", name)
		return
	}
	got := err.Error()
	if keep {
		if !strings.Contains(got, msg) || !strings.Contains(got, "(SQLSTATE "+code+")") {
			t.Errorf("%s: %q, want the server's words %q kept with its SQLSTATE", name, got, msg)
		}
		return
	}
	if want := config.DSNConnectWords(code); got != want {
		t.Errorf("%s: %q, want the words %q", name, got, want)
	}
	if strings.Contains(strings.ToLower(got), password) {
		t.Errorf("%s: the error holds the password: %q", name, got)
	}
}
