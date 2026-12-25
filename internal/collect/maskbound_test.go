package collect

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The bound on a text that holds a word (pwWordTextMax, masktoken.go): rows on the Go copy, and the same texts through
// the server copy on the lab servers, byte for byte.

// maskBoundFirst is s's first n runes.
func maskBoundFirst(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

// maskBoundPad is head, then a filler of plain words to exactly n runes, then tail.
func maskBoundPad(head string, n int, tail string) string {
	var b strings.Builder
	b.WriteString(head)
	for utf8.RuneCountInString(b.String()) < n {
		b.WriteString("x1, ")
	}
	return maskBoundFirst(b.String(), n) + tail
}

type maskBoundCase struct {
	name, text, secret string
	want               string // "" = no fixed form, only the checks every case takes
	cut                bool   // the bound cuts it: the stored form ends in the mark
}

// maskBoundCases are texts on each side of the bound: K-1, K and K+1 characters with a word near their start; a
// 4-byte character as the K-th and as the K+1-th character; a word that stands only past the bound; a text with no word
// far longer than the bound; and texts cut at the places a cut can fall - right after the word and its blank, inside a
// literal after the word, inside a pair's value, inside a URL's password, inside a block comment and a tagged dollar
// quote that hold the word, and a run of pairs (the widest growth). The shipped bound is pinned by number: 2,048 and
// 2,049 characters with a word near the start, and a word that stands only past the 2,048th character.
func maskBoundCases() []maskBoundCase {
	const k = pwWordTextMax
	head := "ALTER ROLE app PASSWORD 'Pb1secret'; SELECT "
	masked := func(s string) string { return strings.Replace(s, "'Pb1secret'", "'<masked>'", 1) }
	var cs []maskBoundCase
	for _, n := range []int{k - 1, k, k + 1} {
		s := maskBoundPad(head, n, "")
		c := maskBoundCase{name: "a word near the start, " + strconv.Itoa(n) + " characters", text: s, secret: "Pb1secret", want: masked(s)}
		if n > k {
			c.want, c.cut = masked(maskBoundFirst(s, k))+"<masked>", true
		}
		cs = append(cs, c)
	}
	// a one-character value the mask grows by 7 ('p' to '<masked>'): a text of K-1 or K characters comes out past the
	// bound, and a second pass must leave it as it is
	grow := "ALTER ROLE app PASSWORD 'p'; SELECT "
	for _, n := range []int{k - 1, k} {
		s := maskBoundPad(grow, n, "")
		cs = append(cs, maskBoundCase{name: "a one-character value, " + strconv.Itoa(n) + " characters, grown past the bound", text: s,
			secret: "'p'", want: strings.Replace(s, "'p'", "'<masked>'", 1)})
	}
	in := maskBoundPad(head, k-1, "\U0001F600tail after the bound")
	cs = append(cs, maskBoundCase{name: "a 4-byte character as the K-th character", text: in, secret: "Pb1secret",
		want: masked(maskBoundFirst(in, k)) + "<masked>", cut: true})
	past := maskBoundPad(head, k, "\U0001F600tail after the bound")
	cs = append(cs, maskBoundCase{name: "a 4-byte character as the K+1-th character", text: past, secret: "Pb1secret",
		want: masked(maskBoundFirst(past, k)) + "<masked>", cut: true})
	late := maskBoundPad("SELECT ", 2*k, "; ALTER ROLE app PASSWORD 'Pb3secret'")
	cs = append(cs, maskBoundCase{name: "the word only past the bound", text: late, secret: "Pb3secret",
		want: maskBoundFirst(late, k) + "<masked>", cut: true})
	const shipped = 2048
	whole := maskBoundPad(head, shipped, "")
	cs = append(cs, maskBoundCase{name: "the shipped bound: a word near the start, 2,048 characters, read whole", text: whole,
		secret: "Pb1secret", want: masked(whole)})
	over := maskBoundPad(head, shipped+1, "")
	cs = append(cs, maskBoundCase{name: "the shipped bound: a word near the start, 2,049 characters, cut at 2,048", text: over,
		secret: "Pb1secret", want: masked(maskBoundFirst(over, shipped)) + "<masked>", cut: true})
	beyond := maskBoundPad("SELECT ", shipped+52, "; ALTER ROLE app PASSWORD 'Pd1secret'")
	cs = append(cs, maskBoundCase{name: "the shipped bound: the word only past the 2,048th character", text: beyond,
		secret: "Pd1secret", want: maskBoundFirst(beyond, shipped) + "<masked>", cut: true})
	none := maskBoundPad("SELECT ", 20000, " FROM dblink('postgres://app:Pb4secret@h/d', 'q')")
	cs = append(cs, maskBoundCase{name: "no word, 20,000 characters and a URL's password", text: none, secret: "Pb4secret",
		want: strings.Replace(none, "app:Pb4secret@", "app:<masked>@", 1)})
	at := func(name, before, after, secret string) {
		cs = append(cs, maskBoundCase{name: name, text: maskBoundPad("SELECT ", k-utf8.RuneCountInString(before), before) + after, secret: secret, cut: true})
	}
	at("cut right after the word and its blank", "; ALTER ROLE app PASSWORD ", "'Pb5secret'; SELECT 2", "Pb5secret")
	at("cut inside a literal after the word", "; ALTER ROLE app PASSWORD 'Pb6se", "cret'; SELECT 2", "Pb6se")
	at("cut inside a pair's value", "; SELECT dblink_connect('host=h password=Pb7se", "cret dbname=d')", "Pb7se")
	at("cut inside a URL's password after a word", "; ALTER ROLE app PASSWORD 'Pb8x'; SELECT dblink_connect('postgres://app:Pb8se", "cret@h/d')", "Pb8se")
	at("cut inside a block comment that holds the word", "; /* ALTER ROLE app PASSWORD 'Pb9se", "cret' */ SELECT 2", "Pb9se")
	at("cut inside a tagged dollar quote that holds the word", "; DO $f$ BEGIN ALTER ROLE app PASSWORD 'Pc1se", "cret'; END $f$", "Pc1se")
	var pairs strings.Builder
	pairs.WriteString("ALTER ROLE app PASSWORD 'Pc2secret'; SELECT '")
	for pairs.Len() < 3*k {
		pairs.WriteString("pwd=x ")
	}
	cs = append(cs, maskBoundCase{name: "a run of pairs past the bound", text: pairs.String() + "'", secret: "Pc2secret", cut: true})
	return cs
}

// maskBoundCheck is what every case takes, from either copy: the value gone, valid UTF-8, the fixed form where one is
// written, a cut text ending in the mark within pwWordTextReread characters, and a second pass that changes nothing.
func maskBoundCheck(t *testing.T, who string, c maskBoundCase, got, again string) {
	t.Helper()
	if strings.Contains(got, c.secret) {
		t.Errorf("BOUND %s %s: red - the value stands", who, c.name)
	}
	if !utf8.ValidString(got) {
		t.Errorf("BOUND %s %s: red - the stored form is not valid UTF-8 (a character split)", who, c.name)
	}
	if c.want != "" && got != c.want {
		t.Errorf("BOUND %s %s: red - %d characters ending %q, want %d ending %q", who, c.name,
			utf8.RuneCountInString(got), maskBoundTail(got), utf8.RuneCountInString(c.want), maskBoundTail(c.want))
	}
	if c.cut {
		if !strings.HasSuffix(got, "<masked>") && !strings.HasSuffix(got, "'<masked>'") {
			t.Errorf("BOUND %s %s: red - a text past the bound does not end in the mark (ends %q)", who, c.name, maskBoundTail(got))
		}
		if n := utf8.RuneCountInString(got); n > pwWordTextReread {
			t.Errorf("BOUND %s %s: red - the stored form holds %d characters, over %d", who, c.name, n, pwWordTextReread)
		}
	}
	if again != got {
		t.Errorf("BOUND %s %s: red - a second pass changed it (%d characters to %d, ending %q)", who, c.name,
			utf8.RuneCountInString(got), utf8.RuneCountInString(again), maskBoundTail(again))
	}
}

func maskBoundTail(s string) string {
	r := []rune(s)
	if len(r) > 40 {
		r = r[len(r)-40:]
	}
	return string(r)
}

// TestMaskWordsBound: each case through the Go copy (maskPasswords).
func TestMaskWordsBound(t *testing.T) {
	for _, c := range maskBoundCases() {
		got := maskPasswords(c.text)
		maskBoundCheck(t, "go", c, got, maskPasswords(got))
		t.Logf("BOUND go %s: %d characters to %d", c.name, utf8.RuneCountInString(c.text), utf8.RuneCountInString(got))
	}
}

// maskBoundSQL is maskSQL over one text on c, with the server's JIT off as a masked read has it.
func maskBoundSQL(ctx context.Context, c *pgx.Conn, s string) (string, error) {
	var got string
	err := c.QueryRow(ctx, `SELECT `+maskSQL("$1::text"), s).Scan(&got)
	return got, err
}

// maskBoundConn connects to dsn's server, to database db where it is not "". In another database it names
// client_encoding UTF8: the driver names none, and a session's own default is its database's encoding, which on LATIN1
// reads the Go copy's UTF-8 bytes as other letters - the two copies would read different texts.
func maskBoundConn(ctx context.Context, t *testing.T, dsn, db string) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if db != "" {
		cfg.Database = db
		cfg.RuntimeParams["client_encoding"] = "UTF8"
	}
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("BOUND connect (%s): %v", db, err)
	}
	if _, err := c.Exec(ctx, maskJITOffSessionSQL); err != nil {
		t.Fatalf("BOUND the session's jit: %v", err)
	}
	return c
}

// maskJITOffSessionSQL turns the server's JIT off for a test's own session where the server has the setting.
const maskJITOffSessionSQL = `SELECT set_config('jit', 'off', false) WHERE current_setting('jit', true) IS NOT NULL`

// TestMaskSQLBound (PGVIGIL_PWDFORMS_DSNS: one DSN a lab server, separated by '|'; skipped without): each case through
// the server copy, the same checks, and byte-equal to the Go copy; then a database in LATIN1, where a 2-byte character
// as the K-th and the K+1-th character must cut where the Go copy cuts, and one in SQL_ASCII, where the server counts
// bytes - logged, not checked (the limit masktoken.go names).
func TestMaskSQLBound(t *testing.T) {
	dsns := os.Getenv("PGVIGIL_PWDFORMS_DSNS")
	if dsns == "" {
		t.Skip("PGVIGIL_PWDFORMS_DSNS is not set")
	}
	for _, dsn := range strings.Split(dsns, "|") {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		c := maskBoundConn(ctx, t, dsn, "")
		var ver string
		_ = c.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&ver)
		ver = ver[:2]
		for _, bc := range maskBoundCases() {
			got, err := maskBoundSQL(ctx, c, bc.text)
			if err != nil {
				t.Errorf("BOUND sql %s %s: red - the mask failed: %v", ver, bc.name, err)
				continue
			}
			again, err := maskBoundSQL(ctx, c, got)
			if err != nil {
				t.Errorf("BOUND sql %s %s: red - the second pass failed: %v", ver, bc.name, err)
				continue
			}
			maskBoundCheck(t, "sql "+ver, bc, got, again)
			if g := maskPasswords(bc.text); got != g {
				t.Errorf("BOUND sql %s %s: red - the two copies differ (sql %d characters, go %d)", ver, bc.name,
					utf8.RuneCountInString(got), utf8.RuneCountInString(g))
			}
			t.Logf("BOUND sql %s %s: %d characters to %d", ver, bc.name, utf8.RuneCountInString(bc.text), utf8.RuneCountInString(got))
		}
		head := "ALTER ROLE app PASSWORD 'Pb1secret'; SELECT "
		for _, enc := range []string{"LATIN1", "SQL_ASCII"} {
			db := "pgv_bound_" + strings.ToLower(enc)
			if _, err := c.Exec(ctx, `DROP DATABASE IF EXISTS `+db); err != nil {
				t.Fatalf("BOUND sql %s %s: %v", ver, enc, err)
			}
			if _, err := c.Exec(ctx, `CREATE DATABASE `+db+` WITH ENCODING '`+enc+`' LC_COLLATE 'C' LC_CTYPE 'C' TEMPLATE template0`); err != nil {
				t.Fatalf("BOUND sql %s %s: %v", ver, enc, err)
			}
			e := maskBoundConn(ctx, t, dsn, db)
			var ce, se string
			_ = e.QueryRow(ctx, `SELECT current_setting('client_encoding'), current_setting('server_encoding')`).Scan(&ce, &se)
			t.Logf("BOUND sql %s %s FACT: server_encoding %s, client_encoding %s", ver, enc, se, ce)
			ch := "é"
			if enc == "SQL_ASCII" {
				ch = "\U0001F600"
			}
			for _, n := range []int{pwWordTextMax - 1, pwWordTextMax} {
				s := maskBoundPad(head, n, ch+"tail after the bound")
				got, err := maskBoundSQL(ctx, e, s)
				var pe *pgconn.PgError
				if err != nil && enc == "SQL_ASCII" && errors.As(err, &pe) && pe.Code == "22021" {
					// the ruled limit: SQL_ASCII counts bytes, so the cut can fall inside a character - logged, not checked
					t.Logf("BOUND sql %s %s, the character as the %d-th: the known limit (SQLSTATE 22021): %v", ver, enc, n+1, err)
					continue
				}
				if err != nil {
					t.Errorf("BOUND sql %s %s, the character as the %d-th: red - the mask failed: %v", ver, enc, n+1, err)
					continue
				}
				g := maskPasswords(s)
				same, valid := got == g, utf8.ValidString(got)
				t.Logf("BOUND sql %s %s, %q as the %d-th character: the copies agree %v, the server's form valid UTF-8 %v, %d bytes against the Go copy's %d",
					ver, enc, ch, n+1, same, valid, len(got), len(g))
				if enc == "LATIN1" && (!same || !valid) {
					t.Errorf("BOUND sql %s LATIN1, the character as the %d-th: red - the copies differ or the form is not valid UTF-8", ver, n+1)
				}
			}
			_ = e.Close(ctx)
			if _, err := c.Exec(ctx, `DROP DATABASE IF EXISTS `+db); err != nil {
				t.Errorf("BOUND sql %s %s: the drop: %v", ver, enc, err)
			}
		}
		_ = c.Close(ctx)
		cancel()
	}
}
