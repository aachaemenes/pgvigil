package collect

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// setTextPrefilter is the SQL test that selects the stored texts the settings mask may change: every head it finds
// (SET, a list entry after one, set_config) holds 'set' in any case, or names its function U&"...", so the test is a superset of what the mask changes
// (TestSettingTextPrefilterIsASuperset); the Go function decides.
func setTextPrefilter(col string) string {
	return `(strpos(lower(` + col + `), 'set') > 0 OR strpos(lower(` + col + `), 'u&') > 0)`
}

// settingTextPlaces are the stored texts the rewrite reads row by row with no key of their own to keep: each table's
// text columns, a counter, and a condition beyond the instance.
var settingTextPlaces = []struct {
	table string
	cols  []string
	where string
	n     func(*Rewritten) *int64
}{
	{"statement_text", []string{"query"}, "", func(w *Rewritten) *int64 { return &w.StatementText }},
	{"statements_monitor_total", []string{"query"}, "", func(w *Rewritten) *int64 { return &w.StatementText }},
	{"vacuum_sample", []string{"query"}, "", func(w *Rewritten) *int64 { return &w.OtherText }},
	{"schema_changes", []string{"before", "after"}, "attribute = 'definition'", func(w *Rewritten) *int64 { return &w.Schema }},
	{"schema_ddl_log", []string{"statement"}, "", func(w *Rewritten) *int64 { return &w.Schema }},
	{"pi_sql", []string{"digest", "full_text"}, "", func(w *Rewritten) *int64 { return &w.OtherText }},
	{"jobs", []string{"command"}, "", func(w *Rewritten) *int64 { return &w.Jobs }},                       // a pg_cron row counts under Jobs,
	{"job_runs", []string{"command", "return_message"}, "", func(w *Rewritten) *int64 { return &w.Runs }}, // once (rewriteCronText)
	{"actions_log", []string{"statement"}, "", func(w *Rewritten) *int64 { return &w.OtherText }},
}

// bodySuffixRE finds the end of a hashed form at a stored definition's end: a body's hash prefix, then nothing or the note
// of a cut. bodyTextRE finds it in a function's definition stored under query_text full, where the body's text stands on
// the lines after it (schemaFinishMode); functionHeadRE is how the read opens a function's definition, so no other object
// is parted at words of its own that look like it.
var (
	bodySuffixRE   = regexp.MustCompile(` body sha256:[0-9a-f]{16}(?: \.\.\. \(cut at [0-9]+ characters\))?$`)
	bodyTextRE     = regexp.MustCompile(` body sha256:[0-9a-f]{16}\n`)
	functionHeadRE = regexp.MustCompile(`^(?:window function|function|procedure) \(`)
)

// splitDefinition parts a stored definition: the text before the body's hash, that hash, kept as it stands when the text
// is masked, and what stands after it (the body's text). A definition with no body is its head alone.
func splitDefinition(s string) (head, suffix, rest string) {
	var loc []int
	if functionHeadRE.MatchString(s) {
		loc = bodyTextRE.FindStringIndex(s)
	}
	if loc == nil {
		loc = bodySuffixRE.FindStringIndex(s)
	}
	if loc == nil {
		return s, "", ""
	}
	end := loc[0] + len(" body sha256:") + 16
	return s[:loc[0]], s[loc[0]:end], s[end:]
}

// storedDefinitionHashes are a stored object's hash and its definition's own hash over its hashed form, as
// schemaFinishMode makes them.
func storedDefinitionHashes(kind, def, owner, acl string) (hash, defHash string) {
	head, suffix, _ := splitDefinition(def)
	dh := sha256.Sum256([]byte(head + suffix))
	return schemaRowHash(kind, head+suffix, owner, acl), hex.EncodeToString(dh[:])
}

// maskDefinition is maskCoveredSettings on a stored definition and on its body's text, the body's hash prefix kept.
func maskDefinition(s string) (string, bool) {
	head, suffix, rest := splitDefinition(s)
	h, did := maskCoveredSettings(head)
	r, didRest := maskCoveredSettings(rest)
	if !did && !didRest {
		return s, false
	}
	return h + suffix + r, true
}

// rewriteSettingText is the stored rewrite of a covered setting's value in statement text (mask_settings on): every
// place the collector stores statement text, through the same function the collector now runs (maskCoveredSettings),
// and the keys made from a changed text made again as the collector makes them now - an activity text's hash (its new
// text row, this instance's samples pointing at it, the old row removed when no sample of any instance points at it),
// a log event's key, a plan's digest key, a schema object's hashes. A text another instance's samples share keeps its
// row for them. mode is the file's query_text for the instance: a stored log event's key is made again wherever it
// stores a statement at the instance's first rewrite under on, and at every rewrite under normalized
// (rewriteLogEventsRange).
func rewriteSettingText(ctx context.Context, db TxConn, id int, mode string, w *Rewritten, st *RangeStats) error {
	for _, p := range settingTextPlaces {
		n, err := eachRange(ctx, db, "settings", p.table, st, func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
			return rewriteTextPlace(ctx, tx, id, rel, lo, hi, p.table, p.cols, p.where)
		})
		if err != nil {
			return fmt.Errorf("the stored statement text (%s): %w", p.table, err)
		}
		*p.n(w) += n
	}
	// a log event's first rewrite is read from the record once, before its first range: the record changes only when
	// migrate writes it, after every pass
	logFirst, err := firstOnRewrite(ctx, db, id)
	if err != nil {
		return fmt.Errorf("the stored statement text (log events): %w", err)
	}
	for _, f := range []struct {
		what, table string
		fn          rangeFn
		n           *int64
	}{
		{"log events", "log_events", rewriteLogEventsRange(id, logFirst, logFirst || mode == "normalized"), &w.LogEvents},
		{"plans", "plans", rewritePlansRange(id), &w.Plans},
		{"schema objects", "schema_objects", rewriteSchemaObjectsRange(id), &w.Schema},
		{"activity text", "query_text", rewriteActivityRange(id), &w.ActivityText},
	} {
		n, err := eachRange(ctx, db, "settings", f.table, st, f.fn)
		if err != nil {
			return fmt.Errorf("the stored statement text (%s): %w", f.what, err)
		}
		*f.n += n
	}
	return nil
}

// rewriteTextPlace masks the text columns of one range of a table's rows of the instance (rel, a leaf relation of
// pgvigil.table), row by row through each row's ctid (no key is needed, a partitioned table included).
func rewriteTextPlace(ctx context.Context, db StoreDB, id int, rel, lo, hi, table string, cols []string, where string) (int64, error) {
	conds := make([]string, len(cols))
	for i, c := range cols {
		conds[i] = setTextPrefilter(c)
	}
	sel := `SELECT ctid::text, ` + strings.Join(cols, ", ") + ` FROM ` + rel + ` WHERE ` + rangeCond + ` AND (` + strings.Join(conds, " OR ") + `)`
	if where != "" {
		sel += ` AND ` + where
	}
	rows, err := db.Query(ctx, sel, id, lo, hi)
	if err != nil {
		return 0, err
	}
	type change struct {
		tid  string
		vals []any
	}
	var todo []change
	for rows.Next() {
		var tid string
		vals := make([]*string, len(cols))
		dest := []any{&tid}
		for i := range vals {
			dest = append(dest, &vals[i])
		}
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return 0, err
		}
		changed := false
		out := make([]any, len(cols))
		for i, v := range vals {
			if v == nil {
				continue
			}
			mask := maskCoveredSettings
			if table == "schema_changes" {
				mask = maskDefinition
			}
			m, did := mask(*v)
			out[i] = m
			changed = changed || did
		}
		if changed {
			todo = append(todo, change{tid, out})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, c := range todo {
		sets := make([]string, len(cols))
		for i, col := range cols {
			sets[i] = fmt.Sprintf("%s = coalesce($%d, %s)", col, i+2, col)
		}
		args := append([]any{c.tid}, c.vals...)
		if _, err := db.Exec(ctx, `UPDATE `+rel+` SET `+strings.Join(sets, ", ")+` WHERE ctid = $1::tid`, args...); err != nil {
			return 0, err
		}
	}
	return int64(len(todo)), nil
}

// storedEventKey is the key migrate gives a stored log event whose text the settings mask changed: md5 over its kind,
// its source, its stored time and pid and its two texts as masked. The store keeps no first line (its time text and
// zone are gone), so it is never the key the reader makes for the same entry: an entry the next read reads again inside
// its overlap is one more row (never a value).
func storedEventKey(kind, source string, at time.Time, pid *int32, stmt, det *string) string {
	pv, s, d := "", "", ""
	if pid != nil {
		pv = strconv.Itoa(int(*pid))
	}
	if stmt != nil {
		s = *stmt
	}
	if det != nil {
		d = *det
	}
	return logEventKey(kind, source, "stored|"+at.UTC().Format(time.RFC3339Nano)+"|"+pv+"|"+s+"\x00"+d)
}

// unstoredEventKeySQL is the key migrate gives a stored log event that holds neither text (stored under query_text
// none): md5 over its kind, its source, its stored time and its pid alone - nothing of the line it was read from.
const unstoredEventKeySQL = `md5(kind || E'\x1f' || source || E'\x1f' || 'unstored|' ||
  to_char(snapshot_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US') || '|' || coalesce(pid::text, ''))`

// firstOnRewrite says whether the instance's next rewrite under on is its first: no record of its settings, or one that
// says mask_settings off (rewriteLogEventsRange).
func firstOnRewrite(ctx context.Context, db StoreDB, id int) (bool, error) {
	var first bool
	err := db.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM pgvigil.instance_text_settings WHERE instance_id = $1 AND mask_settings = 'on')`,
		id).Scan(&first)
	return first, err
}

// rewriteLogEventsRange rewrites a stored log event to the form the collector stores now under mask_settings on: its
// statement and detail through the settings mask, and a 'parameters:' detail beside a statement the mask touched
// withheld (applySettingsMask, the collector's own step). A v0.3.0 or v0.3.1 event's key is md5 over the entry's first
// line as read, and the store keeps no first line, so it cannot tell whether that line held the value: every row whose
// text the mask changes - wherever the value stands in it - takes a new key (storedEventKey). A row that holds neither
// text cannot be read either way: at the instance's first rewrite under on (no record of its settings, or one that says
// off, since under off the reader keeps the key over the plain line) each such row takes a key made of no line at all
// (unstoredEventKeySQL). The FIRST rewrite is read from the record alone (instance_text_settings), never from the
// file: no record for the instance, or one that says mask_settings off - the store then may hold rows of v0.3.0 or
// v0.3.1, or rows read under off, each keyed over its raw first line; once migrate or the collector's door has written
// a record that says on, every row read after it is keyed over the masked line. A switch of the mask from on to off
// makes the record say off, so the next rewrite under on is a first one again. At a first rewrite, and at every
// rewrite while the file says query_text normalized, every row that stores a statement takes the new key too, whether
// the mask changes it or not and whatever query_text the row was stored under: a key read over the raw first line is a
// digest of the unmasked line and has no place beside a masked text, and a text stored under normalized cannot show
// whether that line held a value (the normalizer wrote a set_config's name and value, a DO body, a dblink_exec string
// as '?') - under normalized a collector older than this release, still running after the record says on, stores such
// a key. A row that stores only a detail the mask leaves keeps its key; a key already in its new form is not written
// again, so a second call changes nothing. It runs over one range of a leaf relation of log_events at a time: first is
// the instance's first rewrite under on, read once before the first range (firstOnRewrite), every that each row storing
// a statement takes its key again.
func rewriteLogEventsRange(id int, first, every bool) rangeFn {
	return func(ctx context.Context, db pgx.Tx, rel, lo, hi string) (int64, error) {
		return rewriteLogEventsIn(ctx, db, id, rel, lo, hi, first, every)
	}
}

func rewriteLogEventsIn(ctx context.Context, db StoreDB, id int, rel, lo, hi string, first, every bool) (int64, error) {
	pick := setTextPrefilter("statement")
	if every {
		pick = "statement IS NOT NULL"
	}
	rows, err := db.Query(ctx, `SELECT ctid::text, kind, source, snapshot_at, pid, event_key, statement, detail
	  FROM `+rel+` WHERE `+rangeCond+` AND (`+pick+` OR `+setTextPrefilter("detail")+`)`, id, lo, hi)
	if err != nil {
		return 0, err
	}
	type change struct {
		tid, key  string
		stmt, det *string
	}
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
		r := Row{"kind_of": kind}
		if stmt != nil {
			r["statement"] = *stmt
		}
		if det != nil {
			r["detail"] = *det
		}
		applySettingsMask([]Row{r}, "on")
		text := func(k string, was *string) (*string, bool) {
			s, ok := r[k].(string)
			if !ok {
				return was, false
			}
			return &s, was == nil || *was != s
		}
		ns, cs := text("statement", stmt)
		nd, cd := text("detail", det)
		nk := storedEventKey(kind, source, at, pid, ns, nd)
		if !cs && !cd && (!every || stmt == nil || nk == key) {
			continue
		}
		todo = append(todo, change{tid, nk, ns, nd})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, c := range todo {
		if _, err := db.Exec(ctx, `UPDATE `+rel+` SET statement = $2, detail = $3, event_key = $4 WHERE ctid = $1::tid`, c.tid, c.stmt, c.det, c.key); err != nil {
			return 0, err
		}
	}
	n := int64(len(todo))
	if !first {
		return n, nil
	}
	t, err := db.Exec(ctx, `UPDATE `+rel+` SET event_key = `+unstoredEventKeySQL+`
	   WHERE `+rangeCond+` AND statement IS NULL AND detail IS NULL AND event_key IS DISTINCT FROM `+unstoredEventKeySQL, id, lo, hi)
	if err != nil {
		return 0, err
	}
	return n + t.RowsAffected(), nil
}

// rewritePlansRange masks a range's plans' query, text and JSON and makes their digest keys again; a plan whose new key
// another stored plan of the instance already holds is the same masked plan, and the older row goes.
func rewritePlansRange(id int) rangeFn {
	return func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		return rewritePlansIn(ctx, tx, id, rel, lo, hi)
	}
}

func rewritePlansIn(ctx context.Context, db StoreDB, id int, rel, lo, hi string) (int64, error) {
	rows, err := db.Query(ctx, `SELECT plan_id, source, coalesce(datname, ''), captured_at, plan_key, coalesce(query, ''), plan_text, plan::text,
	       coalesce(format, '')
	  FROM `+rel+` WHERE `+rangeCond+` AND (`+setTextPrefilter("query")+` OR `+setTextPrefilter("plan_text")+` OR `+setTextPrefilter("plan::text")+`)`, id, lo, hi)
	if err != nil {
		return 0, err
	}
	type change struct {
		id         int64
		key, q, pt string
		plan       *string
	}
	var todo []change
	for rows.Next() {
		var pid int64
		var src, dat, key, q, pt, format string
		var at time.Time
		var plan *string
		if err := rows.Scan(&pid, &src, &dat, &at, &key, &q, &pt, &plan, &format); err != nil {
			rows.Close()
			return 0, err
		}
		r := plans.Row{Source: plans.Source(src), Datname: dat, CapturedAt: at, PlanKey: key, Query: q, PlanText: pt, Format: format}
		if plan != nil {
			r.Plan = []byte(*plan)
		}
		if !MaskPlanSettings(&r) {
			continue
		}
		c := change{id: pid, key: r.PlanKey, q: r.Query, pt: r.PlanText}
		if len(r.Plan) > 0 {
			s := string(r.Plan)
			c.plan = &s
		}
		todo = append(todo, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, c := range todo {
		var taken bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pgvigil.plans WHERE instance_id = $1 AND plan_key = $2 AND plan_id <> $3)`,
			id, c.key, c.id).Scan(&taken); err != nil {
			return 0, err
		}
		if taken {
			if _, err := db.Exec(ctx, `DELETE FROM pgvigil.plans WHERE plan_id = $1`, c.id); err != nil {
				return 0, err
			}
			continue
		}
		if _, err := db.Exec(ctx, `UPDATE pgvigil.plans SET plan_key = $2, query = nullif($3, ''), plan_text = $4, plan = $5::jsonb WHERE plan_id = $1`,
			c.id, c.key, c.q, c.pt, c.plan); err != nil {
			return 0, err
		}
	}
	return int64(len(todo)), nil
}

// rewriteSchemaObjectsRange masks a range's schema object definitions (their body's hash prefix kept) and makes its two
// hashes again as schemaFinish makes them from the definition a new read stores.
func rewriteSchemaObjectsRange(id int) rangeFn {
	return func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		return rewriteSchemaObjectsIn(ctx, tx, id, rel, lo, hi)
	}
}

func rewriteSchemaObjectsIn(ctx context.Context, db StoreDB, id int, rel, lo, hi string) (int64, error) {
	rows, err := db.Query(ctx, `SELECT dbid, kind, identity, definition, coalesce(owner, ''), coalesce(acl, '')
	  FROM `+rel+` WHERE `+rangeCond+` AND `+setTextPrefilter("definition"), id, lo, hi)
	if err != nil {
		return 0, err
	}
	type change struct {
		dbid                          int64
		kind, ident, def, hash, dhash string
	}
	var todo []change
	for rows.Next() {
		var dbid int64
		var kind, ident, def, owner, acl string
		if err := rows.Scan(&dbid, &kind, &ident, &def, &owner, &acl); err != nil {
			rows.Close()
			return 0, err
		}
		m, did := maskDefinition(def)
		if !did {
			continue
		}
		h, dh := storedDefinitionHashes(kind, m, owner, acl)
		todo = append(todo, change{dbid, kind, ident, m, h, dh})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, c := range todo {
		if _, err := db.Exec(ctx, `UPDATE pgvigil.schema_objects SET definition = $5, hash = $6, def_hash = $7
		   WHERE instance_id = $1 AND dbid = $2 AND kind = $3 AND identity = $4`, id, c.dbid, c.kind, c.ident, c.def, c.hash, c.dhash); err != nil {
			return 0, err
		}
	}
	return int64(len(todo)), nil
}

// rewriteActivityRange masks a range of the activity texts this instance's samples point at (query_text holds every
// instance's): the masked text gets its own row under
// the hash the collector now makes for it (textHash), this instance's samples point at it, and the old row goes when no
// sample of any instance points at it any more.
func rewriteActivityRange(id int) rangeFn {
	return func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		return rewriteActivityIn(ctx, tx, id, rel, lo, hi)
	}
}

func rewriteActivityIn(ctx context.Context, db StoreDB, id int, rel, lo, hi string) (int64, error) {
	rows, err := db.Query(ctx, `SELECT q.query_hash, q.query, q.first_seen, q.last_seen FROM `+rel+` q
	  WHERE q.ctid >= $2::tid AND q.ctid < $3::tid AND `+setTextPrefilter("q.query")+`
	    AND EXISTS (SELECT 1 FROM pgvigil.activity_sample a WHERE a.instance_id = $1 AND a.query_hash = q.query_hash)`, id, lo, hi)
	if err != nil {
		return 0, err
	}
	type change struct {
		old, new    int64
		text        string
		first, last time.Time
	}
	var todo []change
	for rows.Next() {
		var c change
		if err := rows.Scan(&c.old, &c.text, &c.first, &c.last); err != nil {
			rows.Close()
			return 0, err
		}
		m, did := maskCoveredSettings(c.text)
		if !did {
			continue
		}
		c.text, c.new = m, textHash(m)
		todo = append(todo, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(todo) == 0 {
		return 0, nil
	}
	// set-based, as purge is: the pairs in a temporary table, then ONE insert of the masked texts, ONE update of this
	// instance's samples joined to the pairs and ONE anti-join delete of the old texts no sample of any instance points
	// at - never a scan of activity_sample per text (its one index is (instance_id, snapshot_at))
	olds, news, texts := make([]int64, len(todo)), make([]int64, len(todo)), make([]string, len(todo))
	firsts, lasts := make([]time.Time, len(todo)), make([]time.Time, len(todo))
	for i, c := range todo {
		olds[i], news[i], texts[i], firsts[i], lasts[i] = c.old, c.new, c.text, c.first, c.last
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`CREATE TEMP TABLE IF NOT EXISTS pgv_activity_pairs (old bigint PRIMARY KEY, new bigint NOT NULL, query text NOT NULL,
		    first_seen timestamptz NOT NULL, last_seen timestamptz NOT NULL)`, nil},
		{`TRUNCATE pgv_activity_pairs`, nil},
		{`INSERT INTO pgv_activity_pairs SELECT * FROM unnest($1::bigint[], $2::bigint[], $3::text[], $4::timestamptz[], $5::timestamptz[])`,
			[]any{olds, news, texts, firsts, lasts}},
		{`ANALYZE pgv_activity_pairs`, nil},
		{`INSERT INTO pgvigil.query_text (query_hash, first_seen, last_seen, query)
		  SELECT p.new, min(p.first_seen), max(p.last_seen), min(p.query) FROM pgv_activity_pairs p GROUP BY p.new
		  ON CONFLICT (query_hash) DO UPDATE SET first_seen = least(pgvigil.query_text.first_seen, EXCLUDED.first_seen),
		                                         last_seen = greatest(pgvigil.query_text.last_seen, EXCLUDED.last_seen)`, nil},
		{`UPDATE pgvigil.activity_sample a SET query_hash = p.new FROM pgv_activity_pairs p
		   WHERE a.instance_id = $1 AND a.query_hash = p.old`, []any{id}},
		{`DELETE FROM pgvigil.query_text q USING pgv_activity_pairs p
		   WHERE q.query_hash = p.old AND NOT EXISTS (SELECT 1 FROM pgvigil.activity_sample s WHERE s.query_hash = q.query_hash)`, nil},
		{`DROP TABLE pgv_activity_pairs`, nil},
	} {
		if _, err := db.Exec(ctx, q.sql, q.args...); err != nil {
			return 0, err
		}
	}
	return int64(len(todo)), nil
}
