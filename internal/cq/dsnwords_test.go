package cq

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// The request queue's pool parses the repository's connection string through pgdsn: a string pgvigil refuses gives
// pgdsn's words, never the driver's parse message, which repeats the password's tail after an unquoted space or an '&'.
// (The forms whose tail an '@' leaves pass the driver's parse and would start the worker with no source; the same
// pgdsn.ParsePool call refuses them, shown by pgdsn's own rows.)
func TestQueuePoolDSNWords(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, f := range []struct{ form, dsn string }{
		{"keyword", "host=127.0.0.1 port=1 user=u password=Ab3 W0mark dbname=x"},
		{"URL", "postgres://u@127.0.0.1:1/x?password=Ab3&W0mark"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := Run(ctx, log, &config.Config{CQ: config.CQ{Enabled: true, Workers: 1}, Repository: config.Repository{DSNRaw: f.dsn}}, nil)
		cancel()
		got := ""
		if err != nil {
			got = err.Error()
		}
		if strings.Contains(got, "W0mark") || strings.Contains(got, "Ab3") {
			t.Errorf("%s: the queue's error holds the password's part: %q", f.form, got)
		}
		if want := config.DSNParseWords("the repository dsn"); !strings.Contains(got, want) {
			t.Errorf("%s: %q does not give the words %q", f.form, got, want)
		}
	}
}
