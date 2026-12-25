package reportmail

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/alerts"
	"github.com/aachaemenes/pgvigil/internal/config"
)

// The report mail's pool parses the alerts sender's connection string (alerts_dsn, else the repository's) through
// pgdsn, at its start (Run) and in a single pass (OnceDSN): a string pgvigil refuses gives pgdsn's words naming the
// alerts dsn, never the driver's message, which repeats the password's tail after an unquoted space or an '&', or
// names the host an '@' in a URL's password made.
func TestReportMailDSNWords(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	chs := []alerts.Channel{{Name: "m", Kind: "smtp"}}
	for _, f := range []struct {
		form, dsn string
		words     func(string) string
	}{
		{"keyword", "host=127.0.0.1 port=1 user=u password=Ab3 W0mark dbname=x", config.DSNParseWords},
		{"URL", "postgres://u@127.0.0.1:1/x?password=Ab3&W0mark", config.DSNParseWords},
		{"URL, an '@' in the password", "postgres://u:Ab3@W0mark@127.0.0.1:1/x", config.DSNAtWords},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		runErr := Run(ctx, log, f.dsn, chs)
		_, onceErr := OnceDSN(ctx, f.dsn, chs)
		cancel()
		for _, c := range []struct {
			door string
			err  error
		}{{"Run", runErr}, {"OnceDSN", onceErr}} {
			got := ""
			if c.err != nil {
				got = c.err.Error()
			}
			if strings.Contains(got, "W0mark") || strings.Contains(got, "Ab3") {
				t.Errorf("%s, %s: the error holds the password's part: %q", f.form, c.door, got)
			}
			if want := f.words("the alerts dsn"); !strings.Contains(got, want) {
				t.Errorf("%s, %s: %q does not give the words %q", f.form, c.door, got, want)
			}
		}
	}
}
