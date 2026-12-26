package sched

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestTextGate: an instance whose stored text owes a rewrite is not collected, the reason is logged once with migrate's
// command, and it is collected once the store says nothing is owed; a store that does not answer refuses; and the store
// is asked once more after the first good run, never after that.
func TestTextGate(t *testing.T) {
	ctx := context.Background()
	var asked int
	var owed []string
	var fail error
	var buf bytes.Buffer
	g := newTextGate(slog.New(slog.NewTextHandler(&buf, nil)), config.Instance{Name: "p1", QueryText: "normalized"},
		func(_ context.Context, want []repo.TextSettings) ([]string, error) {
			asked++
			if len(want) != 1 || want[0] != (repo.TextSettings{Name: "p1", QueryText: "normalized", MaskSettings: "on"}) {
				t.Errorf("TEXTGATE: red - asked for %+v", want)
			}
			return owed, fail
		})
	fail = errors.New("no answer")
	if _, err := g.before(ctx); err == nil {
		t.Error("TEXTGATE: red - a store that does not answer lets the instance through")
	}
	fail, owed = nil, []string{"p1: its stored text is under query_text full and mask_settings on, and the file now says query_text normalized and mask_settings on"}
	for range 2 {
		if why, err := g.before(ctx); err != nil || !strings.Contains(why, "and it now has query_text normalized") {
			t.Errorf("TEXTGATE: red - an owed rewrite: %q, %v", why, err)
		}
	}
	if n := strings.Count(buf.String(), "instance not collected"); n != 1 || !strings.Contains(buf.String(), "-rewrite p1 -query-text normalized -mask-settings on") {
		t.Errorf("TEXTGATE: red - logged %d times: %s", n, buf.String())
	}
	owed = nil
	if why, err := g.before(ctx); why != "" || err != nil {
		t.Errorf("TEXTGATE: red - still refused after the rewrite: %q, %v", why, err)
	}
	was := asked
	for range 3 {
		_, _ = g.before(ctx)
		g.after(ctx)
	}
	if asked != was+1 {
		t.Errorf("TEXTGATE: red - asked %d times more, want once after the first good run", asked-was)
	}
}
