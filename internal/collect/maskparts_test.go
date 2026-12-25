package collect

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// maskFenced is maskSQLBound with its two subqueries that hold no FROM - the bound's text (bw) and the token read's
// text, length and role head (z) - kept apart by OFFSET 0, so the planner cannot pull them up into the rows above them
// and each is formed once a text, not once a unit. The measuring row's variant only.
func maskFenced(expr string, bound int) string {
	s := maskSQLBound(expr, bound)
	s = strings.Replace(s, ` AS t) bw)`, ` AS t OFFSET 0) bw)`, 1)
	return strings.Replace(s, ` AS hd) z,`, ` AS hd OFFSET 0) z,`, 1)
}

// TestMaskCostParts (PGVIGIL_PWDFORMS_DSNS: one DSN a lab server, '|' between; skipped without): where a row's cost
// goes in the server copy of the mask, at the bound pwWordTextMax, on 50 texts of 16,384 characters in each of the three
// shapes (bulk, role, body - body the control) and on 50 short texts of the bulk shape (the cut's own length, no cut):
// the whole mask, each part alone - the word test on the input, the bound, the token units (regexp_matches alone), the
// token read, the pair and URL rules on the cut text, the role head on the input - and the whole with its two
// FROM-less subqueries fenced (maskFenced), checked byte-equal to the whole. Each read runs with the server's JIT off,
// the yardstick before and after each shape. PGVIGIL_MASKPART_OUT: a folder for the plans (EXPLAIN ANALYZE VERBOSE of
// the whole and of the fenced whole, as text). A measuring row: it fails only when a read fails or the fenced whole is
// not byte-equal to the whole.
func TestMaskCostParts(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	outDir := os.Getenv("PGVIGIL_MASKPART_OUT")
	const n = 50
	k := pwWordTextMax
	bounded := pwWordTextBoundSQL(`(u.t)::text`, k)
	outer := func(e string) string {
		e = `regexp_replace(` + e + `, ` + sqlLit(pwPairRE) + `, ` + sqlLit(`\1=<masked>`) + `, 'gi')`
		e = `regexp_replace(` + e + `, ` + sqlLit(pwURLRE) + `, ` + sqlLit(`\1<masked>@`) + `, 'gi')`
		e = `regexp_replace(` + e + `, ` + sqlLit(pwURLHostTailRE) + `, ` + sqlLit(`\1<masked>`) + `, 'i')`
		e = `regexp_replace(` + e + `, ` + sqlLit(pwURLTailRE) + `, ` + sqlLit(`\1<masked>`) + `, 'i')`
		return `regexp_replace(` + e + `, ` + sqlLit(pwURLUserTailRE) + `, ` + sqlLit(`\1<masked>`) + `, 'i')`
	}
	parts := []struct{ name, expr string }{
		{"whole", maskSQLBound("u.t", k)},
		{"fenced", maskFenced("u.t", k)},
		{"word test", `((u.t) ~* ` + sqlLit(pwAnyWordRE) + `)::text`},
		{"bound", `(` + bounded + `)`},
		{"token units", `(SELECT count(*) FROM regexp_matches(` + bounded + `, ` + sqlLit(pwTokenRE) + `, 'g'))::text`},
		{"token read", maskWordsSQL("u.t", k)},
		{"pair and URL rules", outer(`(` + bounded + `)`)},
		{"role head on the input", `(` + pwRoleHeadSQL(`(u.t)::text`) + `)::text`},
	}
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel, c, num := maskJITConn(t, dsn)
		ver := num[:2]
		if _, err := c.Exec(ctx, maskJITOffSessionSQL); err != nil {
			t.Fatalf("MASKPART %s: jit off: %v", ver, err)
		}
		yard := func() time.Duration {
			t0 := time.Now()
			if _, err := c.Exec(ctx, `SELECT count(*) FROM generate_series(1, 200000) g WHERE md5(g::text) LIKE '_ab_'`); err != nil {
				t.Fatalf("MASKPART %s yardstick: %v", ver, err)
			}
			return time.Since(t0)
		}
		inputs := []struct {
			name string
			size int
		}{{"bulk", statementsTextMax}, {"role", statementsTextMax}, {"body", statementsTextMax}, {"bulk short", k}}
		for _, in := range inputs {
			shape := strings.Fields(in.name)[0]
			texts := make([]string, n)
			for i := range texts {
				texts[i] = maskLongText(shape, i, in.size)
			}
			l0, y0 := maskCostLoad(), yard()
			var whole []string
			for _, p := range parts {
				q := `SELECT ` + p.expr + ` FROM unnest($1::text[]) AS u(t)`
				t0 := time.Now()
				rows, err := c.Query(ctx, q, texts)
				if err != nil {
					t.Errorf("MASKPART %s %s %s: %v", ver, in.name, p.name, err)
					continue
				}
				var got []string
				for rows.Next() {
					var s *string
					if err := rows.Scan(&s); err != nil {
						t.Fatalf("MASKPART %s %s %s: %v", ver, in.name, p.name, err)
					}
					if s == nil {
						got = append(got, "<null>")
					} else {
						got = append(got, *s)
					}
				}
				rows.Close()
				d := time.Since(t0)
				if err := rows.Err(); err != nil {
					t.Errorf("MASKPART %s %s %s: %v", ver, in.name, p.name, err)
					continue
				}
				t.Logf("MASKPART %s %s | %s | %d rows in %s, %.2f ms a row", ver, in.name, p.name, len(got), d.Round(time.Millisecond), float64(d.Microseconds())/1000/float64(n))
				switch p.name {
				case "whole":
					whole = got
				case "fenced":
					same := len(got) == len(whole)
					for i := 0; same && i < len(got); i++ {
						same = got[i] == whole[i]
					}
					t.Logf("MASKPART %s %s | fenced byte-equal to the whole: %v", ver, in.name, same)
					if !same {
						t.Errorf("MASKPART %s %s: red - the fenced whole is not byte-equal to the whole", ver, in.name)
					}
				}
				if outDir != "" && (p.name == "whole" || p.name == "fenced") && in.name != "body" {
					var b strings.Builder
					prow, err := c.Query(ctx, `EXPLAIN (ANALYZE, VERBOSE, BUFFERS, FORMAT TEXT) `+q, texts)
					if err == nil {
						for prow.Next() {
							var line string
							_ = prow.Scan(&line)
							b.WriteString(line + "\n")
						}
						prow.Close()
					}
					name := fmt.Sprintf("plan-%s-%s-%s.txt", ver, strings.ReplaceAll(in.name, " ", "-"), p.name)
					if err := os.WriteFile(filepath.Join(outDir, name), []byte(b.String()), 0o644); err != nil {
						t.Logf("MASKPART %s: the plan %s not written: %v", ver, name, err)
					}
				}
			}
			t.Logf("MASKPART %s %s | yardstick %s before, %s after; load1 %s before, %s after", ver, in.name,
				y0.Round(time.Millisecond), yard().Round(time.Millisecond), l0, maskCostLoad())
		}
		_ = c.Close(ctx)
		cancel()
	}
}
