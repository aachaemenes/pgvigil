package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// effective is an instance's query_text and mask_settings as its configuration states them, the defaults where it is
// silent.
func effective(in config.Instance) repo.TextSettings { return repo.TextSettingsOf(in) }

// storeReady is the check 'pgvigil run' and 'pgvigil collect' make before they collect: the repository's schema is this
// binary's, and for each instance of their own file the stored text is in the file's settings - its rewrite since the
// upgrade has committed (migrate's mark), the settings that mark records are the file's, and an instance the file names
// normalized holds no text-format plan, whatever its mark says (migrate removes such plans). An instance the file does
// not name never refuses them.
func storeReady(ctx context.Context, r *repo.Repo, ins []config.Instance) error {
	ok, latest, err := r.SchemaCurrent(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("repository schema is behind this binary (needs %s): run 'pgvigil migrate' as the repository owner", latest)
	}
	want := make([]repo.TextSettings, 0, len(ins))
	for _, in := range ins {
		want = append(want, effective(in))
	}
	owed, err := r.TextSettingsOwed(ctx, want)
	if err != nil {
		return err
	}
	if len(owed) > 0 {
		return fmt.Errorf("the stored-text rewrite has not completed for %s: run 'pgvigil migrate' as the repository owner", strings.Join(owed, "; "))
	}
	return nil
}

// serveOwedSQL lists the stored instances whose rewrite since the upgrade is owed: no settings row, first seen before
// v0.3.2's file was applied, or a row that says the password pass or the one for libpq's SCRAM keys (0765) has not
// finished, or one that says normalized beside a text-format plan, which normalized does not keep (migrate removes it). serve reads it with its own login (SELECT on the
// pgvigil tables).
const serveOwedSQL = `
SELECT i.name FROM pgvigil.instances i
 WHERE EXISTS (SELECT 1 FROM pgvigil.instance_text_settings s WHERE s.instance_id = i.instance_id AND NOT (s.passwords_masked AND s.secret_keys_masked))
    OR (NOT EXISTS (SELECT 1 FROM pgvigil.instance_text_settings s WHERE s.instance_id = i.instance_id)
        AND i.first_seen <= coalesce((SELECT v.applied_at FROM pgvigil.schema_version v WHERE v.version = '0062_rewrite_stored_text.sql'),
                                     '-infinity'))
    OR EXISTS (SELECT 1 FROM pgvigil.instance_text_settings s JOIN pgvigil.plans p ON p.instance_id = s.instance_id AND p.format = 'text'
                WHERE s.instance_id = i.instance_id AND s.query_text = 'normalized')
 ORDER BY i.name`

// serveReady is the check 'pgvigil serve' makes before it opens its port: no stored instance owes its rewrite, so no
// page shows text stored before the upgrade in a form its instance's settings no longer keep. serve reads no instance's
// settings from a file (a host that only serves names none), so a settings change refuses run, not serve.
func serveReady(ctx context.Context, dsn string) error {
	pc, err := pgdsn.Parse(dsn, "the repository dsn")
	if err != nil {
		return err
	}
	conn, err := pgdsn.Connect(ctx, pc)
	if err != nil {
		return fmt.Errorf("repository: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	rows, err := conn.Query(ctx, serveOwedSQL)
	if err != nil {
		return fmt.Errorf("the stored-text check (run 'pgvigil migrate' as the repository owner first): %w", err)
	}
	defer rows.Close()
	var owed []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		owed = append(owed, n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(owed) > 0 {
		return fmt.Errorf("the stored-text rewrite has not completed for %s: run 'pgvigil migrate' as the repository owner on the host whose file names them; "+
			"an instance no file names is rewritten by 'pgvigil migrate -config <file> -rewrite <name> -query-text <full|normalized|none> -mask-settings <on|off>'",
			strings.Join(owed, ", "))
	}
	return nil
}
