package web

// The Plan page's API (task 40):
//   GET  /api/plans?instance=N[&queryid=Q][&shape=K][&q=<statement>][&from=&to=]  an instance's captured plans, newest
//        first (with queryid, shape or q: the plans of that statement), each with its rule hits counted, and whether the
//        two EXPLAIN buttons are on (and why not)                                                       -> Server.Plans
//   GET  /api/plan?id=N                       one plan: the plan as captured (the viewer draws plan_text, or plan_json
//                                             - its stored nodes and figures - where the text is stored as <masked>), its notes,
//                                             and its rule hits with why each matters                   -> Server.Plan
//   POST /api/plans/explain                   {instance_id, datname, statement}: EXPLAIN (FORMAT JSON) without
//                                             execution through the monitoring login (the generic form for a $n
//                                             statement), stored as a plan                       -> Actions.Explain
//   POST /api/plans/analyze                   {instance_id, datname, statement, reason, confirm: "analyze"}: EXPLAIN
//                                             ANALYZE through the actions door (internal/actions/explain.go), audited
//                                             in actions_log, the plan stored                    -> Actions.ExplainAnalyze
//   GET  /api/plans/suggest?id=N | ?instance=N&queryid=Q[&db=D]  the suggested indexes of a plan (of a statement: its
//                                             newest plan), each with its reasoning and 'not planner-checked', the
//                                             scans that suggested nothing and why, and whether the check is on
//                                                                                  -> Server.PlanSuggest (task 125)
//   POST /api/plans/hypo                      {plan_id, n, reason}: suggestion n of that plan checked by the planner
//                                             through hypopg on the monitored server (planned, never run; no CREATE),
//                                             audited in actions_log as 'hypo_index'               -> Actions.HypoIndex
// The POSTs need the UI login and the X-Pgvigil header, as cancel and terminate do; they store the plan through the
// actions door's repository login (it may call every import_*). The demo serve (no login) refuses them with the reason.
// The per-instance EXPLAIN ANALYZE switch and query-text policy come from the config through SetPlans.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aachaemenes/pgvigil/internal/actions"
	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/plans"
	"github.com/jackc/pgx/v5"
)

// PlansConfig is what the Plan page needs from the config, by instance name: the EXPLAIN ANALYZE gate (off when
// absent) and the query-text policy a stored plan follows (full when absent).
type PlansConfig struct {
	Gates     map[string]actions.ExplainGate
	QueryText map[string]string
	// DefaultQueryText is the file's query_text, for an instance the page holds (no entry above): Merge's rule
	DefaultQueryText string
	// Hypo turns on the suggested index's planner check (hypopg) per instance; absent = off (task 125).
	Hypo map[string]bool
}

var plansConfigs sync.Map // *Server -> PlansConfig

// SetPlans gives the server its Plan page configuration (serve calls it after Open).
func (s *Server) SetPlans(c PlansConfig) { plansConfigs.Store(s.self(), c) }

func (s *Server) plansConfig() PlansConfig {
	if v, ok := plansConfigs.Load(s.self()); ok {
		return v.(PlansConfig)
	}
	return PlansConfig{}
}

var shapeKeyRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// sqlPlansList: an instance's plans in the window (or every plan of one statement, any age), with their rule hits.
const sqlPlansList = `
SELECT p.plan_id, p.source, p.source AS "@pgsrc", p.captured_at, p.first_seen, p.queryid, p.datname, p.usename, p.duration_ms, p.calls, p.total_ms,
       p.analyzed, p.format AS "format@pgfmt", left(coalesce(p.query, st.query, ''), 300) AS "query@pgq", p.plan_note,
       (SELECT count(*) FROM pgvigil.plan_rules(p.plan)) AS hits,
       (SELECT string_agg(DISTINCT r.rule, ', ') FROM pgvigil.plan_rules(p.plan) r) AS rules
  FROM pgvigil.plans p
  LEFT JOIN LATERAL (SELECT t.query FROM pgvigil.statement_text t WHERE t.instance_id = p.instance_id AND t.queryid = p.queryid LIMIT 1) st ON p.query IS NULL
 WHERE p.instance_id = $1
   AND CASE WHEN $4::bigint IS NOT NULL THEN p.queryid = $4
            WHEN $5::text IS NOT NULL THEN p.shape_key = $5
            ELSE p.captured_at > $2 AND p.captured_at <= $3 END
 ORDER BY p.captured_at DESC, p.plan_id DESC
 LIMIT 200`

const sqlPlanOne = `
SELECT p.plan_id, p.instance_id AS "instance_id@inst", i.name AS instance, p.source, p.source AS "@pgsrc", p.captured_at, p.first_seen, p.queryid, p.planid, p.datname, p.usename,
       coalesce(p.query, (SELECT t.query FROM pgvigil.statement_text t WHERE t.instance_id = p.instance_id AND t.queryid = p.queryid LIMIT 1)) AS "query@pgq",
       p.duration_ms, p.calls, p.total_ms, p.analyzed, p.format AS "format@pgfmt", p.plan_text AS "plan_text@pgplantext", p.plan_note, p.shape_key,
       (p.plan->>'Planning Time')::float8 AS planning_ms, (p.plan->>'Execution Time')::float8 AS execution_ms,
       CASE WHEN p.plan_text = '<masked>' THEN p.plan::text END AS "plan_json@pgplan"
  FROM pgvigil.plans p JOIN pgvigil.instances i USING (instance_id)
 WHERE p.plan_id = $1`

const sqlPlanHits = `
SELECT r.rule, r.severity, r.node_path, r.node_type, r.object, r.value AS "value@doc", r.why, r.suggested, p.instance_id AS "@inst"
  FROM pgvigil.plans p CROSS JOIN LATERAL pgvigil.plan_rules(p.plan) r
 WHERE p.plan_id = $1
 ORDER BY r.severity = 'warning' DESC, r.node_path, r.rule`

// planButtons says whether the two EXPLAIN buttons work for an instance, and why not.
type planButtons struct {
	Explain       bool   `json:"explain"`
	ExplainReason string `json:"explain_reason,omitempty"`
	Analyze       bool   `json:"analyze"`
	AnalyzeReason string `json:"analyze_reason,omitempty"`
}

func (s *Server) planButtons(name string) planButtons { return s.planButtonsOn(s.doorsNow(), name) }

// planButtonsOn: the buttons on the request's door set. A page door (Admin > Instances) never plans: EXPLAIN and the
// index advisor stay on pgvigil.yaml's instances in this release, checked on the door's Page flag.
func (s *Server) planButtonsOn(ds *doorSet, name string) planButtons {
	a := s.actions
	var b planButtons
	switch {
	case a == nil:
		b.ExplainReason = "actions are off on this server"
	case a.off != "":
		b.ExplainReason = a.off
	case ds.PG[name].Page:
		b.ExplainReason = fileOnly(name)
	case ds.PG[name].Monitor == "":
		b.ExplainReason = fmt.Sprintf("instance %s has no monitoring dsn in this server's config", name)
	case ds.planPolicy(name) == "none":
		// TEXT-NOW (decision T4): no statement text is shown or used under none, the stored text of before included
		b.ExplainReason = textNoneWords
	default:
		b.Explain = true
	}
	switch g := ds.Gates[name]; {
	case !b.Explain:
		b.AnalyzeReason = b.ExplainReason
	case g.Off(name) != "":
		b.AnalyzeReason = g.Off(name)
	default:
		b.Analyze = true
	}
	return b
}

// Plans is GET /api/plans.
func (s *Server) Plans(w http.ResponseWriter, r *http.Request) {
	id, from, to, err := params(r, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	q := r.URL.Query()
	var queryid, shape any
	if v := q.Get("queryid"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("queryid must be a number"))
			return
		}
		queryid = n
	}
	if v := q.Get("shape"); v != "" {
		if !shapeKeyRE.MatchString(v) {
			writeErr(w, http.StatusBadRequest, errors.New("shape must be a shape_key (32 hex characters)"))
			return
		}
		shape = v
	}
	ctx := r.Context()
	if v := q.Get("q"); v != "" && queryid == nil && shape == nil {
		if len(v) > plans.MaxStatement {
			writeErr(w, http.StatusBadRequest, errors.New("q is too long"))
			return
		}
		var k string
		if err := s.pool.QueryRow(ctx, `SELECT md5(pgvigil.slow_shape($1))`, v).Scan(&k); err != nil {
			s.reply(w, r, nil, err)
			return
		}
		shape = k
	}
	var name string
	if err := s.pool.QueryRow(ctx, `SELECT name FROM pgvigil.instances WHERE instance_id = $1`, id).Scan(&name); err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("no instance %d", id))
		return
	}
	out := struct {
		Buttons planButtons `json:"buttons"`
		Shape   any         `json:"shape"`
		Plans   *table      `json:"plans"`
	}{Buttons: s.planButtons(name), Shape: shape}
	out.Plans, err = s.query(ctx, sqlPlansList, id, from, to, queryid, shape)
	s.reply(w, r, out, err)
}

// Plan is GET /api/plan?id=N.
func (s *Server) Plan(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("id must be a positive plan_id"))
		return
	}
	ctx := r.Context()
	plan, err := s.query(ctx, sqlPlanOne, id)
	if err != nil {
		s.reply(w, r, nil, err)
		return
	}
	if len(plan.Rows) == 0 {
		writeErr(w, http.StatusNotFound, fmt.Errorf("no plan %d", id))
		return
	}
	hits, err := s.query(ctx, sqlPlanHits, id)
	name, _ := plan.Rows[0][2].(string)
	s.reply(w, r, map[string]any{"plan": plan, "hits": hits, "buttons": s.planButtons(name)}, err)
}

type explainBody struct {
	InstanceID int    `json:"instance_id"`
	Datname    string `json:"datname"`
	Statement  string `json:"statement"`
	Reason     string `json:"reason"`
	Confirm    string `json:"confirm"`
}

// door checks what both POSTs need: the header, the door on, the login, the body, the instance.
func (a *Actions) planRequest(w http.ResponseWriter, r *http.Request) (in explainBody, name, user string, ok bool) {
	if a == nil {
		writeErr(w, http.StatusForbidden, errors.New("actions are off on this server"))
		return
	}
	if r.Header.Get(loginHeader) == "" {
		writeErr(w, http.StatusForbidden, errors.New("the X-Pgvigil header is required"))
		return
	}
	if a.off != "" {
		writeErr(w, http.StatusForbidden, errors.New(a.off))
		return
	}
	if user = a.s.sessionUser(r); user == "" {
		writeErr(w, http.StatusUnauthorized, errors.New("login required"))
		return
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2*plans.MaxStatement)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("body: %w", err))
		return
	}
	if in.InstanceID <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("instance_id must be a positive instance_id"))
		return
	}
	if strings.ContainsRune(in.Statement, 0) || strings.ContainsRune(in.Datname, 0) || strings.ContainsRune(in.Reason, 0) {
		writeErr(w, http.StatusBadRequest, errors.New("the request holds a NUL character: nothing was run"))
		return
	}
	if len(in.Datname) > 63 {
		writeErr(w, http.StatusBadRequest, errors.New("datname is longer than a database name can be"))
		return
	}
	if err := a.s.pool.QueryRow(r.Context(), `SELECT name FROM pgvigil.instances WHERE instance_id = $1`, in.InstanceID).Scan(&name); err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("no instance %d", in.InstanceID))
		return
	}
	return in, name, user, true
}

// queryText: an instance's statement-text policy on the set - its own, else the configuration's default (never an
// empty policy read as full text)
func (ds *doorSet) queryText(name string) string {
	if qt, ok := ds.QueryText[name]; ok {
		return qt
	}
	return ds.DefaultQT
}

// settingsMaskOn is the instance's mask_settings as the store records it (pgvigil.instance_text_settings): off only
// where a row says off; an instance with no row is masked, the safe side.
func (a *Actions) settingsMaskOn(ctx context.Context, instanceID int) bool {
	var ms *string
	_ = a.s.pool.QueryRow(ctx, `SELECT mask_settings FROM pgvigil.instance_text_settings WHERE instance_id = $1`, instanceID).Scan(&ms)
	return ms == nil || *ms != "off"
}

// storePlan writes a plan row through the door's repository login, after the stored plans' masks (collect.PlanToStore:
// the instance's query-text policy, the credential mask, the settings mask), and returns its plan_id (0 when the policy
// keeps no plan).
func (a *Actions) storePlan(ctx context.Context, ds *doorSet, instanceID int, name string, row plans.Row) (int64, string, error) {
	if qt := ds.queryText(name); !collect.PlanToStore(&row, qt, a.settingsMaskOn(ctx, instanceID)) {
		return 0, "the instance's query_text policy (" + qt + ") keeps no such plan: it was not stored", nil
	}
	payload, err := json.Marshal([]plans.Row{row})
	if err != nil {
		return 0, "", err
	}
	if _, err := a.audit.Exec(ctx, `SELECT pgvigil.import_plans($1, $2, $3::jsonb, $4::text)`, instanceID, row.CapturedAt, string(payload), a.writer); err != nil {
		// logged here, in the words the page shows, for both callers (EXPLAIN and EXPLAIN ANALYZE)
		err = fmt.Errorf("the plan could not be stored: %w", err)
		a.s.log.Error("plans: "+err.Error(), "instance", name, "plan_key", row.PlanKey)
		return 0, "", err
	}
	var id int64
	err = a.s.pool.QueryRow(ctx, `SELECT plan_id FROM pgvigil.plans WHERE instance_id = $1 AND plan_key = $2`, instanceID, row.PlanKey).Scan(&id)
	return id, "", err
}

// logExplain is serve's log line of an on-demand EXPLAIN: its error as collect.AuditDetail keeps it beside the statement
// the operator typed, nil when the plan was made. The reply still carries the message as the server gave it.
func logExplain(log *slog.Logger, name, datname, user, statement, mode string, settingsMask bool, err error) {
	var words any
	if err != nil {
		words = collect.AuditDetail(statement, err.Error(), mode, settingsMask)
	}
	log.Info("plans: explain", "instance", name, "datname", datname, "user", user, "err", words)
}

// explainAudited is an EXPLAIN ANALYZE attempt's audit row and the result serve's log line prints: the statement and
// the outcome's words under the stored texts' masks (collect.AuditStatement, collect.AuditDetail), the same words in
// the row and the line.
func explainAudited(at time.Time, req actions.ExplainRequest, res actions.Result, mode string, settingsMask bool) (actions.ExplainLogRow, actions.Result) {
	res.Detail = collect.AuditDetail(req.Statement, res.Detail, mode, settingsMask)
	req.Statement = collect.AuditStatement(req.Statement, mode, settingsMask)
	return actions.ExplainRow(at, req, res), res
}

// logExplainAnalyze is serve's log line of an EXPLAIN ANALYZE attempt; res is explainAudited's result.
func logExplainAnalyze(log *slog.Logger, name, datname, user string, res actions.Result) {
	log.Info("plans: explain analyze", "instance", name, "datname", datname, "user", user, "outcome", res.Outcome, "detail", res.Detail)
}

// Explain is POST /api/plans/explain: the plan without execution, through the monitoring login.
func (a *Actions) Explain(w http.ResponseWriter, r *http.Request) {
	in, name, user, ok := a.planRequest(w, r)
	if !ok {
		return
	}
	ds := a.doorsNow() // the request's one door set
	if b := a.s.planButtonsOn(ds, name); !b.Explain {
		writeErr(w, http.StatusForbidden, errors.New(b.ExplainReason))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), plans.ExplainTimeout+20*time.Second)
	defer cancel()
	row, err := plans.Explain(ctx, ds.PG[name].Monitor, ds.PG[name].Secret, in.Datname, in.Statement, pgRefusal)
	logExplain(a.s.log, name, in.Datname, user, in.Statement, ds.queryText(name), a.settingsMaskOn(ctx, in.InstanceID), err)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	id, note, err := a.storePlan(ctx, ds, in.InstanceID, name, row)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	a.s.reply(w, r, map[string]any{"plan_id": id, "note": note, "plan_note": row.PlanNote, "plan_text": row.PlanText}, nil)
}

// ExplainAnalyze is POST /api/plans/analyze: EXPLAIN ANALYZE through the actions door, every attempt audited.
func (a *Actions) ExplainAnalyze(w http.ResponseWriter, r *http.Request) {
	in, name, user, ok := a.planRequest(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), actions.MaxExplainTimeout+time.Minute)
	defer cancel()
	if err := a.audit.Ping(ctx); err != nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("the actions log cannot be written (%v): nothing was run", err))
		return
	}
	// the repository's writer check, as the cancel and terminate door makes it (actions.go writerCheck)
	checkNote, refused := a.writerCheck(ctx, in.InstanceID, name, string(actions.ExplainAnalyzeKind))
	if refused != nil {
		writeErr(w, http.StatusConflict, fmt.Errorf("nothing was run: %v", refused))
		return
	}
	req := actions.ExplainRequest{InstanceID: in.InstanceID, Instance: name, Datname: in.Datname, Statement: in.Statement,
		Reason: in.Reason, User: user, Client: clientIP(r)}
	var res actions.Result
	var row *plans.Row
	ds := a.doorsNow() // the request's one door set
	switch {
	case ds.PG[name].Page:
		res = actions.Result{Outcome: actions.Refused, Detail: fileOnly(name)}
	case ds.planPolicy(name) == "none":
		res = actions.Result{Outcome: actions.Refused, Detail: textNoneWords}
	case strings.TrimSpace(strings.ToLower(in.Confirm)) != "analyze":
		res = actions.Result{Outcome: actions.Refused, Detail: `the typed confirmation is not "analyze"`}
	default:
		res, row = actions.ExplainAnalyze(ctx, ds.PG[name], ds.Gates[name], req)
	}
	at := time.Now()
	audited, logged := explainAudited(at, req, res, ds.queryText(name), a.settingsMaskOn(ctx, in.InstanceID))
	payload, err := json.Marshal([]actions.ExplainLogRow{audited})
	if err == nil {
		_, err = a.audit.Exec(context.WithoutCancel(ctx), actions.ImportSQL, in.InstanceID, at, string(payload), a.writer)
	}
	if err != nil {
		a.s.log.Error("plans: the EXPLAIN ANALYZE audit row was not written", "instance", name, "user", user, "outcome", logged.Outcome, "detail", logged.Detail, "err", err)
		// the reply goes to the operator who typed the statement: the detail as the server gave it
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("%s: %s; the audit row could not be written: %v%s", res.Outcome, res.Detail, err, checkSuffix(checkNote)))
		return
	}
	logExplainAnalyze(a.s.log, name, in.Datname, user, logged)
	out := map[string]any{"outcome": string(res.Outcome), "detail": res.Detail}
	if checkNote != "" {
		out["writer_check"] = checkNote
	}
	code := http.StatusOK
	switch res.Outcome {
	case actions.Refused:
		code = http.StatusConflict
	case actions.Failed:
		code = http.StatusBadGateway
	}
	if row != nil {
		id, note, err := a.storePlan(ctx, ds, in.InstanceID, name, *row)
		switch {
		case err != nil:
			out["note"] = err.Error()
		default:
			out["plan_id"], out["note"] = id, note
		}
	}
	if code != http.StatusOK {
		out["error"] = res.Detail
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(out)
}

// sqlPlanForSuggest: one plan by id, or the newest plan of a statement: its queryid (pg_store_plans), or its shape (an
// EXPLAIN of the statement's text or an auto_explain line carry no queryid: the shape of "n = 42" and of "n = $1" is
// the same), in its database when given.
const sqlPlanForSuggest = `
SELECT p.plan_id, p.instance_id, i.name AS instance, p.datname, p.analyzed, p.source, p.captured_at, p.plan::text AS plan,
       coalesce(p.query, (SELECT t.query FROM pgvigil.statement_text t WHERE t.instance_id = p.instance_id AND t.queryid = p.queryid LIMIT 1)) AS query
  FROM pgvigil.plans p JOIN pgvigil.instances i USING (instance_id)
 WHERE CASE WHEN $1::bigint IS NOT NULL THEN p.plan_id = $1
            ELSE p.instance_id = $2 AND ($4::text IS NULL OR p.datname = $4)
             AND (p.queryid = $3 OR p.shape_key = (SELECT md5(pgvigil.slow_shape(t.query)) FROM pgvigil.statement_text t
                                                    WHERE t.instance_id = $2 AND t.queryid = $3)) END
   AND p.plan IS NOT NULL
 ORDER BY p.captured_at DESC, p.plan_id DESC
 LIMIT 1`

type suggestPlan struct {
	PlanID     int64
	InstanceID int
	Instance   string
	Datname    *string
	Analyzed   bool
	Source     string
	CapturedAt time.Time
	Plan       string
	Query      *string
}

func (s *Server) planForSuggest(ctx context.Context, planID, instance, queryid, db any) (*suggestPlan, error) {
	var p suggestPlan
	err := s.pool.QueryRow(ctx, sqlPlanForSuggest, planID, instance, queryid, db).Scan(&p.PlanID, &p.InstanceID, &p.Instance, &p.Datname,
		&p.Analyzed, &p.Source, &p.CapturedAt, &p.Plan, &p.Query)
	if err != nil {
		return nil, err
	}
	// TEXT-NOW: the plan and its query under the instance's policy now (textread.go): none = no plan, as none at the
	// capture would have stored none; normalized = masked as the plan collector masks it
	tr, err := s.textRuleOf(ctx, s.doorsNow())
	if err != nil {
		return nil, err
	}
	v := tr.row(p.InstanceID, []string{"pgq", "pgplan", "pgsrc"}, []any{deref0(p.Query), p.Plan, p.Source})
	pl, _ := v[1].(string)
	if pl == "" {
		if tr.policy(p.InstanceID, true) == "none" {
			return nil, errTextNone
		}
		if p.Source == string(plans.AutoExplain) {
			return nil, errTextLogPlan
		}
		return nil, pgx.ErrNoRows
	}
	p.Plan = pl
	if p.Query != nil {
		p.Query = strOf(v[0])
	}
	return &p, nil
}

func (p *suggestPlan) suggestions() ([]plans.Suggestion, []plans.Skipped) {
	var obj map[string]any
	if json.Unmarshal([]byte(p.Plan), &obj) != nil {
		return nil, nil
	}
	return plans.Suggest(obj)
}

func deref0(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// PlanSuggest is GET /api/plans/suggest.
func (s *Server) PlanSuggest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var planID, inst, qid, db any
	if v := q.Get("id"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			writeErr(w, http.StatusBadRequest, errors.New("id must be a positive plan_id"))
			return
		}
		planID = n
	} else {
		id, err := strconv.Atoi(q.Get("instance"))
		if err != nil || id <= 0 {
			writeErr(w, http.StatusBadRequest, errors.New("id (a plan) or instance and queryid (a statement) name the plan"))
			return
		}
		n, d, err := queryidDB(q)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		inst, qid, db = id, n, d
	}
	p, err := s.planForSuggest(r.Context(), planID, inst, qid, db)
	if errors.Is(err, errTextNone) || errors.Is(err, errTextLogPlan) {
		s.reply(w, r, map[string]any{"plan_id": nil, "suggestions": []plans.Suggestion{}, "skipped": []plans.Skipped{}, "note": err.Error()}, nil)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// no plan: nothing to suggest from, and the page says how to get one
		s.reply(w, r, map[string]any{"plan_id": nil, "suggestions": []plans.Suggestion{}, "skipped": []plans.Skipped{},
			"note": "no plan of this statement is stored: EXPLAIN it on Plans (or capture it with auto_explain / pg_store_plans), then the suggestion reads that plan"}, nil)
		return
	}
	if err != nil {
		s.reply(w, r, nil, err)
		return
	}
	sug, skipped := p.suggestions()
	hypo, hypoWhy := s.hypoButton(p.Instance)
	if sug == nil {
		sug = []plans.Suggestion{}
	}
	if skipped == nil {
		skipped = []plans.Skipped{}
	}
	s.reply(w, r, map[string]any{"plan_id": p.PlanID, "datname": p.Datname, "analyzed": p.Analyzed, "source": p.Source, "captured_at": p.CapturedAt,
		"suggestions": sug, "skipped": skipped, "label": plans.NotChecked, "hypo": hypo, "hypo_reason": hypoWhy}, nil)
}

// hypoButton says whether the planner check works for an instance, and why not: the actions door on (the UI login and
// the instance's monitoring dsn, as EXPLAIN) and the instance's own switch (hypo_index in the config; off by default).
func (s *Server) hypoButton(name string) (bool, string) { return s.hypoButtonOn(s.doorsNow(), name) }

func (s *Server) hypoButtonOn(ds *doorSet, name string) (bool, string) {
	if b := s.planButtonsOn(ds, name); !b.Explain {
		return false, b.ExplainReason
	}
	if !ds.Hypo[name] {
		return false, fmt.Sprintf("the planner check is off on instance %s: it is turned on per instance in the config (hypo_index: true), off by default", name)
	}
	if ds.planPolicy(name) == "normalized" {
		return false, textNormalizedHypoWords
	}
	return true, ""
}

type hypoBody struct {
	PlanID int64  `json:"plan_id"`
	N      int    `json:"n"`
	Reason string `json:"reason"`
	DDL    string `json:"ddl"` // the suggestion the page shows: a plan re-captured since (its scans reordered) is refused
}

// HypoIndex is POST /api/plans/hypo: one suggestion checked by the planner through hypopg, every attempt audited.
func (a *Actions) HypoIndex(w http.ResponseWriter, r *http.Request) {
	if a == nil {
		writeErr(w, http.StatusForbidden, errors.New("actions are off on this server"))
		return
	}
	if r.Header.Get(loginHeader) == "" {
		writeErr(w, http.StatusForbidden, errors.New("the X-Pgvigil header is required"))
		return
	}
	if a.off != "" {
		writeErr(w, http.StatusForbidden, errors.New(a.off))
		return
	}
	user := a.s.sessionUser(r)
	if user == "" {
		writeErr(w, http.StatusUnauthorized, errors.New("login required"))
		return
	}
	var in hypoBody
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("body: %w", err))
		return
	}
	if in.PlanID <= 0 || in.N < 0 {
		writeErr(w, http.StatusBadRequest, errors.New("plan_id must be a positive plan_id and n a suggestion's number"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*plans.ExplainTimeout+time.Minute)
	defer cancel()
	p, err := a.s.planForSuggest(ctx, in.PlanID, nil, nil, nil)
	if errors.Is(err, errTextNone) {
		writeErr(w, http.StatusForbidden, errTextNone)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("no plan %d", in.PlanID))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := a.audit.Ping(ctx); err != nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("the actions log cannot be written (%v): nothing was run", err))
		return
	}
	// the repository's writer check, as the cancel and terminate door makes it (actions.go writerCheck)
	checkNote, refused := a.writerCheck(ctx, p.InstanceID, p.Instance, "hypo_index")
	if refused != nil {
		writeErr(w, http.StatusConflict, fmt.Errorf("nothing was run: %v", refused))
		return
	}
	sug, _ := p.suggestions()
	var ddl string
	res := actions.Result{Outcome: actions.Done}
	var hr plans.HypoResult
	ds := a.doorsNow() // the request's one door set
	switch on, why := a.s.hypoButtonOn(ds, p.Instance); {
	case !on:
		res = actions.Result{Outcome: actions.Refused, Detail: why}
	case len([]rune(strings.TrimSpace(in.Reason))) < actions.MinReason:
		res = actions.Result{Outcome: actions.Refused, Detail: fmt.Sprintf("a reason of at least %d characters is required", actions.MinReason)}
	case in.N >= len(sug):
		res = actions.Result{Outcome: actions.Refused, Detail: fmt.Sprintf("plan %d has %d suggestions: no suggestion %d", in.PlanID, len(sug), in.N)}
	case in.DDL != "" && in.DDL != sug[in.N].DDL:
		res = actions.Result{Outcome: actions.Refused, Detail: fmt.Sprintf("plan %d changed since the page read it (suggestion %d is now %s): reload the page", in.PlanID, in.N, sug[in.N].DDL)}
	case deref0(p.Query) == "":
		res = actions.Result{Outcome: actions.Refused, Detail: "the plan has no statement text (the query-text policy keeps none): nothing to plan"}
	default:
		ddl = sug[in.N].DDL
		hr, err = plans.Hypo(ctx, ds.PG[p.Instance].Monitor, ds.PG[p.Instance].Secret, deref0(p.Datname), deref0(p.Query), ddl, pgRefusal)
		switch {
		case err != nil:
			res = actions.Result{Outcome: actions.Failed, Detail: err.Error()}
		case !hr.Checked:
			res = actions.Result{Outcome: actions.Refused, Detail: hr.Note}
		default:
			res.Detail = hr.Note
		}
	}
	at := time.Now()
	req := actions.ExplainRequest{InstanceID: p.InstanceID, Instance: p.Instance, Datname: deref0(p.Datname), Reason: in.Reason, User: user, Client: clientIP(r)}
	row := actions.ExplainRow(at, req, res)
	row.Action = actions.Kind("hypo_index")
	stmt := ddl
	if q := collect.PolicyText(deref0(p.Query), ds.queryText(p.Instance)); q != "" { // the audit follows the query-text policy
		stmt = strings.TrimSpace(stmt + "\n-- for: " + q)
	}
	if rs := []rune(stmt); len(rs) > plans.MaxStatement {
		stmt = string(rs[:plans.MaxStatement])
	}
	row.Statement = strings.ReplaceAll(stmt, "\x00", "")
	payload, err := json.Marshal([]actions.ExplainLogRow{row})
	if err == nil {
		_, err = a.audit.Exec(context.WithoutCancel(ctx), actions.ImportSQL, p.InstanceID, at, string(payload), a.writer)
	}
	if err != nil {
		a.s.log.Error("plans: the hypo_index audit row was not written", "instance", p.Instance, "user", user, "outcome", res.Outcome, "detail", res.Detail, "err", err)
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("%s: %s; the audit row could not be written: %v%s", res.Outcome, res.Detail, err, checkSuffix(checkNote)))
		return
	}
	a.s.log.Info("plans: hypo_index", "instance", p.Instance, "plan", p.PlanID, "user", user, "outcome", res.Outcome, "detail", res.Detail)
	out := map[string]any{"outcome": string(res.Outcome), "detail": res.Detail, "ddl": ddl, "checked": hr.Checked,
		"cost_before": hr.CostBefore, "cost_after": hr.CostAfter, "used": hr.Used, "hypopg": hr.Hypopg}
	if checkNote != "" {
		out["writer_check"] = checkNote
	}
	code := http.StatusOK
	switch res.Outcome {
	case actions.Refused:
		code = http.StatusConflict
		if !hr.Checked && hr.Note != "" {
			code = http.StatusOK // no hypopg: a plain answer, the suggestion stays 'not planner-checked'
		}
	case actions.Failed:
		code = http.StatusBadGateway
	}
	if code != http.StatusOK {
		out["error"] = res.Detail
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(out)
}
