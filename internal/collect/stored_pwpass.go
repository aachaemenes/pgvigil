package collect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/plans"
)

// pwPickWords are the words one of which every text the password mask changes holds (maskPasswords: PASSWORD or
// IDENTIFIED BY before a literal, a $n or a dollar quote, a password=, passfile=, sslkey=, sslpassword= or pwd= pair,
// libpq's scram_client_key and scram_server_key, a URL's '://', the bare PASSWORD after CREATE or ALTER and a role, a user or a group, and the T-SQL forms' words:
// secret, sp_addlogin, sp_password, sp_addlinkedsrvlogin, sp_addapprole, sp_setapprole, sp_approlepassword, passphrase,
// decryptbycert, decryptbyasymkey, decryptbykeyautoasymkey, decryptbykeyautocert, signbyasymkey, signbycert,
// certprivatekey, sp_change_users_login, sp_xp_cmdshell_proxy_account, the client tools sqlcmd, bcp and osql (a
// command line's -P), openrowset, opendatasource; pwdcompare and
// pwdencrypt are picked by pwd, sp_control_dbmasterkey_password by password; a key-taking call's name before its '(', a
// comment or the mark's '<' that its cut leaves - 'crypt' and the letters after it, hmac, signby - (pwKeyCallRE); and
// 'private key', a private key block's BEGIN line, which its mask keeps), in lower case, in the server's regular expression syntax. The mask's (?i) is Go's, which matches 's' to U+017F (long s) and 'k' to U+212A
// (the Kelvin sign); whether the server's ~* does so depends on the database's collation, so each such letter of a
// word is spelt with its partner. The constant holds the two partners as letters; every statement carries
// pwPickWordsSQL, where they are the server's regular expression escapes, so no byte outside ASCII enters it.
const pwPickWords = `(pa[sſ][sſ]word|identified|[sſ]cram_client_[k` + "K" + `]ey|[sſ]cram_[sſ]erver_[k` + "K" + `]ey|pa[sſ][sſ]file|[sſ][sſ]l[kK]ey|pwd|://|[sſ]ecret|[sſ]p_addlogin|[sſ]p_addlin[k` + "K" + `]ed[sſ]rvlogin|[sſ]p_addapprole|[sſ]p_[sſ]etapprole|pa[sſ][sſ]phra[sſ]e|decryptbycert|decryptbya[sſ]ym[k` + "K" + `]ey|decryptby[k` + "K" + `]eyautoa[sſ]ym[k` + "K" + `]ey|decryptby[k` + "K" + `]eyautocert|[sſ]ignbya[sſ]ym[k` + "K" + `]ey|[sſ]ignbycert|certprivate[k` + "K" + `]ey|[sſ]p_change_u[sſ]er[sſ]_login|[sſ]p_xp_cmd[sſ]hell_proxy_account|[sſ]qlcmd|bcp|o[sſ]ql|openrow[sſ]et|opendata[sſ]ource|` +
	`crypt[a-z_ſ` + "K" + `]*"?[ \t\n\r\f\v]*[(/<-]|hmac"?[ \t\n\r\f\v]*[(/<-]|[sſ]ignby|private [k` + "K" + `]ey)`

// pwPickWordsGo is pwPickWords in Go's syntax (TestPasswordPickIsASuperset reads the two as one).
const pwPickWordsGo = `(pa[s\x{17f}][s\x{17f}]word|identified|[s\x{17f}]cram_client_[k\x{212a}]ey|[s\x{17f}]cram_[s\x{17f}]erver_[k\x{212a}]ey|pa[s\x{17f}][s\x{17f}]file|[s\x{17f}][s\x{17f}]l[k\x{212a}]ey|pwd|://|[s\x{17f}]ecret|[s\x{17f}]p_addlogin|[s\x{17f}]p_addlin[k\x{212a}]ed[s\x{17f}]rvlogin|[s\x{17f}]p_addapprole|[s\x{17f}]p_[s\x{17f}]etapprole|pa[s\x{17f}][s\x{17f}]phra[s\x{17f}]e|decryptbycert|decryptbya[s\x{17f}]ym[k\x{212a}]ey|decryptby[k\x{212a}]eyautoa[s\x{17f}]ym[k\x{212a}]ey|decryptby[k\x{212a}]eyautocert|[s\x{17f}]ignbya[s\x{17f}]ym[k\x{212a}]ey|[s\x{17f}]ignbycert|certprivate[k\x{212a}]ey|[s\x{17f}]p_change_u[s\x{17f}]er[s\x{17f}]_login|[s\x{17f}]p_xp_cmd[s\x{17f}]hell_proxy_account|[s\x{17f}]qlcmd|bcp|o[s\x{17f}]ql|openrow[s\x{17f}]et|opendata[s\x{17f}]ource|` +
	`crypt[a-z_\x{17f}\x{212a}]*"?[ \t\n\r\f\v]*[(/<-]|hmac"?[ \t\n\r\f\v]*[(/<-]|[s\x{17f}]ignby|private [k\x{212a}]ey)`

// pwPickRE is pwPickSQL's Go twin, read over a text whose ASCII letters are lowered (asciiLower).
var pwPickRE = regexp.MustCompile(pwPickWordsGo)

// PasswordPick is the SQL test that picks the stored texts the password pass reads: a superset of the texts
// maskPasswords changes (TestPasswordPickIsASuperset); the Go function decides. It is a variable so the upgrade proof's
// oracle leg can read every row (a test that returns "true").
var PasswordPick = pwPickSQL

// pwPickWordsSQL is pwPickWords as a statement carries it: its two letters outside ASCII written as the server's
// regular expression escapes (regexEscape), so the statement holds ASCII bytes alone and reads in a database of any
// encoding; like every pattern of this package it is sent as sqlLit writes it, so it reads the same with
// standard_conforming_strings on or off.
var pwPickWordsSQL = strings.NewReplacer(string(rune(0x017f)), regexEscape(0x017f), string(rune(0x212a)), regexEscape(0x212a)).Replace(pwPickWords)

// pwPickSQL is pwPick as it ships.
func pwPickSQL(col string) string { return `(` + col + ` ~* ` + sqlLit(pwPickWordsSQL) + `)` }

// secretKeysOnly says the ranges read only the texts that name one of libpq's secrets (SecretKeysPass). migrate is one
// process and runs one pass at a time.
var secretKeysOnly bool

// secretKeysPick is SecretKeysPass's test: pwPickWords' own spelling of the three names, as the server's escapes.
func secretKeysPick(col string) string {
	sf, kelvin := regexEscape(0x017f), regexEscape(0x212a)
	return `(` + col + ` ~* ` + sqlLit(`([s`+sf+`]cram_(client|[s`+sf+`]erver)_[k`+kelvin+`]ey|oauth_client_[s`+sf+`]ecret)`) + `)`
}

// SecretKeysPass is PasswordPass over the texts that name libpq's SCRAM keys or its OAuth client's secret alone, for a
// store whose password pass an earlier release made. A second whole pass would judge again, by the rules for a store no
// release had masked, what that release left whole on purpose: a plan whose filter names a column password, a failed
// EXPLAIN ANALYZE's message.
func SecretKeysPass(ctx context.Context, db TxConn, id int, stats *RangeStats) (Rewritten, error) {
	pick := PasswordPick
	PasswordPick, secretKeysOnly = secretKeysPick, true
	defer func() { PasswordPick, secretKeysOnly = pick, false }()
	return PasswordPass(ctx, db, id, stats)
}

// pwPicked is pwPickSQL in Go, as the server can be relied on to read it: ~* matches an ASCII letter in either case;
// whether it matches a non-ASCII rune to an ASCII letter depends on the database's collation, so the twin assumes it
// does not.
func pwPicked(s string) bool { return pwPickRE.MatchString(asciiLower(s)) }

// asciiLower is s with its ASCII letters lowered and every other byte as it stands.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

// TxConn is a repository connection the stored text passes run their ranges on: a *pgx.Conn (each range a transaction
// of its own), or a transaction (each range then a savepoint inside it). Not a pool: the pg_cron rewrite makes its
// pairs table on the connection outside the ranges and reads it inside them, which needs one session throughout.
type TxConn interface {
	StoreDB
	Begin(ctx context.Context) (pgx.Tx, error)
}

// StoredRangeBlocks is the blocks of one partition of a table one transaction of a stored text pass reads.
var StoredRangeBlocks int64 = 1000

// PassStop is called, when set (a row's stop), after each range a pass commits, with the pass's name and the ranges it
// has committed; an error stops the pass there, as a stop of migrate between two ranges would.
var PassStop func(pass string, ranges int) error

// RangeStats is what one pass's ranges held: how many committed, the longest one's time, and the most locks and the
// most changed rows one range held before its commit (each changed row also holds its tuple lock until then).
type RangeStats struct {
	Ranges            int
	Longest           time.Duration
	MaxLocks, MaxRows int64
}

func (s RangeStats) String() string {
	return fmt.Sprintf("%d ranges, the longest %s, at most %d locks and %d changed rows in one", s.Ranges, s.Longest.Round(time.Millisecond), s.MaxLocks, s.MaxRows)
}

// rangeFn is one range's work in its transaction: rel is a leaf relation of the table, lo and hi the range's first
// tid and the first tid after it; it returns the rows it changed.
type rangeFn func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error)

// eachRange runs fn over every range of StoredRangeBlocks blocks of each leaf relation of pgvigil.table (a partitioned
// table's partitions, or the table itself), as the relation's size stood when the pass reached it, each range in its own
// transaction committed before the next: a row a range changes gets a new version in a later block or a freed one, read
// again by a later range and left as it is (the mask gives a masked text back unchanged), so a pass is never held
// open for its whole length and a stop between two ranges leaves every committed range done. Each range reads only its
// own blocks: from PostgreSQL 14 a TID range scan; on 13 the server reads the relation whole for each range.
func eachRange(ctx context.Context, db TxConn, pass, table string, st *RangeStats, fn rangeFn) (int64, error) {
	// a plain table is its own one leaf; pg_partition_tree lists a partitioned table's leaves and returns no row for a
	// table that is not partitioned
	rows, err := db.Query(ctx, `SELECT c.oid::regclass::text, pg_relation_size(c.oid) / current_setting('block_size')::bigint
	  FROM pg_class c WHERE c.oid = $1::regclass AND c.relkind = 'r'
	 UNION ALL
	SELECT p.relid::regclass::text, pg_relation_size(p.relid) / current_setting('block_size')::bigint
	  FROM pg_partition_tree($1::regclass) p JOIN pg_class c ON c.oid = p.relid
	 WHERE p.isleaf AND c.relkind = 'r' AND p.relid <> $1::regclass
	 ORDER BY 1`, "pgvigil."+table)
	if err != nil {
		return 0, err
	}
	type leaf struct {
		rel    string
		blocks int64
	}
	var ls []leaf
	for rows.Next() {
		var l leaf
		if err := rows.Scan(&l.rel, &l.blocks); err != nil {
			rows.Close()
			return 0, err
		}
		ls = append(ls, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	tid := func(b int64) string { return "(" + strconv.FormatInt(b, 10) + ",0)" }
	var total int64
	for _, l := range ls {
		for b := int64(0); b < l.blocks; b += StoredRangeBlocks {
			start := time.Now()
			tx, err := db.Begin(ctx)
			if err != nil {
				return total, err
			}
			n, err := fn(ctx, tx, l.rel, tid(b), tid(b+StoredRangeBlocks))
			var locks int64
			if err == nil {
				err = tx.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE pid = pg_backend_pid()`).Scan(&locks)
			}
			if err != nil {
				_ = tx.Rollback(ctx)
				return total, fmt.Errorf("%s, blocks %d to %d: %w", l.rel, b, b+StoredRangeBlocks-1, err)
			}
			if err := tx.Commit(ctx); err != nil {
				return total, err
			}
			total += n
			st.Ranges++
			st.Longest = max(st.Longest, time.Since(start))
			st.MaxLocks, st.MaxRows = max(st.MaxLocks, locks), max(st.MaxRows, n)
			if PassStop != nil {
				if err := PassStop(pass, st.Ranges); err != nil {
					return total, err
				}
			}
		}
	}
	return total, nil
}

// rangeCond is a range's condition on its relation's rows: the instance ($1) and the range's tids ($2, $3).
const rangeCond = `instance_id = $1 AND ctid >= $2::tid AND ctid < $3::tid`

// pwDefinition is the password mask on a stored definition: the one the schema read runs (maskDefinitionPasswords, and
// maskBody on a body's text), its body's hash kept as it stands (splitDefinition).
func pwDefinition(s string) string {
	head, suffix, rest := splitDefinition(s)
	return maskDefinitionPasswords(head) + suffix + maskBody(rest)
}

// pwTextRange masks the text columns cols of a place's rows (mask: maskPasswords on a statement place, whose stored
// text must equal the server copy's; maskPasswordsWhole where no server copy writes it; pwDefinition on a definition),
// each row through its own ctid inside the range's transaction.
func pwTextRange(id int, cols []string, where string, mask func(string) string) rangeFn {
	return func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		conds := make([]string, len(cols))
		for i, c := range cols {
			conds[i] = PasswordPick(c)
		}
		sel := `SELECT ctid::text, ` + strings.Join(cols, ", ") + ` FROM ` + rel + ` WHERE ` + rangeCond + ` AND (` + strings.Join(conds, " OR ") + `)`
		if where != "" {
			sel += ` AND ` + where
		}
		rows, err := tx.Query(ctx, sel, id, lo, hi)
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
				if m := mask(*v); m != *v {
					out[i], changed = m, true
				}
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
			if _, err := tx.Exec(ctx, `UPDATE `+rel+` SET `+strings.Join(sets, ", ")+` WHERE ctid = $1::tid`, append([]any{c.tid}, c.vals...)...); err != nil {
				return 0, err
			}
		}
		return int64(len(todo)), nil
	}
}

// pwLogEventsRange masks a stored log event's statement and detail as the collector masks them now (maskTextWhole's
// maskPasswordsWhole on each: the Go collector alone writes them, so no word-holding bound), and makes its key again from its stored columns (storedEventKey) in the same transaction, so
// no range commits a masked text under the key of its unmasked line.
func pwLogEventsRange(id int) rangeFn {
	return func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		rows, err := tx.Query(ctx, `SELECT ctid::text, kind, source, snapshot_at, pid, event_key, statement, detail FROM `+rel+`
		  WHERE `+rangeCond+` AND (`+PasswordPick("statement")+` OR `+PasswordPick("detail")+`)`, id, lo, hi)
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
			ns, nd, changed := stmt, det, false
			if stmt != nil {
				if m := maskPasswordsWhole(*stmt); m != *stmt {
					ns, changed = &m, true
				}
			}
			if det != nil {
				if m := maskPasswordsWhole(*det); m != *det {
					nd, changed = &m, true
				}
			}
			if changed {
				todo = append(todo, change{tid, storedEventKey(kind, source, at, pid, ns, nd), ns, nd})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		for _, c := range todo {
			if _, err := tx.Exec(ctx, `UPDATE `+rel+` SET statement = $2, detail = $3, event_key = $4 WHERE ctid = $1::tid`, c.tid, c.stmt, c.det, c.key); err != nil {
				return 0, err
			}
		}
		return int64(len(todo)), nil
	}
}

// withheldDetail is a stored attempt's detail: '<masked>' whole beside a statement or a detail the password pass picks,
// since the server's message can quote any literal of the statement and the stored statement may have lost, to an older
// release's mask, the words that would tell which. The door judges a new one word by word (AuditDetail).
func withheldDetail(stmt, detail string) string {
	if detail != "" && (pwPicked(stmt) || pwPicked(detail)) {
		return masked
	}
	return detail
}

// pwActionsLogRange masks a range of the stored EXPLAIN ANALYZE attempts' audit rows: the statement under
// maskPasswordsWhole (no server copy writes it) and the detail '<masked>' whole beside a statement or a detail the pick
// reads (withheldDetail); no other column is touched. A cancel's or a terminate's row holds no statement and is not read.
//
// withheldDetail judges the detail by the statement as typed; a stored statement
// written under query_text normalized or none no longer shows it - the attempt SELECT 'host=h password=' || 'x'::int
// stored as 'SELECT ? || ?::int' beside the message 'invalid input syntax for type integer: "x"' holds no pick word in either
// column. So a failed attempt's non-empty detail is '<masked>' whole where the stored statement shows a '?' placeholder
// or no text, or the instance's recorded query_text (instance_text_settings) is normalized or none.
// The cost, named in README: such a store loses an old failed attempt's message, and a
// statement under full that holds a '?' (a jsonb operator) loses its failed detail too.
func pwActionsLogRange(id int) rangeFn {
	return func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		blind := `(outcome = 'failed' AND coalesce(detail, '') <> '' AND (coalesce(statement, '') = '' OR strpos(statement, '?') > 0 OR
		  EXISTS (SELECT 1 FROM pgvigil.instance_text_settings s WHERE s.instance_id = $1 AND s.query_text IN ('normalized', 'none'))))`
		if secretKeysOnly {
			blind = `false` // an earlier release judged those messages
		}
		rows, err := tx.Query(ctx, `SELECT ctid::text, statement, detail, `+blind+` FROM `+rel+`
		  WHERE `+rangeCond+` AND action = 'explain_analyze' AND (`+PasswordPick("statement")+` OR `+PasswordPick("detail")+` OR `+blind+`)`, id, lo, hi)
		if err != nil {
			return 0, err
		}
		type change struct {
			tid       string
			stmt, det *string
		}
		var todo []change
		for rows.Next() {
			var tid string
			var stmt, det *string
			var unseen bool
			if err := rows.Scan(&tid, &stmt, &det, &unseen); err != nil {
				rows.Close()
				return 0, err
			}
			ns, nd, changed := stmt, det, false
			s := ""
			if stmt != nil {
				s = *stmt
				if m := maskPasswordsWhole(s); m != s {
					ns, changed = &m, true
				}
			}
			if det != nil {
				m := withheldDetail(s, *det)
				if unseen {
					m = "<masked>"
				}
				if m != *det {
					nd, changed = &m, true
				}
			}
			if changed {
				todo = append(todo, change{tid, ns, nd})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		for _, c := range todo {
			if _, err := tx.Exec(ctx, `UPDATE `+rel+` SET statement = $2, detail = $3 WHERE ctid = $1::tid`, c.tid, c.stmt, c.det); err != nil {
				return 0, err
			}
		}
		return int64(len(todo)), nil
	}
}

// pwStrings says whether the password mask (maskPasswordsWhole: no server copy writes a plan) changes a string
// anywhere inside v (a decoded JSON plan), its keys included; nothing is changed.
func pwStrings(v any) bool {
	switch x := v.(type) {
	case string:
		return maskPasswordsWhole(x) != x
	case map[string]any:
		for k, e := range x {
			if maskPasswordsWhole(k) != k || pwStrings(e) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if pwStrings(e) {
				return true
			}
		}
	}
	return false
}

// withholdStoredPlan is a stored plan under the password mask on the whole text (maskPasswordsWhole: no server copy
// writes a plan, and a cut would change a long text that holds no value): its query through it, and when the mask
// changes the query, the plan's text or any string of its JSON, the plan keeps no value - its text and its JSON keep
// only what plans.KeepOnly keeps (the Query Text through the same mask; a text, xml or yaml plan is the mark alone),
// never a pattern over the JSON's text (a password form masks to the text's end). A plan whose key is the digest gets
// it again. True when a column changed. The collector's own plans take maskPlanPasswords, which reads each literal; a
// plan stored by an older release may have been cut or masked by that release's rules, so here it is withheld whole.
func withholdStoredPlan(r *plans.Row) bool {
	touched := false
	if m := maskPasswordsWhole(r.Query); m != r.Query {
		r.Query, touched = m, true
	}
	touched = touched || maskPasswordsWhole(r.PlanText) != r.PlanText
	var doc any
	if len(r.Plan) > 0 {
		if err := json.Unmarshal(r.Plan, &doc); err == nil {
			touched = touched || pwStrings(doc)
		} else {
			touched = touched || maskPasswordsWhole(string(r.Plan)) != string(r.Plan)
		}
	}
	if !touched {
		return false
	}
	digest := digestShaped(r.PlanKey, string(r.Source))
	r.PlanText = withholdPlanTextBy(r.PlanText, maskPasswordsWhole)
	if len(r.Plan) > 0 {
		if doc == nil {
			r.Plan = nil
		} else if plans.KeepOnly(doc, maskedSetting, maskPasswordsWhole) {
			if b, err := json.Marshal(doc); err == nil {
				r.Plan = b
			} else {
				r.Plan = nil
			}
		}
	}
	if digest {
		r.PlanKey = plans.DigestKey(r.Source, r.Datname, r.Query, r.PlanText, r.CapturedAt)
	}
	return true
}

// pwPlansRange masks a range's stored plans (withholdStoredPlan); a plan whose new key another stored plan of the
// instance already holds is the same masked plan, and this row goes.
func pwPlansRange(id int) rangeFn { return plansRangeBy(id, withholdStoredPlan) }

// plansRangeBy is pwPlansRange with the mask given: true when it changed the row.
func plansRangeBy(id int, mask func(*plans.Row) bool) rangeFn {
	return func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		rows, err := tx.Query(ctx, `SELECT plan_id, source, coalesce(datname, ''), captured_at, plan_key, coalesce(query, ''), plan_text, plan::text,
		       coalesce(format, '')
		  FROM `+rel+` WHERE `+rangeCond+` AND (`+PasswordPick("query")+` OR `+PasswordPick("plan_text")+` OR `+PasswordPick("plan::text")+`)`, id, lo, hi)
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
			if !mask(&r) {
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
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pgvigil.plans WHERE instance_id = $1 AND plan_key = $2 AND plan_id <> $3)`,
				id, c.key, c.id).Scan(&taken); err != nil {
				return 0, err
			}
			if taken {
				if _, err := tx.Exec(ctx, `DELETE FROM pgvigil.plans WHERE plan_id = $1`, c.id); err != nil {
					return 0, err
				}
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE pgvigil.plans SET plan_key = $2, query = nullif($3, ''), plan_text = $4, plan = $5::jsonb WHERE plan_id = $1`,
				c.id, c.key, c.q, c.pt, c.plan); err != nil {
				return 0, err
			}
		}
		return int64(len(todo)), nil
	}
}

// pwSchemaObjectsRange masks a range's stored schema object definitions as the schema read masks them (pwDefinition) and
// makes the object's two hashes again as schemaFinish makes them, so the next read finds the row it would store and
// records no change (a definition the cap cut is hashed as stored: its next read records one).
func pwSchemaObjectsRange(id int) rangeFn {
	return func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		rows, err := tx.Query(ctx, `SELECT ctid::text, kind, definition, coalesce(owner, ''), coalesce(acl, '')
		  FROM `+rel+` WHERE `+rangeCond+` AND `+PasswordPick("definition"), id, lo, hi)
		if err != nil {
			return 0, err
		}
		type change struct{ tid, def, hash, dhash string }
		var todo []change
		for rows.Next() {
			var tid, kind, def, owner, acl string
			if err := rows.Scan(&tid, &kind, &def, &owner, &acl); err != nil {
				rows.Close()
				return 0, err
			}
			m := pwDefinition(def)
			if m == def {
				continue
			}
			h, dh := storedDefinitionHashes(kind, m, owner, acl)
			todo = append(todo, change{tid, m, h, dh})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		for _, c := range todo {
			if _, err := tx.Exec(ctx, `UPDATE `+rel+` SET definition = $2, hash = $3, def_hash = $4 WHERE ctid = $1::tid`, c.tid, c.def, c.hash, c.dhash); err != nil {
				return 0, err
			}
		}
		return int64(len(todo)), nil
	}
}

// pwMaskJSON is v (a decoded JSON value) with maskPasswordsWhole on every string inside it (a custom check's rows: no
// server copy writes them), an object's keys included - the road pwStrings reads, here writing - and whether a string
// changed; a number, a boolean and a null stand as they are.
// An object's keys are read in their sorted order, so two keys the mask makes one keep the value of the key sorted
// last, the same on every run.
func pwMaskJSON(v any) (any, bool) {
	switch x := v.(type) {
	case string:
		m := maskPasswordsWhole(x)
		return m, m != x
	case []any:
		changed := false
		for i, e := range x {
			m, c := pwMaskJSON(e)
			x[i], changed = m, changed || c
		}
		return x, changed
	case map[string]any:
		out := make(map[string]any, len(x))
		changed := false
		for _, k := range slices.Sorted(maps.Keys(x)) {
			m, c := pwMaskJSON(x[k])
			mk := maskPasswordsWhole(k)
			out[mk], changed = m, changed || c || mk != k
		}
		return out, changed
	}
	return v, false
}

// pwCustomRowsRange masks a range's kept custom check rows (custom_results.rows): the cells a monitored server returned
// to a check, each string cell masked by the collector of its day as it stored it (cellOf), so a row an older mask
// kept can hold a password the mask reads now. Every string of the JSON goes through maskPasswords (pwMaskJSON), each
// number, boolean and null stays. The pick reads the JSON's text, where a pick word stands as in the string itself (the
// text escapes a quote, a backslash and a control character, never a letter, ':' or '/').
func pwCustomRowsRange(id int) rangeFn {
	return func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		rows, err := tx.Query(ctx, `SELECT ctid::text, rows::text FROM `+rel+` WHERE `+rangeCond+` AND `+PasswordPick("rows::text"), id, lo, hi)
		if err != nil {
			return 0, err
		}
		type change struct{ tid, doc string }
		var todo []change
		for rows.Next() {
			var tid string
			var doc *string
			if err := rows.Scan(&tid, &doc); err != nil {
				rows.Close()
				return 0, err
			}
			if doc == nil {
				continue // a result that kept no rows (a pick that reads every row reads it too)
			}
			d := json.NewDecoder(strings.NewReader(*doc))
			d.UseNumber() // a number is written back as the stored text holds it
			var v any
			if err := d.Decode(&v); err != nil {
				rows.Close()
				return 0, fmt.Errorf("the kept rows at %s: %w", tid, err)
			}
			m, changed := pwMaskJSON(v)
			if !changed {
				continue
			}
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(m); err != nil {
				rows.Close()
				return 0, fmt.Errorf("the kept rows at %s: %w", tid, err)
			}
			todo = append(todo, change{tid, b.String()})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		for _, c := range todo {
			if _, err := tx.Exec(ctx, `UPDATE `+rel+` SET rows = $2::jsonb WHERE ctid = $1::tid`, c.tid, c.doc); err != nil {
				return 0, err
			}
		}
		return int64(len(todo)), nil
	}
}

// pwActivityRange masks a range of the activity texts (query_text holds every instance's, under the text's hash) that
// this instance's samples point at: the masked text gets its own row under the hash the collector now makes for it
// (textHash), this instance's samples point at it, and the old row goes when no sample of any instance points at it any
// more - in the range's transaction, set-based as rewriteActivityText is.
func pwActivityRange(id int) rangeFn {
	return func(ctx context.Context, tx pgx.Tx, rel, lo, hi string) (int64, error) {
		rows, err := tx.Query(ctx, `SELECT q.query_hash, q.query, q.first_seen, q.last_seen FROM `+rel+` q
		  WHERE q.ctid >= $2::tid AND q.ctid < $3::tid AND `+PasswordPick("q.query")+`
		    AND EXISTS (SELECT 1 FROM pgvigil.activity_sample a WHERE a.instance_id = $1 AND a.query_hash = q.query_hash)`, id, lo, hi)
		if err != nil {
			return 0, err
		}
		var olds, news []int64
		var texts []string
		var firsts, lasts []time.Time
		for rows.Next() {
			var old int64
			var text string
			var first, last time.Time
			if err := rows.Scan(&old, &text, &first, &last); err != nil {
				rows.Close()
				return 0, err
			}
			m := maskPasswords(text)
			if m == text {
				continue
			}
			olds, news, texts, firsts, lasts = append(olds, old), append(news, textHash(m)), append(texts, m), append(firsts, first), append(lasts, last)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		if len(olds) == 0 {
			return 0, nil
		}
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`CREATE TEMP TABLE IF NOT EXISTS pgv_pw_activity_pairs (old bigint PRIMARY KEY, new bigint NOT NULL, query text NOT NULL,
			    first_seen timestamptz NOT NULL, last_seen timestamptz NOT NULL)`, nil},
			{`TRUNCATE pgv_pw_activity_pairs`, nil},
			{`INSERT INTO pgv_pw_activity_pairs SELECT * FROM unnest($1::bigint[], $2::bigint[], $3::text[], $4::timestamptz[], $5::timestamptz[])`,
				[]any{olds, news, texts, firsts, lasts}},
			{`INSERT INTO pgvigil.query_text (query_hash, first_seen, last_seen, query)
			  SELECT p.new, min(p.first_seen), max(p.last_seen), min(p.query) FROM pgv_pw_activity_pairs p GROUP BY p.new
			  ON CONFLICT (query_hash) DO UPDATE SET first_seen = least(pgvigil.query_text.first_seen, EXCLUDED.first_seen),
			                                         last_seen = greatest(pgvigil.query_text.last_seen, EXCLUDED.last_seen)`, nil},
			{`UPDATE pgvigil.activity_sample a SET query_hash = p.new FROM pgv_pw_activity_pairs p
			   WHERE a.instance_id = $1 AND a.query_hash = p.old`, []any{id}},
			{`DELETE FROM pgvigil.query_text q USING pgv_pw_activity_pairs p
			   WHERE q.query_hash = p.old AND NOT EXISTS (SELECT 1 FROM pgvigil.activity_sample s WHERE s.query_hash = q.query_hash)`, nil},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				return 0, err
			}
		}
		return int64(len(olds)), nil
	}
}

// PasswordPassColumns is every stored text column the password pass reads, as 'table.column' (a census row and the
// upgrade note read it).
func PasswordPassColumns() []string {
	var out []string
	for _, p := range settingTextPlaces {
		for _, c := range p.cols {
			out = append(out, p.table+"."+c)
		}
	}
	for _, p := range indexTextPlaces {
		for _, c := range p.cols {
			out = append(out, p.table+"."+c)
		}
	}
	return append(out, "actions_log.detail", "log_events.statement", "log_events.detail", "plans.query", "plans.plan_text", "plans.plan",
		"schema_objects.definition", "query_text.query", "custom_results.rows")
}

// indexTextPlaces are the stored definitions of indexes, masked as the read masks them (maskIndexTexts).
var indexTextPlaces = []struct {
	table string
	cols  []string
	mask  func(string) string
}{
	{"index_inventory", []string{"index_def", "columns"}, maskDefinitionPasswords},
	{"index_state", []string{"index_def", "covered_by_def"}, maskDefinitionPasswords},
	{"index_state", []string{"undo_sql"}, maskUndoScript},
}

// DefinitionPass is the password pass over the stored definitions alone - the schema's objects and their changes, the
// indexes - for a store whose password pass v0.3.2 ran: that release's schema read stored a definition's password again
// after it. It needs none of the instance's settings, so migrate runs it for every instance, one no file names too.
func DefinitionPass(ctx context.Context, db TxConn, id int, stats *RangeStats) (int64, error) {
	if stats == nil {
		stats = &RangeStats{}
	}
	places := []struct {
		table string
		fn    rangeFn
	}{{"schema_changes", pwTextRange(id, []string{"before", "after"}, "", pwDefinition)}, {"schema_objects", pwSchemaObjectsRange(id)}}
	for _, p := range indexTextPlaces {
		places = append(places, struct {
			table string
			fn    rangeFn
		}{p.table, pwTextRange(id, p.cols, "", p.mask)})
	}
	var total int64
	for _, p := range places {
		n, err := eachRange(ctx, db, "definitions", p.table, stats, p.fn)
		if err != nil {
			return total, fmt.Errorf("the definitions' pass (%s): %w", p.table, err)
		}
		total += n
	}
	return total, nil
}

// PasswordPass is migrate's password pass over what the repository already holds of one instance (from v0.3.2): every
// stored text place the collector now writes through the password mask - the places the settings pass
// reads (settingTextPlaces: the statements' and the monitor's text, a vacuum's query, the schema read's changes and DDL
// log, Performance Insights' text, every scheduler's jobs and runs; the actions log in its own range, an EXPLAIN ANALYZE
// attempt's statement and detail, pwActionsLogRange), the log events (each key made
// again in its range's transaction), the plans (maskPlanPasswords), the schema objects' definitions (their hashes made again),
// the activity text and a custom check's kept rows (every string of their JSON, counted under OtherText) - in ranges of
// blocks, one transaction a range (eachRange). It runs before the settings pass,
// at a migrate whose record of the instance is absent or says the pass has not finished (instance_text_settings'
// passwords_masked); a stop leaves the committed ranges masked and the next migrate reads it all again, changing only
// what is left. stats, when not nil, gets each place's ranges.
func PasswordPass(ctx context.Context, db TxConn, id int, stats *RangeStats) (Rewritten, error) {
	var w Rewritten
	if stats == nil {
		stats = &RangeStats{}
	}
	for _, p := range settingTextPlaces {
		if p.table == "actions_log" || p.table == "schema_changes" {
			continue // the actions log's own range is below: its statement and detail together; the changes' is DefinitionPass
		}
		mask := maskPasswords    // a statement place: the stored text must equal the server copy's at collection
		if p.table == "pi_sql" { // no server copy writes it: a cut would change a long text that holds no value
			mask = maskPasswordsWhole
		}
		n, err := eachRange(ctx, db, "password", p.table, stats, pwTextRange(id, p.cols, p.where, mask))
		if err != nil {
			return w, fmt.Errorf("the password pass (%s): %w", p.table, err)
		}
		*p.n(&w) += n
	}
	for _, f := range []struct {
		table string
		fn    rangeFn
		n     *int64
	}{
		{"actions_log", pwActionsLogRange(id), &w.OtherText},
		{"log_events", pwLogEventsRange(id), &w.LogEvents},
		{"plans", pwPlansRange(id), &w.Plans},
		{"query_text", pwActivityRange(id), &w.ActivityText},
		{"custom_results", pwCustomRowsRange(id), &w.OtherText},
	} {
		n, err := eachRange(ctx, db, "password", f.table, stats, f.fn)
		if err != nil {
			return w, fmt.Errorf("the password pass (%s): %w", f.table, err)
		}
		*f.n += n
	}
	n, err := DefinitionPass(ctx, db, id, stats)
	w.Schema += n
	return w, err
}
