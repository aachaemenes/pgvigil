package collect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/plans"
	"github.com/aachaemenes/pgvigil/internal/platform"
)

// plansCollector reads pg_store_plans where it is installed in the connected database: the plans with the most
// total time, each with its queryid (pg_stat_statements' where the extension keeps both), its planid, its calls
// and total time (cumulative), the database and the role, into pgvigil.plans through import_plans (0029). The
// plan text is what pg_store_plans.plan_format makes it (text by default, JSON when set); internal/plans reads
// either into the JSON form the plan rules read.
//
// pg_store_plans shows another role's plans to a member of pg_read_all_stats (pg_monitor holds it), as
// pg_stat_statements does. Where it is absent the run is skipped with the reason; the other two capture paths
// (auto_explain in the log, the on-demand EXPLAIN) do not depend on it.
type plansCollector struct{}

func init() { Register(plansCollector{}) }

func (plansCollector) Name() string                   { return "plans" }
func (plansCollector) DefaultInterval() time.Duration { return 15 * time.Minute }
func (plansCollector) Applies(platform.Info) (bool, string) {
	return true, "" // whether pg_store_plans is installed is read by the run itself
}

// plansTopN bounds one read: the plans with the most total time.
const plansTopN = 100

// RunInstance applies the instance's query-text policy to the plans (their conditions carry the statements'
// literals): none skips the read, normalized masks every expression of every plan.
func (c plansCollector) RunInstance(ctx context.Context, conn *pgx.Conn, _ platform.Info, in config.Instance, _ CursorFunc) ([]Row, error) {
	if in.QueryText == "none" {
		return nil, fmt.Errorf("query_text is none on this instance: a plan's conditions carry the statement's literals, so plans are not read: %w", ErrSkip)
	}
	return c.read(ctx, conn, in.QueryText)
}

func (c plansCollector) Run(ctx context.Context, conn *pgx.Conn, _ platform.Info) ([]Row, error) {
	return c.read(ctx, conn, "")
}

func (plansCollector) read(ctx context.Context, conn *pgx.Conn, mode string) ([]Row, error) {
	var schema string
	err := conn.QueryRow(ctx, `SELECT n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'pg_store_plans'`).Scan(&schema)
	if err == pgx.ErrNoRows {
		return nil, fmt.Errorf("pg_store_plans is not installed in the connected database (CREATE EXTENSION pg_store_plans, with it in shared_preload_libraries): %w", ErrSkip)
	}
	if err != nil {
		return nil, fmt.Errorf("pg_store_plans schema: %w", err)
	}
	cols := map[string]bool{}
	rows, err := conn.Query(ctx, `SELECT a.attname FROM pg_attribute a WHERE a.attrelid = ($1 || '.pg_store_plans')::regclass AND a.attnum > 0 AND NOT a.attisdropped`, quoteIdent(schema))
	if err != nil {
		return nil, fmt.Errorf("pg_store_plans columns: %w", err)
	}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			rows.Close()
			return nil, err
		}
		cols[c] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sql, err := plansQuery(cols, quoteIdent(schema))
	if err != nil {
		return nil, err
	}
	rs, err := conn.Query(ctx, sql)
	if err != nil {
		return nil, fmt.Errorf("pg_store_plans: %w", err)
	}
	defer rs.Close()
	now := time.Now()
	var out []Row
	for rs.Next() {
		var (
			dbid, userid    int64
			queryid, planid int64
			plan            string
			calls           int64
			total           float64
			datname, role   *string
		)
		if err := rs.Scan(&dbid, &userid, &queryid, &planid, &plan, &calls, &total, &datname, &role); err != nil {
			return nil, err
		}
		r := plansRow(now, dbid, userid, queryid, planid, plan, calls, total, plansDeref(datname), plansDeref(role))
		if PlanToStore(&r, mode) {
			out = append(out, r.Map())
		}
	}
	return out, rs.Err()
}

// plansQuery builds the read from the columns the installed pg_store_plans has: the queryid that matches
// pg_stat_statements (queryid_stat_statements where the version has it, else queryid), the total time
// (total_exec_time where the version has it, else total_time).
func plansQuery(cols map[string]bool, schema string) (string, error) {
	pick := func(names ...string) string {
		for _, n := range names {
			if cols[n] {
				return "p." + n
			}
		}
		return ""
	}
	qid := pick("queryid_stat_statements", "queryid")
	total := pick("total_exec_time", "total_time")
	if qid == "" || total == "" || !cols["planid"] || !cols["plan"] || !cols["calls"] || !cols["dbid"] || !cols["userid"] {
		return "", fmt.Errorf("pg_store_plans has an unknown shape (columns %v): %w", plansColumns(cols), ErrSkip)
	}
	return fmt.Sprintf(`
SELECT p.dbid::int8, p.userid::int8, coalesce(%s, 0)::int8, p.planid::int8, p.plan, p.calls::int8, %s::float8, d.datname, r.rolname
  FROM %s.pg_store_plans p
  LEFT JOIN pg_database d ON d.oid = p.dbid
  LEFT JOIN pg_roles r    ON r.oid = p.userid
 WHERE p.plan IS NOT NULL AND p.plan NOT LIKE '<insufficient privilege>%%'
 ORDER BY %s DESC
 LIMIT %d`, qid, total, schema, total, plansTopN), nil
}

// plansRow is one pg_store_plans row as an import_plans row; the key holds the database and the role, since a
// queryid and planid pair repeats across them.
func plansRow(at time.Time, dbid, userid, queryid, planid int64, plan string, calls int64, total float64, datname, role string) plans.Row {
	key := "psp:" + strconv.FormatInt(dbid, 10) + ":" + strconv.FormatInt(userid, 10) + ":" + strconv.FormatInt(queryid, 10) + ":" + strconv.FormatInt(planid, 10)
	r := plans.Build(plans.PgStorePlans, at, key, datname, "", plan)
	r.Usename = role
	if queryid != 0 {
		r.QueryID = &queryid
	}
	r.PlanID = &planid
	r.Calls = &calls
	r.TotalMS = &total
	return r
}

func plansDeref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func plansColumns(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// PolicyText is a statement as the instance's query-text policy lets the repository keep it outside a plan (the
// EXPLAIN ANALYZE audit row): the text under full; its shape, literals replaced, under normalized and none (an audit
// row must say what ran, so none keeps the shape rather than nothing).
func PolicyText(s, mode string) string {
	if mode == "normalized" || mode == "none" {
		return normalizeSQL(s)
	}
	return s
}

// AuditStatement is an EXPLAIN ANALYZE attempt's statement as its audit row keeps it (actions_log.statement): the
// credential mask on the text the operator typed, then the instance's query-text policy (PolicyText).
func AuditStatement(s, mode string) string { return PolicyText(maskLogText(s), mode) }

// AuditDetail is that attempt's outcome in words as its audit row (actions_log.detail) and serve's log line keep it: the
// server's message can quote any literal of the statement, so beside a statement the credential mask changes a word it
// quotes stays only where the masked statement still shows it. The operator's own reply keeps the message as it came.
func AuditDetail(stmt, detail string) string {
	if m := maskLogText(stmt); m != stmt {
		detail = maskQuotedWords(detail, stmt, m)
	}
	return maskLogText(detail)
}

// PlanToStore is an on-demand plan (EXPLAIN or EXPLAIN ANALYZE) as the web's door stores it: under the instance's
// query-text policy, then under the credential mask a logged plan takes. False = the policy keeps no plan.
func PlanToStore(r *plans.Row, mode string) bool {
	if !MaskPlan(r, mode) {
		return false
	}
	maskPlanPasswords(r)
	return true
}

// MaskPlan applies an instance's query-text policy (full | normalized | none) to a plan row with the collector's own
// normalizer: false = the policy keeps no plan. The web reads a stored plan under the policy now through it.
func MaskPlan(r *plans.Row, mode string) bool { return plans.Mask(r, mode, normalizeSQL) }

// planRowsFromLog turns the auto_explain events a log reader (logs, serverlog) produced into import_plans rows: the
// event's duration and plan text rebuilt into the message auto_explain wrote, parsed by internal/plans, masked by
// the instance's query-text policy (none keeps no plan). Any other collection, or a log batch without plan events,
// gives nil. The log row itself stays a log_events row of kind plan (its text follows the text policy).
func planRowsFromLog(collection string, rows []Row, mode string) []Row {
	if collection != "logs" && collection != "serverlog" || !LiveTextKept(config.EnginePostgres, mode) {
		return nil
	}
	var out []Row
	for _, row := range rows {
		if row["kind"] != "event" || row["kind_of"] != string(logparse.Plan) {
			continue
		}
		text, _ := row["statement"].(string)
		at, _ := row["at"].(time.Time)
		if text == "" || at.IsZero() {
			continue
		}
		dur := "0" // the readers store the duration as a float64; printed in plain decimal (fmt's shortest form turns 1000000 into 1e+06, which the auto_explain pattern does not read)
		switch d := row["duration_ms"].(type) {
		case float64:
			dur = strconv.FormatFloat(d, 'f', -1, 64)
		case nil:
		default:
			dur = fmt.Sprint(d)
		}
		datname, _ := row["datname"].(string)
		usename, _ := row["usename"].(string)
		pr, ok := plans.FromLogMessage(at, datname, usename, "duration: "+dur+" ms  plan:\n"+text)
		if !ok || !plans.Mask(&pr, mode, normalizeSQL) {
			continue
		}
		maskPlanPasswords(&pr)
		if ek, _ := row["event_key"].(string); ek != "" {
			pr.PlanKey = string(plans.AutoExplain) + ":" + ek // the log entry's own: two plans of one second stay two
		}
		out = append(out, pr.Map())
	}
	return out
}

// jsonPlain is v as JSON with <, > and & as they are.
func jsonPlain(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return bytes.TrimSpace(b.Bytes()), err
}

// maskPlanPasswords is the credential mask over a plan under full: its query as a statement of the log (maskLogText), its
// text and every string of its JSON form as a plan's (maskPlanText), each apart and only once the plan is read, so no
// mask takes a quote the reader counts. The key is made again from what is stored.
func maskPlanPasswords(r *plans.Row) {
	r.Query = maskLogText(r.Query)
	changed := false
	if r.Plan != nil {
		var v any
		d := json.NewDecoder(bytes.NewReader(r.Plan))
		d.UseNumber() // a query identifier keeps its last digits
		if err := d.Decode(&v); err == nil {
			masked := maskAnyWith(v, func(s string) string {
				m := maskPlanText(s)
				changed = changed || m != s
				return m
			})
			if b, err := jsonPlain(masked); err == nil && changed {
				r.Plan = b
			}
		}
	}
	switch {
	case r.Format != "json":
		r.PlanText = maskPlanText(r.PlanText)
	case changed:
		r.PlanText = string(r.Plan) // the text stays JSON
	case r.Plan == nil:
		r.PlanText = maskPlanText(r.PlanText)
	}
	r.Rekey()
}
