package repo

import (
	"io/fs"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestWriterWords: an older release's session is named by its pid and user, with its address and start where the
// server shows them; a field the server does not show to this login is said so, never printed as an empty value.
func TestWriterWords(t *testing.T) {
	u, a := "pgvigil_agent", "10.0.0.5"
	at := time.Date(2026, 12, 11, 17, 20, 1, 0, time.FixedZone("PST", -8*3600))
	for _, c := range []struct {
		name string
		w    Writer
		want string
	}{
		{"shown", Writer{PID: 7, App: "pgvigil-repo", User: &u, Addr: &a, Start: &at}, "pid 7, a collector named pgvigil-repo, user pgvigil_agent, from 10.0.0.5, connected since 2026-12-12 01:20:01 UTC"},
		{"local socket", Writer{PID: 8, App: "pgvigil-repo", User: &u, Start: &at}, "pid 8, a collector named pgvigil-repo, user pgvigil_agent, from a local socket, connected since 2026-12-12 01:20:01 UTC"},
		{"not shown", Writer{PID: 9, App: "pgvigil-serve-audit", User: &u}, "pid 9, a web process (serve) named pgvigil-serve-audit, user pgvigil_agent (its address and start are not shown to this login)"},
		{"no user", Writer{PID: 10, App: "pgvigil-serve"}, "pid 10, a web process (serve) named pgvigil-serve, user not shown (its address and start are not shown to this login)"},
	} {
		if got := c.w.Words(); got != c.want {
			t.Errorf("WORDS %s: red - %q, want %q", c.name, got, c.want)
		}
	}
}

// TestLatestMigrationIsSchemaCurrentsLatest: the writer's migration the collector names is the last file Migrate applies:
// the last name sort.Strings gives over the embedded .sql files, as Migrate orders them (repo.go). Any other value - a
// constant, a file Migrate applies earlier, a name it never applies - fails.
func TestLatestMigrationIsSchemaCurrentsLatest(t *testing.T) {
	entries, err := fs.ReadDir(migrations, "sql")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		t.Fatal("no embedded migration")
	}
	sort.Strings(names)
	want := names[len(names)-1]
	if l, err := LatestMigration(); err != nil || l != want {
		t.Errorf("LATEST: red - %q, %v; want %q, the last file Migrate applies", l, err, want)
	}
}
