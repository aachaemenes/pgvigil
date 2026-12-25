//go:build !windows

package collect

import (
	"context"
	"testing"
)

// 0254's collector_target_host, the store's own cut, takes a name-form target whole too, as
// targetHost does, and names with a ',', a ':' or a '\' stay apart: needs a repository's owner (PGVIGIL_REPO_DSN;
// skipped without it unless PGVIGIL_DSNWORDS_REQUIRED is set).
func TestNameTargetStoreCutTakesItWhole(t *testing.T) {
	_, conn, _ := dsnWordsRepo(t)
	seen := map[string]string{}
	// "a," and "a%2C": the encoding of '%' keeps them apart (a guard: no change of this fold can make it red)
	for _, n := range []string{"prod1", "a,b", "a,c", "a:1", "a:2", `a\x`, `a\y`, "a,", "a%2C"} {
		tg := NameTarget("mssql", n)
		var h string
		if err := conn.QueryRow(context.Background(), `SELECT pgvigil.collector_target_host($1)`, tg).Scan(&h); err != nil {
			t.Fatal(err)
		}
		if h != targetHost(tg) {
			t.Errorf("%q: collector_target_host = %q, targetHost = %q (the two cuts differ)", n, h, targetHost(tg))
		}
		if o, ok := seen[h]; ok {
			t.Errorf("%q and %q cut to one host %q in the store", o, n, h)
		}
		seen[h] = n
	}
}
