package web

// The actions door: POST /api/actions/cancel and /api/actions/terminate send pg_cancel_backend or
// pg_terminate_backend to one pid of a monitored server, GET /api/actions/log reads an instance's audit
// and whether its buttons are on. The work and its checks are internal/actions; this file is the HTTP
// side: the UI login, the X-Pgvigil header, the typed confirmation, and the audit row of every attempt.
//
// The rest of the server stays read-only: the audit is written through a second, small pool on the
// repository login that may call pgvigil.import_actions_log (the collector login, the config's
// repository dsn), never through the UI's read-only pool.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aachaemenes/pgvigil/internal/actions"
	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/aachaemenes/pgvigil/internal/repo"
	"github.com/aachaemenes/pgvigil/internal/secrets"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ActionsConfig turns the actions door on: LogDSN is the repository login that writes the audit (it
// must be allowed to EXECUTE pgvigil.import_actions_log), Doors the configured instances' logins.
type ActionsConfig struct {
	LogDSN string
	Doors  map[string]actions.Door
}

// Actions holds the door's state; a nil config leaves it off with the reason, and every route still
// answers (the log stays readable, the buttons say why they are disabled).
type Actions struct {
	s     *Server
	audit *pgxpool.Pool
	// writer is this binary's newest embedded migration, which the door's writes name: the repository refuses a web
	// process older than it (0763)
	writer string
	doors  map[string]actions.Door
	off    string // why the door is off on this server; "" = on
	run    func(ctx context.Context, d actions.Door, r actions.Request) actions.Result
	// ask is the repository's writer check before an action (nil: the store's own, askStore)
	ask func(ctx context.Context, instanceID int) error

	mu      sync.Mutex
	suCache map[string]suEntry // the superuser roles per instance, a minute old at most
}

// NewActions builds the door for s. It never returns nil: an error leaves the door off with the reason
// the routes then give, and is returned so serve can log it.
func (s *Server) NewActions(ctx context.Context, c *ActionsConfig) (*Actions, error) {
	a := &Actions{s: s, run: actions.Execute, suCache: map[string]suEntry{}}
	switch {
	case c == nil:
		a.off = "actions are off on this server (no actions configuration)"
		return a, nil
	case s.auth == nil:
		a.off = "actions need the UI login: this server runs with -no-login"
		return a, nil
	case strings.TrimSpace(c.LogDSN) == "":
		a.off = "actions need the repository login that writes the audit (the config's repository dsn)"
		return a, nil
	}
	a.doors = c.Doors
	pc, err := pgdsn.ParsePool(c.LogDSN, "the repository dsn (the actions audit login)")
	if err != nil {
		// the helper's words: why the string was refused and its cure, no byte of the string
		a.off = err.Error()
		return a, err
	}
	pc.ConnConfig.ConnectTimeout = 10 * time.Second
	rp := pc.ConnConfig.RuntimeParams
	rp["application_name"] = "pgvigil-serve-audit"
	rp["statement_timeout"] = "5000"
	rp["lock_timeout"] = "2000"
	pc.MaxConns = 2
	pool, err := pgdsn.NewPool(ctx, pc)
	if err != nil {
		a.off = "the audit login could not connect"
		return a, fmt.Errorf("actions audit: %w", err)
	}
	var may bool
	if a.writer, err = repo.LatestMigration(); err != nil {
		pool.Close()
		a.off = "the binary's migrations could not be read"
		return a, fmt.Errorf("actions audit: %w", err)
	}
	err = pool.QueryRow(ctx, `SELECT coalesce(has_function_privilege(to_regprocedure('pgvigil.import_actions_log(int, timestamptz, jsonb, text)'), 'EXECUTE'), false)`).Scan(&may)
	switch {
	case err != nil:
		pool.Close()
		a.off = "the audit login could not connect"
		return a, fmt.Errorf("actions audit: %w", err)
	case !may:
		pool.Close()
		a.off = "the audit login may not write the actions log: run 'pgvigil migrate' (0028) and give the config's repository dsn a login IN ROLE pgvigil_collector"
		return a, errors.New(a.off)
	}
	a.audit = pool
	return a, nil
}

// Close releases the audit pool.
func (a *Actions) Close() {
	if a != nil && a.audit != nil {
		a.audit.Close()
	}
}

// Cancel is POST /api/actions/cancel.
func (a *Actions) Cancel(w http.ResponseWriter, r *http.Request) { a.act(w, r, actions.Cancel) }

// Terminate is POST /api/actions/terminate.
func (a *Actions) Terminate(w http.ResponseWriter, r *http.Request) { a.act(w, r, actions.Terminate) }

type actionBody struct {
	InstanceID   int    `json:"instance_id"`
	PID          int    `json:"pid"`
	BackendStart string `json:"backend_start"`
	Reason       string `json:"reason"`
	Confirm      string `json:"confirm"`
}

func (a *Actions) act(w http.ResponseWriter, r *http.Request, kind actions.Kind) {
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
	var in actionBody
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("body: %w", err))
		return
	}
	if strings.ContainsRune(in.Reason, 0) || strings.ContainsRune(in.Confirm, 0) || strings.ContainsRune(in.BackendStart, 0) {
		writeErr(w, http.StatusBadRequest, errors.New("the request holds a NUL character: nothing was sent"))
		return
	}
	if in.InstanceID <= 0 {
		writeErr(w, http.StatusBadRequest, errors.New("instance_id must be a positive instance_id"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var name, engine string
	if err := a.s.pool.QueryRow(ctx, `SELECT name, engine FROM pgvigil.instances WHERE instance_id = $1`, in.InstanceID).Scan(&name, &engine); err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("no instance %d", in.InstanceID))
		return
	}
	// cancel and terminate are PostgreSQL's: a SQL Server instance has its own door (/api/mssql/actions), said as such
	if engine != "postgres" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("instance %s is a %s instance: its sessions are ended through the SQL Server actions, not this route; nothing was sent", name, engine))
		return
	}
	// the audit door first: an attempt that cannot be written is not made
	if err := a.audit.Ping(ctx); err != nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("the actions log cannot be written (%v): nothing was sent", err))
		return
	}
	// then the repository's writer check: its refusal of a web process older than it stops the action; any other
	// failure of the check lets the action go as before, said on the page and in the log
	checkNote, refused := a.writerCheck(ctx, in.InstanceID, name, string(kind))
	if refused != nil {
		writeErr(w, http.StatusConflict, fmt.Errorf("nothing was sent: %v", refused))
		return
	}
	req := actions.Request{InstanceID: in.InstanceID, Instance: name, Kind: kind, PID: in.PID, Reason: in.Reason,
		User: user, Client: clientIP(r)}
	var res actions.Result
	if bs, err := time.Parse(time.RFC3339Nano, in.BackendStart); err != nil {
		res = actions.Result{Outcome: actions.Refused, Detail: "backend_start of the row shown is missing or not a timestamp"}
	} else if req.BackendStart = bs; strings.TrimSpace(in.Confirm) != strconv.Itoa(in.PID) {
		res = actions.Result{Outcome: actions.Refused, Detail: fmt.Sprintf("the typed confirmation is not the pid %d", in.PID)}
	} else {
		res = a.run(ctx, a.doorsNow().PG[name], req) // the door read once, here
	}
	at := time.Now()
	payload, err := actions.Payload(actions.Row(at, req, res))
	if err == nil {
		_, err = a.audit.Exec(context.WithoutCancel(ctx), actions.ImportSQL, in.InstanceID, at, string(payload), a.writer)
	}
	if err != nil {
		a.s.log.Error("actions: the audit row was not written", "instance", name, "action", kind, "pid", in.PID, "user", user,
			"outcome", res.Outcome, "detail", res.Detail, "err", err)
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("%s: %s; the audit row could not be written: %v%s", res.Outcome, res.Detail, err, checkSuffix(checkNote)))
		return
	}
	a.s.log.Info("actions: attempt", "instance", name, "action", kind, "pid", in.PID, "user", user, "outcome", res.Outcome, "detail", res.Detail)
	code := http.StatusOK
	switch res.Outcome {
	case actions.Refused:
		code = http.StatusConflict
	case actions.Failed:
		code = http.StatusBadGateway
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	out := map[string]string{"outcome": string(res.Outcome), "detail": res.Detail}
	if code != http.StatusOK {
		out["error"] = res.Detail
	}
	if checkNote != "" {
		out["writer_check"] = checkNote
	}
	_ = json.NewEncoder(w).Encode(out)
}

// writerCheck asks the repository, before an action, whether this web process may write the actions log: the
// four-argument import_actions_log with an empty payload, which writes nothing (0763). Its refusal of a web process
// older than the repository comes back as refused - logged, and the action is not made. Any other failure comes back
// as a note and the action goes as before: a kill in an incident is never held by the check.
func (a *Actions) writerCheck(ctx context.Context, instanceID int, name, what string) (note string, refused error) {
	ask := a.ask
	if ask == nil {
		ask = a.askStore
	}
	err := ask(ctx, instanceID)
	switch {
	case err == nil:
		return "", nil
	case repo.OlderWriterRefused(err):
		a.s.log.Error("actions: the repository refused this web process before the action: nothing was sent", "instance", name,
			"action", what, "err", err)
		return "", err
	}
	note = fmt.Sprintf("the repository's writer check could not be made (%v): the action was sent as before", err)
	a.s.log.Warn("actions: "+note, "instance", name, "action", what)
	return note, nil
}

// askStore is writerCheck's call through the audit pool.
func (a *Actions) askStore(ctx context.Context, instanceID int) error {
	_, err := a.audit.Exec(ctx, actions.ImportSQL, instanceID, time.Now(), "[]", a.writer)
	return err
}

// checkSuffix is the note of a failed writer check, after the words of an answer.
func checkSuffix(note string) string {
	if note == "" {
		return ""
	}
	return "; " + note
}

// sqlActionsLog is one instance's audit, newest first.
const sqlActionsLog = `
SELECT action_id, at, ui_user, client, action, pid, backend_start, target_user, target_app, reason, outcome, detail
  FROM pgvigil.actions_log
 WHERE instance_id = $1
 ORDER BY at DESC, action_id DESC
 LIMIT 500`

// Log is GET /api/actions/log?instance=N: whether the instance's buttons are on (and why not), the
// superuser roles of the server (their sessions' buttons stay disabled), and the audit rows.
func (a *Actions) Log(w http.ResponseWriter, r *http.Request) {
	if a == nil {
		writeErr(w, http.StatusForbidden, errors.New("actions are off on this server"))
		return
	}
	id, _, _, err := params(r, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx := r.Context()
	out := struct {
		Enabled    bool     `json:"enabled"`
		Reason     string   `json:"reason,omitempty"`
		Superusers []string `json:"superusers"`
		Log        *table   `json:"log"`
	}{Superusers: []string{}}
	var name string
	if err := a.s.pool.QueryRow(ctx, `SELECT name FROM pgvigil.instances WHERE instance_id = $1`, id).Scan(&name); err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("no instance %d", id))
		return
	}
	door := a.doorsNow().PG[name]
	switch {
	case a.off != "":
		out.Reason = a.off
	case door.Off(name) != "":
		out.Reason = door.Off(name)
	case strings.TrimSpace(door.Monitor) == "":
		// as actions.Execute: an empty string would let the driver sign in from serve's own environment
		out.Reason = fmt.Sprintf("instance %s: the monitoring dsn resolved to an empty string", name)
	default:
		out.Enabled = true
		su, err := a.superusers(ctx, name, door.Monitor, door.Secret)
		if err != nil {
			out.Enabled, out.Reason = false, "the monitoring login could not read the server's roles: "+err.Error()
		} else {
			out.Superusers = su
		}
	}
	out.Log, err = a.s.query(ctx, sqlActionsLog, id)
	a.s.reply(w, r, out, err)
}

// superusers lists the server's superuser roles through the monitoring login (pg_roles is readable by any
// login), kept a minute per instance: the Running queries page asks on every refresh. sec: the login's password_secret
// (nil = none), set on the parsed config.
func (a *Actions) superusers(ctx context.Context, instance, dsn string, sec *secrets.Ref) ([]string, error) {
	if strings.TrimSpace(dsn) == "" { // never the driver's defaults (serve's environment, its local socket)
		return nil, errors.New("the monitoring dsn resolved to an empty string")
	}
	a.mu.Lock()
	if c, ok := a.suCache[instance]; ok && time.Since(c.at) < time.Minute {
		a.mu.Unlock()
		return c.names, nil
	}
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cfg, err := pgdsn.Parse(dsn, "the monitoring dsn")
	if err != nil {
		return nil, err
	}
	if err := secrets.FillPG(ctx, cfg, dsn, sec); err != nil {
		return nil, err
	}
	cfg.ConnectTimeout = 10 * time.Second
	cfg.RuntimeParams["application_name"] = "pgvigil-actions-check"
	cfg.RuntimeParams["statement_timeout"] = "5000"
	conn, err := pgdsn.ConnectInstance(ctx, cfg) // pg_roles is pg_catalog's, whatever the database's path
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	rows, err := conn.Query(ctx, `SELECT rolname FROM pg_roles WHERE rolsuper ORDER BY rolname`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if names == nil {
		names = []string{}
	}
	a.mu.Lock()
	a.suCache[instance] = suEntry{at: time.Now(), names: names}
	a.mu.Unlock()
	return names, nil
}

type suEntry struct {
	at    time.Time
	names []string
}
