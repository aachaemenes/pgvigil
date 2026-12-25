package sched

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// The page lease's own repository connection parses the repository's connection string through pgdsn: a string
// pgvigil refuses gives pgdsn's words, never the driver's message, which repeats the password's tail after an
// unquoted space or an '&', or names the host an '@' in a URL's password made.
func TestPageLeaseDSNWords(t *testing.T) {
	for _, f := range []struct {
		form, dsn string
		words     func(string) string
	}{
		{"keyword", "host=127.0.0.1 port=1 user=u password=Ab3 W0mark dbname=x", config.DSNParseWords},
		{"URL", "postgres://u@127.0.0.1:1/x?password=Ab3&W0mark", config.DSNParseWords},
		{"URL, an '@' in the password", "postgres://u:Ab3@W0mark@127.0.0.1:1/x", config.DSNAtWords},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := (&pageLease{dsn: f.dsn}).callRepo(ctx, "h")
		cancel()
		got := ""
		if err != nil {
			got = err.Error()
		}
		if strings.Contains(got, "W0mark") || strings.Contains(got, "Ab3") {
			t.Errorf("%s: the lease's error holds the password's part: %q", f.form, got)
		}
		if want := f.words("the repository dsn"); !strings.Contains(got, want) {
			t.Errorf("%s: %q does not give the words %q", f.form, got, want)
		}
	}
}
