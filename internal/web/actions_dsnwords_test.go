package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// The actions door off because its audit login's dsn is refused: the reason the page shows (the Log route's reason
// and a press's 403) is the helper's own words - why the string was refused and its cure - and holds no byte of the
// string. Ab3 and W0mark are a password's parts.
func TestActionsOffSaysTheAuditDSNWords(t *testing.T) {
	which := "the repository dsn (the actions audit login)"
	for _, c := range []struct {
		form, dsn string
		words     func(string) string
	}{
		{"keyword, a value with an unquoted space", "host=127.0.0.1 port=1 user=u password=Ab3 W0mark dbname=x", config.DSNParseWords},
		{"URL, an '@' in the password", "postgres://u:Ab3@W0mark@127.0.0.1:1/x", config.DSNAtWords},
		{"URL, a '?' in the password", "postgres://u:Ab3?W0mark@127.0.0.1:1/x", config.DSNQueryAtWords},
		{"URL with an upper-case scheme", "Postgres://u:Ab3W0mark@127.0.0.1:1/x?sslmode=disable", config.DSNSchemeWords},
	} {
		s := &Server{log: discardLog()}
		s.auth = newAuth(func(context.Context, string) (string, error) { return "h", nil }, false, time.Hour)
		a, err := s.NewActions(context.Background(), &ActionsConfig{LogDSN: c.dsn})
		if err == nil {
			t.Errorf("%s: NewActions gave no error", c.form)
		}
		want := c.words(which)
		if a.off != want {
			t.Errorf("%s: the door's reason %q, want the helper's words %q", c.form, a.off, want)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/actions/cancel", strings.NewReader(`{}`))
		req.Header.Set(loginHeader, "1")
		a.Cancel(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: a press gives %d %q, want 403 with the words", c.form, rec.Code, rec.Body.String())
		}
		for _, got := range []string{a.off, rec.Body.String()} {
			for _, m := range []string{"Ab3", "W0mark"} {
				if strings.Contains(got, m) {
					t.Errorf("%s: the reason holds the password's part %q: %q", c.form, m, got)
				}
			}
		}
	}
}
