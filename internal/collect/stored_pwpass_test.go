package collect

import (
	"strings"
	"testing"
	"unicode"
)

// pwPickShapes are texts in the shapes a pattern misses first: mixed case, a newline
// or a tab between PASSWORD and its value, an E'...' literal, a value at the text's very end, a password inside a JSON
// plan's string and inside a function's definition. The values are made of parts, so no literal here holds one.
func pwPickShapes() []string {
	v := "s3" + "cr3t"
	return []string{
		"ALTER ROLE app PaSsWoRd '" + v + "'",
		"ALTER ROLE app PASSWORD\n'" + v + "'",
		"ALTER ROLE app PASSWORD\t'" + v + "'",
		"CREATE USER app WITH PASSWORD E'" + v + "\\'x'",
		"ALTER USER app PASSWORD '" + v + "'",
		"ALTER USER app PASSWORD " + v,
		"CREATE USER app IDENTIFIED\tBY '" + v + "'",
		`{"Plan": {"Node Type": "Result", "Output": ["'` + pwdURL("postgresql", "app", v, "db/x") + `'::text"]}}`,
		`{"Query Text": "ALTER ROLE app PASSWORD '` + v + `'"}`,
		"CREATE FUNCTION f() RETURNS void LANGUAGE sql AS $$ SELECT dblink_connect('host=h " + "pass" + "word=" + v + "') $$ body sha256:0123456789abcdef",
		"SELECT dblink('" + "pwd=" + v + "')",
		"SELECT 1 -- " + pwdURL("https", "u", v, "h"),
		// the separator, the quoted option name and the pair as libpq reads it
		"ALTER ROLE app PASSWORD'" + v + "'",
		"ALTER ROLE app PASSWORD /* a /* b */ c */ $$" + v + "$$",
		"ALTER ROLE app PASSWORD -- c\n'" + v + "'",
		"CREATE USER app IDENTIFIED/**/BY '" + v + "'",
		"CREATE USER MAPPING FOR u SERVER s OPTIONS (\"PassWord\" '" + v + "')",
		"CREATE SUBSCRIPTION s CONNECTION 'host=h " + "pass" + "word = " + v + "' PUBLICATION p",
		"SELECT dblink_connect('host=h " + "pass" + "word=''" + v + " w'' dbname=d')",
	}
}

// foldVariants is s with each ASCII letter whose case-folding orbit holds a non-ASCII rune (Go's (?i) matches 'ſ' for
// 's' and the Kelvin sign for 'k') written as that rune: one variant a letter and rune, and one with every such letter
// written so at once.
func foldVariants(s string) []string {
	var out []string
	all := []rune(s)
	changed := false
	for i, r := range []rune(s) {
		if r > unicode.MaxASCII || !unicode.IsLetter(r) {
			continue
		}
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f <= unicode.MaxASCII {
				continue
			}
			v := []rune(s)
			v[i] = f
			out = append(out, string(v))
			all[i], changed = f, true
		}
	}
	if changed {
		out = append(out, string(all))
	}
	return out
}

// TestPasswordPickIsASuperset: every text the password mask changes is one the password pass picks (pwPickSQL's Go
// twin, pwPicked), over the mask's own forms and guards (pwdForms), the shapes a pattern misses first (pwPickShapes),
// and each of those with a
// letter written as a rune Go's case-folding matches to it - the pass's SQL reads only what the pick lets through, so a
// text it passes over keeps its password.
func TestPasswordPickIsASuperset(t *testing.T) {
	var texts []string
	for _, f := range pwdForms() {
		texts = append(texts, f.text)
	}
	texts = append(texts, pwPickShapes()...)
	n, changed := 0, 0
	for _, base := range texts {
		for _, s := range append([]string{base}, foldVariants(base)...) {
			n++
			if maskPasswords(s) == s {
				continue
			}
			changed++
			if !pwPicked(s) {
				t.Errorf("PWPICK %q: red - the mask changes it, the pick passes it over", s)
			}
		}
	}
	if changed < 20 {
		t.Errorf("PWPICK: %d of %d texts are changed by the mask (want 20 or more: the corpus lost its forms)", changed, n)
	}
	t.Logf("PWPICK: %d texts, %d changed by the mask, each picked", n, changed)
	if !strings.Contains(pwPickSQL("x"), sqlLit(pwPickWordsSQL)) {
		t.Errorf("PWPICK: pwPickSQL does not read pwPickWordsSQL as an E'...' literal")
	}
	if g := strings.NewReplacer(`\x{17f}`, `ſ`, `\x{212a}`, `K`).Replace(pwPickWordsGo); g != pwPickWords {
		t.Errorf("PWPICK: the Go twin's words %q are not the server's %q", g, pwPickWords)
	}
}

// TestPasswordPickReadsTheMasksOutput: every text the password mask changes is picked again once masked. The stored
// rewrite masks a pg_cron command, then reads the run's message beside it by the pick's words (cronMessageWithheld), and
// a store an older build masked holds such commands already: a form whose mark leaves no word of the pick would leave
// that message readable (the upgrade proof's job_runs.return_message, red on the box at b9cc7d4da9, where a key-taking
// call's cut left no '(' after its name and a private key block was masked with its BEGIN line).
func TestPasswordPickReadsTheMasksOutput(t *testing.T) {
	var texts []string
	for _, f := range pwdForms() {
		texts = append(texts, f.text)
	}
	texts = append(texts, pwPickShapes()...)
	n := 0
	for _, base := range texts {
		for _, s := range append([]string{base}, foldVariants(base)...) {
			m := maskPasswords(s)
			if m == s {
				continue
			}
			n++
			if !pwPicked(m) {
				t.Errorf("PWPICKOUT %q: red - the mask writes %q, which the pick passes over", s, m)
			}
		}
	}
	if n < 20 {
		t.Errorf("PWPICKOUT: %d texts changed by the mask (want 20 or more: the corpus lost its forms)", n)
	}
	t.Logf("PWPICKOUT: %d masked texts, each picked again", n)
}
