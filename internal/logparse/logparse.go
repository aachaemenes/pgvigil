// Package logparse turns PostgreSQL server log entries into events: slow statements
// (log_min_duration_statement), lock waits (log_lock_waits), deadlocks, failed logins, the plans
// auto_explain writes, and the messages a damaged page, file or TOAST value leaves (corruption).
// It reads the RDS / Aurora prefix '%t:%r:%u@%d:[%p]:' and, for an entry that spans lines,
// takes the continuation lines (a leading tab, or DETAIL / HINT / CONTEXT / STATEMENT lines
// with the same prefix and pid) as part of the entry before it.
package logparse

import (
	"bufio"
	"github.com/aachaemenes/pgvigil/internal/sqllex"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Kind of event.
type Kind string

// The kinds of event Parse returns.
const (
	Slow     Kind = "slow"
	LockWait Kind = "lock_wait"
	Deadlock Kind = "deadlock"
	AuthFail Kind = "auth_fail"
	// Plan is an auto_explain entry ('duration: N ms  plan:'): DurationMS is the statement's time and
	// Statement the plan as logged (text, JSON, YAML or XML; the text format keeps its indentation).
	Plan Kind = "plan"
	// Corruption is a message that only a damaged page, file, TOAST value or transaction status raises:
	// Detail is the message with its DETAIL / CONTEXT lines, Statement the statement that met it.
	Corruption Kind = "corruption"
	// Error is a WARNING, ERROR, FATAL or PANIC entry no other rule took (a syntax error, a constraint violation, a
	// permission denied): Detail is the message with its DETAIL / HINT / CONTEXT lines, which can quote row values, so
	// the query-text policy governs it like a statement; Statement is the STATEMENT line.
	Error Kind = "error"
	// Checkpoint is a checkpoint's or a restartpoint's 'starting' or 'complete' line (log_checkpoints): Detail is the
	// server's own line (the cause flags, or the buffers written and the write, sync and total times); a complete
	// line's DurationMS is its total time.
	Checkpoint Kind = "checkpoint"
)

// Event is one parsed log entry of interest.
type Event struct {
	Kind       Kind
	At         time.Time
	Client     string
	User       string
	Database   string
	PID        int
	DurationMS float64 // slow: the statement's duration; lock_wait: the wait so far
	Statement  string  // slow / deadlock / lock_wait: the statement text where the log has it
	Detail     string  // deadlock: the DETAIL lines; lock_wait: the holders; auth_fail: the message
	// Level is the entry's level as logged (LOG, WARNING, ERROR, FATAL, PANIC).
	Level string
	// Message is the shape of the entry's first message line (MessageShape: quoted names, literals and numbers as
	// ...), the key the Logs page groups by; empty for a slow statement and a plan, whose text is a statement.
	Message string
	// Key identifies the entry from its first line alone (time text, level, pid, message), so an entry
	// read once without its DETAIL / STATEMENT lines and again with them keeps one key.
	Key string
	// Road is the entry's first message line as the road stores it under normalized and none (RoadStored): the form of
	// the one listed sentence that takes it whole, or RoadCut; empty for a slow statement and a plan, which have no
	// message. The collector's store step alone reads it.
	Road string
	// Span is the prefix's whole '%u@%d' text when it holds more than one '@': a role and a database may each hold
	// '@', so the bytes do not say where the user ends. User and Database are then the split at the first '@', and
	// the collector picks the split by the names the instance holds (collect.FailedLoginNames). Empty otherwise.
	Span string
	// Doubt is set when the message also holds a prefix anchor (':[<pid>]:<LEVEL>:'): a name holding one and a message
	// holding one cannot be told apart, so User and Database may be wrong; the collector stores both marks under the
	// query-text settings normalized and none.
	Doubt bool
}

// Levels are the severities the server writes after a line's prefix (elog.c's error_severity, DEBUG1 to DEBUG5
// printed as DEBUG) and the lines that follow an entry, BACKTRACE among them (written between LOCATION and STATEMENT
// when backtrace_functions names the failing function; its frames follow it on tab-led lines).
const Levels = `DEBUG[1-5]?|INFO|NOTICE|WARNING|ERROR|LOG|FATAL|PANIC|DETAIL|HINT|QUERY|CONTEXT|LOCATION|BACKTRACE|STATEMENT`

// prefix: 2026-11-09 12:00:00 UTC:10.0.0.1(54321):postgres@postgres:[1234]:LOG:  message
// %r is empty, [local] or host(port); the host may be IPv6, so it is matched up to its (port), and holds no '@', so it
// never runs into the span. The '%u@%d' span runs to the first ':[<pid>]:<LEVEL>:' that a space follows, so a role or
// a database may hold ':' (and ':[<digits>]' with no level after it); splitSpan reads the span.
var prefixRE = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}(?:\.\d+)?) ([^\s:]+):(\[local\]|[^@]*?\(\d+\)|):(.*?):\[(\d+)\]:(` + Levels + `):\s+(.*)$`)

// anchorAtRE reads a doubt line at one of its later anchors: the process, the level and the message from there.
var anchorAtRE = regexp.MustCompile(`^:\[(\d+)\]:(` + Levels + `):\s+(.*)$`)

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// nameSpanMax is the longest '%u@%d' text the server writes: a user and a database of NAMEDATALEN-1 (63) bytes each
// and the '@', counted in characters (63 bytes are at most 63 characters whatever the reader replaces).
// anchorMax is room for a whole anchor after it (':[', a pid, ']:', a level, ':' and a space).
const (
	nameSpanMax = 63 + 1 + 63
	anchorMax   = 40
)

// anchorRE finds a second prefix anchor inside a message (the Doubt case).
var anchorRE = regexp.MustCompile(`:\[\d+\]:(?:` + Levels + `):\s`)

// The reader of the server's own files knows where its prefix puts each name, so it writes a name's bytes that the
// RDS prefix would read otherwise as two-byte codes led by a NUL (no PostgreSQL name holds a NUL): every ':' as
// SpanColon, so the span always ends at the anchor that reader wrote and a name holding a whole anchor neither cuts
// the span early nor reaches the message; and an '@' as SpanSep where its log_line_prefix delimits the user and the
// database by something else, so the split it knew is not lost. SpanDoubt, before the span, says the line's message
// holds that prefix's own tail and a level (Event.Doubt). splitSpan and the readers of a message give each code back
// (spanCodes); a NUL left in a prefixed line's names or message is dropped. A tab-led line (a statement's or a
// backtrace's continuation) is not decoded: rewrite writes no code there, so only a damaged file carries a NUL in it.
const (
	SpanSep   = "\x00a"
	SpanColon = "\x00c"
	SpanDoubt = "\x00d"
)

var spanCodes = strings.NewReplacer(SpanSep, "@", SpanColon, ":", SpanDoubt, "", "\x00", "")

// splitSpan reads the prefix's '%u@%d' span: the user and the database split at the first '@', the span itself when
// it holds more than one '@' (Event.Span), whether the reader of the server's own files marked the line in doubt,
// and false when it holds no '@' (no '%u@%d' prefix: not an entry).
func splitSpan(s string) (user, db, multi string, doubt, ok bool) {
	s, doubt = strings.CutPrefix(s, SpanDoubt)
	u, d, ok := strings.Cut(s, "@")
	if !ok {
		return "", "", "", false, false
	}
	if strings.Contains(d, "@") {
		multi = spanCodes.Replace(s)
	}
	return spanCodes.Replace(u), spanCodes.Replace(d), multi, doubt, true
}

var offsetRE = regexp.MustCompile(`^([+-])(\d{2})(\d{2})?$`)

var (
	durationRE = regexp.MustCompile(`^duration: ([0-9.]+) ms\s+(?:statement|execute [^:]*|parse [^:]*|bind [^:]*):\s?(.*)$`)
	lockWaitRE = regexp.MustCompile(`^process \d+ still waiting for .* after ([0-9.]+) ms`)
	planRE     = regexp.MustCompile(`^duration: ([0-9.]+) ms\s+plan:\s?(.*)$`)
	// checkpointRE: log_checkpoints' two lines, on a primary (checkpoint) and on a standby (restartpoint)
	checkpointRE = regexp.MustCompile(`^(checkpoint|restartpoint) (starting|complete):`)
	cpTotalRE    = regexp.MustCompile(`total=([0-9.]+) s`)
)

// copyContextRE: COPY's error context names the table and the line (and column) and then quotes the row's data;
// the data is cut, the position kept.
var copyContextRE = regexp.MustCompile(`^(COPY \S+, line \d+(?:, column \S+)?): "`)

// contextQuoteRE opens a CONTEXT line that quotes a statement between double quotes (spi.c _SPI_error_callback; the two
// PL/pgSQL forms since 14); contextHeadRE is any line that opens a CONTEXT sentence of the server's or a contrib module's;
// contextPlainRE is one that quotes no text of anyone's, so the line after it opens a sentence again; contextDblinkRE is
// dblink's whole sentence (dblink_res_error), whose connection name is a text the application passed.
var (
	contextQuoteRE  = regexp.MustCompile(`^(SQL statement|PL/pgSQL expression|PL/pgSQL assignment) "`)
	contextHeadRE   = regexp.MustCompile(`^(?:SQL statement "|PL/pgSQL |SQL function "|remote SQL command: |while |COPY |parallel worker$|automatic |processing |referenced |portal )`)
	contextPlainRE  = regexp.MustCompile(`^(?:PL/pgSQL (?:function|inline_code|inline_code_block) .*|SQL function ".*|while .*|parallel worker|automatic .*|COPY \S+, line \d+)$`)
	contextDblinkRE = regexp.MustCompile(`^(while executing (?:query|command) on (?:unnamed dblink connection|dblink connection))(?: named ".*")?$`)
)

// splitContext sorts an event's CONTEXT lines: a line that carries statement text goes to the statement WITHOUT its
// wrapper, so the query-text policy's normalizer sees plain SQL and masks its literals (PL/pgSQL's `SQL statement
// "..."`, postgres_fdw's `remote SQL command: ...`; dblink's sentence rides along without its connection's name); a COPY
// line keeps its position and loses the quoted row data, with every line after it; everything else (a block, a relation, a
// process, a PL/pgSQL function and line, `SQL function "f" statement N`) stays in the detail.
//
// The server writes a quoted statement as it is, over several lines and with double quotes of its own, so its end is the
// first line that ends with a double quote where the text before that quote is closed SQL (sqllex.Open). One whose end is
// not found takes every line after it along, and none of them is kept. A line of no known sentence may hold a value of any
// shape (a portal's parameters): it and every line after it stay in the detail, and none is read as a statement.
func splitContext(v string) (ctx, stmt []string) {
	lines := strings.Split(v, "\n")
	at := make([]int, len(lines)) // where each line starts in v
	for i := 1; i < len(lines); i++ {
		at[i] = at[i-1] + len(lines[i-1]) + 1
	}
	text := func(i, head, j int) string { return v[at[i]+head : at[j]+len(lines[j])] }
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		switch m := contextQuoteRE.FindStringSubmatch(l); {
		case m != nil:
			end := contextQuoted(lines, i, len(m[0]), text)
			if end < 0 {
				return ctx, stmt
			}
			if m[1] != "SQL statement" {
				ctx = append(ctx, lines[i:end+1]...)
			} else if body := strings.TrimSuffix(text(i, len(m[0]), end), `"`); body != "" {
				stmt = append(stmt, body)
			}
			i = end
		case strings.HasPrefix(l, "remote SQL command: "):
			const head = len("remote SQL command: ")
			end := contextRemote(lines, i, head, text)
			if end < 0 {
				return ctx, stmt
			}
			stmt = append(stmt, text(i, head, end))
			i = end
		case contextDblinkRE.MatchString(l):
			stmt = append(stmt, contextDblinkRE.FindStringSubmatch(l)[1])
		case copyContextRE.MatchString(l):
			return append(ctx, copyContextRE.FindStringSubmatch(l)[1]), stmt
		case !contextPlainRE.MatchString(l):
			return append(ctx, lines[i:]...), stmt
		default:
			ctx = append(ctx, l)
		}
	}
	return ctx, stmt
}

// contextReads bounds the reads of one quoted text, each from its start: a statement with more lines than that which end
// as its last would is given up, with the CONTEXT after it.
const contextReads = 200

// contextQuoted is the line that ends the statement quoted from lines[i] on, after the head bytes of that line; -1 when
// none does. In a -- comment a double quote at the line's end is the statement's end only where the next line opens a
// sentence of its own, or none follows.
func contextQuoted(lines []string, i, head int, text func(i, head, j int) string) int {
	reads := 0
	for j := i; j < len(lines) && reads < contextReads; j++ {
		b, ok := strings.CutSuffix(lines[j], `"`)
		if !ok || j == i && len(b) < head {
			continue
		}
		reads++
		closer, line := sqllex.Open(strings.TrimSuffix(text(i, head, j), `"`))
		if closer == "" && (!line || j+1 == len(lines) || contextHeadRE.MatchString(lines[j+1])) {
			return j
		}
	}
	return -1
}

// contextRemote is the last line of a remote command that opens in lines[i]: the first closed one before a line that opens
// a sentence of its own, or the last of all; -1 when that is not found in time.
func contextRemote(lines []string, i, head int, text func(i, head, j int) string) int {
	reads := 0
	for j := i; j+1 < len(lines); j++ {
		if !contextHeadRE.MatchString(lines[j+1]) {
			continue
		}
		if reads++; reads > contextReads {
			return -1
		}
		if closer, _ := sqllex.Open(text(i, head, j)); closer == "" {
			return j
		}
	}
	return len(lines) - 1
}

// joinSQL joins statements into one text, a ; and a line's end between them, none read inside another: one that ends
// open is closed first (its quote, its tag or its */ written after it), and where that does not close it the rest is left
// out. The ; stops an E'..' literal that ends one statement from going on at the next one's first quote.
func joinSQL(parts ...string) string {
	out := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if out != "" {
			for tries := 0; ; tries++ {
				closer, comment := sqllex.Open(out)
				if comment {
					out += "\n" // the ; stands after the comment, not in it
				}
				if closer == "" {
					break
				}
				if tries == 8 {
					return out
				}
				out += closer
			}
			out += ";\n"
		}
		out += p
	}
	return out
}

// corruptionRE are the messages of a damaged page, file, TOAST value or commit log, as PostgreSQL 12 to 18
// word them (bufmgr, md.c / smgr, the checksum check, detoast, heap vacuum's freeze checks, slru, multixact, the
// B-tree page checks). A missing file
// counts only under the data directory's relation and status paths: a missing file elsewhere (COPY's input,
// pg_hba.conf) is not damage.
var corruptionRE = []*regexp.Regexp{
	regexp.MustCompile(`^page verification failed, calculated checksum \d+ but expected \d+`),
	regexp.MustCompile(`^ignoring checksum failure in block \d+`),
	regexp.MustCompile(`^invalid page in block \d+ of relation `),
	// PostgreSQL 18's combined reads: one message for several damaged blocks of one read
	regexp.MustCompile(`^\d+ invalid pages among blocks \d+\.\.\d+ of relation `),
	regexp.MustCompile(`^(zeroing out \d+ invalid pages|ignoring \d+ checksum failures|zeroing \d+ page\(s\) and ignoring \d+ checksum failure\(s\)) among blocks `),
	regexp.MustCompile(`^index ".*" contains (unexpected zero page|corrupted page) at block \d+`),
	regexp.MustCompile(`^MultiXactId \d+ (has not been created yet|does no longer exist) -- apparent wraparound`),
	regexp.MustCompile(`^could not read blocks? \d+(\.\.\d+)? in file `),
	regexp.MustCompile(`^could not open file "(base|global|pg_tblspc|pg_xact|pg_multixact|pg_subtrans|pg_commit_ts)/`),
	regexp.MustCompile(`^could not access status of transaction \d+`),
	regexp.MustCompile(`^(unexpected|missing) chunk number \d+ .*for toast value \d+`),
	regexp.MustCompile(`^found (xmin|xmax|multixact|update xid) \d+ from before (relfrozenxid|relminmxid|xid cutoff|cutoff multixact)`),
	regexp.MustCompile(`^uncommitted xmin \d+ from before xid cutoff`),
}

// isCorruption says whether an entry is a corruption message. At LOG level only the checksum line counts:
// PostgreSQL 18 writes a LOG copy of each invalid-page, ignored-checksum and short-read message beside the
// ERROR / WARNING the backend raises (from an I/O worker, or the backend itself), and counting both would
// count one damaged read twice; 'page verification failed' is LOG-only there, WARNING before 18.
func isCorruption(level, msg string) bool {
	switch level {
	case "WARNING", "ERROR", "FATAL", "PANIC":
	case "LOG":
		if !strings.HasPrefix(msg, "page verification failed") {
			return false
		}
	default:
		return false
	}
	for _, re := range corruptionRE {
		if re.MatchString(msg) {
			return true
		}
	}
	return false
}

type entry struct {
	at                   time.Time
	key                  string
	client, user, dbname string
	span                 string // the '%u@%d' text when it holds more than one '@' (Event.Span)
	doubt                bool   // the first line's message holds a prefix anchor too (Event.Doubt)
	pid                  int
	level, msg           string
	more                 []moreLine // continuation lines and DETAIL / STATEMENT entries of the same pid
	alts                 []reading  // a doubt line's readings at its later anchors, in order (pick)
}

// reading is a doubt line read at one of its later prefix anchors: the process, level and message from there.
type reading struct {
	pid             int
	level, msg, key string
}

// takes says whether a line of process pid can continue the entry: its own process, or one of its later readings'.
func (e *entry) takes(pid int) bool {
	if pid == e.pid {
		return true
	}
	for _, r := range e.alts {
		if pid == r.pid {
			return true
		}
	}
	return false
}

// JoinsLevel says whether a line of this level continues the entry before it of the same process (joins).
func JoinsLevel(level string) bool { return joins(level) }

// joins says whether a line of this level continues the entry before it of the same process.
func joins(level string) bool {
	switch level {
	case "DETAIL", "HINT", "CONTEXT", "STATEMENT", "QUERY", "BACKTRACE":
		return true
	}
	return false
}

// pick classifies an entry; a doubt line is classified at each of its readings (its names are the first reading's
// at every one). A reading that is a failed login wins, the first such in line order, so a name crafted to look like
// an anchor cannot hide one (a statement quoting a failed login's line in that shape is then stored as one: a false
// row on the alert side, never a lost one); else the first reading when it is a kept event of an entry's level; else
// the last reading's.
// failedLoginIn reports whether a later reading of a line is a failed login.
func failedLoginIn(alts []reading) bool {
	for _, r := range alts {
		if r.level == "FATAL" && IsAuthFail(r.msg) {
			return true
		}
	}
	return false
}

func pick(e *entry) (Event, bool) {
	first, ok1 := classify(e)
	if len(e.alts) == 0 || ok1 && first.Kind == AuthFail {
		return first, ok1
	}
	var last Event
	var okLast bool
	for _, r := range e.alts {
		a := *e
		a.pid, a.level, a.msg, a.key = r.pid, r.level, r.msg, r.key
		last, okLast = classify(&a)
		if okLast && last.Kind == AuthFail {
			return last, true
		}
	}
	if ok1 && !joins(e.level) {
		return first, true
	}
	return last, okLast
}

// Parse reads log text written in UTC; see ParseIn.
func Parse(r io.Reader) ([]Event, error) { return ParseIn(r, time.UTC) }

// ParseIn reads log text and returns the events in order; lines it cannot read are skipped.
// loc is the server's log_timezone: %t prints only a zone abbreviation, so a time is read in loc
// unless its zone is UTC / GMT or a numeric offset (+03, -0530).
func ParseIn(r io.Reader, loc *time.Location) ([]Event, error) {
	if loc == nil {
		loc = time.UTC
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var out []Event
	var cur *entry
	// a checkpoint's start line, per process, until its complete line pairs with it (pairStart)
	starts := map[int]Event{}
	flush := func() {
		if cur != nil {
			if ev, ok := pick(cur); ok {
				if ev.Kind == Checkpoint {
					pairStart(starts, &ev)
				}
				out = append(out, ev)
			}
			cur = nil
		}
	}
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.HasPrefix(line, "\t") {
			if cur != nil {
				cur.more = append(cur.more, moreLine{text: strings.TrimSpace(line), raw: strings.TrimPrefix(line, "\t")})
			}
			continue
		}
		mi := prefixRE.FindStringSubmatchIndex(line)
		if mi == nil {
			continue
		}
		m := make([]string, len(mi)/2)
		for i := range m {
			if mi[2*i] >= 0 {
				m[i] = line[mi[2*i]:mi[2*i+1]]
			}
		}
		user, dbname, span, marked, ok := splitSpan(m[4])
		msg := spanCodes.Replace(m[7])
		// a line whose message holds another anchor, or whose first span holds no '@' (an anchor inside the user), is
		// read at each of its anchors in turn: the names from the first reading whose span holds an '@', every later
		// reading kept for pick (the server echoes a typed name in its message, so an anchor in a name can stand there)
		var alts []reading
		inName := false
		if !ok || anchorRE.MatchString(msg) {
			head := m[1] + " " + m[2]
			// the server cuts a typed user and database to NAMEDATALEN-1 bytes each (ProcessStartupPacket, REL_13 to
			// REL_18), so an anchor inside a name starts within nameSpanMax characters of the names' start: counted in
			// characters, since a raw byte that is no UTF-8 reaches the reader as U+FFFD (three bytes) and a code is
			// one character written as two; one further is a message's and is not read, and a line of many anchors
			// costs a few readings
			win := line[mi[8]:]
			if len(win) > nameSpanMax*utf8.UTFMax+anchorMax {
				win = win[:nameSpanMax*utf8.UTFMax+anchorMax]
			}
			for _, loc := range anchorRE.FindAllStringIndex(win, -1) {
				if utf8.RuneCountInString(spanCodes.Replace(win[:loc[0]])) > nameSpanMax {
					break
				}
				p := mi[8] + loc[0]
				if p <= mi[9] {
					continue // the first reading's own anchor
				}
				am := anchorAtRE.FindStringSubmatch(line[p:])
				if am == nil {
					continue
				}
				u2, d2, s2, mk2, ok2 := splitSpan(line[mi[8]:p])
				if !ok2 {
					continue
				}
				r := reading{pid: atoi(am[1]), level: am[2], msg: spanCodes.Replace(am[3])}
				r.key = head + "|" + r.level + "|" + am[1] + "|" + r.msg
				if !ok {
					user, dbname, span, marked, ok, inName = u2, d2, s2, mk2, true, true
					m[5], m[6], msg = am[1], am[2], r.msg
					continue
				}
				alts = append(alts, r)
			}
		}
		if !ok {
			continue
		}
		pid, _ := strconv.Atoi(m[5])
		level := m[6]
		doubt := marked || inName || anchorRE.MatchString(msg)
		// a doubt line continues the entry before it only where none of its readings is a failed login: its level may
		// be a name's text, and a name typed to look like a continuation must not hide one
		if cur != nil && cur.takes(pid) && joins(level) && (!doubt || !failedLoginIn(alts)) {
			cur.more = append(cur.more, moreLine{tag: level, text: msg, raw: msg})
			continue
		}
		flush()
		layout := "2006-01-02 15:04:05"
		if len(m[1]) > 19 {
			layout += ".999999"
		}
		at, err := time.ParseInLocation(layout, m[1], zoneOf(m[2], loc))
		if err != nil {
			continue
		}
		cur = &entry{at: at, key: m[1] + " " + m[2] + "|" + level + "|" + m[5] + "|" + msg,
			client: m[3], user: user, dbname: dbname, span: span, doubt: doubt, pid: pid, level: level, msg: msg, alts: alts}
	}
	flush()
	return out, sc.Err()
}

// pairStart pairs a checkpoint's (or restartpoint's) complete line with the start line of the same process read
// before it, in log order, which a log prefix of whole seconds (%t) cannot do by time: two back-to-back checkpoints
// log the first's complete and the second's start in one second. The complete event's detail gains a line
// "STARTED: <start time, RFC 3339> <flags>"; the IO page reads it and pairs by time only a complete line whose start
// was in another read (pgvigil.log_events, q_io.go). A start no complete follows stays pending.
func pairStart(starts map[int]Event, ev *Event) {
	m := checkpointRE.FindStringSubmatch(ev.Detail)
	if m == nil {
		return
	}
	if m[2] == "starting" {
		starts[ev.PID] = *ev
		return
	}
	st, ok := starts[ev.PID]
	if !ok {
		return
	}
	delete(starts, ev.PID)
	if sm := checkpointRE.FindStringSubmatch(st.Detail); sm == nil || sm[1] != m[1] {
		return // a restartpoint's start does not pair with a checkpoint's completion
	}
	flags := strings.TrimSpace(st.Detail[strings.Index(st.Detail, ":")+1:])
	ev.Detail += "\nSTARTED: " + st.At.UTC().Format(time.RFC3339Nano) + " " + flags
}

func zoneOf(abbr string, loc *time.Location) *time.Location {
	if abbr == "UTC" || abbr == "GMT" {
		return time.UTC
	}
	if m := offsetRE.FindStringSubmatch(abbr); m != nil {
		h, _ := strconv.Atoi(m[2])
		mi, _ := strconv.Atoi(m[3])
		off := h*3600 + mi*60
		if m[1] == "-" {
			off = -off
		}
		return time.FixedZone(abbr, off)
	}
	return loc
}

func classify(e *entry) (Event, bool) {
	ev := Event{At: e.at, Client: e.client, User: e.user, Database: e.dbname, PID: e.pid, Key: e.key, Level: e.level,
		Span: e.span, Doubt: e.doubt}
	ok := classifyInto(e, &ev)
	if ok && ev.Kind != Slow && ev.Kind != Plan {
		ev.Message = MessageShape(e.msg)
		ev.Road = RoadStoredBy(e.msg, RoadWho{Level: e.level, PID: e.pid,
			Session: e.user != "" || e.dbname != "" || e.client != ""})
	}
	return ev, ok
}

func classifyInto(e *entry, ev *Event) bool {
	switch {
	case e.level == "LOG" && planRE.MatchString(e.msg):
		m := planRE.FindStringSubmatch(e.msg)
		ev.Kind, ev.DurationMS = Plan, atof(m[1])
		// the plan's own lines alone: a nested statement's plan has a CONTEXT, whose lines hold the statement again
		ev.Statement = strings.TrimRight(strings.Join(append([]string{m[2]}, plainRaw(e.more)...), "\n"), "\n ")
		ev.Statement = strings.TrimLeft(ev.Statement, "\n")
	case isCorruption(e.level, e.msg):
		// Detail keeps the server's own text (the message, its DETAIL / HINT, the CONTEXT lines that name a block,
		// a relation or a process); a CONTEXT line that quotes statement text (SQL statement "...", while executing
		// ...) and a QUERY line go to Statement with the STATEMENT, so the query_text policy governs every statement text.
		ev.Kind = Corruption
		d := []string{e.msg}
		for _, t := range []string{"DETAIL", "HINT"} {
			if v := tagged(e.more, t); v != "" {
				d = append(d, t+": "+v)
			}
		}
		var ctx, stmt []string
		if v := tagged(e.more, "CONTEXT"); v != "" {
			ctx, stmt = splitContext(v)
		}
		if len(ctx) > 0 {
			d = append(d, "CONTEXT: "+strings.Join(ctx, "\n"))
		}
		for _, t := range []string{"QUERY", "STATEMENT"} {
			if v := tagged(e.more, t); v != "" {
				stmt = append(stmt, v)
			}
		}
		ev.Detail, ev.Statement = strings.Join(d, "\n"), joinSQL(stmt...)
	case e.level == "LOG" && strings.HasPrefix(e.msg, "duration: "):
		m := durationRE.FindStringSubmatch(e.msg)
		if m == nil {
			return false // a bare duration line (log_duration) has no statement
		}
		ev.Kind, ev.DurationMS = Slow, atof(m[1])
		ev.Statement = strings.TrimSpace(strings.Join(append([]string{m[2]}, plain(e.more)...), "\n"))
	case e.level == "LOG" && checkpointRE.MatchString(e.msg):
		ev.Kind, ev.Detail = Checkpoint, e.msg
		if m := cpTotalRE.FindStringSubmatch(e.msg); m != nil {
			ev.DurationMS = atof(m[1]) * 1000
		}
	case e.level == "LOG" && lockWaitRE.MatchString(e.msg):
		ev.Kind, ev.DurationMS = LockWait, atof(lockWaitRE.FindStringSubmatch(e.msg)[1])
		ev.Detail, ev.Statement = tagged(e.more, "DETAIL"), tagged(e.more, "STATEMENT")
	case e.level == "ERROR" && strings.HasPrefix(e.msg, "deadlock detected"):
		// the statements' lines as the server wrote them: a line of a statement may open with blanks, one of the report's
		// never does, and the page reads a cut statement by its length
		ev.Kind = Deadlock
		ev.Detail, ev.Statement = taggedRaw(e.more, "DETAIL"), tagged(e.more, "STATEMENT")
		// the CONTEXT line names the relation of a tuple deadlock ('while updating tuple (0,2) in relation "t"'): kept
		// in the detail; its lines that quote statement text (a function's inner statement) go to the statement, where
		// the query-text policy governs them (task 161's Deadlocks page reads both)
		if v := tagged(e.more, "CONTEXT"); v != "" {
			ctx, stmt := splitContext(v)
			if len(ctx) > 0 {
				ev.Detail += "\nCONTEXT: " + strings.Join(ctx, "\n")
			}
			ev.Statement = joinSQL(append([]string{ev.Statement}, stmt...)...)
		}
	case e.level == "FATAL" && IsAuthFail(e.msg):
		ev.Kind, ev.Detail = AuthFail, e.msg
	default:
		// a message no rule above took: the pganalyze classes (classes_pganalyze.go), one event kind each. The detail
		// is the server's own message with its DETAIL and HINT lines (a temp file's path and size, a crash's signal,
		// a conflict's reason, the wraparound hint); a crash's "Failed process was running:" DETAIL is the statement,
		// so the query-text policy governs it; an autovacuum cancel's CONTEXT names the table.
		k, _, ok := ClassifyMore(e.level, e.msg)
		if !ok {
			return classifyError(e, ev)
		}
		ev.Kind = k
		d := []string{e.msg}
		stmt := tagged(e.more, "STATEMENT")
		if v := tagged(e.more, "DETAIL"); v != "" {
			if s, found := strings.CutPrefix(v, "Failed process was running: "); found {
				stmt = joinSQL(strings.TrimSpace(s), stmt)
			} else {
				d = append(d, "DETAIL: "+v)
			}
		}
		if v := tagged(e.more, "HINT"); v != "" {
			d = append(d, "HINT: "+v)
		}
		if k == AutovacuumCancel {
			if v := tagged(e.more, "CONTEXT"); v != "" {
				d = append(d, "CONTEXT: "+v)
			}
		}
		ev.Detail, ev.Statement = strings.Join(d, "\n"), stmt
	}
	return true
}

// IsAuthFail reports whether a FATAL message is a sign-in the server refused for who is signing in: a failed
// authentication of any method ('... authentication failed for user ...', the line auth_failed writes after a wrong
// password, a failed LDAP bind or a failed certificate check), no pg_hba.conf entry, a pg_hba.conf reject of an
// ordinary or a replication connection, a role that does not exist and a role that is not permitted to log in
// (libpq/auth.c, utils/init/miscinit.c, REL_13_STABLE to REL_18_STABLE). A role over its connection limit is refused
// for the server's capacity and is a connection limit event.
func IsAuthFail(msg string) bool {
	return strings.Contains(msg, "authentication failed") || strings.HasPrefix(msg, "no pg_hba.conf entry") ||
		strings.HasPrefix(msg, "pg_hba.conf rejects connection for host ") ||
		strings.HasPrefix(msg, "pg_hba.conf rejects replication connection for host ") ||
		strings.HasPrefix(msg, "role ") && (strings.Contains(msg, "does not exist") || strings.HasSuffix(msg, " is not permitted to log in"))
}

// classifyError takes a WARNING / ERROR / FATAL / PANIC entry no rule classified as an Error event: the message with
// its DETAIL and HINT, the CONTEXT lines that do not quote statement text (splitContext), and the statement text
// (the quoted CONTEXT lines, QUERY, STATEMENT) apart. A LOG entry no rule took is not stored, and neither is one of
// pgaudit's entries at any level (pgaudit.log_level can write them as WARNING): they carry statement text, and the
// audit reader takes them (audit.go).
func classifyError(e *entry, ev *Event) bool {
	if strings.HasPrefix(e.msg, auditPrefix) {
		return false
	}
	switch e.level {
	case "WARNING", "ERROR", "FATAL", "PANIC":
	default:
		return false
	}
	ev.Kind = Error
	d := []string{e.msg}
	for _, t := range []string{"DETAIL", "HINT"} {
		if v := tagged(e.more, t); v != "" {
			d = append(d, t+": "+v)
		}
	}
	var ctx, stmt []string
	if v := tagged(e.more, "CONTEXT"); v != "" {
		ctx, stmt = splitContext(v)
	}
	if len(ctx) > 0 {
		d = append(d, "CONTEXT: "+strings.Join(ctx, "\n"))
	}
	for _, t := range []string{"QUERY", "STATEMENT"} {
		if v := tagged(e.more, t); v != "" {
			stmt = append(stmt, v)
		}
	}
	ev.Detail, ev.Statement = strings.Join(d, "\n"), joinSQL(stmt...)
	return true
}

func atof(s string) float64 { f, _ := strconv.ParseFloat(s, 64); return f }

// moreLine is a line that belongs to the entry before it: one the server opened with a prefix and a level of its own
// (DETAIL, HINT, CONTEXT, STATEMENT, QUERY, BACKTRACE: the tag), or a continuation line, which the server writes behind a
// tab (tag ""). A continuation line is a line of some text, a statement's literal too: whatever it reads like, it opens
// and closes nothing. raw is the line as the server wrote it behind the tab, text the same without blanks at its ends.
type moreLine struct{ tag, text, raw string }

// plain returns the message's own continuation lines: those before the first line with a tag.
func plain(more []moreLine) []string { return plainAs(more, func(l moreLine) string { return l.text }) }

// plainRaw is plain with each line as the server wrote it.
func plainRaw(more []moreLine) []string {
	return plainAs(more, func(l moreLine) string { return l.raw })
}

func plainAs(more []moreLine, as func(moreLine) string) []string {
	var out []string
	for _, l := range more {
		if l.tag != "" {
			break
		}
		out = append(out, as(l))
	}
	return out
}

// tagged returns the text of the lines tagged with tag, with the untagged lines that follow them.
func tagged(more []moreLine, tag string) string {
	return taggedAs(more, tag, func(l moreLine) string { return l.text })
}

// taggedRaw is tagged with each line as the server wrote it.
func taggedRaw(more []moreLine, tag string) string {
	return taggedAs(more, tag, func(l moreLine) string { return l.raw })
}

func taggedAs(more []moreLine, tag string, as func(moreLine) string) string {
	var out []string
	in := false
	for _, l := range more {
		if l.tag != "" {
			in = l.tag == tag
		}
		if in {
			out = append(out, as(l))
		}
	}
	return strings.Join(out, "\n")
}
