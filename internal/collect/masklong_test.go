package collect

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// maskLongText is a text of exactly size bytes in one of three shapes, each holding a password word, cut where the
// size ends as the statements read cuts a text at statementsTextMax:
//   - bulk: an INSERT whose column list names the word, then rows of literals - many units for the token read;
//   - role: a role command with its password, then a long select list with no literal;
//   - body: a DO block whose body creates a role with its password, then calls with literals - cut inside the body.
func maskLongText(shape string, i, size int) string {
	var b strings.Builder
	switch shape {
	case "bulk":
		b.WriteString("INSERT INTO app_users (id, name, password) VALUES ")
		for r := 1; b.Len() < size; r++ {
			fmt.Fprintf(&b, "(%d, 'user%d_%d', 'Lb%dsecret'), ", r, i, r, r)
		}
	case "role":
		fmt.Fprintf(&b, "ALTER ROLE app%d PASSWORD 'Lr%dsecret'; SELECT ", i, i)
		for c := 1; b.Len() < size; c++ {
			fmt.Fprintf(&b, "t.col_%d + coalesce(t.col_%d, 0) AS x%d, ", c, c+1, c)
		}
	case "body":
		fmt.Fprintf(&b, "DO $$ BEGIN CREATE ROLE app%d LOGIN PASSWORD 'Ld%dsecret'; ", i, i)
		for s := 1; b.Len() < size; s++ {
			fmt.Fprintf(&b, "PERFORM set_config('app.k%d', 'v%d', false); ", s, s)
		}
	}
	return b.String()[:size]
}

// maskLongRead sends texts through readMasked as the rows of one statement (unnest of one array parameter), the
// read's own shape - the mask over a column, planned once, run a row at a time, with the server's JIT off in the
// read's own transaction - and logs the time at the client, the time a row, the rows that fell back to the constant
// (a statement past the session's 30 s statement_timeout falls back whole), and how many rows fit in 30 s at that
// rate. The time holds sending the texts to the server and their masked forms back, which the real reads do not
// send; on the box's own containers that part is small. It fails only when the read fails or returns another count; it
// returns the time and the rows that fell back. bound is the bound on a word-holding text the mask is built with
// (pwWordTextMax, or another only to measure it).
func maskLongRead(ctx context.Context, t *testing.T, c *pgx.Conn, ver, label string, bound int, texts []string) (time.Duration, int) {
	t.Helper()
	q := `SELECT ` + maskSQLBound("u.t", bound) + ` AS t FROM unnest($1::text[]) AS u(t)`
	qn := `SELECT ` + notReadSQL("u.t") + ` AS t FROM unnest($1::text[]) AS u(t)`
	l := maskCostLoad()
	t0 := time.Now()
	rows, err := readMasked(ctx, c, "long texts", q, qn, texts)
	d := time.Since(t0)
	if err != nil {
		t.Fatalf("MASKLONG %s %s: %v", ver, label, err)
	}
	if len(rows) != len(texts) {
		t.Fatalf("MASKLONG %s %s: %d rows back, not %d", ver, label, len(rows), len(texts))
	}
	notRead := 0
	for _, r := range rows {
		if fmt.Sprint(r["t"]) == pwNotRead {
			notRead++
		}
	}
	bytes := 0
	for _, s := range texts {
		bytes += len(s)
	}
	per := d / time.Duration(len(texts))
	fit := "none: the read fell back"
	if notRead == 0 && per > 0 {
		fit = fmt.Sprint(int64(30 * time.Second / per))
	}
	t.Logf("MASKLONG %s %s, bound %d: %d rows, %d bytes, in %s (%.2f ms a row), load1 %s; rows that fell back to the constant: %d; rows that fit in 30 s at this rate: %s",
		ver, label, bound, len(texts), bytes, d.Round(time.Millisecond), float64(per.Microseconds())/1000, l, notRead, fit)
	return d, notRead
}

// maskLongBar is the time the statements read's own bound of long word-holding texts must take through the mask with
// the bound on a word-holding text (pwWordTextMax): half the read's 30 s, none fallen back. Over it the bound halves
// and the row runs again.
const maskLongBar = 15 * time.Second

// TestMaskSQLLongTexts (PGVIGIL_PWDFORMS_DSNS: one DSN a lab server, separated by '|'; skipped without): what the
// server copy of the mask costs on the longest texts a read sends and on a full page of the DDL log, in a session set
// up as the collector's (its 30 s statement_timeout).
//
// The long texts: statementsTextMax (16,384) bytes each, every one holding a password word, in three shapes
// (maskLongText), first 50 rows and then the statements read's own bound - its top statementsTopN by time and
// statementsTopCalls by calls, at most 700 rows - as one statement. The page: schemaDDLPage (5,000) rows of the
// pwdForms texts, each holding a word, three times. A fixed server-side CPU yardstick is logged before and after.
//
// Each shape's read of the statements read's bound must end inside maskLongBar with no row fallen back: those texts
// are past pwWordTextMax, so the mask reads each one's first pwWordTextMax characters. Logged beside them, not checked:
// the same bound of texts that end in the mark and hold pwWordTextReread characters - the mask's own output of a cut
// text, which it reads whole - the reach of the whole-read fallback that stays the last guard.
func TestMaskSQLLongTexts(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	var short []string
	for _, f := range pwdForms() {
		short = append(short, f.text)
	}
	if len(short) == 0 {
		t.Fatal("no short text to read")
	}
	bound := statementsTopN + statementsTopCalls
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel, c, num := maskJITConn(t, dsn)
		ver := num[:2]
		yardstick := func() time.Duration {
			t0 := time.Now()
			if _, err := c.Exec(ctx, `SELECT count(*) FROM generate_series(1, 200000) g WHERE md5(g::text) LIKE '_ab_'`); err != nil {
				t.Fatalf("MASKLONG %s yardstick: %v", ver, err)
			}
			return time.Since(t0)
		}
		y0 := yardstick()
		for _, shape := range []string{"bulk", "role", "body"} {
			for _, n := range []int{50, bound} {
				texts := make([]string, n)
				for i := range texts {
					texts[i] = maskLongText(shape, i, statementsTextMax)
				}
				d, notRead := maskLongRead(ctx, t, c, ver, fmt.Sprintf("16 KB texts, %s", shape), pwWordTextMax, texts)
				if n == bound && (d > maskLongBar || notRead > 0) {
					t.Errorf("MASKLONG %s 16 KB texts, %s: red - %d rows in %s with %d fallen back, over %s or fallen back at the bound %d",
						ver, shape, n, d.Round(time.Millisecond), notRead, maskLongBar, pwWordTextMax)
				}
			}
		}
		// logged, not checked: the two shapes that cost most at twice and four times the bound and with no cut at all
		// (the read's own 16,384) - what a larger bound would cost; the server's yardstick is read right before each
		// read and printed in its line, so each figure can be set against the host's speed at that moment
		for _, k := range []int{2 * pwWordTextMax, 4 * pwWordTextMax, statementsTextMax} {
			for _, shape := range []string{"bulk", "role"} {
				texts := make([]string, bound)
				for i := range texts {
					texts[i] = maskLongText(shape, i, statementsTextMax)
				}
				y := yardstick()
				maskLongRead(ctx, t, c, ver, fmt.Sprintf("16 KB texts, %s (measured only, yardstick %s)", shape, y.Round(time.Millisecond)), k, texts)
			}
		}
		marked := make([]string, bound)
		for i := range marked {
			marked[i] = maskLongText("bulk", i, pwWordTextReread-len("<masked>")) + "<masked>"
		}
		// the departure (texts that end in the mark, read whole) is checked against the same bar, the host's load1 and the
		// yardstick printed beside it, each read at the leg's start and again at its end: a one-minute mean read once can
		// sit on a host that is climbing, so a reader counts the figure only where both reads say the host was quiet
		load1Now := func() string {
			if b, err := os.ReadFile("/proc/loadavg"); err == nil {
				return strings.Fields(string(b))[0]
			}
			return "?"
		}
		load1 := load1Now()
		yd := yardstick()
		dd, ddNotRead := maskLongRead(ctx, t, c, ver, fmt.Sprintf("%d-character texts that end in the mark, read whole, bulk (load1 %s, yardstick %s)",
			pwWordTextReread, load1, yd.Round(time.Millisecond)), pwWordTextMax, marked)
		load1End, ydEnd := load1Now(), yardstick()
		t.Logf("MASKLONG %s the departure's two reads: load1 %s at its start and %s at its end, yardstick %s at its start and %s at its end",
			ver, load1, load1End, yd.Round(time.Millisecond), ydEnd.Round(time.Millisecond))
		if dd > maskLongBar || ddNotRead > 0 {
			t.Errorf("MASKLONG %s the departure: red - %d texts that end in the mark in %s with %d fallen back, over %s or fallen back",
				ver, bound, dd.Round(time.Millisecond), ddNotRead, maskLongBar)
		}
		page := make([]string, schemaDDLPage)
		for i := range page {
			page[i] = short[i%len(short)]
		}
		for run := 1; run <= 3; run++ {
			maskLongRead(ctx, t, c, ver, fmt.Sprintf("the DDL log's page of short texts, run %d", run), pwWordTextMax, page)
		}
		t.Logf("MASKLONG %s yardstick %s before, %s after", ver, y0.Round(time.Millisecond), yardstick().Round(time.Millisecond))
		_ = c.Close(ctx)
		cancel()
	}
}
