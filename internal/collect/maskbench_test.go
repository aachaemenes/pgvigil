package collect

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestMaskSQLShortTexts (PGVIGIL_PWDFORMS_DSNS: one DSN a lab server, separated by '|'; skipped without): the server
// copy's time over short texts - pwdForms' texts, each holding a word, five rounds - logged with the per-text mean, and
// a fixed server-side CPU yardstick beside it. A measuring row, no bound: it reads where a masked read's time goes,
// spelling by spelling.
func TestMaskSQLShortTexts(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	var texts []string
	for _, f := range pwdForms() {
		texts = append(texts, f.text)
	}
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		var ver string
		_ = c.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&ver)
		ver = ver[:2]
		q := `SELECT ` + maskSQL("$1::text")
		var got string
		_ = c.QueryRow(ctx, q, texts[0]).Scan(&got) // the plan and the patterns made once
		t0 := time.Now()
		_, _ = c.Exec(ctx, `SELECT count(*) FROM generate_series(1, 200000) g WHERE md5(g::text) LIKE '_ab_'`)
		yard := time.Since(t0)
		start := time.Now()
		for range 5 {
			for _, s := range texts {
				if err := c.QueryRow(ctx, q, s).Scan(&got); err != nil {
					t.Fatalf("MASKBENCH %s: %v", ver, err)
				}
			}
		}
		took := time.Since(start)
		n := 5 * len(texts)
		t.Logf("MASKBENCH %s: %d texts in %s, %.2f ms a text; yardstick %s", ver, n, took.Round(time.Millisecond),
			float64(took.Microseconds())/float64(n)/1000, yard.Round(time.Millisecond))
		_ = c.Close(ctx)
		cancel()
	}
}
