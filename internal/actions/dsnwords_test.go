package actions

import (
	"context"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// A Terminate or Cancel press connects as the monitoring login, then as the actions login; a dsn of either that
// pgvigil refuses gives the words, never the driver's message (which repeats the password's tail into
// actions_log.detail and the press's answer) and never a connect error that prints a password's tail as the host.
func TestConnectDSNWords(t *testing.T) {
	for _, c := range []struct {
		dsn   string
		words func(string) string
	}{
		{"host=127.0.0.1 port=1 user=u password=Ab3 W0mark dbname=x", config.DSNParseWords},
		{"postgres://u@127.0.0.1:1/x?password=Ab3&W0mark", config.DSNParseWords},
		{"postgres://u:Ab3@W0mark@127.0.0.1:1/x", config.DSNAtWords},
		{"postgres://u:Ab3@Wx/W0mark@127.0.0.1:1/x", config.DSNAtWords},
		{"postgres://u:/W0mark@127.0.0.1:1/x", config.DSNAtWords},
		{"postgres://127.0.0.1:1?password=Ab3@W0mark", config.DSNQueryAtWords},
		{"postgres://u:Ab3@Bx7mark?c=d@127.0.0.1:1/x", config.DSNAtWords},
		{"postgres://127.0.0.1:1?password=Ab3@Hy7mark/W0mark", config.DSNQueryAtWords},
		{"postgres://u:/W0mark?c=d@127.0.0.1:1/x", config.DSNAtWords},
	} {
		conn, err := connect(context.Background(), c.dsn, nil, "pgvigil-test")
		if conn != nil {
			_ = conn.Close(context.Background())
		}
		if err == nil {
			t.Fatalf("%q: no error: the row read nothing", c.dsn)
		}
		if strings.Contains(err.Error(), "W0mark") || strings.Contains(err.Error(), "Ab3") {
			t.Errorf("connect: the error holds the password's part: %q", err)
		}
		if !strings.Contains(err.Error(), c.words("its dsn")) {
			t.Errorf("connect: %q does not give the words %q", err, c.words("its dsn"))
		}
	}
}

// A string that parses and whose server does not answer keeps the driver's connect error, never the refusal's
// words and never the password.
func TestConnectFailureKeepsTheServersError(t *testing.T) {
	conn, err := connect(context.Background(), "host=127.0.0.1 port=1 user=u password=Ab3 dbname=x", nil, "pgvigil-test")
	if conn != nil {
		_ = conn.Close(context.Background())
	}
	if err == nil {
		t.Fatal("no error: the row read nothing")
	}
	got := err.Error()
	if !strings.Contains(got, "failed to connect") {
		t.Errorf("%q: want the driver's connect error ('failed to connect')", got)
	}
	for _, w := range []string{"does not parse as a", " is refused: ", "names a file pgvigil cannot read", "Ab3"} {
		if strings.Contains(got, w) {
			t.Errorf("%q holds %q: a connect failure is not a refusal of the string", got, w)
		}
	}
}
