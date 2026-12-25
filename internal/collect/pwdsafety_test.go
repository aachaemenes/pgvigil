package collect

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// pwdSafetyBar is the time one text may take through either copy of the password mask: the reads run under a
// statement_timeout of 30 s (collect.go) over many rows, so one text of the read's length must take a small part of it.
const pwdSafetyBar = time.Second

// pwdSafetyTexts are texts a monitored database's users can write that make a pattern read far or often: 16,384
// single quotes; 8,192 pairs of a quote and a letter; long runs of '$', '/', '-',
// "/*" and '"'; 2,000 short literals before the word; E'\ repeated - each holding a value of its own after a word.
func pwdSafetyTexts() []pwdForm {
	return []pwdForm{
		{"16,384 single quotes", "ALTER ROLE a PASSWORD 'Pw20a'; SELECT " + strings.Repeat("'", 16384), "Pw20a", ""},
		{"8,192 pairs of a quote and a letter", "ALTER ROLE a PASSWORD 'Pw20b'; SELECT " + strings.Repeat("'a", 8192), "Pw20b", ""},
		{"16,384 dollar signs", strings.Repeat("$", 16384) + " ALTER ROLE a PASSWORD 'Pw20c'", "Pw20c", ""},
		{"16,384 slashes", strings.Repeat("/", 16384) + " ALTER ROLE a PASSWORD 'Pw20d'", "Pw20d", ""},
		{"16,384 dashes", strings.Repeat("-", 16384) + "\nALTER ROLE a PASSWORD 'Pw20e'", "Pw20e", ""},
		{"2,000 short literals before the word", strings.Repeat("'x', ", 2000) + "ALTER ROLE a PASSWORD 'Pw20f'", "Pw20f", ""},
		{"8,192 comment openers", strings.Repeat("/*", 8192) + " ALTER ROLE a PASSWORD 'Pw20g'", "Pw20g", ""},
		{"16,383 double quotes", strings.Repeat(`"`, 16383) + " ALTER ROLE a PASSWORD 'Pw20h'", "Pw20h", ""},
		{"5,000 E'\\ openers", strings.Repeat(`E'\`, 5000) + " PASSWORD 'Pw20i'", "Pw20i", ""},
	}
}

// TestPasswordMaskSafetyGo: each safety text through the Go copy in under the bar, its value gone.
func TestPasswordMaskSafetyGo(t *testing.T) {
	for _, f := range pwdSafetyTexts() {
		start := time.Now()
		got := maskPasswords(f.text)
		took := time.Since(start)
		t.Logf("SAFETY go %s: %d characters in %s", f.name, len(f.text), took.Round(time.Microsecond))
		if strings.Contains(got, f.secret) {
			t.Errorf("SAFETY go %s: red - the value stands", f.name)
		}
		if took > pwdSafetyBar {
			t.Errorf("SAFETY go %s: red - %s, over the bar %s", f.name, took, pwdSafetyBar)
		}
	}
}

// TestPasswordMaskSafetySQL (PGVIGIL_PWDFORMS_DSNS: one DSN a lab server, separated by '|'; skipped without): each safety
// text through maskSQL, run by the server, in under the bar, its value gone, and the same text as the Go copy gives.
func TestPasswordMaskSafetySQL(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		var ver string
		_ = c.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&ver)
		ver = ver[:2]
		// a fixed CPU yardstick on the same server, none of the mask's code, timed before and after: each text's time
		// can be read against the box's load, since a fixed wall-clock bound alone moves with the load
		yard := func() time.Duration {
			t0 := time.Now()
			_, _ = c.Exec(ctx, `SELECT count(*) FROM generate_series(1, 200000) g WHERE md5(g::text) LIKE '%ab%'`)
			return time.Since(t0)
		}
		y0 := yard()
		for _, f := range pwdSafetyTexts() {
			var got string
			start := time.Now()
			err := c.QueryRow(ctx, `SELECT `+maskSQL("$1::text"), f.text).Scan(&got)
			took := time.Since(start)
			if err != nil {
				t.Errorf("SAFETY sql %s %s: red - the mask failed after %s: %v", ver, f.name, took, err)
				continue
			}
			t.Logf("SAFETY sql %s %s: %d characters in %s", ver, f.name, len(f.text), took.Round(time.Microsecond))
			if strings.Contains(got, f.secret) {
				t.Errorf("SAFETY sql %s %s: red - the value stands", ver, f.name)
			}
			if took > pwdSafetyBar {
				t.Errorf("SAFETY sql %s %s: red - %s, over the bar %s", ver, f.name, took, pwdSafetyBar)
			}
			if want := maskPasswords(f.text); got != want {
				t.Errorf("SAFETY sql %s %s: red - the two copies differ (sql %d characters, go %d)", ver, f.name, len(got), len(want))
			}
		}
		t.Logf("SAFETY sql %s yardstick: %s before the texts, %s after", ver, y0.Round(time.Millisecond), yard().Round(time.Millisecond))
		_ = c.Close(ctx)
		cancel()
	}
}
