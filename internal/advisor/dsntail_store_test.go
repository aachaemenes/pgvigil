//go:build !windows

package advisor

// The index advisor's connect with a keyword=value string whose password held an unquoted space
// ('password=Wx1 Ta1mark=1'): the driver sends the text after the space as another setting, and a server that lets
// the login in with no password check refuses it at the connect, repeating a part of the password - an unknown name
// (42704) or a value the setting refuses (22023). The error the advisor answers with (logged and shown on the page)
// holds pgvigil's words and not that part. A server that checks the password refuses the sign-in first: there the row
// is a guard (no part), which its log says. Needs PGVIGIL_DSNWORDS_SERVER_DSN (a superuser's keyword dsn).

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/jackc/pgx/v5"
)

// tailSkip skips the row, or fails it where the run says the connection-string rows must run (CI's test step sets
// PGVIGIL_DSNWORDS_REQUIRED beside the stores they need).
func tailSkip(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("PGVIGIL_DSNWORDS_REQUIRED") != "" {
		t.Fatal(why + ": PGVIGIL_DSNWORDS_REQUIRED is set, so this row must run here")
	}
	t.Skip(why)
}

func TestAdvisorConnectTailName(t *testing.T) {
	server := os.Getenv("PGVIGIL_DSNWORDS_SERVER_DSN")
	if server == "" {
		tailSkip(t, "PGVIGIL_DSNWORDS_SERVER_DSN not set")
	}
	sc, err := pgx.ParseConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := fmt.Sprintf("%09d", time.Now().UnixNano()%1_000_000_000)
	for _, c := range []struct{ form, piece, part string }{
		{"an unknown name", "Ta1mark" + key + "=1", "Ta1mark" + key},
		{"a value the setting refuses", "client_min_messages=Ta2mark" + key, "Ta2mark" + key},
	} {
		tail := fmt.Sprintf("host=%s port=%d user=%s dbname=%s password=Wx1 %s", sc.Host, sc.Port, sc.User, sc.Database, c.piece)
		_, err := Run(ctx, tail, nil, "", Options{})
		if err == nil {
			t.Errorf("%s: the advisor's connect gave no error", c.form)
			continue
		}
		got := err.Error()
		if strings.Contains(got, c.part) {
			t.Errorf("%s: the advisor's error holds the password's part %q: %q", c.form, c.part, got)
		}
		if strings.Contains(got, "28P01") {
			t.Logf("%s: the server checks the password, so it never read the setting (a guard here): %q", c.form, got)
			continue
		}
		if words := config.DSNSettingWords(); !strings.Contains(got, words) {
			t.Errorf("%s: the advisor's error %q does not hold the words %q", c.form, got, words)
		}
	}
}
