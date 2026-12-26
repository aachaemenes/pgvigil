package sched

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// textGate is run's stored-text check for one instance as the scheduler starts it. 'pgvigil run' makes that check once,
// at its start, for its file's instances; an instance of Admin > Instances starts later and can change its query_text
// while the collector runs, so its loops ask here. Its stored text is in its own settings, or no loop of it collects
// until migrate has rewritten it (asked again at each tick, so no restart is needed). The store writes the instance's
// settings record at the first question after the instance is stored, so the gate asks once more after its first good
// run: a new instance, the file's too, has its record then and its pages say its settings.
type textGate struct {
	log  *slog.Logger
	want repo.TextSettings
	owed func(context.Context, []repo.TextSettings) ([]string, error)

	ready    atomic.Bool // the stored text is in want
	recorded atomic.Bool // asked after a good run
	mu       sync.Mutex  // one question at a time
	said     string
}

// textGateWait bounds one question, so a store that does not answer holds an instance's other loops no longer than this.
const textGateWait = 15 * time.Second

func newTextGate(log *slog.Logger, in config.Instance, owed func(context.Context, []repo.TextSettings) ([]string, error)) *textGate {
	return &textGate{log: log, want: repo.TextSettingsOf(in), owed: owed}
}

// before says why the instance may not be collected now, "" when it may.
func (g *textGate) before(ctx context.Context) (string, error) {
	if g.ready.Load() {
		return "", nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ready.Load() {
		return "", nil
	}
	return g.ask(ctx)
}

// after is called when a collection of the instance has run well: the instance is stored now.
func (g *textGate) after(ctx context.Context) {
	if g.recorded.Load() || !g.mu.TryLock() {
		return // asked already, or another loop is asking now
	}
	defer g.mu.Unlock()
	if g.recorded.Load() {
		return
	}
	if _, err := g.ask(ctx); err != nil {
		return // asked again after the next run
	}
	g.recorded.Store(true)
}

// ask is the question, with mu held. A refusal is logged once while its words stay.
func (g *textGate) ask(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, textGateWait)
	defer cancel()
	owed, err := g.owed(ctx, []repo.TextSettings{g.want})
	if err != nil {
		return "", err
	}
	g.ready.Store(len(owed) == 0)
	if g.ready.Load() {
		g.said = ""
		return "", nil
	}
	why := strings.Replace(strings.Join(owed, "; "), "and the file now says", "and it now has", 1)
	if why != g.said {
		g.log.Warn("instance not collected: run 'pgvigil migrate' as the repository owner, then it goes on by itself", "instance", g.want.Name, "why", why,
			"command", "pgvigil migrate -config <file> -rewrite "+g.want.Name+" -query-text "+g.want.QueryText+" -mask-settings "+g.want.MaskSettings)
		g.said = why
	}
	return why, nil
}
