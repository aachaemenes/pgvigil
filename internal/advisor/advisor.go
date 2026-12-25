// Package advisor is pgvigil's index advisor, a tool run on demand (never on a schedule): on one database of a
// monitored server where pg_qualstats (Ronan Dunklau and the PoWA team, PostgreSQL licence) and HypoPG (PostgreSQL
// licence) are installed, it asks pg_qualstats_index_advisor() which indexes the predicates it sampled would want,
// then tests each one in the planner as a HYPOTHETICAL index: hypopg_create_index() adds it to this session's planner
// only (nothing is written to the catalog or to disk), the statements that would use it are EXPLAINed (planned, not
// executed: a STABLE or IMMUTABLE function the planner folds does run while planning, in this read-only session) before
// and after, and the cost difference is the gain shown. The session ends with hypopg_reset().
// The advisor never runs a CREATE INDEX: a suggestion is text for a person to review and run.
//
// It connects with the instance's monitoring login, read only, under a statement timeout. EXPLAIN needs SELECT on the
// tables a statement reads, which pg_monitor does not give: a statement whose table the login cannot read is listed
// with that reason (the client DBA's opt-in is pg_read_all_data or a grant on the tables).
package advisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/secrets"
)

// Options bound one run.
type Options struct {
	MinFilter      int           // pg_qualstats_index_advisor's min_filter: rows a predicate must filter on average (1000)
	MinSelectivity int           // its min_selectivity: the share of rows filtered, in % (30)
	MaxIndexes     int           // suggestions tested (10)
	MaxQueries     int           // statements tested per suggestion (5)
	Timeout        time.Duration // statement_timeout of the session (10 s)
}

func (o Options) withDefaults() Options {
	if o.MinFilter <= 0 {
		o.MinFilter = 1000
	}
	if o.MinSelectivity <= 0 {
		o.MinSelectivity = 30
	}
	if o.MaxIndexes <= 0 {
		o.MaxIndexes = 10
	}
	if o.MaxQueries <= 0 {
		o.MaxQueries = 5
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	return o
}

// Query is one statement tested against a suggestion.
type Query struct {
	QueryID    int64    `json:"queryid"`
	Query      string   `json:"query,omitempty"`
	CostBefore *float64 `json:"cost_before,omitempty"`
	CostAfter  *float64 `json:"cost_after,omitempty"`
	Gain       *float64 `json:"gain_pct,omitempty"` // (before - after) / before, in %
	Used       bool     `json:"uses_index"`         // the plan with the hypothetical index reads it
	Note       string   `json:"note,omitempty"`     // why it was not tested, or what failed
}

// Suggestion is one index pg_qualstats proposed and how the planner took it.
type Suggestion struct {
	DDL       string   `json:"ddl"`
	Hypo      string   `json:"hypothetical_index,omitempty"` // HypoPG's name for it in this session
	SizeBytes *int64   `json:"estimated_bytes,omitempty"`
	Gain      *float64 `json:"best_gain_pct,omitempty"`
	Queries   []Query  `json:"queries"`
	Note      string   `json:"note,omitempty"`
}

// Report is one run's result.
type Report struct {
	Database    string            `json:"database"`
	At          time.Time         `json:"at"`
	Skipped     string            `json:"skipped,omitempty"` // the run could not happen here, and why
	Suggestions []Suggestion      `json:"suggestions"`
	Unoptimised []json.RawMessage `json:"unoptimised"` // predicates pg_qualstats saw that no index would serve
	Note        string            `json:"note"`
	Cut         string            `json:"cut,omitempty"` // the run stopped early, and where
}

// sizeNotRead opens a suggestion's note when hypopg did not answer its estimated size.
const sizeNotRead = "the estimated size was not read: "

// note is the line every report carries.
const note = "hypothetical indexes in the planner only (HypoPG); statements planned with EXPLAIN, not executed (functions the planner folds while planning do run, in a read-only session); no index was created"

// Run connects to database (empty = the DSN's own) with dsn and runs the advisor; sec is the login's password_secret
// (task B24e; nil = none), set on the parsed config.
func Run(ctx context.Context, dsn string, sec *secrets.Ref, database string, o Options) (Report, error) {
	o = o.withDefaults()
	rep := Report{At: time.Now().UTC(), Suggestions: []Suggestion{}, Unoptimised: []json.RawMessage{}, Note: note}
	cfg, err := connConfig(dsn, database, o)
	if err != nil {
		return rep, err
	}
	if err := secrets.FillPG(ctx, cfg, dsn, sec); err != nil {
		return rep, err
	}
	conn, err := pgdsn.Connect(ctx, cfg)
	if err != nil {
		return rep, fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return runOn(ctx, conn, rep, o)
}

// connConfig is the advisor's connection: the monitoring dsn, the database named (empty = the dsn's own) and the
// run's own session settings.
func connConfig(dsn, database string, o Options) (*pgx.ConnConfig, error) {
	cfg, err := pgdsn.Parse(dsn, "the monitoring dsn")
	if err != nil {
		return nil, err
	}
	if database != "" {
		cfg.Database = database
	}
	cfg.ConnectTimeout = 10 * time.Second
	// statements are described and run as the unnamed statement, never prepared under a name: a named prepared
	// statement is the server session's and outlives the run's transaction, so through a transaction pooler it would
	// stay on the server connection the next client gets (pgx v5.12.0 conn.go L546-571: CacheStatement prepares under
	// stmtcache.StatementName, CacheDescribe under "")
	cfg.DefaultQueryExecMode = pgx.QueryExecModeCacheDescribe
	rp := cfg.RuntimeParams
	rp["application_name"] = "pgvigil-advisor"
	rp["default_transaction_read_only"] = "on"
	rp["statement_timeout"] = fmt.Sprint(o.Timeout.Milliseconds())
	rp["lock_timeout"] = "1000"
	return cfg, nil
}

// testHooks are nil in the product. A live test sets them to act at three points of a run - after the index
// advisor's answer is read and before the first suggestion is tested, right after a suggestion's hypothetical index is
// made, and after each suggestion - each given the run's own transaction; an error ends the run there, as a failed
// read of the run's own path does. skipQualstatsRead (false in the product) lets a live test reach pg_qualstats' two
// calls past the read of functions that are not pg_qualstats' own, so the calls' casts are shown alone;
// skipHypopgRead (false in the product) does the same for hypopg's four calls. Only this package's _test.go files set
// them (TestHooksSetOnlyByTestFiles reads every other file of the package for that).
var testHooks struct {
	afterAdvisor, afterCreate, afterSuggestion func(pgx.Tx) error
	skipQualstatsRead, skipHypopgRead          bool
}

// runOn is one run on conn (o with its defaults).
func runOn(ctx context.Context, conn *pgx.Conn, rep Report, o Options) (Report, error) {
	// The whole run is ONE read-only transaction: the advisor's own reads run under pgdsn.InstancePath set for that
	// transaction alone, each application statement it plans under the login's own path set in a savepoint of it
	// (costUnder), and the transaction is rolled back at the end - nothing of the run outlives it, so through a
	// transaction pooler the server connection goes back to the pool with none of the advisor's settings, and its
	// hypothetical indexes stay on the one backend that holds the transaction.
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return rep, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	login, err := pgdsn.PinLocal(ctx, tx)
	if err != nil {
		return rep, err
	}
	// the run's first savepoint, after the path is pinned: the reset of the hypothetical indexes rolls back to it
	// first, so it runs even where a failed statement left the transaction aborted (hypopg's entries are the
	// backend's, not the transaction's: through a transaction pooler the next client of that server connection would
	// plan with any the run left)
	if _, err := tx.Exec(ctx, `SAVEPOINT pgvigil_run`); err != nil {
		return rep, fmt.Errorf("the run's savepoint: %w", err)
	}
	return run(ctx, tx, rep, o, login)
}

// inSave runs f in a savepoint of tx: a failure rolls back to it, so a read that fails leaves the run's one
// transaction usable for the rest (as each read of its own transaction did); a success releases it, and a release
// that fails is rolled back to as well. The savepoint is taken by name here rather than by pgx's own nested
// transaction, whose Commit marks itself closed even when its RELEASE failed, so that its Rollback then sends nothing
// (pgx v5.12.0 tx.go L345-366). Calls of inSave nest properly, so one name serves: a rollback or a release names the
// newest savepoint of that name.
func inSave(ctx context.Context, tx pgx.Tx, f func(pgx.Tx) error) error {
	if _, err := tx.Exec(ctx, `SAVEPOINT pgvigil_step`); err != nil {
		return err
	}
	back := func() {
		c := context.WithoutCancel(ctx)
		if _, err := tx.Exec(c, `ROLLBACK TO SAVEPOINT pgvigil_step`); err == nil {
			_, _ = tx.Exec(c, `RELEASE SAVEPOINT pgvigil_step`)
		}
	}
	if err := f(tx); err != nil {
		back()
		return err
	}
	if _, err := tx.Exec(ctx, `RELEASE SAVEPOINT pgvigil_step`); err != nil {
		back()
		return err
	}
	return nil
}

// inSaveUndone runs f in a savepoint of tx and always rolls back to it, whatever f did: f's own error first, then
// the rollback's (a rollback that fails leaves the transaction's state not known).
func inSaveUndone(ctx context.Context, tx pgx.Tx, f func(pgx.Tx) error) (ferr, rerr error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("the savepoint before hypopg_create_index: %w", err)
	}
	ferr = f(sp)
	if err := sp.Rollback(context.WithoutCancel(ctx)); err != nil {
		return ferr, fmt.Errorf("roll back to the savepoint after hypopg_create_index: %w", err)
	}
	return ferr, nil
}

type extInfo struct {
	qualstats, hypopg, pgss string // schema of each, "" = absent
	version                 int
	login                   string // the login's own search_path, which an application statement is planned under
	// other is every function named as one of the four of hypopg's the advisor calls (hypopg, hypopg_create_index,
	// hypopg_relation_size, hypopg_reset) that stands in hypopg's schema and is not hypopg's own (no pg_depend row of
	// kind 'e' on hypopg's extension), joined by ', ' in name order, "" = none: a role that may CREATE in that schema
	// can stand an overload whose extra parameter has a default, and a call by name then fails as ambiguous ('is not
	// unique'). Every name is read, so the skip names each one a DBA has to drop.
	other string
}

// foreignWords is a skip's words where an extension's schema holds functions named as its own that are not its own:
// names is every such name (joined by ', '), owner the extension's possessive ("hypopg's").
func foreignWords(names, owner, schema string) string {
	if strings.Contains(names, ", ") {
		return fmt.Sprintf("functions %s that are not %s stand in its schema %s; pgvigil calls none of them", names, owner, schema)
	}
	return fmt.Sprintf("a function %s that is not %s stands in its schema %s; pgvigil calls none of them", names, owner, schema)
}

func readExt(ctx context.Context, tx pgx.Tx) (extInfo, error) {
	var e extInfo
	var db string
	err := tx.QueryRow(ctx, `
SELECT current_database()::text, current_setting('server_version_num')::int,
       coalesce((SELECT n.nspname::text FROM pg_extension x JOIN pg_namespace n ON n.oid = x.extnamespace WHERE x.extname = 'pg_qualstats'), ''),
       coalesce((SELECT n.nspname::text FROM pg_extension x JOIN pg_namespace n ON n.oid = x.extnamespace WHERE x.extname = 'hypopg'), ''),
       coalesce((SELECT n.nspname::text FROM pg_extension x JOIN pg_namespace n ON n.oid = x.extnamespace WHERE x.extname = 'pg_stat_statements'), ''),
       coalesce((SELECT pg_catalog.string_agg(DISTINCT p.proname::text COLLATE "C", ', ' ORDER BY p.proname::text COLLATE "C")
                  FROM pg_catalog.pg_extension x JOIN pg_catalog.pg_proc p ON p.pronamespace = x.extnamespace
                  WHERE x.extname = 'hypopg' AND p.proname IN ('hypopg', 'hypopg_create_index', 'hypopg_relation_size', 'hypopg_reset')
                    AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
                                     WHERE d.classid = 'pg_catalog.pg_proc'::pg_catalog.regclass AND d.objid = p.oid
                                       AND d.refclassid = 'pg_catalog.pg_extension'::pg_catalog.regclass
                                       AND d.refobjid = x.oid AND d.deptype = 'e')), '')`).
		Scan(&db, &e.version, &e.qualstats, &e.hypopg, &e.pgss, &e.other)
	return e, err
}

// costedAfterNote is said in the note of a suggestion costed after a failed hypopg_reset of the run.
const costedAfterNote = "costed while a hypothetical index an earlier suggestion's test left stood (hypopg_reset failed): its costs and gain may count it"

// leftStanding says what becomes of the hypothetical indexes a run could not remove at its end.
const leftStanding = "they stand in the server's session until it ends - this run's connection closes now, which ends it on a direct connection; through a connection pooler that keeps the session open, a later client's plans there may count them"

// closedWords says what became of the hypothetical indexes standing when the run's connection closed before its end
// (a cut-off run's cancelled statement can close it): no reset could be sent.
const closedWords = "the run's connection closed before its end, so its hypothetical indexes could not be removed: on a direct connection they ended with its session; through a connection pooler, whether the server's session ended too is not read by pgvigil"

// ddlSep joins the statements a note names, apart from the '; ' that joins the note's clauses.
const ddlSep = " | "

// resetWords is the run's note on its failed hypopg_resets: the suggestions whose reset failed (their DDL, in the
// run's order), the first failure's error, and the suggestions costed after the first failure, whose costs and gain
// may count an index it left standing. "" = no reset failed.
func resetWords(fails []string, first string, after []string) string {
	if len(fails) == 0 {
		return ""
	}
	w := "hypopg_reset failed after testing " + strings.Join(fails, ddlSep)
	if len(fails) == 1 {
		w += " (" + first + ")"
	} else {
		w += " (the first time: " + first + ")"
	}
	switch len(after) {
	case 0:
		return w + ": no suggestion was costed after it"
	case 1:
		return w + ": " + after[0] + " was then costed while a hypothetical index it left stood, so its costs and gain may count that index"
	default:
		return w + ": " + strings.Join(after, ddlSep) + " were then costed while hypothetical indexes it left stood, so their costs and gains may count them"
	}
}

func run(ctx context.Context, tx pgx.Tx, in Report, o Options, login string) (rep Report, err error) {
	rep = in
	if err := tx.QueryRow(ctx, `SELECT current_database()::text`).Scan(&rep.Database); err != nil {
		return rep, err
	}
	e, err := readExt(ctx, tx)
	if err != nil {
		return rep, fmt.Errorf("extensions: %w", err)
	}
	e.login = login
	switch {
	case e.qualstats == "" && e.hypopg == "":
		rep.Skipped = "neither pg_qualstats nor hypopg is installed in database " + rep.Database
		return rep, nil
	case e.qualstats == "":
		rep.Skipped = "pg_qualstats is not installed in database " + rep.Database + " (it proposes the indexes)"
		return rep, nil
	case e.hypopg == "":
		rep.Skipped = "hypopg is not installed in database " + rep.Database + " (it tests them in the planner)"
		return rep, nil
	case e.other != "" && !testHooks.skipHypopgRead:
		// read before any call of the run: none of hypopg's functions is called, so none can resolve to it
		rep.Skipped = foreignWords(e.other, "hypopg's", e.hypopg)
		return rep, nil
	}
	var raw []byte
	// every function named as one of the two of pg_qualstats' the advisor calls (pg_qualstats_example_query,
	// pg_qualstats_index_advisor), or as one of the four pg_qualstats_index_advisor's own body calls in its schema
	// (pg_qualstats(), pg_qualstats_deparse_qual, pg_qualstats_get_idx_col, pg_qualstats_get_qualnode_rel:
	// pg_qualstats--2.1.4.sql L485, L496, L532, L654, L670, L678), that stands in pg_qualstats' schema and is not
	// pg_qualstats' own (no pg_depend row of kind 'e' on pg_qualstats' extension), read once a run beside the read of
	// the extensions. A role that may CREATE there can stand one whose parameter takes double precision (the numeric
	// category's preferred type), and a call with an untyped value resolves to it and runs it as the monitoring login
	// (one taking text is resolved to as well, and the driver then refuses to send the integer: a failure, not a run) -
	// so none is called; the calls' values are cast besides, so pg_qualstats' own forms are exact matches. The body's
	// calls pass typed values, so a plant beside them can only make a call ambiguous ('is not unique') - the run then
	// says why in its own words, never in the server's error. Every such name is read, so the skip names each one a DBA
	// has to drop.
	var qother string
	if err := tx.QueryRow(ctx, `SELECT coalesce((SELECT pg_catalog.string_agg(DISTINCT p.proname::text COLLATE "C", ', ' ORDER BY p.proname::text COLLATE "C")
         FROM pg_catalog.pg_extension x
         JOIN pg_catalog.pg_proc p ON p.pronamespace = x.extnamespace
        WHERE x.extname = 'pg_qualstats'
          AND p.proname IN ('pg_qualstats_example_query', 'pg_qualstats_index_advisor',
                            'pg_qualstats', 'pg_qualstats_deparse_qual', 'pg_qualstats_get_idx_col', 'pg_qualstats_get_qualnode_rel')
          AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
                           WHERE d.classid = 'pg_catalog.pg_proc'::pg_catalog.regclass AND d.objid = p.oid
                             AND d.refclassid = 'pg_catalog.pg_extension'::pg_catalog.regclass
                             AND d.refobjid = x.oid AND d.deptype = 'e')), '')`).Scan(&qother); err != nil {
		return rep, fmt.Errorf("extensions: %w", err)
	}
	if qother != "" && !testHooks.skipQualstatsRead {
		rep.Skipped = foreignWords(qother, "pg_qualstats'", e.qualstats)
		return rep, nil
	}
	// pg_qualstats' version and whether it owns the type adv_quals, read before any call: older than 2.1, or updated
	// from 2.0, the run is refused (qualstats_version.go)
	var qv string
	var advType bool
	if err := tx.QueryRow(ctx, `SELECT x.extversion,
       EXISTS (SELECT 1 FROM pg_catalog.pg_depend d
                 JOIN pg_catalog.pg_type t ON t.oid = d.objid
                WHERE d.classid = 'pg_catalog.pg_type'::pg_catalog.regclass
                  AND d.refclassid = 'pg_catalog.pg_extension'::pg_catalog.regclass
                  AND d.refobjid = x.oid AND d.deptype = 'e' AND t.typname = 'adv_quals')
  FROM pg_catalog.pg_extension x WHERE x.extname = 'pg_qualstats'`).Scan(&qv, &advType); err != nil {
		return rep, fmt.Errorf("pg_qualstats' version: %w", err)
	}
	if w := qualstatsRefusal(qv, advType); w != "" {
		rep.Skipped = w
		return rep, nil
	}
	if err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT %s.pg_qualstats_index_advisor(min_filter => $1::int, min_selectivity => $2::int)::text`, ident(e.qualstats)),
		o.MinFilter, o.MinSelectivity).Scan(&raw); err != nil {
		return rep, fmt.Errorf("pg_qualstats_index_advisor: %w", err)
	}
	var adv struct {
		Indexes []struct {
			DDL      string  `json:"ddl"`
			QueryIDs []int64 `json:"queryids"`
		} `json:"indexes"`
		Unoptimised []json.RawMessage `json:"unoptimised"`
	}
	if err := json.Unmarshal(raw, &adv); err != nil {
		return rep, fmt.Errorf("pg_qualstats_index_advisor answer: %w", err)
	}
	if adv.Unoptimised != nil {
		rep.Unoptimised = adv.Unoptimised
	}
	if h := testHooks.afterAdvisor; h != nil {
		if err := h(tx); err != nil {
			return rep, err
		}
	}
	// the run's failed hypopg_resets (a hypopg_reset another role made in hypopg's schema after the run's read makes
	// each one fail as not unique): the suggestions whose reset failed, the first failure, and the suggestions costed
	// after it - each said, never swallowed
	var resetFails, costedAfter []string
	var resetFirst string
	// standing: a hypothetical index of the run may stand now - one was made and no hypopg_reset has passed since (a
	// reset that passes removes every one of the session's)
	standing := false
	// whatever happens below, the run's hypothetical indexes are reset before its transaction ends: the rollback to the
	// run's first savepoint (runOn) comes first, so an aborted transaction still takes the reset. A reset that fails, or
	// a rollback that fails before it, is said in the run's note (and in its error, if it ends in one) with what it
	// leaves - only while an index of the run stands: with none standing there is nothing left to say of - as is every
	// failed reset of the run's suggestions. A connection that has closed is said as closed: no reset could be sent.
	defer func() {
		c := context.WithoutCancel(ctx)
		var end string
		var endErr error
		if _, endErr = tx.Exec(c, `ROLLBACK TO SAVEPOINT pgvigil_run`); endErr != nil {
			end = fmt.Sprintf("the run's hypothetical indexes were not removed at its end (the rollback to its first savepoint failed: %v; hypopg_reset was not called)", endErr)
		} else if _, endErr = tx.Exec(c, fmt.Sprintf(`SELECT %s.hypopg_reset()`, ident(e.hypopg))); endErr != nil {
			end = fmt.Sprintf("the run's hypothetical indexes were not removed at its end (hypopg_reset: %v)", endErr)
		}
		switch {
		case end == "" || !standing:
			end = ""
		case tx.Conn().IsClosed():
			end = fmt.Sprintf("%s (%v)", closedWords, endErr)
		default:
			end += ": " + leftStanding
		}
		var words []string
		for _, w := range []string{resetWords(resetFails, resetFirst, costedAfter), end} {
			if w != "" {
				words = append(words, w)
			}
		}
		if len(words) == 0 {
			return
		}
		said := strings.Join(words, "; ")
		rep.Note += "; " + said
		if err != nil {
			err = fmt.Errorf("%w; %s", err, said)
		}
	}()
	for i, ix := range adv.Indexes {
		if i >= o.MaxIndexes {
			break
		}
		if ctx.Err() != nil {
			rep.Cut = fmt.Sprintf("the run's time ran out after %d of %d suggestions: the rest were not tested", i, min(len(adv.Indexes), o.MaxIndexes))
			break
		}
		s, resetFailed, err := testOne(ctx, tx, e, ix.DDL, ix.QueryIDs, o)
		if s.Hypo != "" {
			// this suggestion's index was made: it stands, with any before it, unless its own reset passed
			standing = resetFailed != "" || err != nil
		}
		if err != nil {
			// the savepoint a suggestion was made in could not be rolled back to: no later read of the run's own may run
			return rep, err
		}
		if ctx.Err() != nil {
			// this suggestion's notes are the cut-off's errors, not its own
			rep.Cut = fmt.Sprintf("the run's time ran out during suggestion %d of %d: it and the rest are not reported", i+1, min(len(adv.Indexes), o.MaxIndexes))
			break
		}
		if len(resetFails) > 0 && costed(s) {
			// planned after an earlier suggestion's reset failed: its figures may count that index
			if s.Note != "" {
				s.Note += "; "
			}
			s.Note += costedAfterNote
			costedAfter = append(costedAfter, clip(s.DDL, 200))
		}
		if resetFailed != "" {
			if len(resetFails) == 0 {
				resetFirst = resetFailed
			}
			resetFails = append(resetFails, clip(s.DDL, 200))
		}
		rep.Suggestions = append(rep.Suggestions, s)
		if h := testHooks.afterSuggestion; h != nil {
			if err := h(tx); err != nil {
				return rep, err
			}
		}
	}
	return rep, nil
}

// createIndexRE is the only statement shape handed to hypopg_create_index.
var createIndexRE = regexp.MustCompile(`(?i)^\s*CREATE\s+INDEX\s+ON\s+[^;]+$`)

// costed is whether any of a suggestion's statements was planned (its cost before read).
func costed(s Suggestion) bool {
	for _, q := range s.Queries {
		if q.CostBefore != nil {
			return true
		}
	}
	return false
}

// testOne tests one suggestion inside the run's transaction tx. resetFailed is the server's answer where the
// hypopg_reset after the suggestion's plans failed ("" = its hypothetical index was removed): the index then stands
// while the run's later suggestions are planned. Its error is only that the savepoint the hypothetical index is made in
// could not be taken or rolled back to (the path pgvigil's own reads would run under is then not known, so no later
// read of the run may run).
func testOne(ctx context.Context, tx pgx.Tx, e extInfo, ddl string, ids []int64, o Options) (s Suggestion, resetFailed string, err error) {
	s = Suggestion{DDL: ddl, Queries: []Query{}}
	if !createIndexRE.MatchString(ddl) {
		s.Note = "not a plain CREATE INDEX ON ...: not tested"
		return s, "", nil
	}
	type plan struct {
		q    Query
		text string
	}
	var ps []plan
	for i, id := range ids {
		if i >= o.MaxQueries {
			break
		}
		q := Query{QueryID: id}
		text, why := queryText(ctx, tx, e, id)
		q.Query = clip(text, 2000)
		if why == "" {
			why = explainable(text, e.version)
		}
		if why != "" {
			q.Note = why
		} else if c, _, err := costUnder(ctx, tx, e.login, text, e.version); err != nil {
			q.Note = explainErr(err)
		} else {
			q.CostBefore = &c
		}
		ps = append(ps, plan{q, text})
	}
	// The suggestion's DDL is parsed under the login's own path, as the statements it is tested for are planned: its
	// operator class (pg_qualstats writes one without its schema) is found where that login's session finds it. The
	// savepoint is ROLLED BACK TO after the create, never released: hypopg keeps its entry outside the transaction (in
	// a memory context of its own under TopMemoryContext, with no transaction or subtransaction callback: hypopg.c's
	// _PG_init), so the index stays for the plans below, while the rollback ends both the login's path set inside it
	// and the lock the create took on the table (hypopg_index.c opens the table with AccessShareLock and closes it
	// with NoLock) - a released savepoint would hold that lock to the run's end, and a site's ALTER TABLE would queue
	// behind the run and every query on the table behind the ALTER. The run's own path is then the one PinLocal set.
	var name string
	cerr, rerr := inSaveUndone(ctx, tx, func(sp pgx.Tx) error {
		if err := pgdsn.LoginPathLocal(ctx, sp, e.login); err != nil {
			return err
		}
		// the value cast to hypopg_create_index's own type, as the run's other calls are - named with its schema: this
		// statement runs under the login's own path, where a 'text' written alone may be a type another role made
		return sp.QueryRow(ctx, fmt.Sprintf(`SELECT indexname FROM %s.hypopg_create_index($1::pg_catalog.text)`, ident(e.hypopg)), ddl).Scan(&name)
	})
	if rerr != nil {
		// the rollback to the savepoint failed: the path the run's own reads would run under is not known (an index
		// made is named, so the run knows it stands)
		s.Hypo = name
		return s, "", rerr
	}
	if cerr != nil {
		s.Note = "hypopg_create_index: " + cerr.Error()
		for _, p := range ps {
			s.Queries = append(s.Queries, p.q)
		}
		return s, "", nil
	}
	s.Hypo = name
	if h := testHooks.afterCreate; h != nil {
		if err := h(tx); err != nil {
			return s, "", err
		}
	}
	// a size that cannot be read is said in the suggestion's note: the page then shows why the estimate is missing
	var size int64
	if err := inSave(ctx, tx, func(sp pgx.Tx) error {
		return sp.QueryRow(ctx, fmt.Sprintf(`SELECT %[1]s.hypopg_relation_size(h.indexrelid) FROM %[1]s.hypopg() h WHERE h.indexname = $1`, ident(e.hypopg)), name).Scan(&size)
	}); err != nil {
		s.Note = sizeNotRead + err.Error()
	} else {
		s.SizeBytes = &size
	}
	for _, p := range ps {
		q := p.q
		if q.CostBefore != nil {
			if c, js, err := costUnder(ctx, tx, e.login, p.text, e.version); err != nil {
				q.Note = explainErr(err)
			} else {
				q.CostAfter = &c
				q.Used = strings.Contains(js, name)
				if *q.CostBefore > 0 {
					g := 100 * (*q.CostBefore - c) / *q.CostBefore
					q.Gain = &g
					if q.Used && (s.Gain == nil || g > *s.Gain) {
						s.Gain = &g
					}
				}
			}
		}
		s.Queries = append(s.Queries, q)
	}
	// a reset that fails leaves this suggestion's hypothetical index standing for the run's later plans: said by the run
	if rerr := inSave(ctx, tx, func(sp pgx.Tx) error {
		_, err := sp.Exec(ctx, fmt.Sprintf(`SELECT %s.hypopg_reset()`, ident(e.hypopg)))
		return err
	}); rerr != nil {
		return s, rerr.Error(), nil
	}
	return s, "", nil
}

// queryText finds a statement's text: pg_stat_statements' normalised text first ($n for the constants), else
// pg_qualstats' example query (with its constants, when pg_qualstats samples them).
//
// Below PostgreSQL 16 a normalised text ($n) cannot be planned (no GENERIC_PLAN), so there the example, which carries
// its constants, is tried first. A read that fails says why (a cut-off run, a missing grant), never "no text".
func queryText(ctx context.Context, tx pgx.Tx, e extInfo, id int64) (string, string) {
	normalised := func() (*string, error) {
		if e.pgss == "" {
			return nil, nil
		}
		var t *string
		err := inSave(ctx, tx, func(sp pgx.Tx) error {
			return sp.QueryRow(ctx, fmt.Sprintf(`SELECT query FROM %s.pg_stat_statements
 WHERE queryid = $1 AND dbid = (SELECT oid FROM pg_database WHERE datname = current_database()) LIMIT 1`, ident(e.pgss)), id).Scan(&t)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return t, err
	}
	// the query id is cast to bigint, the type of pg_qualstats' own pg_qualstats_example_query (pg_qualstats--2.1.4.sql
	// L16), so its call is an exact match: an untyped value would let a form of another type in its schema be chosen
	example := func() (*string, error) {
		var t *string
		err := inSave(ctx, tx, func(sp pgx.Tx) error {
			return sp.QueryRow(ctx, fmt.Sprintf(`SELECT %s.pg_qualstats_example_query($1::bigint)`, ident(e.qualstats)), id).Scan(&t)
		})
		return t, err
	}
	usable := func(t *string) bool { return t != nil && *t != "" && !strings.HasPrefix(*t, "<insufficient") }
	first, second := normalised, example
	if e.version < 160000 {
		first, second = example, normalised
	}
	var errs []string
	for _, f := range []func() (*string, error){first, second} {
		t, err := f()
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if usable(t) {
			return *t, ""
		}
	}
	if len(errs) > 0 {
		return "", "the statement text could not be read: " + strings.Join(errs, "; ")
	}
	return "", "no statement text: neither pg_stat_statements nor a pg_qualstats example has it"
}

var (
	paramRE   = regexp.MustCompile(`\$[0-9]+`)
	commentRE = regexp.MustCompile(`(?s)^(\s+|--[^\n]*\n|/\*.*?\*/)+`)
	selectRE  = regexp.MustCompile(`(?i)^(SELECT|WITH|TABLE|VALUES)\b`)
	writeRE   = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|MERGE)\b`)
)

// explainable says why a text is not EXPLAINed here ("" = it is): a SELECT only (a WITH that writes is not), one
// statement, and $n parameters only where EXPLAIN (GENERIC_PLAN) exists (PostgreSQL 16).
func explainable(text string, version int) string {
	t := strings.TrimSpace(commentRE.ReplaceAllString(text, ""))
	switch {
	case !selectRE.MatchString(t):
		return "not a SELECT: the advisor plans reads only"
	case strings.HasPrefix(strings.ToUpper(t), "WITH") && writeRE.MatchString(t):
		return "a WITH that may write: not planned"
	case strings.Contains(strings.TrimRight(t, "; \n\t"), ";"):
		return "more than one statement: not planned"
	case paramRE.MatchString(t) && version < 160000:
		return "a parameterised statement needs EXPLAIN (GENERIC_PLAN), PostgreSQL 16 or later"
	}
	return ""
}

// cost EXPLAINs a statement without executing it and returns the plan's total cost and its JSON.
func cost(ctx context.Context, conn *pgx.Conn, text string, version int) (float64, string, error) {
	opts := "FORMAT JSON"
	if paramRE.MatchString(text) && version >= 160000 {
		opts = "GENERIC_PLAN, FORMAT JSON"
	}
	// the simple query protocol, raw: the statement's own $n stay in its text for GENERIC_PLAN (pgx's extended and
	// simple modes both read them as pgx's parameters). explainable has refused any text with a ';' inside, so this
	// is one statement, and the session is read only.
	res, err := conn.PgConn().Exec(ctx, "EXPLAIN ("+opts+") "+strings.TrimRight(strings.TrimSpace(text), "; \n\t")).ReadAll()
	if err != nil {
		return 0, "", err
	}
	if len(res) != 1 || len(res[0].Rows) != 1 || len(res[0].Rows[0]) != 1 {
		return 0, "", errors.New("EXPLAIN answered more than one row or result")
	}
	js := string(res[0].Rows[0][0])
	var p []struct {
		Plan struct {
			TotalCost float64 `json:"Total Cost"`
		} `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(js), &p); err != nil || len(p) == 0 {
		return 0, js, fmt.Errorf("EXPLAIN answer: %v", err)
	}
	return p[0].Plan.TotalCost, js, nil
}

// costUnder is cost for an application's statement, resolved under the login's own search_path (login): in a
// savepoint of the run's transaction tx that sets it for itself alone and is rolled back to (which also undoes the
// path), so the run's pinned path holds for every read of the advisor's own. A STABLE or IMMUTABLE function the
// planner folds while planning runs with the monitoring login's rights, as the report's note says.
func costUnder(ctx context.Context, tx pgx.Tx, login, text string, version int) (float64, string, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = sp.Rollback(context.WithoutCancel(ctx)) }()
	if err := pgdsn.LoginPathLocal(ctx, sp, login); err != nil {
		return 0, "", err
	}
	return cost(ctx, sp.Conn(), text, version)
}

func explainErr(err error) string {
	s := err.Error()
	if strings.Contains(s, "permission denied") {
		return "EXPLAIN: " + s + " (EXPLAIN needs SELECT on the table: the client DBA's opt-in is pg_read_all_data or a grant to the monitoring login)"
	}
	return "EXPLAIN: " + s
}

func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
