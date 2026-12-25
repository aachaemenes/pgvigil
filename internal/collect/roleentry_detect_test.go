package collect

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// roleEntryHead opens every value these rows plant; the values are made of parts, so no literal here holds one.
const roleEntryHead = "Re" + "nt"

// rolePairWords is the word group the password mask's pair opens with (pwPairRE's first group), read from the mask's
// own constant, so a word added there is read by these rows too.
func rolePairWords(t *testing.T) (group string, words []string) {
	t.Helper()
	m := regexp.MustCompile(`^\(([^()]*)\)`).FindStringSubmatch(pwPairRE)
	if m == nil {
		t.Fatalf("ROLEDETECT: pwPairRE does not open with its word group: %q", pwPairRE)
	}
	return m[0], strings.Split(m[1], "|")
}

// roleEntry is a role's or a database's 'name=value' entry; masked says whether mask_settings on masks it whole.
type roleEntry struct {
	name, entry string
	masked      bool
}

// roleEntries are entries whose names no rule covers (app.target, app.link), so the detection of a password inside the
// value decides alone: each word of the mask's pair, the pair with blanks around '=' and in libpq's quoting, a URL whose
// password holds a space or an '@' or that names no user before its password; and two guards, an entry with no spelling
// and a URL with a user and a port and no password.
func roleEntries(t *testing.T) []roleEntry {
	_, words := rolePairWords(t)
	var es []roleEntry
	for i, w := range words {
		es = append(es, roleEntry{"the pair word " + w, fmt.Sprintf("app.target=host=h %s=%s%dw", w, roleEntryHead, i), true})
	}
	v := roleEntryHead + "9"
	return append(es,
		roleEntry{"the pair with blanks around '='", "app.target=host=h passfile = " + v + "a dbname=d", true},
		roleEntry{"the pair in libpq's quoting", "app.target=host=h sslkey='" + v + "b x' dbname=d", true},
		roleEntry{"pwd with blanks around '='", "app.target=Driver=x;Pwd = " + v + "c", true},
		roleEntry{"a URL whose password holds a space", "app.link=postgresql://u:" + v + "d x" + "@" + "db/app", true},
		roleEntry{"a URL whose password holds an '@'", "app.link=postgresql://u:" + v + "e" + "@" + "x" + "@" + "db/app", true},
		roleEntry{"a URL with no user before its password", "app.link=postgresql://:" + v + "f" + "@" + "db/app", true},
		roleEntry{"a guard: no spelling", "app.mode=fast", false},
		roleEntry{"a guard: a URL with a user and a port and no password", "app.link=postgresql://u" + "@" + "db:5432/app", false},
	)
}

// TestRoleEntryDetectionReadsTheMaskConstants: the detection of a password inside a role's or a database's entry under
// mask_settings on - roleConfigCovered (the instance read and the stored rewrite's role list) and roleHistoryHit (the
// stored rewrite's role history) - reads the password mask's own constants: the pair's word group (pwPairRE's) and the
// URL pattern (pwURLRE), never narrower words of its own, so a spelling the mask reads is one the detection reads.
func TestRoleEntryDetectionReadsTheMaskConstants(t *testing.T) {
	group, _ := rolePairWords(t)
	for name, q := range map[string]string{"roleConfigCovered": roleConfigCovered("c"), "roleHistoryHit": roleHistoryHit("c", "r", "a", "i")} {
		if !strings.Contains(q, group) {
			t.Errorf("ROLEDETECT %s: red - it does not read the mask's pair words %s", name, group)
		}
		if !strings.Contains(q, sqlLit(pwURLRE)) {
			t.Errorf("ROLEDETECT %s: red - it does not read the mask's URL pattern (pwURLRE)", name)
		}
	}
}

// TestRoleEntryDetectionReadsTheMaskSpellings (PGVIGIL_REPO_DSN; skipped without): each entry of roleEntries through
// roleConfigCovered and roleHistoryHit on the server - masked whole exactly where the row says.
func TestRoleEntryDetectionReadsTheMaskSpellings(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "roledetect")
	for _, e := range roleEntries(t) {
		var cfg, hist bool
		if err := conn.QueryRow(ctx, `SELECT `+roleConfigCovered("$1::text")+`, `+roleHistoryHit("$1::text", "NULL::text", "now()", "$2::int"),
			e.entry, id).Scan(&cfg, &hist); err != nil {
			t.Fatalf("ROLEDETECT %s: %v", e.name, err)
		}
		if cfg != e.masked {
			t.Errorf("ROLEDETECT %s: red - roleConfigCovered says %v, want %v", e.name, cfg, e.masked)
		}
		if hist != e.masked {
			t.Errorf("ROLEDETECT %s: red - roleHistoryHit says %v, want %v", e.name, hist, e.masked)
		}
	}
}

// TestStoredRewriteRoleEntriesReadTheMaskSpellings (PGVIGIL_REPO_DSN; skipped without): a role's settings and its
// history as an earlier release stored them, one role and one history row an entry of roleEntries beside a plain entry;
// RewriteStored under mask_settings on leaves no planted value readable in either, keeps both guards whole, and a
// second call changes nothing.
func TestStoredRewriteRoleEntriesReadTheMaskSpellings(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "roledetect-store")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	es := roleEntries(t)
	for i, e := range es {
		role := fmt.Sprintf("pgv_role%d", i)
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.role_attributes (instance_id, rolname, snapshot_at, super, inherit, createrole,
		       createdb, canlogin, replication, bypassrls, config) VALUES ($1, $2, $3, false, true, false, false, true, false, false, $4)`,
			id, role, at, []string{"search_path=app", e.entry}); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.role_history (instance_id, changed_at, object_kind, object, change, old_value, new_value)
		       VALUES ($1, $2, 'role setting', $3, 'changed', NULL, $4)`, id, at, role, "search_path=app; "+e.entry); err != nil {
			t.Fatal(err)
		}
	}
	in := config.Instance{QueryText: "full", MaskSettings: "on"}
	if _, err := RewriteStored(ctx, conn, id, in); err != nil {
		t.Fatalf("ROLESTORE: red - the rewrite failed: %v", err)
	}
	for i, e := range es {
		role := fmt.Sprintf("pgv_role%d", i)
		var cfg, hist string
		if err := conn.QueryRow(ctx, `SELECT (SELECT config::text FROM pgvigil.role_attributes WHERE instance_id = $1 AND rolname = $2),
		       (SELECT new_value FROM pgvigil.role_history WHERE instance_id = $1 AND object = $2)`, id, role).Scan(&cfg, &hist); err != nil {
			t.Fatal(err)
		}
		for place, s := range map[string]string{"the role's settings": cfg, "the role history": hist} {
			kept := strings.Contains(s, e.entry)
			if e.masked && strings.Contains(s, roleEntryHead) {
				t.Errorf("ROLESTORE %s: red - %s keeps the value: %q", e.name, place, s)
			} else if !e.masked && !kept {
				t.Errorf("ROLESTORE %s: red - %s lost the plain entry: %q", e.name, place, s)
			}
		}
	}
	if again, err := RewriteStored(ctx, conn, id, in); err != nil || again.Roles+again.RoleHistory != 0 {
		t.Errorf("ROLESTORE: red - the second call changed %d roles and %d history rows (err %v), want 0", again.Roles, again.RoleHistory, err)
	}
}
