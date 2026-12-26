package collect

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aachaemenes/pgvigil/internal/config"
)

// StoreDB is a connection to the repository: a *pgx.Conn, a pool or a transaction.
type StoreDB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Rewritten counts the rows RewriteStored changed, per table.
type Rewritten struct {
	Jobs, Runs, State, History, Roles, RoleHistory, SessionSets, Pooler int64
	// a covered setting's value in stored statement text (mask_settings on): the statements' and the monitor's text,
	// the activity text, log events, plans, the schema read's definitions, changes and DDL log, and the rest (a
	// vacuum's query, Performance Insights' text, pg_cron text, the actions log; under the password pass a custom
	// check's kept rows too)
	StatementText, ActivityText, LogEvents, Plans, Schema, OtherText int64
}

// Total is the rows changed in all the tables.
func (w Rewritten) Total() int64 {
	return w.Jobs + w.Runs + w.State + w.History + w.Roles + w.RoleHistory + w.SessionSets + w.Pooler +
		w.StatementText + w.ActivityText + w.LogEvents + w.Plans + w.Schema + w.OtherText
}

// RewriteStored rewrites what the repository already holds of one instance to that instance's settings: its stored
// pg_cron text (a job's command, a run's command and message) to the password mask and its query_text (rewriteCronText),
// and under mask_settings on the stored
// copies of a setting's value - the server's list and its history, a role's ALTER ROLE ... SET and its history, a
// session's SET (session_sets: its value and its statement) and PgBouncer's SHOW CONFIG (pooler_state) - to
// the settings mask (settingCovered). 'pgvigil migrate' calls it as the repository's owner: the collector's login holds
// no table right. It touches only rows not yet in that form, so a second call changes nothing - for a normalized
// command that holds only while normalizing a normalized text changes nothing (TestNormalizeTwiceIsByteEqual).
//
// The large places are read in ranges of blocks, each committed alone (eachRange, the pass name 'settings'); each of the
// settings copies' one statement runs as its own transaction on db. On a transaction (a row's) each range is a
// savepoint inside it.
func RewriteStored(ctx context.Context, db TxConn, instanceID int, in config.Instance) (Rewritten, error) {
	return RewriteStoredRanges(ctx, db, instanceID, in, nil)
}

// RewriteStoredRanges is RewriteStored with its ranges counted in st (nil: not counted).
func RewriteStoredRanges(ctx context.Context, db TxConn, instanceID int, in config.Instance, st *RangeStats) (Rewritten, error) {
	var w Rewritten
	if st == nil {
		st = &RangeStats{}
	}
	if err := rewriteCronText(ctx, db, instanceID, in.QueryText, in.MaskSettings != "off", &w, st); err != nil {
		return w, err
	}
	// a stored plan through the mask the read runs now, at every migrate: a release before this one read a plan's literal
	// as printed and could keep a password in it, whatever its password pass recorded
	n, err := eachRange(ctx, db, "settings", "plans", st, plansRangeBy(instanceID, maskStoredPlan))
	w.Plans += n
	if err != nil {
		return w, fmt.Errorf("the stored plans: %w", err)
	}
	if in.QueryText == "normalized" || in.QueryText == "none" { // a pgAgent step's output, which the read drops (jobText)
		n, err := eachRange(ctx, db, "settings", "job_runs", st, func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
			tag, err := tx.Exec(ctx, `UPDATE `+rel+` SET return_message = NULL WHERE `+rangeCond+` AND scheduler = 'pgagent' AND return_message IS NOT NULL`, instanceID, lo, hi)
			return tag.RowsAffected(), err
		})
		w.Runs += n
		if err != nil {
			return w, fmt.Errorf("the stored pgAgent output: %w", err)
		}
	}
	if in.MaskSettings == "off" {
		n, err := rekeyPasswordLogEvents(ctx, db, instanceID, st)
		w.LogEvents += n
		return w, err
	}
	if err := rewriteSettingCopies(ctx, db, instanceID, &w); err != nil {
		return w, err
	}
	return w, rewriteSettingText(ctx, db, instanceID, in.QueryText, &w, st)
}

// rewriteCronText rewrites the stored pg_cron text (a job's command, a run's command and its return_message) to the
// form the collector stores now under the instance's query_text: the password mask statements get (maskSQL, the same
// SQL the collector sends, run here by the repository), then under normalized the normalizer and no return_message, then
// under mask_settings on the settings mask (applyJobTextPolicy, then applySettingsMask); under none no text. v0.3.0 and
// v0.3.1 stored pg_cron text raw in every mode, so under full a password a command or a message held is masked here,
// and a run's message beside a command the password pass picks is '<masked>' whole (cronMessageWordRE). Each
// table takes one update, so a row is changed and counted once, under Jobs or Runs, and the settings text places then
// find nothing left to change in it.
func rewriteCronText(ctx context.Context, db TxConn, id int, mode string, mask bool, w *Rewritten, st *RangeStats) error {
	// exec runs one UPDATE over every range of its table's leaf relations (sql of the relation, aliased j or r: $1 the
	// instance, $2 and $3 the range's tids)
	exec := func(n *int64, what, table string, sql func(rel string) string) error {
		m, err := eachRange(ctx, db, "settings", table, st, func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
			t, err := tx.Exec(ctx, sql(rel), id, lo, hi)
			return t.RowsAffected(), err
		})
		if err != nil {
			return fmt.Errorf("the stored pg_cron text (%s): %w", what, err)
		}
		*n += m
		return nil
	}
	const jr, rr = ` AND j.ctid >= $2::tid AND j.ctid < $3::tid`, ` AND r.ctid >= $2::tid AND r.ctid < $3::tid`
	if mode == "none" {
		if err := exec(&w.Jobs, "jobs", "jobs", func(rel string) string {
			return `UPDATE ` + rel + ` j SET command = NULL
		   WHERE j.instance_id = $1 AND j.scheduler = 'pg_cron' AND j.command IS NOT NULL` + jr
		}); err != nil {
			return err
		}
		return exec(&w.Runs, "runs", "job_runs", func(rel string) string {
			return `UPDATE ` + rel + ` r SET command = NULL, return_message = NULL
		   WHERE r.instance_id = $1 AND r.scheduler = 'pg_cron' AND (r.command IS NOT NULL OR r.return_message IS NOT NULL)` + rr
		})
	}
	// SQL cannot normalize or run the settings mask: each distinct stored text is read with the password mask applied
	// (maskSQL), formed by the collector's own functions, and written back where it changed. Under normalized that is
	// every command (a run's message is not kept); under full it is the texts the password mask changes or the settings
	// mask may change (its prefilter, a superset), commands and messages alike, since both take the same form there.
	normalized := mode == "normalized"
	src := `SELECT command AS t FROM pgvigil.jobs WHERE instance_id = $1 AND scheduler = 'pg_cron' AND command IS NOT NULL
	  UNION SELECT command FROM pgvigil.job_runs WHERE instance_id = $1 AND scheduler = 'pg_cron' AND command IS NOT NULL`
	if !normalized {
		src += `
	  UNION SELECT return_message FROM pgvigil.job_runs WHERE instance_id = $1 AND scheduler = 'pg_cron' AND return_message IS NOT NULL`
	}
	// the mask is computed once a row (a subquery, fenced by OFFSET 0 so the planner does not pull it up and run the
	// mask again in the condition), then compared
	sel := `SELECT u.t, u.m FROM (SELECT s.t, ` + maskSQL("s.t") + ` AS m FROM (` + src + `) s OFFSET 0) u`
	if !normalized {
		pre := `false`
		if mask {
			pre = setTextPrefilter("u.t")
		}
		sel += ` WHERE u.m <> u.t OR ` + pre
	}
	{
		raw, norm, err := cronPairs(ctx, db, sel, id, normalized, mask)
		if err != nil {
			return err
		}
		if !normalized && len(raw) == 0 {
			// full: no stored text changes; a run's message beside a command that names a password is still withheld
			return exec(&w.Runs, "runs", "job_runs", func(rel string) string {
				return `UPDATE ` + rel + ` r SET return_message = '<masked>'
			  WHERE r.instance_id = $1 AND r.scheduler = 'pg_cron' AND ` + cronMessageWithheld + rr
			})
		}
		// the pairs go to a temporary table indexed on a hash of the raw text, the raw text compared beside it, so each
		// stored row finds its normalized form by one index probe whatever the planner knows of the tables' sizes (a join
		// of the runs with the pairs or with themselves let a plan made on stale statistics loop over every pair for
		// every run: minutes at 20,000 runs), and a command of any length fits (an index on the raw text itself refuses a
		// row past the index's row size)
		for _, q := range []string{`CREATE TEMP TABLE IF NOT EXISTS pgv_rewrite_pairs (h bigint NOT NULL, raw text NOT NULL, norm text NOT NULL)`,
			`CREATE INDEX IF NOT EXISTS pgv_rewrite_pairs_h ON pgv_rewrite_pairs (h)`, `TRUNCATE pgv_rewrite_pairs`} {
			if _, err := db.Exec(ctx, q); err != nil {
				return fmt.Errorf("the stored pg_cron text (its pairs): %w", err)
			}
		}
		if len(raw) > 0 {
			if _, err := db.Exec(ctx, `INSERT INTO pgv_rewrite_pairs SELECT hashtextextended(u.r, 0), u.r, u.n FROM unnest($1::text[], $2::text[]) u(r, n)`, raw, norm); err != nil {
				return fmt.Errorf("the stored pg_cron text (its pairs): %w", err)
			}
			if _, err := db.Exec(ctx, `ANALYZE pgv_rewrite_pairs`); err != nil {
				return fmt.Errorf("the stored pg_cron text (its pairs): %w", err)
			}
		}
		if err := exec(&w.Jobs, "jobs", "jobs", func(rel string) string {
			return `UPDATE ` + rel + ` j SET command = (SELECT m.norm FROM pgv_rewrite_pairs m WHERE m.h = hashtextextended(j.command, 0) AND m.raw = j.command)
		   WHERE j.instance_id = $1 AND j.scheduler = 'pg_cron'
		     AND EXISTS (SELECT 1 FROM pgv_rewrite_pairs m WHERE m.h = hashtextextended(j.command, 0) AND m.raw = j.command)` + jr
		}); err != nil {
			return err
		}
		if !normalized {
			// beside a command this pass masks, too: the command as stored holds no mark yet
			withheld := `(` + cronMessageWithheld + ` OR (r.return_message IS NOT NULL AND r.return_message <> '<masked>' AND EXISTS (SELECT 1 FROM pgv_rewrite_pairs m
			      WHERE m.h = hashtextextended(r.command, 0) AND m.raw = r.command AND strpos(m.norm, '<masked>') > 0)))`
			return exec(&w.Runs, "runs", "job_runs", func(rel string) string {
				return `UPDATE ` + rel + ` r SET
			    command = coalesce((SELECT m.norm FROM pgv_rewrite_pairs m WHERE m.h = hashtextextended(r.command, 0) AND m.raw = r.command), r.command),
			    return_message = CASE WHEN ` + withheld + ` THEN '<masked>'
			      ELSE coalesce((SELECT m.norm FROM pgv_rewrite_pairs m WHERE m.h = hashtextextended(r.return_message, 0) AND m.raw = r.return_message), r.return_message) END
			  WHERE r.instance_id = $1 AND r.scheduler = 'pg_cron'
			    AND (EXISTS (SELECT 1 FROM pgv_rewrite_pairs m WHERE m.h = hashtextextended(r.command, 0) AND m.raw = r.command)
			         OR EXISTS (SELECT 1 FROM pgv_rewrite_pairs m WHERE m.h = hashtextextended(r.return_message, 0) AND m.raw = r.return_message)
			         OR ` + withheld + `)` + rr
			})
		}
		return exec(&w.Runs, "runs", "job_runs", func(rel string) string {
			return `UPDATE ` + rel + ` r SET return_message = NULL,
		    command = coalesce((SELECT m.norm FROM pgv_rewrite_pairs m WHERE m.h = hashtextextended(r.command, 0) AND m.raw = r.command), r.command)
		  WHERE r.instance_id = $1 AND r.scheduler = 'pg_cron'
		    AND (r.return_message IS NOT NULL
		         OR EXISTS (SELECT 1 FROM pgv_rewrite_pairs m WHERE m.h = hashtextextended(r.command, 0) AND m.raw = r.command))` + rr
		})
	}
}

// rekeyPasswordLogEvents is the stored log events' keys under mask_settings off, at the instance's first migrate (no
// record of its settings): a v0.3.0 or v0.3.1 event's key is md5 over its raw first line, which can hold a password the
// statement column masks, and the store keeps no first line. An event whose statement or detail holds what the
// password mask reads (PASSWORD, IDENTIFIED, a password=, passfile=, sslkey= or pwd= pair, a URL with '://', or the
// mask's own mark) takes a key made of its stored columns (storedEventKey), and an event that stores neither text a key
// made of no line (unstoredEventKeySQL). Under mask_settings on the first rewrite re-keys every such event already
// (rewriteLogEventsRange). Once the record stands, the collector makes every key over the masked line, so a later
// migrate changes nothing here.
func rekeyPasswordLogEvents(ctx context.Context, db TxConn, id int, st *RangeStats) (int64, error) {
	var first bool
	if err := db.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM pgvigil.instance_text_settings WHERE instance_id = $1)`, id).Scan(&first); err != nil {
		return 0, err
	}
	if !first {
		return 0, nil
	}
	const heads = `'(password|identified|passfile=|sslkey=|pwd=|://|<masked>)'`
	return eachRange(ctx, db, "settings", "log_events", st, func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		rows, err := tx.Query(ctx, `SELECT ctid::text, kind, source, snapshot_at, pid, event_key, statement, detail
		  FROM `+rel+` WHERE `+rangeCond+` AND (statement ~* `+heads+` OR detail ~* `+heads+`)`, id, lo, hi)
		if err != nil {
			return 0, err
		}
		type change struct{ tid, key string }
		var todo []change
		for rows.Next() {
			var tid, kind, source, key string
			var at time.Time
			var pid *int32
			var stmt, det *string
			if err := rows.Scan(&tid, &kind, &source, &at, &pid, &key, &stmt, &det); err != nil {
				rows.Close()
				return 0, err
			}
			if nk := storedEventKey(kind, source, at, pid, stmt, det); nk != key {
				todo = append(todo, change{tid, nk})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		for _, c := range todo {
			if _, err := tx.Exec(ctx, `UPDATE `+rel+` SET event_key = $2 WHERE ctid = $1::tid`, c.tid, c.key); err != nil {
				return 0, err
			}
		}
		t, err := tx.Exec(ctx, `UPDATE `+rel+` SET event_key = `+unstoredEventKeySQL+`
		   WHERE `+rangeCond+` AND statement IS NULL AND detail IS NULL AND event_key IS DISTINCT FROM `+unstoredEventKeySQL, id, lo, hi)
		if err != nil {
			return 0, err
		}
		return int64(len(todo)) + t.RowsAffected(), nil
	})
}

// cronMessageWithheld is a stored pg_cron run (alias r) whose message the collector now withholds and the store still
// holds: a message beside a command the password pass picks (cronMessageWordRE, the pick's own words), read on the
// command as stored - a stored command the password mask changes still holds the word, or its URL's '://'.
// A command that holds the mask's mark held a value, whatever word is left of it: migrate's file step may have masked it
// before this one reads it (repo's remask).
var cronMessageWithheld = `(r.return_message IS NOT NULL AND r.return_message <> '<masked>' AND (r.command ~* ` + sqlLit(cronMessageWordRE) + ` OR strpos(r.command, '<masked>') > 0))`

// cronPairs reads pairs of a distinct stored text and its password-masked form (maskSQL, run by the query) and returns
// the texts the collector's form changes, with that form: the masked text, normalized when normalized, then masked for
// settings when mask.
//
// The read runs in its own transaction after maskJITOffSQL, as every read that sends maskSQL does (maskfallback.go).
func cronPairs(ctx context.Context, db TxConn, sql string, id int, normalized, mask bool) (raw, norm []string, err error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("the stored pg_cron text: %w", err)
	}
	defer rollbackQuietly(ctx, tx)
	if _, err := tx.Exec(ctx, maskJITOffSQL); err != nil {
		return nil, nil, fmt.Errorf("the stored pg_cron text: turning the server's JIT off: %w", err)
	}
	rows, err := tx.Query(ctx, sql, id)
	if err != nil {
		return nil, nil, fmt.Errorf("the stored pg_cron text: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c, n string
		if err := rows.Scan(&c, &n); err != nil {
			return nil, nil, err
		}
		if normalized {
			n = normalizeSQL(n)
		}
		if mask {
			n, _ = maskCoveredSettings(n)
		}
		if n != c {
			raw, norm = append(raw, c), append(norm, n)
		}
	}
	return raw, norm, rows.Err()
}

// settingMaskedOf is a stored value v of the setting named n under mask_settings on, as the instance read would have
// stored it (settingValueOn over the name and the value); NULL stays NULL.
func settingMaskedOf(n, v string) string {
	return `(CASE WHEN ` + v + ` IS NULL THEN NULL ELSE (SELECT ` + settingValueOn + ` FROM (SELECT ` + n + ` AS name, ` + v + ` AS setting) z) END)`
}

// roleHistoryRest follows a masked entry of a stored role setting history value when anything stood after it.
const roleHistoryRest = " (the rest of this stored line is not kept)"

// roleHistoryHit is a piece c of a stored role setting history value from which the value is masked to its end: an
// entry (a piece that holds '=') whose name is covered - its name alone, or joined after run, the pieces with no '='
// right before it (NULL when none: PostgreSQL 13 takes a custom name that holds '; ', and the collector joined the
// entries with '; ') - or a password the password mask reads anywhere in the piece (roleEntryPassword). A piece with no
// '=' is never an entry of its own, so its text is never read as a name by itself. A piece that is exactly
// '<name>=********' is the collector's own mark of a whole entry, '; ' included, and is never a hit: the next piece
// starts a new entry - where a collector can have written it (roleHistoryMark).
func roleHistoryHit(c, run, at, inst string) string {
	eq := `position('=' in ` + c + `)`
	return `(NOT (` + eq + ` > 0 AND substr(` + c + `, ` + eq + ` + 1) = '********' AND ` + roleHistoryMark(c, run, at, inst) + `) AND ((` + eq + ` > 0 AND (` +
		settingCovered(`split_part(`+c+`, '=', 1)`) + ` OR (` + run + ` IS NOT NULL AND ` + settingCovered(`(`+run+` || '; ' || split_part(`+c+`, '=', 1))`) + `)))
	   OR ` + roleEntryPassword(c) + `))`
}

// roleHistoryMark says whether a piece c shaped '<name>=********' on a history row of instance inst written at at can
// be a collector's own mark: a row written after the rewrite that recorded mask_settings on for that instance (its
// instance_text_settings row: since is when mask_settings took its present value; no such row, or one that says off =
// no row is after it), or a name v0.3.0's and v0.3.1's list covered (pass, secret, token or key: roleConfigCoveredOff's
// name test). Before that mark no collector wrote the mark under any other name - v0.3.0's and v0.3.1's did not, nor
// v0.3.2's under off - so there '********' is the site's own text and the entry is cut from its value's first byte. The
// row's time is the collector host's clock and the mark's the repository's: a collector clock behind the repository's
// reads a line as older, which cuts more and keeps no value. An instance turned on, off and on again cuts the lines of
// its first on period the same way.
func roleHistoryMark(c, run, at, inst string) string {
	name := `split_part(` + c + `, '=', 1)`
	return `(` + at + ` > coalesce((SELECT rhm_s.since FROM pgvigil.instance_text_settings rhm_s WHERE rhm_s.instance_id = ` + inst + ` AND rhm_s.mask_settings = 'on'), 'infinity')
	   OR ` + name + ` ~* '(pass|secret|token|key)' OR (` + run + ` IS NOT NULL AND (` + run + ` || '; ' || ` + name + `) ~* '(pass|secret|token|key)'))`
}

// roleConfigMaskedOf is a stored role setting list v under mask_settings on; NULL and the empty text stay as they are.
// The collector joined the entries 'name=value' with '; ' and no escaping (0020_roles.sql), so a value that holds '; '
// cannot be split back with certainty. The entries before the first piece that hits (roleHistoryHit) are kept. The mask
// starts at that entry's '=', or at that piece when it holds no '=', or at the first of the pieces with no '=' right
// before it when it holds one (a name read across them). Everything from there to the text's end is replaced by the
// collector's mark, then roleHistoryRest when anything followed the piece. A text no piece hits is kept as it is: a
// pair's name and its '=' stand in one piece, but a URL whose password holds '; ' is cut in two pieces, neither holding
// both its ':' and its '@', and is not read (a stated limit). A piece already in that form gives the same
// text again, so a second call changes nothing. at and inst are the row's time and instance (roleHistoryMark). Its own
// aliases begin rhm_, so v may name any column of the caller's statement (the history UPDATE's own alias is h).
func roleConfigMaskedOf(v, at, inst string) string {
	pieces := func(a string) string {
		return `unnest(string_to_array(` + v + `, '; ')) WITH ORDINALITY ` + a + `(c, o)`
	}
	return `(CASE WHEN ` + v + ` IS NULL OR ` + v + ` = '' THEN ` + v + ` ELSE (SELECT CASE
	   WHEN rhm_m.k IS NULL THEN ` + v + `
	   ELSE coalesce(rhm_m.pre || '; ', '') || rhm_m.head || '********'
	        || CASE WHEN rhm_m.k < rhm_m.n OR rhm_m.val = '********` + roleHistoryRest + `' THEN '` + roleHistoryRest + `' ELSE '' END END
	  FROM (SELECT rhm_g.k, rhm_g.n,
	               (SELECT string_agg(rhm_p.c, '; ' ORDER BY rhm_p.o) FROM ` + pieces("rhm_p") + ` WHERE rhm_p.o < rhm_g.s) AS pre,
	               CASE WHEN rhm_g.s = rhm_g.k AND position('=' in rhm_g.piece) > 0 THEN split_part(rhm_g.piece, '=', 1) || '=' ELSE '' END AS head,
	               CASE WHEN position('=' in rhm_g.piece) > 0 THEN substr(rhm_g.piece, position('=' in rhm_g.piece) + 1) ELSE rhm_g.piece END AS val
	          FROM (SELECT min(rhm_u.o) FILTER (WHERE rhm_u.hit) AS k, max(rhm_u.o) AS n,
	                       (array_agg(rhm_u.c ORDER BY rhm_u.o) FILTER (WHERE rhm_u.hit))[1] AS piece,
	                       (array_agg(rhm_u.s ORDER BY rhm_u.o) FILTER (WHERE rhm_u.hit))[1] AS s
	                  FROM (SELECT rhm_r.c, rhm_r.o, rhm_r.s, ` + roleHistoryHit("rhm_r.c", "rhm_r.run", at, inst) + ` AS hit
	                          FROM (SELECT rhm_x.c, rhm_x.o, rhm_x.s,
	                                       (SELECT string_agg(rhm_j.c, '; ' ORDER BY rhm_j.o) FROM ` + pieces("rhm_j") + `
	                                         WHERE rhm_j.o >= rhm_x.s AND rhm_j.o < rhm_x.o) AS run
	                                  FROM (SELECT rhm_w.c, rhm_w.o,
	                                               CASE WHEN position('=' in rhm_w.c) > 0
	                                                    THEN coalesce(max(rhm_w.o) FILTER (WHERE position('=' in rhm_w.c) > 0)
	                                                                  OVER (ORDER BY rhm_w.o ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING), 0) + 1
	                                                    ELSE rhm_w.o END AS s
	                                          FROM ` + pieces("rhm_w") + `) rhm_x) rhm_r) rhm_u) rhm_g) rhm_m) END)`
}

func rewriteSettingCopies(ctx context.Context, db StoreDB, id int, w *Rewritten) error {
	state := `(SELECT jsonb_agg(CASE WHEN v.setting IS NULL THEN v.e ELSE jsonb_set(v.e, '{value}', to_jsonb(` + settingValueOn + `)) END ORDER BY v.ord)
	   FROM (SELECT t.e, t.ord, t.e->>'name' AS name, t.e->>'value' AS setting
	           FROM jsonb_array_elements(s.non_default_settings) WITH ORDINALITY t(e, ord)) v)`
	roles := `(SELECT array_agg(CASE WHEN ` + roleConfigCovered("u.c") + ` THEN ` + roleConfigMasked("u.c") + ` ELSE u.c END ORDER BY u.o)
	   FROM unnest(a.config) WITH ORDINALITY u(c, o))`
	setQuery := `(CASE WHEN s.query IS NULL THEN NULL ELSE s.command || ' ' || s.setting || ' = ` + maskedSetting + `' END)`
	pooler := `(SELECT jsonb_agg(CASE WHEN v.e->>'value' IS NOT NULL AND ` + settingCovered("(v.e->>'key')") + `
	                THEN jsonb_set(v.e, '{value}', to_jsonb('` + maskedSetting + `'::text)) ELSE v.e END ORDER BY v.ord)
	   FROM jsonb_array_elements(p.config) WITH ORDINALITY v(e, ord))`
	ho, hn := settingMaskedOf("h.name", "h.old_value"), settingMaskedOf("h.name", "h.new_value")
	ro, rn := roleConfigMaskedOf("h.old_value", "h.changed_at", "h.instance_id"), roleConfigMaskedOf("h.new_value", "h.changed_at", "h.instance_id")
	for _, u := range []struct {
		n         *int64
		what, sql string
	}{
		{&w.State, "the settings list", `UPDATE pgvigil.instance_state s SET non_default_settings = ` + state + `
		   WHERE s.instance_id = $1 AND jsonb_typeof(s.non_default_settings) = 'array' AND jsonb_array_length(s.non_default_settings) > 0
		     AND s.non_default_settings IS DISTINCT FROM ` + state},
		{&w.History, "the setting history", `UPDATE pgvigil.instance_setting_history h SET old_value = ` + ho + `, new_value = ` + hn + `
		   WHERE h.instance_id = $1 AND (h.old_value IS DISTINCT FROM ` + ho + ` OR h.new_value IS DISTINCT FROM ` + hn + `)`},
		{&w.Roles, "the roles' settings", `UPDATE pgvigil.role_attributes a SET config = ` + roles + `
		   WHERE a.instance_id = $1 AND cardinality(a.config) > 0 AND a.config IS DISTINCT FROM ` + roles},
		{&w.RoleHistory, "the roles' setting history", `UPDATE pgvigil.role_history h SET old_value = ` + ro + `, new_value = ` + rn + `
		   WHERE h.instance_id = $1 AND h.object_kind = 'role setting'
		     AND (h.old_value IS DISTINCT FROM ` + ro + ` OR h.new_value IS DISTINCT FROM ` + rn + `)`},
		{&w.SessionSets, "the sessions' SETs", `UPDATE pgvigil.session_sets s SET value = NULL, query = ` + setQuery + `
		   WHERE s.instance_id = $1 AND s.command <> 'RESET' AND ` + settingCovered("s.setting") + `
		     AND (s.value IS NOT NULL OR s.query IS DISTINCT FROM ` + setQuery + `)`},
		{&w.Pooler, "the pooler's settings", `UPDATE pgvigil.pooler_state p SET config = ` + pooler + `
		   WHERE p.instance_id = $1 AND jsonb_typeof(p.config) = 'array' AND jsonb_array_length(p.config) > 0
		     AND p.config IS DISTINCT FROM ` + pooler},
	} {
		t, err := db.Exec(ctx, u.sql, id)
		if err != nil {
			return fmt.Errorf("%s: %w", u.what, err)
		}
		*u.n += t.RowsAffected()
	}
	return nil
}
