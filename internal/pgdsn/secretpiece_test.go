package pgdsn

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// A password set on a config after Parse or ParsePool made it - a secrets store's, as the collector and the doors set
// a login's password_secret - is a piece as the string's own password is: a kept code whose words hold it gives the
// words, at a connect and at a pool's first connect; the same answer without it keeps its words. Xs4Sec9mark is the
// store's password; the string itself holds none.
func TestPasswordSetAfterParseIsAPiece(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		keep bool
	}{
		{"a kept code holding the password set after the parse", `database "Xs4Sec9mark" does not exist`, false},
		{"the same in another case", `database "xs4sec9MARK" does not exist`, false},
		{"a kept code without it", `database "d" does not exist`, true},
	}
	for _, pool := range []bool{false, true} {
		for _, c := range cases {
			name := c.name
			if pool {
				name = "pool: " + name
			}
			addr := answeringServer(t, pgproto3.ErrorResponse{Code: "3D000", Message: c.msg})
			host, port, _ := net.SplitHostPort(addr)
			dsn := "host=" + host + " port=" + port + " user=u dbname=d sslmode=disable"
			var err error
			if pool {
				cfg, perr := ParsePool(dsn, "the row's dsn")
				if perr != nil {
					t.Fatalf("%s: parse: %v", name, perr)
				}
				cfg.ConnConfig.Password = "Xs4Sec9mark"
				p, nerr := NewPool(context.Background(), cfg)
				if p != nil {
					p.Close()
				}
				err = nerr
			} else {
				cfg, perr := Parse(dsn, "the row's dsn")
				if perr != nil {
					t.Fatalf("%s: parse: %v", name, perr)
				}
				cfg.Password = "Xs4Sec9mark"
				conn, cerr := Connect(context.Background(), cfg)
				if conn != nil {
					_ = conn.Close(context.Background())
				}
				err = cerr
			}
			if err == nil {
				t.Errorf("%s: no error", name)
				continue
			}
			got := err.Error()
			if c.keep {
				if !strings.Contains(got, c.msg) || !strings.Contains(got, "(SQLSTATE 3D000)") {
					t.Errorf("%s: %q, want the server's words %q kept with its SQLSTATE", name, got, c.msg)
				}
				continue
			}
			if want := config.DSNConnectWords("3D000"); got != want {
				t.Errorf("%s: %q, want the words %q", name, got, want)
			}
			if strings.Contains(strings.ToLower(got), "xs4sec9mark") {
				t.Errorf("%s: the error holds the password: %q", name, got)
			}
		}
	}
}
