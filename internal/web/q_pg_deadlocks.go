package web

// The Deadlocks page of a PostgreSQL instance (task 161; DBA Dash's Deadlocks report, graph and charts): every
// 'deadlock detected' the log reader stored (pgvigil.log_events, kind deadlock) in the range, each taken apart from its
// DETAIL lines - PostgreSQL writes, for every process of the cycle, "Process P waits for MODE on LOCK; blocked by
// process Q." and then "Process P: <statement>" in the same order, the first being the process that found the deadlock
// and was cancelled (the victim) - into participants and the locks between them, drawn as the SQL Server page's graph
// draws (web/src/deadlock_graph.ts); grouped by the statements and relations involved; counted by database, user,
// application and relation.
//
// What the log does not carry is said as such: the holder's own lock mode (a transaction lock's holder holds
// ExclusiveLock on its transaction, any other's is 'a conflicting mode'); the application (not in the prefixes the
// reader takes: it comes from the activity samples, the pid seen within 90 seconds before the deadlock, and is 'not
// sampled' otherwise); the other processes' user and database (the same samples; the deadlock's database otherwise).
// A relation is named from a lock on a relation, a page or a tuple (its OID resolved through the tables collection),
// else from a CONTEXT line where the event keeps one ('while updating tuple (0,2) in relation "t"'), else from the
// statement's target (UPDATE / DELETE FROM / INSERT INTO / FROM ... FOR UPDATE / LOCK), marked 'from the statement'.
// Under the query_text policies 'normalized' and 'none' the wait lines are kept with the numbers the server computes, so
// the graph is drawn under both (logparse.DeadlockDetail): the statements are normalized or gone, an advisory lock's
// fields and the CONTEXT line's relation are marks. A deadlock an earlier version stored under normalized holds '?' for
// every number: its processes are named by their place in the cycle; one it stored under none has no detail at all.
//
//   GET /api/pg/deadlocks?instance=N&from=&to=   deadlocks (the newest 500, each with its processes and resources),
//                                                groups, by_database, by_user, by_application, by_relation, trend

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// pgDlProc is one process of a deadlock in the row shape deadlock_graph.ts's graphFromRows reads.
type pgDlProc struct {
	Process      string  `json:"process"`
	Spid         *int    `json:"spid"`
	Victim       bool    `json:"victim"`
	Login        *string `json:"login"`
	Host         *string `json:"host"`
	Program      *string `json:"program"`
	Database     *string `json:"database"`
	WaitsOn      *string `json:"waits_on"`
	WaitsMode    *string `json:"waits_mode"`
	WaitMS       *int    `json:"wait_ms"`
	WaitResource *string `json:"wait_resource"`
	Statement    *string `json:"statement"`
	Proc         *string `json:"proc"`
	BlockedBy    string  `json:"blocked_by"`
	Relation     *string `json:"relation"`
	RelationFrom *string `json:"relation_from"` // lock | context | statement
	lockKind     string
	lockRel      *pgRelRef
}

type pgDlRef struct {
	Process string  `json:"process"`
	Spid    *int    `json:"spid"`
	Mode    *string `json:"mode"`
}

// pgDlRes is one lock of a deadlock: its kind, the object as the log names it, who holds it and who waits for it.
type pgDlRes struct {
	Type    string    `json:"type"`
	Object  *string   `json:"object"`
	Index   *string   `json:"index"`
	Mode    *string   `json:"mode"`
	Owners  []pgDlRef `json:"owners"`
	Waiters []pgDlRef `json:"waiters"`
}

type pgRelRef struct{ rel, db int64 }

// pgDeadlock is one deadlock taken apart.
type pgDeadlock struct {
	Processes []*pgDlProc `json:"processes"`
	Resources []*pgDlRes  `json:"resources"`
	Parsed    bool        `json:"parsed"` // false: no DETAIL line of the cycle's shape (none stored, or a cut entry)
}

var (
	// "Process 123 waits for ShareLock on transaction 456; blocked by process 789." (numbers '?' in an earlier version's
	// row under 'normalized')
	dlWaitRE = regexp.MustCompile(`^Process (\d+|\?) waits for (\w+) on (.+?); blocked by process (\d+|\?)\.?$`)
	dlStmtRE = regexp.MustCompile(`^Process (\d+|\?):(?: (.*))?$`)
	// an earlier version's row under 'normalized', and the demo's, stand on one line: split again at the lines' starts
	dlSplitRE = regexp.MustCompile(`\s+(Process (?:\d+|\?)(?: waits for |:)|CONTEXT: |HINT: )`)
	// the lock tags of DescribeLockTag that carry a relation
	dlRelRE = regexp.MustCompile(`^(?:extension of |page \S+ of |tuple \(\S+\) of )?relation (\d+|\?) of database (\d+|\?)$`)
	// the lock-wait contexts of lmgr.c (XactLockTableWaitErrorCb's texts)
	dlCtxRE = regexp.MustCompile(`(?m)while (?:(?:updating|locking|deleting|inserting index|checking uniqueness of|rechecking updated|inserting) tuple \([^)]*\)|locking updated version \([^)]*\) of tuple|checking exclusion constraint on tuple \([^)]*\)) in relation "([^"]+)"`)
	// a statement's target: UPDATE / DELETE FROM / INSERT INTO / LOCK [TABLE] name, or the first FROM name of a SELECT
	// that is not a function call (from now()); leading comments and a BEGIN; are skipped
	dlTargetRE = regexp.MustCompile(`(?is)^(?:update\s+(?:only\s+)?|delete\s+from\s+(?:only\s+)?|insert\s+into\s+|lock\s+(?:table\s+)?(?:only\s+)?)((?:"[^"]+"|[\w$]+)(?:\.(?:"[^"]+"|[\w$]+))?)`)
	dlFromRE   = regexp.MustCompile(`(?is)\bfrom\s+(?:only\s+)?((?:"[^"]+"|[\w$]+)(?:\.(?:"[^"]+"|[\w$]+))?)\s*(\(?)`)
	dlLeadRE   = regexp.MustCompile(`(?is)^(?:\s+|/\*.*?\*/|--[^\n]*\n?|begin\s*;|start\s+transaction\s*;)+`)
	dlNumRE    = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)
	dlStrRE    = regexp.MustCompile(`'(?:[^']|'')*'`)
	dlSpaceRE  = regexp.MustCompile(`\s+`)
)

// stmtTarget is the relation a statement works on, "" when it names none this reading can tell
func stmtTarget(st string) string {
	st = dlLeadRE.ReplaceAllString(st, "")
	if m := dlTargetRE.FindStringSubmatch(st); m != nil {
		return strings.ReplaceAll(m[1], `"`, "")
	}
	if len(st) >= 6 && strings.EqualFold(st[:6], "select") {
		for _, m := range dlFromRE.FindAllStringSubmatch(st, -1) {
			if m[2] == "" { // not a function call
				return strings.ReplaceAll(m[1], `"`, "")
			}
		}
	}
	return ""
}

func deref0i(p *int) int {
	if p == nil {
		return -1
	}
	return *p
}

func strp(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

// lockKindOf is the lock tag's kind: transaction, relation, tuple, page, advisory, ... (no word 'lock' in it: the graph
// adds its own)
func lockKindOf(tag string) string {
	for _, k := range []string{"virtual transaction", "speculative token", "extension of relation", "advisory lock", "user lock",
		"remote transaction", "applying transaction", "tuple", "page", "relation", "transaction", "object", "pg_database.datfrozenxid"} {
		if strings.HasPrefix(tag, k) {
			return strings.TrimSuffix(k, " lock")
		}
	}
	return "other"
}

// pgDeadlockRoles are the read rule's roles of a deadlock event's statement, detail and kind (textread.go)
var pgDeadlockRoles = []string{"livestmt", "logdetail", "logkind"}

// opensPgStatement: a statement line's process number is this process's ('?' where its wait line has no number)
func opensPgStatement(p *pgDlProc, n string) bool {
	if p.Spid == nil {
		return n == "?"
	}
	return strconv.Itoa(*p.Spid) == n
}

// pgDeadlockSig is a deadlock's group: its statements' shapes, relations and lock modes; one that names no statement and
// no relation is a group of its own (its event's key), never one with every other such
func pgDeadlockSig(shapes []string, rels, modes, key string) string {
	sig := strings.Join(shapes, " | ") + " || " + rels + " || " + modes
	if rels == "" && !slices.ContainsFunc(shapes, func(sh string) bool { return sh != noStatementText }) {
		sig += " || " + key
	}
	return sig
}

// noStatementText stands for a process's statement the row does not hold
const noStatementText = "(no statement text)"

// pgStatementCut is the shortest statement, in bytes, the server's default track_activity_query_size (1024) can have cut:
// its last byte is the text's end, and a character of up to four bytes is never split. A statement's length is counted with
// a byte more a line: the reader takes a carriage return off each line's end
const pgStatementCut = 1024 - 1 - 3

// pgLineInText: the lines that follow stand in cur's text, not in the report's: cur ends inside a literal, a comment or
// a quoted name, is too short to have been cut there, and a later line opens the next process (n statements are open)
func pgLineInText(cur *pgDlProc, procs []*pgDlProc, n int, later []string) bool {
	if cur == nil || cur.Statement == nil || n >= len(procs) || len(*cur.Statement)+strings.Count(*cur.Statement, "\n") >= pgStatementCut || !collect.StatementOpen(*cur.Statement) {
		return false
	}
	for _, l := range later {
		if m := dlStmtRE.FindStringSubmatch(strings.TrimRight(l, " \t")); m != nil && opensPgStatement(procs[n], m[1]) {
			return true
		}
	}
	return false
}

// parsePgDeadlock takes a deadlock's DETAIL lines (and a CONTEXT line where the event keeps one) apart. victimPID is the
// pid of the entry (the process that logged the ERROR); statement is the entry's STATEMENT. A statement may hold any
// line, so the wait lines are read from the top only, and a 'Process N:' line opens a statement only where N is the next
// process in the wait lines' order (the server's own). A line of the report's own that stands in a statement that ends
// inside a literal or a comment there, too short to have been cut there by the server, is a line of that statement where
// a later line opens the next process (pgLineInText). Any other is a line of the statement it stands in.
func parsePgDeadlock(detail, statement string, victimPID int) pgDeadlock {
	var d pgDeadlock
	var stmts []*pgDlProc
	var cur *pgDlProc
	ctxRel := ""
	detail = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(detail)
	head, rest := detail, ""
	if i := strings.Index(detail, "\nCONTEXT:"); i >= 0 {
		head, rest = detail[:i], detail[i:]
	}
	if !strings.Contains(head, "\n") {
		detail = dlSplitRE.ReplaceAllString(head, "\n$1") + rest
	}
	// the relation's mark (a detail stored under normalized or none) is no name
	if m := dlCtxRE.FindStringSubmatch(detail); m != nil && m[1] != logparse.DeadlockRelationToken {
		ctxRel = m[1]
	}
	waitsOver := false
	stmtByPid := map[int]int{} // pid -> its index in stmts (a continuation line replaces the statement's pointer)
	lines := strings.Split(detail, "\n")
	for i, raw := range lines {
		l := strings.TrimRight(raw, " \t")
		inText := pgLineInText(cur, d.Processes, len(stmts), lines[i+1:])
		if !inText && (strings.HasPrefix(l, "CONTEXT: ") || l == "CONTEXT:" || strings.HasPrefix(l, "HINT: ")) {
			cur, waitsOver = nil, true
			continue
		}
		if m := dlWaitRE.FindStringSubmatch(l); m != nil && !waitsOver {
			p := &pgDlProc{WaitsMode: strp(m[2]), WaitResource: strp(m[3]), BlockedBy: m[4], lockKind: lockKindOf(m[3])}
			if n, err := strconv.Atoi(m[1]); err == nil {
				p.Spid = &n
			}
			p.WaitsOn = strp(m[3])
			if rm := dlRelRE.FindStringSubmatch(m[3]); rm != nil {
				rel, e1 := strconv.ParseInt(rm[1], 10, 64)
				db, e2 := strconv.ParseInt(rm[2], 10, 64)
				if e1 == nil && e2 == nil {
					p.lockRel = &pgRelRef{rel, db}
				}
			}
			d.Processes = append(d.Processes, p)
			cur = nil
			continue
		}
		if l != "" {
			waitsOver = true
		}
		if m := dlStmtRE.FindStringSubmatch(l); m != nil && len(stmts) < len(d.Processes) && opensPgStatement(d.Processes[len(stmts)], m[1]) && !inText {
			st := strings.TrimPrefix(strings.TrimPrefix(raw, "Process "+m[1]+":"), " ")
			p := &pgDlProc{Statement: &st}
			stmts = append(stmts, p)
			if n, err := strconv.Atoi(m[1]); err == nil {
				stmtByPid[n] = len(stmts) - 1
			}
			cur = p
			continue
		}
		if cur != nil { // a statement of several lines, each as written: its length tells a cut one
			v := *cur.Statement + "\n" + raw
			cur.Statement = &v
		}
	}
	for _, p := range stmts {
		v := strings.TrimRight(*p.Statement, " \t\n")
		p.Statement = &v
	}
	if len(d.Processes) == 0 {
		return d
	}
	d.Parsed = true
	// a statement by its pid where the log has numbers, else by its place (the statements follow the waits in order)
	for i, p := range d.Processes {
		if k, ok := stmtByPid[deref0i(p.Spid)]; ok && p.Spid != nil {
			p.Statement = stmts[k].Statement
		} else if p.Spid == nil && i < len(stmts) {
			p.Statement = stmts[i].Statement
		}
		if p.Statement != nil && strings.TrimSpace(*p.Statement) == "" {
			p.Statement = nil
		}
		if p.Spid != nil {
			p.Process = "process " + strconv.Itoa(*p.Spid)
		} else {
			p.Process = "process #" + strconv.Itoa(i+1)
		}
	}
	// blocked by: the pid, or under '?' the next process of the cycle (PostgreSQL prints the cycle in order)
	for i, p := range d.Processes {
		next := d.Processes[(i+1)%len(d.Processes)]
		if n, err := strconv.Atoi(p.BlockedBy); err == nil {
			p.BlockedBy = "process " + strconv.Itoa(n)
		} else {
			p.BlockedBy = next.Process
		}
	}
	// the victim: the entry's own pid, else the first process (the one that found the cycle)
	victim := 0
	for i, p := range d.Processes {
		if p.Spid != nil && *p.Spid == victimPID {
			victim = i
			break
		}
	}
	d.Processes[victim].Victim = true
	if d.Processes[victim].Statement == nil && strings.TrimSpace(statement) != "" {
		st := statement
		d.Processes[victim].Statement = &st
	}
	// the relation of each wait: the lock's own (resolved later), the CONTEXT line's (the victim's wait), the statement's target
	for i, p := range d.Processes {
		switch {
		case p.lockRel != nil:
			from := "lock"
			p.RelationFrom = &from
		case ctxRel != "" && i == victim:
			r, from := ctxRel, "context"
			p.Relation, p.RelationFrom = &r, &from
		case p.Statement != nil:
			if t := stmtTarget(*p.Statement); t != "" {
				r, from := t, "statement"
				p.Relation, p.RelationFrom = &r, &from
			}
		}
	}
	// the locks: one per lock tag, its waiters and its holders (a transaction's holder holds ExclusiveLock on it)
	byTag := map[string]*pgDlRes{}
	for _, p := range d.Processes {
		tag := deref(p.WaitResource)
		// a tag whose numbers are marks ('transaction ?' in an earlier version's row, an advisory lock's fields under
		// normalized and none) names no one lock: one lock per holder, or the cycle merges into one
		if strings.Contains(tag, "?") || strings.Contains(tag, logparse.DeadlockFieldToken) {
			tag += " | " + p.BlockedBy
		}
		res, ok := byTag[tag]
		if !ok {
			res = &pgDlRes{Type: p.lockKind, Object: p.WaitResource, Owners: []pgDlRef{}, Waiters: []pgDlRef{}}
			byTag[tag] = res
			d.Resources = append(d.Resources, res)
		}
		res.Waiters = append(res.Waiters, pgDlRef{Process: p.Process, Spid: p.Spid, Mode: p.WaitsMode})
		mode := "a conflicting mode"
		if p.lockKind == "transaction" {
			mode = "ExclusiveLock"
		}
		var holderSpid *int
		for _, q := range d.Processes {
			if q.Process == p.BlockedBy {
				holderSpid = q.Spid
			}
		}
		dup := false
		for _, o := range res.Owners {
			if o.Process == p.BlockedBy {
				dup = true
			}
		}
		if !dup {
			res.Owners = append(res.Owners, pgDlRef{Process: p.BlockedBy, Spid: holderSpid, Mode: &mode})
		}
	}
	return d
}

// dlShape is a statement's shape for grouping: literals and numbers as ?, white space folded, the first 300 characters.
func dlShape(s string) string {
	s = dlStrRE.ReplaceAllString(s, "?")
	s = dlNumRE.ReplaceAllString(s, "?")
	s = strings.TrimSpace(dlSpaceRE.ReplaceAllString(s, " "))
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300])
	}
	return s
}

const sqlPgDeadlockEvents = `
SELECT e.snapshot_at, e.event_key, e.pid, e.usename, e.datname, e.client, e.statement, e.detail
  FROM pgvigil.log_events e
 WHERE e.instance_id = $1 AND e.kind = 'deadlock' AND e.snapshot_at >= $2 AND e.snapshot_at < $3
 ORDER BY e.snapshot_at DESC, e.event_key
 LIMIT 501`

// the application, user and database of a participant: the newest activity sample of its pid within 90 s before
const sqlPgDeadlockSamples = `
SELECT x.k, x.pid, s.application_name, s.usename, s.datname
  FROM unnest($2::text[], $3::int[], $4::timestamptz[]) AS x(k, pid, at)
  CROSS JOIN LATERAL (SELECT a.application_name, a.usename, a.datname FROM pgvigil.activity_sample a
                       WHERE a.instance_id = $1 AND a.pid = x.pid
                         AND a.snapshot_at >= x.at - interval '90 seconds' AND a.snapshot_at <= x.at + interval '5 seconds'
                       ORDER BY a.snapshot_at DESC LIMIT 1) s`

const sqlPgDeadlockRels = `
SELECT t.dbid, t.relid, t.schema_name || '.' || t.table_name
  FROM pgvigil.tables t
  JOIN unnest($2::bigint[], $3::bigint[]) AS x(db, rel) ON t.dbid = x.db AND t.relid = x.rel
 WHERE t.instance_id = $1`

// every deadlock of the range, by step: the total and the trend (the list, the groups and the breakdowns read the
// newest 500)
const sqlPgDeadlockTrend = `
SELECT floor(extract(epoch FROM e.snapshot_at) / $4)::bigint * $4 AS bucket, count(*) AS n
  FROM pgvigil.log_events e
 WHERE e.instance_id = $1 AND e.kind = 'deadlock' AND e.snapshot_at >= $2 AND e.snapshot_at < $3
 GROUP BY 1`

// the deadlock counter of pg_stat_database (dbstats: the rise per database, in the window) beside the log's count
const sqlPgDeadlockCounter = `
SELECT coalesce(sum(d.hi - d.lo), 0)::bigint AS counted, count(*) AS databases
  FROM (SELECT s.dbid, s.epoch, max(s.deadlocks) AS hi, min(s.deadlocks) AS lo
          FROM pgvigil.dbstats s
         WHERE s.instance_id = $1 AND s.snapshot_at >= $2 AND s.snapshot_at <= $3
         GROUP BY s.dbid, s.epoch) d`

type pgDlEvent struct {
	At       time.Time   `json:"event_at"`
	Key      string      `json:"event_key"`
	PID      *int        `json:"victim_pid"`
	User     *string     `json:"victim_user"`
	Database *string     `json:"database"`
	Client   *string     `json:"client"`
	Program  *string     `json:"victim_program"`
	VStmt    *string     `json:"victim_statement"`
	Count    int         `json:"process_count"`
	Rels     string      `json:"relations"`
	Modes    string      `json:"lock_modes"`
	Sig      string      `json:"signature"`
	Group    int         `json:"group"`
	Procs    []*pgDlProc `json:"processes"`
	Res      []*pgDlRes  `json:"resources"`
	Parsed   bool        `json:"parsed"`
	stmt     string      // the entry's STATEMENT
}

type dlCount struct {
	Name  string    `json:"name"`
	Count int       `json:"deadlocks"`
	Procs int       `json:"processes"`
	Last  time.Time `json:"last"`
}

type dlGroup struct {
	Group      int       `json:"group"`
	Count      int       `json:"deadlocks"`
	First      time.Time `json:"first"`
	Last       time.Time `json:"last"`
	Statements []string  `json:"statements"`
	Relations  string    `json:"relations"`
	Modes      string    `json:"lock_modes"`
	Databases  string    `json:"databases"`
	Users      string    `json:"users"`
	Sig        string    `json:"signature"`
	Latest     string    `json:"latest_key"`
	LatestAt   time.Time `json:"latest_at"`
}

// PgDeadlocks is GET /api/pg/deadlocks.
func (s *Server) PgDeadlocks(w http.ResponseWriter, r *http.Request) {
	id, from, to, err := params(r, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx := r.Context()
	var engine string
	if err := s.pool.QueryRow(ctx, `SELECT engine FROM pgvigil.instances WHERE instance_id = $1`, id).Scan(&engine); err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("no instance %d", id))
		return
	}
	if engine != "postgres" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("instance %d is a %s instance: its deadlocks are on the SQL Server Deadlocks tab", id, engine))
		return
	}
	// TEXT-NOW: the statement and the detail (each process's statement) under the instance's policy now (textread.go)
	tr, err := s.textRuleOf(ctx, s.doorsNow())
	if err != nil {
		s.reply(w, r, nil, fmt.Errorf("deadlocks: %w", err))
		return
	}
	rows, err := s.pool.Query(ctx, sqlPgDeadlockEvents, id, from, to)
	if err != nil {
		s.reply(w, r, nil, fmt.Errorf("deadlocks: %w", err))
		return
	}
	var evs []*pgDlEvent
	for rows.Next() {
		var (
			at                  time.Time
			key                 string
			pid                 *int
			usr, db, cl, st, dt *string
		)
		if err := rows.Scan(&at, &key, &pid, &usr, &db, &cl, &st, &dt); err != nil {
			rows.Close()
			s.reply(w, r, nil, fmt.Errorf("deadlocks: %w", err))
			return
		}
		vp := 0
		if pid != nil {
			vp = *pid
		}
		v := tr.row(id, pgDeadlockRoles, []any{deref(st), deref(dt), string(logparse.Deadlock)})
		st, dt = strOf(v[0]), strOf(v[1])
		d := parsePgDeadlock(deref(dt), deref(st), vp)
		e := &pgDlEvent{At: at, Key: key, PID: pid, User: usr, Database: db, Client: cl, Procs: d.Processes, Res: d.Resources, Parsed: d.Parsed, stmt: deref(st)}
		if e.Procs == nil {
			e.Procs, e.Res = []*pgDlProc{}, []*pgDlRes{}
		}
		evs = append(evs, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		s.reply(w, r, nil, fmt.Errorf("deadlocks: %w", err))
		return
	}
	more := len(evs) > 500
	if more {
		evs = evs[:500]
	}
	// the participants' application / user / database from the activity samples, the relations' names from the tables
	var ks []string
	var ps []int
	var ats []time.Time
	var dbs, rels []int64
	for _, e := range evs {
		if !e.Parsed && e.PID != nil {
			ks, ps, ats = append(ks, e.Key), append(ps, *e.PID), append(ats, e.At)
		}
		for _, p := range e.Procs {
			if p.Spid != nil {
				ks, ps, ats = append(ks, e.Key), append(ps, *p.Spid), append(ats, e.At)
			}
			if p.lockRel != nil {
				dbs, rels = append(dbs, p.lockRel.db), append(rels, p.lockRel.rel)
			}
		}
	}
	type sample struct{ app, user, db *string }
	samples := map[string]sample{}
	if len(ks) > 0 {
		srows, err := s.pool.Query(ctx, sqlPgDeadlockSamples, id, ks, ps, ats)
		if err != nil {
			s.reply(w, r, nil, fmt.Errorf("samples: %w", err))
			return
		}
		for srows.Next() {
			var k string
			var pid int
			var sm sample
			if err := srows.Scan(&k, &pid, &sm.app, &sm.user, &sm.db); err != nil {
				srows.Close()
				s.reply(w, r, nil, fmt.Errorf("samples: %w", err))
				return
			}
			samples[k+"|"+strconv.Itoa(pid)] = sm
		}
		srows.Close()
	}
	relName := map[pgRelRef]string{}
	if len(rels) > 0 {
		rrows, err := s.pool.Query(ctx, sqlPgDeadlockRels, id, dbs, rels)
		if err != nil {
			s.reply(w, r, nil, fmt.Errorf("relations: %w", err))
			return
		}
		for rrows.Next() {
			var db, rel int64
			var n string
			if err := rrows.Scan(&db, &rel, &n); err != nil {
				rrows.Close()
				s.reply(w, r, nil, fmt.Errorf("relations: %w", err))
				return
			}
			relName[pgRelRef{rel, db}] = n
		}
		rrows.Close()
	}
	notSampled := "not sampled"
	groups := map[string]*dlGroup{}
	var gl []*dlGroup
	byDB, byUser, byApp, byRel := map[string]*dlCount{}, map[string]*dlCount{}, map[string]*dlCount{}, map[string]*dlCount{}
	bump := func(m map[string]*dlCount, name string, at time.Time, procs int) {
		c, ok := m[name]
		if !ok {
			c = &dlCount{Name: name}
			m[name] = c
		}
		c.Count++
		c.Procs += procs
		if at.After(c.Last) {
			c.Last = at
		}
	}
	for _, e := range evs {
		e.Count = len(e.Procs)
		relSet, modeSet, dbSet, userSet, appSet := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
		var shapes []string
		for _, p := range e.Procs {
			if p.lockRel != nil {
				n, ok := relName[*p.lockRel]
				if !ok {
					n = fmt.Sprintf("relation %d of database %d", p.lockRel.rel, p.lockRel.db)
				}
				p.Relation = &n
			}
		}
		// a bare name (from CONTEXT or a statement) takes the schema of the same table named by a lock of this deadlock
		for _, p := range e.Procs {
			if p.Relation == nil || strings.Contains(*p.Relation, ".") {
				continue
			}
			for _, q := range e.Procs {
				if q.lockRel != nil && q.Relation != nil && strings.HasSuffix(*q.Relation, "."+*p.Relation) {
					v := *q.Relation
					p.Relation = &v
					break
				}
			}
		}
		for _, p := range e.Procs {
			if p.Victim {
				p.Login, p.Database = e.User, e.Database
			}
			if p.Spid != nil {
				if sm, ok := samples[e.Key+"|"+strconv.Itoa(*p.Spid)]; ok {
					p.Program = sm.app
					if p.Login == nil {
						p.Login = sm.user
					}
					if p.Database == nil {
						p.Database = sm.db
					}
				}
			}
			if p.Program == nil {
				p.Program = &notSampled
			}
			if p.Database == nil {
				p.Database = e.Database
			}
			if p.Victim {
				e.Program, e.VStmt = p.Program, p.Statement
			}
			if p.Relation != nil {
				relSet[*p.Relation] = true
			}
			modeSet[deref(p.WaitsMode)+" on "+p.lockKind] = true
			if p.Database != nil {
				dbSet[*p.Database] = true
			}
			if p.Login != nil {
				userSet[*p.Login] = true
			} else {
				userSet["not sampled"] = true
			}
			appSet[deref(p.Program)] = true
			sh := dlShape(deref(p.Statement))
			if sh == "" {
				sh = noStatementText // the policy none, or a process whose statement the server could not read
			}
			shapes = append(shapes, sh)
		}
		if !e.Parsed {
			// no cycle in the detail: the entry's own statement is the victim's, its database and user the log line's, its
			// application the victim pid's sample
			e.VStmt = strp(e.stmt)
			shapes = append(shapes, "(no DETAIL lines: not stored under this setting, or an entry cut short)")
			if e.Database != nil {
				dbSet[*e.Database] = true
			}
			if e.User != nil {
				userSet[*e.User] = true
			} else {
				userSet["not sampled"] = true
			}
			e.Program = &notSampled
			if e.PID != nil {
				if sm, ok := samples[e.Key+"|"+strconv.Itoa(*e.PID)]; ok && sm.app != nil {
					e.Program = sm.app
				}
			}
			appSet[*e.Program] = true
		}
		sort.Strings(shapes)
		e.Rels, e.Modes = joinSet(relSet), joinSet(modeSet)
		e.Sig = pgDeadlockSig(shapes, e.Rels, e.Modes, e.Key)
		g, ok := groups[e.Sig]
		if !ok {
			g = &dlGroup{Group: len(gl) + 1, First: e.At, Last: e.At, Statements: shapes, Relations: e.Rels, Modes: e.Modes, Sig: e.Sig,
				Latest: e.Key, LatestAt: e.At}
			groups[e.Sig] = g
			gl = append(gl, g)
		}
		g.Count++
		if e.At.Before(g.First) {
			g.First = e.At
		}
		if e.At.After(g.Last) {
			g.Last, g.Latest, g.LatestAt = e.At, e.Key, e.At
		}
		g.Databases = mergeList(g.Databases, dbSet)
		g.Users = mergeList(g.Users, userSet)
		e.Group = g.Group
		for n := range dbSet {
			bump(byDB, n, e.At, e.Count)
		}
		if len(dbSet) == 0 {
			bump(byDB, "unknown", e.At, e.Count)
		}
		for n := range userSet {
			bump(byUser, n, e.At, e.Count)
		}
		for n := range appSet {
			bump(byApp, n, e.At, e.Count)
		}
		for n := range relSet {
			bump(byRel, n, e.At, e.Count)
		}
		if len(relSet) == 0 {
			bump(byRel, "not named", e.At, e.Count)
		}
	}
	sort.SliceStable(gl, func(i, j int) bool {
		if gl[i].Count != gl[j].Count {
			return gl[i].Count > gl[j].Count
		}
		return gl[i].Last.After(gl[j].Last)
	})
	// the trend: deadlocks per step of the range (an hour's step for a day or more, else 5 minutes)
	step := 5 * time.Minute
	if to.Sub(from) >= 24*time.Hour {
		step = time.Hour
	}
	// keyed by Unix seconds: a time read from the repository and one parsed from the URL differ in their Location
	trend := map[int64]int64{}
	var total int64
	trows, err := s.pool.Query(ctx, sqlPgDeadlockTrend, id, from, to, int64(step.Seconds()))
	if err != nil {
		s.reply(w, r, nil, fmt.Errorf("trend: %w", err))
		return
	}
	for trows.Next() {
		var b, n int64
		if err := trows.Scan(&b, &n); err != nil {
			trows.Close()
			s.reply(w, r, nil, fmt.Errorf("trend: %w", err))
			return
		}
		trend[b] = n
		total += n
	}
	trows.Close()
	type tp struct {
		At    time.Time `json:"snapshot_at"`
		Count int64     `json:"deadlocks"`
	}
	var tl []tp
	st := int64(step.Seconds())
	for b := from.Unix() / st * st; b <= to.Unix(); b += st {
		tl = append(tl, tp{time.Unix(b, 0).UTC(), trend[b]})
		if len(tl) > 2000 {
			break
		}
	}
	var counted, dbn int64
	if err := s.pool.QueryRow(ctx, sqlPgDeadlockCounter, id, from, to).Scan(&counted, &dbn); err != nil {
		s.reply(w, r, nil, fmt.Errorf("counter: %w", err))
		return
	}
	if evs == nil {
		evs = []*pgDlEvent{}
	}
	if gl == nil {
		gl = []*dlGroup{}
	}
	out := map[string]any{
		"deadlocks": evs, "more": more, "total": total, "groups": gl, "trend": tl, "step_secs": int(step.Seconds()),
		"by_database": sortedCounts(byDB), "by_user": sortedCounts(byUser), "by_application": sortedCounts(byApp), "by_relation": sortedCounts(byRel),
		"counter": map[string]any{"deadlocks": counted, "databases": dbn},
	}
	// every list here read the window: a cut one says what it read, as a table's read_from / read_to do (markRead)
	if rw := readWindowOf(r); rw != nil {
		out["read_from"], out["read_to"] = rw.from, rw.to
	}
	s.reply(w, r, out, nil)
}

func joinSet(m map[string]bool) string {
	var l []string
	for k := range m {
		if k != "" {
			l = append(l, k)
		}
	}
	sort.Strings(l)
	return strings.Join(l, ", ")
}

func mergeList(have string, add map[string]bool) string {
	m := map[string]bool{}
	for _, v := range strings.Split(have, ", ") {
		if v != "" {
			m[v] = true
		}
	}
	for k := range add {
		m[k] = true
	}
	return joinSet(m)
}

func sortedCounts(m map[string]*dlCount) []*dlCount {
	l := make([]*dlCount, 0, len(m))
	for _, c := range m {
		l = append(l, c)
	}
	sort.Slice(l, func(i, j int) bool {
		if l[i].Count != l[j].Count {
			return l[i].Count > l[j].Count
		}
		return l[i].Name < l[j].Name
	})
	return l
}
