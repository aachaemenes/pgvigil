package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// rewriteInstance is one instance's rewrite, in its ranges (a variable so a row can make one instance fail).
var rewriteInstance = collect.RewriteStored

// dropTextPlans is the pass that removes an instance's text-format plans when its stored text is to be normalized;
// textPlansStand the probe that says one stands.
var (
	dropTextPlans  = collect.DropTextPlans
	textPlansStand = collect.TextPlansStand
)

// storedInstancesSQL is every stored instance with what migrate needs of it: whether it was first seen before v0.3.2's
// file was applied (it may hold v0.3.0's rows) and the settings its stored text is in, if a row records them.
const storedInstancesSQL = `
SELECT i.instance_id, i.name,
       i.first_seen <= coalesce((SELECT v.applied_at FROM pgvigil.schema_version v WHERE v.version = '0062_rewrite_stored_text.sql'),
                                '-infinity') AS before_upgrade,
       s.query_text, s.mask_settings, coalesce(s.passwords_masked, false), coalesce(s.definitions_masked, false),
       coalesce(s.secret_keys_masked, false)
  FROM pgvigil.instances i LEFT JOIN pgvigil.instance_text_settings s ON s.instance_id = i.instance_id
 ORDER BY i.name`

// markSQL records, last in the instance's transaction, the settings its stored text is now in, and that its password
// pass has finished (it ran before, or a record said so). since is when mask_settings took its present value: a migrate
// that keeps it (a query_text change alone) keeps since, so the role history's time rule (collect's roleHistoryMark)
// still reads a line written under on after that time as the collector's own form.
const markSQL = `
INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, since, set_by, passwords_masked, definitions_masked, secret_keys_masked)
VALUES ($1, $2, $3, now(), 'migrate', true, true, true)
ON CONFLICT (instance_id) DO UPDATE SET query_text = EXCLUDED.query_text, mask_settings = EXCLUDED.mask_settings,
       since = CASE WHEN instance_text_settings.mask_settings = EXCLUDED.mask_settings THEN instance_text_settings.since
                    ELSE EXCLUDED.since END,
       set_by = EXCLUDED.set_by, passwords_masked = true, definitions_masked = true, secret_keys_masked = true`

// rewriteLockKey is the advisory lock that serialises the rewrites of migrates on several hosts: two that ran at once
// would each see the other's samples still pointing at a shared activity text, and neither would remove it.
const rewriteLockKey int64 = 7265471133002

// rewriteStored is migrate's last step, as the repository's owner: each stored instance the configuration names has
// what is already stored rewritten - first, where its query_text is normalized and a text-format plan of it stands
// (collect.TextPlansStand, whatever its record says), its text-format plans removed (collect.DropTextPlans), then its
// password pass while its record is absent
// or says the pass has not finished (collect.PasswordPass), then its settings (collect.RewriteStored), each in ranges
// committed alone - and the
// settings recorded beside it last (instance_text_settings), with one line printed per pass and instance (the rows
// rewritten by table, 0 when nothing was left). A failed instance is printed and the instances after it go on; the error returned
// names every failed one, and none of them is marked, so run stays refused for it. An instance the configuration does
// not name is never rewritten under settings guessed from this file: its line says whether it owes its rewrite and, if
// so, the one command that rewrites it under settings the operator names (cfg.Flags.Rewrite, which then rewrites that
// instance alone). An instance of Admin > Instances is rewritten as a file's is where its own Settings state its
// query_text; one that takes its collector's file's is left with that command, since this file may be another's
// (pageInstances).
func rewriteStored(ctx context.Context, out io.Writer, dsn string, cfg *config.Config) error {
	pc, err := pgdsn.Parse(dsn, "the repository dsn")
	if err != nil {
		return err
	}
	conn, err := pgdsn.Connect(ctx, pc)
	if err != nil {
		return fmt.Errorf("repository: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, rewriteLockKey); err != nil { // released with the connection
		return fmt.Errorf("the rewrite's lock: %w", err)
	}
	type stored struct {
		id     int
		name   string
		before bool
		qt, ms *string
		pwDone bool // the record says the password pass has finished
		dfDone bool // and that the definitions' own pass has (0764)
		kyDone bool // and that the pass has read libpq's SCRAM keys (0765)
	}
	rows, err := conn.Query(ctx, storedInstancesSQL)
	if err != nil {
		return fmt.Errorf("the stored instances: %w", err)
	}
	var all []stored
	for rows.Next() {
		var s stored
		if err := rows.Scan(&s.id, &s.name, &s.before, &s.qt, &s.ms, &s.pwDone, &s.dfDone, &s.kyDone); err != nil {
			rows.Close()
			return err
		}
		all = append(all, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	named := map[string]config.Instance{}
	for _, in := range cfg.Instances {
		named[in.Name] = in
	}
	page, err := pageInstances(ctx, conn, cfg)
	if err != nil {
		// each is then left as an instance no file names; the collector keeps one that owes a rewrite out by itself
		_, _ = fmt.Fprintf(out, "the instances of Admin > Instances were not read, so none of them is rewritten: %v\n", err)
	}
	only := cfg.Flags.Rewrite
	if only.Name != "" {
		if !validRewrite(only) {
			return &usageError{fmt.Errorf("-rewrite %s: -query-text must be full, normalized or none and -mask-settings on or off", only.Name)}
		}
		if in, ok := named[only.Name]; ok {
			if e, o := effective(in), effective(only); e != o {
				return &usageError{fmt.Errorf("-rewrite %s: this file names it with query_text %s and mask_settings %s; run migrate without -rewrite to use them",
					only.Name, e.QueryText, e.MaskSettings)}
			}
		}
	}
	var failed []string
	found := false
	for _, s := range all {
		in, ok := named[s.name]
		if only.Name != "" {
			if s.name != only.Name {
				continue
			}
			in, ok, found = only, true, true
		}
		if !ok {
			if p, held := page[s.name]; held && (p.own || s.qt != nil && s.ms != nil && repo.TextSettingsOf(p.in) == (repo.TextSettings{Name: s.name, QueryText: *s.qt, MaskSettings: *s.ms})) {
				in, ok = p.in, true
			}
		}
		if !s.dfDone && (s.pwDone || !ok) {
			// for one no file names too, and one with no record (first seen after v0.3.2's upgrade: its record waits for its
			// collector's next start): the pass needs none of its settings, and a second one changes nothing
			var st collect.RangeStats
			n, err := collect.DefinitionPass(ctx, conn, s.id, &st)
			if err == nil {
				_, err = conn.Exec(ctx, `UPDATE pgvigil.instance_text_settings SET definitions_masked = true WHERE instance_id = $1`, s.id)
			}
			_, _ = fmt.Fprintf(out, "definitions %s: %d rows masked; %s\n", s.name, n, st)
			if err != nil {
				failed = append(failed, s.name)
				_, _ = fmt.Fprintf(out, "not rewritten %s: %v\n", s.name, err)
				continue
			}
		}
		if !s.kyDone && (s.pwDone || !ok) {
			// the same for every instance: the texts that name one of libpq's secrets, once more by this release's words. One the
			// file names with no finished password pass has that whole pass below
			if err := secretKeysPass(ctx, conn, out, s.id, s.name); err != nil {
				failed = append(failed, s.name)
				_, _ = fmt.Fprintf(out, "not rewritten %s: %v\n", s.name, err)
				continue
			}
		}
		if !ok {
			p, held := page[s.name]
			switch {
			case held && s.qt != nil && s.pwDone:
				e := repo.TextSettingsOf(p.in)
				_, _ = fmt.Fprintf(out, "kept %s: an instance of Admin > Instances whose query_text is its collector's file's; its stored text is under query_text %s and mask_settings %s. "+
					"If this is that file: pgvigil migrate -config <this file> -rewrite %s -query-text %s -mask-settings %s\n",
					s.name, *s.qt, *s.ms, s.name, e.QueryText, e.MaskSettings)
			case s.qt != nil && !s.pwDone:
				_, _ = fmt.Fprintf(out, "not rewritten %s: not in this file, and its stored text has not had its password pass since the upgrade (run, collect and serve stay refused until it has): "+
					"run migrate on the host whose file names it, or pgvigil migrate -config <this file> -rewrite %s -query-text %s -mask-settings %s\n",
					s.name, s.name, *s.qt, *s.ms)
			case s.qt != nil:
				_, _ = fmt.Fprintf(out, "kept %s: not in this file; its stored text is under query_text %s and mask_settings %s\n", s.name, *s.qt, *s.ms)
			case s.before:
				_, _ = fmt.Fprintf(out, "not rewritten %s: not in this file, and its stored text has not been rewritten since the upgrade (serve stays refused until it is): "+
					"run migrate on the host whose file names it, or pgvigil migrate -config <this file> -rewrite %s -query-text <full|normalized|none> -mask-settings <on|off> with its collector's settings\n",
					s.name, s.name)
			default:
				_, _ = fmt.Fprintf(out, "kept %s: not in this file; first seen after the upgrade, so nothing older is stored for it\n", s.name)
			}
			continue
		}
		e := effective(in)
		if e.QueryText == "normalized" {
			// under normalized no text-format plan is kept, and one stored before may hold a constant no reading of its
			// lines finds: removed before any pass reads a line of it (collect.DropTextPlans), at every migrate where one
			// stands (collect.TextPlansStand), whatever the record says - a collector that ran through migrate, or a
			// record the door wrote over such plans, leaves one behind a record of normalized
			stands, err := textPlansStand(ctx, conn, s.id)
			if err == nil && stands {
				var st collect.RangeStats
				var n int64
				n, err = dropTextPlans(ctx, conn, s.id, &st)
				_, _ = fmt.Fprintf(out, "text plans %s: %d removed (query_text normalized keeps no text-format plan); %s\n", s.name, n, st)
			}
			if err != nil {
				failed = append(failed, s.name)
				_, _ = fmt.Fprintf(out, "not rewritten %s: %v - stop its collector (the pgvigil service) before migrate and run migrate again: a collector that runs through migrate stores again what migrate removes\n", s.name, err)
				continue
			}
		}
		if !s.pwDone {
			// the password pass first, in ranges each committed alone (collect.PasswordPass); a stop leaves no record, so the
			// next migrate runs it again and changes only what is left
			var st collect.RangeStats
			pw, err := collect.PasswordPass(ctx, conn, s.id, &st)
			if err == nil { // pg_cron's texts take the job rules after the pass (repo.RemaskCronText)
				err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return repo.RemaskCronText(ctx, tx, s.id) })
			}
			_, _ = fmt.Fprintf(out, "password pass %s: %d rows (statement text %d, activity text %d, log events %d, plans %d, schema %d, jobs %d, runs %d, other text %d); %s\n",
				s.name, pw.Total(), pw.StatementText, pw.ActivityText, pw.LogEvents, pw.Plans, pw.Schema, pw.Jobs, pw.Runs, pw.OtherText, st)
			if err != nil {
				failed = append(failed, s.name)
				_, _ = fmt.Fprintf(out, "not rewritten %s: %v\n", s.name, err)
				continue
			}
		}
		w, err := rewriteOne(ctx, conn, s.id, config.Instance{Name: s.name, QueryText: e.QueryText, MaskSettings: e.MaskSettings})
		if err != nil {
			failed = append(failed, s.name)
			_, _ = fmt.Fprintf(out, "not rewritten %s: %v\n", s.name, err)
			continue
		}
		_, _ = fmt.Fprintf(out, "rewritten %s under query_text %s and mask_settings %s: pg_cron jobs %d, runs %d; settings list %d, setting history %d; role settings %d, role history %d; session sets %d, pooler settings %d; "+
			"statement text %d, activity text %d, log events %d, plans %d, schema %d, other text %d\n",
			s.name, e.QueryText, e.MaskSettings, w.Jobs, w.Runs, w.State, w.History, w.Roles, w.RoleHistory, w.SessionSets, w.Pooler,
			w.StatementText, w.ActivityText, w.LogEvents, w.Plans, w.Schema, w.OtherText)
	}
	if only.Name != "" && !found {
		return &usageError{fmt.Errorf("-rewrite %s: the repository holds no instance of that name", only.Name)}
	}
	if len(failed) > 0 {
		return fmt.Errorf("the stored-text rewrite failed for %s (each line above): run, collect and serve stay refused for one whose record is not written until a migrate rewrites it",
			strings.Join(failed, ", "))
	}
	return nil
}

// secretKeysPass is the pass for libpq's SCRAM keys and its OAuth client's secret over an instance whose password pass an
// earlier release made (collect.SecretKeysPass), and the record of it (0765), last. An instance with no record keeps
// none: a second pass changes nothing.
func secretKeysPass(ctx context.Context, conn *pgx.Conn, out io.Writer, id int, name string) error {
	var st collect.RangeStats
	pw, err := collect.SecretKeysPass(ctx, conn, id, &st)
	if err == nil {
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return repo.RemaskCronText(ctx, tx, id) })
	}
	if err == nil {
		_, err = conn.Exec(ctx, `UPDATE pgvigil.instance_text_settings SET secret_keys_masked = true WHERE instance_id = $1`, id)
	}
	_, _ = fmt.Fprintf(out, "secret keys %s: %d rows masked; %s\n", name, pw.Total(), st)
	return err
}

// rewriteOne rewrites one instance, its large places in ranges each committed alone (collect.RewriteStored), and then
// records its settings, alone and last: a stop or a failure before the mark leaves no new record, so run stays refused
// and the next migrate rewrites it again, changing only what is left.
func rewriteOne(ctx context.Context, conn *pgx.Conn, id int, in config.Instance) (collect.Rewritten, error) {
	w, err := rewriteInstance(ctx, conn, id, in)
	if err != nil {
		return w, err
	}
	_, err = conn.Exec(ctx, markSQL, id, in.QueryText, in.MaskSettings)
	return w, err
}

// pageInstance is an enabled instance of Admin > Instances as a collector with this file would collect it. own says its own
// Settings state its query_text; otherwise its collector's file gives it, and this file may be another's.
type pageInstance struct {
	in  config.Instance
	own bool
}

// pageInstances reads the page's instances with the settings run gives them (config.Merge).
func pageInstances(ctx context.Context, conn *pgx.Conn, cfg *config.Config) (map[string]pageInstance, error) {
	rows, err := conn.Query(ctx, config.InventorySQL)
	if err != nil {
		return nil, err
	}
	list, _, err := config.ScanInventory(rows)
	rows.Close()
	if err != nil {
		return nil, err
	}
	own := map[string]bool{}
	for _, p := range list {
		ps, err := config.ParsePageSettings(p.SettingsRaw)
		own[p.Name] = err == nil && ps.QueryText != ""
	}
	out := map[string]pageInstance{}
	all, _ := config.Merge(nil, list, cfg.QueryText, cfg.MSSQLCounters)
	for _, in := range all {
		out[in.Name] = pageInstance{in: in, own: own[in.Name]}
	}
	return out, nil
}

// validRewrite is -rewrite's settings: both stated and each one of its values.
func validRewrite(in config.Instance) bool {
	return (in.QueryText == "full" || in.QueryText == "normalized" || in.QueryText == "none") && (in.MaskSettings == "on" || in.MaskSettings == "off")
}
