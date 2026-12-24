package web

import (
	"errors"
	"net/http"
	"strings"
	"time"
)

// The waiting-tasks API (task 177, darling-open D01; migration 0108). web.go wires the route in Handler:
//   GET /api/waiting?instance=N[&from=..&to=..][&at=<RFC 3339>][&wait=<wait type>][&part=...] -> s.Waiting
// A SQL Server instance's parts: snapshots (each read of the range: tasks, sessions, THREADPOOL, the longest wait),
// tasks (one read's waiting tasks: the newest read at or before at, else at or before the range's end; wait narrows
// to one wait type),
// bytype (the range's wait types over the stored reads). A PostgreSQL instance's: pg (the waiting backends of one
// running-queries sample, the same at and wait rules; wait is '<type>:<event>' or the event) and pgbytype. Each read
// returns no row for the other engine, so the page asks for its engine's parts only.

// waitingWait reads wait=: a wait type or a PostgreSQL '<type>:<event>', 1..120 characters of [A-Za-z0-9_:].
func waitingWait(r *http.Request) (*string, error) {
	v := r.URL.Query().Get("wait")
	if v == "" {
		return nil, nil
	}
	if len(v) > 120 || strings.Trim(v, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_:") != "" {
		return nil, errors.New("wait must be a wait type (letters, digits, '_' and ':')")
	}
	return &v, nil
}

// sqlWaitingOwnHidden: the tasks / backends the default hid; the read's own tasks in all (the tiles' 'includes n of
// pgvigil's own'); since: when the repository began to mark them (a read before it marks none). Counts only: it returns
// no text of the two functions it reads.
const sqlWaitingOwnHidden = `SELECT (SELECT count(*) FROM pgvigil.mssql_waiting_at($1, $2, $3) w WHERE w.hide AND NOT $4::boolean) AS tasks,
       (SELECT count(*) FROM pgvigil.pg_waiting_at($1, $2, $3) w WHERE w.hide AND NOT $4::boolean) AS pg,
       (SELECT count(*) FROM pgvigil.mssql_waiting_at($1, $2, $3) w WHERE w.is_own) AS own_tasks, ` + ownSince + ` AS since`

// Waiting is the Waiting tasks tab of either engine.
func (s *Server) Waiting(w http.ResponseWriter, r *http.Request) {
	id, from, to, err := params(r, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	wait, err := waitingWait(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var at *time.Time
	if v := r.URL.Query().Get("at"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("at must be an RFC 3339 time"))
			return
		}
		at = &t
	} else {
		at = &to // no read named: the newest read of the range, never one after it
	}
	// own=1 shows pgvigil's own sessions (B24 OWN, 0265: is_own decided by the collector); by default they are hidden
	// unless a reason shows them (the functions' hide); own_hidden counts what the default hid, per engine
	own := r.URL.Query().Get("own") == "1"
	s.multiPart(w, r, []part{
		{"snapshots", `SELECT * FROM pgvigil.mssql_waiting_snapshots($1, $2, $3)`, []any{id, from, to}},
		{"tasks", `SELECT * FROM pgvigil.mssql_waiting_at($1, $2, $3) w WHERE $4::boolean OR NOT w.hide /* text: statement=stmt */`, []any{id, at, wait, own}},
		{"bytype", `SELECT * FROM pgvigil.mssql_waiting_by_type($1, $2, $3, $4)`, []any{id, from, to, own}},
		{"pg", `SELECT * FROM pgvigil.pg_waiting_at($1, $2, $3) w WHERE $4::boolean OR NOT w.hide /* text: query=livestmt */`, []any{id, at, wait, own}},
		{"pgbytype", `SELECT * FROM pgvigil.pg_waiting_by_type($1, $2, $3, $4)`, []any{id, from, to, own}},
		{"own_hidden", sqlWaitingOwnHidden, []any{id, at, wait, own}},
	})
}
