package collect

import (
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// TestRoleHistoryWrittenUnderOffThenOn (PGVIGIL_REPO_DSN): a role-history line is read as written in the collector's
// own form - '<name>=********' its mark of a whole entry - only when it is newer than the rewrite that recorded
// mask_settings on for its instance. A line written under off after the upgrade holds the site's own text: under a name
// v0.3.0's list did not cover, '********; x=1' is the value as the server gave it, and a later turn to on and migrate
// cut it from the value's first byte. A line written after the instance's on mark keeps the collector's form, and a
// second rewrite changes neither.
func TestRoleHistoryWrittenUnderOffThenOn(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "stored-rewrite-offon")
	const rest = " (the rest of this stored line is not kept)"
	const text = "app.db_pwd=********; x=1"
	now := time.Now().UTC().Truncate(time.Second)
	mark := func(ms string, since time.Time) {
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, since, set_by)
		       VALUES ($1, 'full', $2, $3, 'migrate')
		       ON CONFLICT (instance_id) DO UPDATE SET mask_settings = EXCLUDED.mask_settings, since = EXCLUDED.since`, id, ms, since); err != nil {
			t.Fatal(err)
		}
	}
	ins := func(obj string, at time.Time) {
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.role_history (instance_id, changed_at, object_kind, object, change, old_value, new_value)
		       VALUES ($1, $2, 'role setting', $3, 'added', NULL, $4)`, id, at, obj, text); err != nil {
			t.Fatal(err)
		}
	}
	got := func(obj string) string {
		var v string
		if err := conn.QueryRow(ctx, `SELECT new_value FROM pgvigil.role_history WHERE instance_id = $1 AND object = $2`, id, obj).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	on := config.Instance{QueryText: "full", MaskSettings: "on"}
	// the instance ran under off from an hour ago; the line is written after the upgrade, under off
	mark("off", now.Add(-time.Hour))
	ins("offrow", now.Add(time.Minute))
	if _, err := RewriteStored(ctx, conn, id, on); err != nil {
		t.Fatalf("OFFON: the rewrite failed: %v", err)
	}
	if g, want := got("offrow"), "app.db_pwd=********"+rest; g != want {
		t.Errorf("OFFON: red - a line written under off kept the site's own text after the entry: %q, want %q", g, want)
	}
	// migrate records on; a line written after that mark is the collector's own form and is kept
	mark("on", now.Add(90*time.Second))
	ins("onrow", now.Add(2*time.Minute))
	if _, err := RewriteStored(ctx, conn, id, on); err != nil {
		t.Fatalf("OFFON: the second rewrite failed: %v", err)
	}
	if g := got("onrow"); g != text {
		t.Errorf("OFFON: red - a line written after the instance's on mark was cut: %q, want %q", g, text)
	}
	if g, want := got("offrow"), "app.db_pwd=********"+rest; g != want {
		t.Errorf("OFFON: red - the second rewrite changed the cut line: %q, want %q", g, want)
	}
}
