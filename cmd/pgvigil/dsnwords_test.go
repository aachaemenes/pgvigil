package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// The upgrade's and the uninstall's own connects - the repository owner's string and this host's repository string -
// go through pgdsn: a string pgvigil refuses gives pgdsn's words, never the driver's message, which repeats the
// password's tail after an unquoted space or an '&', or names the host an '@' in a URL's password made.
func TestOwnerStringsDSNWords(t *testing.T) {
	for _, f := range []struct {
		form, dsn string
		words     func(string) string
	}{
		{"keyword", "host=127.0.0.1 port=1 user=u password=Ab3 W0mark dbname=x", config.DSNParseWords},
		{"URL", "postgres://u@127.0.0.1:1/x?password=Ab3&W0mark", config.DSNParseWords},
		{"URL, an '@' in the password", "postgres://u:Ab3@W0mark@127.0.0.1:1/x", config.DSNAtWords},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		ownerErr := ownerFacts(ctx, &upgradePlan{ownerDSN: f.dsn})
		hostErr := sameRepository(ctx, f.dsn, &dropPlan{dump: &upgradePlan{}})
		cancel()
		for _, c := range []struct {
			door, which string
			err         error
		}{{"the owner's facts", "the owner's connection string", ownerErr}, {"this host's repository", "this host's repository connection string", hostErr}} {
			got := ""
			if c.err != nil {
				got = c.err.Error()
			}
			if strings.Contains(got, "W0mark") || strings.Contains(got, "Ab3") {
				t.Errorf("%s, %s: the error holds the password's part: %q", f.form, c.door, got)
			}
			if want := f.words(c.which); !strings.Contains(got, want) {
				t.Errorf("%s, %s: %q does not give the words %q", f.form, c.door, got, want)
			}
		}
	}
}
