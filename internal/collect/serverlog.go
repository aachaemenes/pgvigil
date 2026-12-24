package collect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/platform"
)

// serverlogCollector reads the on-prem server log (the stderr files of the logging collector) for the same
// events as the CloudWatch reader: slow statements, lock waits, deadlocks and failed logins. It lists the log
// directory with pg_ls_logdir() (pg_monitor) and reads the files through one of two doors the client's DBA
// opens for the monitoring login (the opt-in):
//
//   - the narrow door (preferred): a superuser-owned SECURITY DEFINER function pgvigil_read_log(text, bigint,
//     bigint) in any schema of the monitored database that serves only the names pg_ls_logdir() lists
//     (ServerlogDoorSQL is its text);
//   - the wide door: GRANT EXECUTE ON FUNCTION pg_catalog.pg_read_binary_file(text, bigint, bigint, boolean).
//     It opens every file under the data directory (pg_hba.conf, server.key, the pg_authid heap with the
//     password hashes) as well as an absolute log_directory (PostgreSQL 18, proof-slow.sh sections A, H, I).
//
// pg_read_server_files alone opens neither (the function stays superuser-only). With no door the run is
// skipped with that reason. Each run reads from the stored cursor minus
// the CloudWatch reader's overlap: the files written since then, each from the first line at or after that
// time (a binary search over the file), so a re-read event is dropped by the repository's event key. Every
// line is rewritten from the server's log_line_prefix into the RDS prefix and classified by internal/logparse.
type serverlogCollector struct{}

func init() { Register(serverlogCollector{}) }

const (
	serverlogChunk    = 4 << 20  // bytes per pg_read_binary_file call
	serverlogMaxBytes = 64 << 20 // per run; the rest is read on the next run
	serverlogProbe    = 64 << 10 // bytes read per binary-search probe
)

// serverlogReadFn names the function the wide door grants, as has_function_privilege takes it.
const serverlogReadFn = "pg_catalog.pg_read_binary_file(text, bigint, bigint, boolean)"

// ServerlogDoorSQL is the narrow door the client's DBA creates as a superuser in the monitored database (the
// schema is free; the reader finds it by name, argument types, owner and SECURITY DEFINER).
const ServerlogDoorSQL = `CREATE FUNCTION public.pgvigil_read_log(p_name text, p_offset bigint, p_length bigint) RETURNS bytea
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog AS $$
  SELECT pg_read_binary_file(current_setting('log_directory') || '/' || p_name, p_offset, p_length, true)
   WHERE p_name IN (SELECT name FROM pg_ls_logdir())
$$;
REVOKE ALL ON FUNCTION public.pgvigil_read_log(text, bigint, bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION public.pgvigil_read_log(text, bigint, bigint) TO <login>;`

// serverlogDoorFind returns the narrow door the login may run, schema-qualified, or NULL.
const serverlogDoorFind = `
SELECT format('%I.%I', n.nspname, p.proname)
  FROM pg_proc p
  JOIN pg_namespace n ON n.oid = p.pronamespace
  JOIN pg_roles r ON r.oid = p.proowner
 WHERE p.proname = 'pgvigil_read_log' AND p.prosecdef AND r.rolsuper
   AND p.proargtypes = '25 20 20'::oidvector AND p.prorettype = 'bytea'::regtype
   AND has_function_privilege(p.oid, 'EXECUTE')
 ORDER BY n.nspname
 LIMIT 1`

func (serverlogCollector) Name() string                   { return "serverlog" }
func (serverlogCollector) DefaultInterval() time.Duration { return time.Minute }
func (serverlogCollector) Applies(info platform.Info) (bool, string) {
	if info.Kind == platform.OnPrem {
		return true, ""
	}
	return false, "the server-log file reader covers on-prem servers; RDS and Aurora are read from CloudWatch (the logs collection)"
}

func (serverlogCollector) Run(context.Context, *pgx.Conn, platform.Info) ([]Row, error) {
	return nil, fmt.Errorf("serverlog needs its cursor: %w", ErrSkip)
}

// logFile is one entry of pg_ls_logdir().
type logFile struct {
	Name     string
	Size     int64
	Modified time.Time
}

// logDir is the door to the log directory: the server in production, a recorded set in tests.
type logDir interface {
	List(ctx context.Context) ([]logFile, error)
	// Read returns up to n bytes of a file from off; nil, nil when the file is gone (rotated away).
	Read(ctx context.Context, name string, off, n int64) ([]byte, error)
}

// pgLogDir reads through the monitored connection.
type pgLogDir struct {
	conn *pgx.Conn
	dir  string // log_directory: relative to the data directory or absolute
	door string // the narrow door, schema-qualified and quoted from the catalog; "" = the wide door
}

func (d pgLogDir) List(ctx context.Context) ([]logFile, error) {
	rows, err := d.conn.Query(ctx, `SELECT name, size, modification FROM pg_ls_logdir()`)
	if err != nil {
		return nil, fmt.Errorf("pg_ls_logdir: %w", err)
	}
	defer rows.Close()
	var out []logFile
	for rows.Next() {
		var f logFile
		if err := rows.Scan(&f.Name, &f.Size, &f.Modified); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (d pgLogDir) Read(ctx context.Context, name string, off, n int64) ([]byte, error) {
	var b []byte
	var err error
	if d.door != "" { // the name comes from the catalog through format('%I.%I'), never from input
		err = d.conn.QueryRow(ctx, `SELECT `+d.door+`($1, $2, $3)`, name, off, n).Scan(&b)
	} else {
		err = d.conn.QueryRow(ctx, `SELECT pg_read_binary_file($1, $2, $3, true)`, strings.TrimRight(d.dir, "/")+"/"+name, off, n).Scan(&b)
	}
	if err != nil {
		return nil, fmt.Errorf("pg_read_binary_file %s: %w", name, err)
	}
	return b, nil
}

// serverlogSettings is what the reader needs from the server before it reads.
type serverlogSettings struct {
	Collector, Destination, Directory, Prefix, TimeZone string
	Door                                                string // the narrow door, "" when there is none
	CanList, CanRead                                    bool   // CanRead: the wide door
}

// check returns the reason the reader cannot run on these settings, or "".
func (s serverlogSettings) check() string {
	switch {
	case s.Collector != "on":
		return "logging_collector is off: the server log is not in files the server can list"
	case !hasDest(s.Destination, "stderr"):
		return fmt.Sprintf("log_destination is %q: the reader reads the stderr files (csvlog and jsonlog not so far)", s.Destination)
	case !s.CanList:
		return "the monitoring login may not run pg_ls_logdir() (GRANT pg_monitor TO <login>)"
	case s.Door == "" && !s.CanRead:
		return "the monitoring login may not read the log files: the client DBA's opt-in is the function pgvigil_read_log " +
			"(SECURITY DEFINER, serves only the log files; `pgvigil roles` prints it), or the wide door GRANT EXECUTE ON FUNCTION " +
			serverlogReadFn + " TO <login>, which also opens every file under the data directory (pg_hba.conf, server.key, " +
			"pg_authid's password hashes); pg_read_server_files alone opens neither"
	}
	return ""
}

func hasDest(dest, want string) bool {
	for _, d := range strings.Split(dest, ",") {
		if strings.TrimSpace(d) == want {
			return true
		}
	}
	return false
}

func (serverlogCollector) RunInstance(ctx context.Context, conn *pgx.Conn, _ platform.Info, _ config.Instance, cursor CursorFunc) ([]Row, error) {
	var s serverlogSettings
	err := conn.QueryRow(ctx, `
SELECT current_setting('logging_collector'), current_setting('log_destination'), current_setting('log_directory'),
       current_setting('log_line_prefix'), current_setting('log_timezone'),
       has_function_privilege('pg_catalog.pg_ls_logdir()', 'EXECUTE'),
       has_function_privilege($1, 'EXECUTE'), coalesce((`+serverlogDoorFind+`), '')`, serverlogReadFn).
		Scan(&s.Collector, &s.Destination, &s.Directory, &s.Prefix, &s.TimeZone, &s.CanList, &s.CanRead, &s.Door)
	if err != nil {
		return nil, fmt.Errorf("serverlog settings: %w", err)
	}
	if why := s.check(); why != "" {
		return nil, fmt.Errorf("%s: %w", why, ErrSkip)
	}
	lp, err := compilePrefix(s.Prefix)
	if err != nil {
		return nil, fmt.Errorf("%v: %w", err, ErrSkip)
	}
	z, err := serverZone(ctx, conn, s.TimeZone)
	if err != nil {
		return nil, err
	}
	source := "serverlog:" + s.Directory
	from, err := readFrom(ctx, cursor, source, time.Now())
	if err != nil {
		return nil, err
	}
	return serverlogRows(ctx, pgLogDir{conn: conn, dir: s.Directory, door: s.Door}, lp, z, source, from, serverlogMaxBytes)
}

// serverlogRows reads the stderr files written since from, oldest first, up to maxBytes, and returns the event
// rows plus one cursor row. The cursor is the time of the newest line read (the files are written one after
// the other, so there is no slower stream to wait for); a run that hit maxBytes puts it one overlap past its
// last line, so the next run starts at that line instead of re-reading the same bytes for ever. A single line
// longer than maxBytes is not read: the cursor goes past it to the next line (a stated limit: its event is lost).
// Lines whose time zone cannot be read are dropped, and a collector_error row says so (the run ends 'partial').
func serverlogRows(ctx context.Context, dir logDir, lp *linePrefix, z *logZone, source string, from time.Time, maxBytes int64) ([]Row, error) {
	files, err := dir.List(ctx)
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].Modified.Equal(files[j].Modified) {
			return files[i].Modified.Before(files[j].Modified)
		}
		return files[i].Name < files[j].Name
	})
	var rows []Row
	var last, skipTo time.Time
	budget, full := maxBytes, false
	z.misses = 0
	for _, f := range files {
		if strings.HasSuffix(f.Name, ".csv") || strings.HasSuffix(f.Name, ".json") || f.Modified.Add(time.Second).Before(from) || f.Size == 0 {
			// pg_ls_logdir's modification has whole seconds: a file closed in from's own second is read
			continue
		}
		if budget <= 0 {
			full = true
			break
		}
		start, err := seekTime(ctx, dir, lp, z, f, from)
		if err != nil {
			return nil, err
		}
		if start >= f.Size {
			continue
		}
		end := f.Size
		if end-start > budget {
			end, full = start+budget, true
		}
		buf, err := readRange(ctx, dir, f.Name, start, end)
		if err != nil {
			return nil, err
		}
		budget -= int64(len(buf))
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 { // a line still being written is read next run
			buf = buf[:i+1]
		} else {
			buf = nil
		}
		text, newest := lp.rewrite(strings.ToValidUTF8(string(buf), "�"), z)
		if newest.After(last) {
			last = newest
		}
		if full && !newest.After(from) && end < f.Size { // no progress: one line longer than the budget, go past it
			_, t, ok, err := nextLine(ctx, dir, lp, z, f, end)
			if err != nil {
				return nil, err
			}
			if ok {
				skipTo = t
			}
		}
		parsed, _ := logparse.ParseIn(strings.NewReader(text), time.UTC) // rewrite writes UTC times
		for _, p := range parsed {
			rows = append(rows, LogEventRow(p, source, f.Name))
		}
		if full {
			break
		}
	}
	readTo := from
	switch {
	case full && !skipTo.IsZero(): // past a line longer than the budget: the next run starts at the line after it
		readTo = skipTo.Add(logsOverlap)
	case full && !last.IsZero():
		readTo = last.Add(logsOverlap)
	case last.After(from):
		readTo = last
	}
	if z.misses > 0 {
		rows = append(rows, Row{"kind": "collector_error", "source": "serverlog", "message": fmt.Sprintf(
			"%d log lines skipped: their time zone is neither one the collector can load (log_timezone %q) nor an abbreviation of pg_timezone_abbrevs", z.misses, z.name)})
	}
	rows = append(rows, logsFormRow())
	rows = append(rows, Row{"kind": "cursor", "source": source, "read_from": from.UTC(), "read_to": readTo.UTC()})
	return rows, nil
}

// readRange reads [start, end) of a file in chunks; a file gone mid-read returns what was read.
func readRange(ctx context.Context, dir logDir, name string, start, end int64) ([]byte, error) {
	var out []byte
	for off := start; off < end; {
		n := min(int64(serverlogChunk), end-off)
		b, err := dir.Read(ctx, name, off, n)
		if err != nil {
			return nil, err
		}
		if len(b) == 0 {
			break
		}
		out = append(out, b...)
		off += int64(len(b))
	}
	return out, nil
}

// seekTime returns the offset of the first line of f written at or after from (f.Size when there is none): a
// binary search over the file (a log file is written in time order) to within a probe, then a walk forward
// line by line. The walk reads past a line written before from however long it is, so a line longer than the
// run's budget is never the start of the next read.
func seekTime(ctx context.Context, dir logDir, lp *linePrefix, z *logZone, f logFile, from time.Time) (int64, error) {
	lo, hi := int64(0), f.Size
	for hi-lo > serverlogProbe {
		mid := lo + (hi-lo)/2
		_, t, ok, err := nextLine(ctx, dir, lp, z, f, mid)
		if err != nil {
			return 0, err
		}
		if ok && t.Before(from) {
			lo = mid // the first line after mid is older: so is every line before it
		} else {
			hi = mid
		}
	}
	for off := lo; off < f.Size; {
		start, t, ok, err := nextLine(ctx, dir, lp, z, f, off)
		if err != nil || !ok {
			return f.Size, err
		}
		if !t.Before(from) {
			return start, nil
		}
		off = start + 1
	}
	return f.Size, nil
}

// nextLine finds the first line with a prefix that starts at or after off (at off itself only when off is 0 or
// follows a newline the caller knows of: off 0), reading forward a probe at a time; false when the file ends
// first. A line is matched on its first probe's worth of text, which holds its prefix.
func nextLine(ctx context.Context, dir logDir, lp *linePrefix, z *logZone, f logFile, off int64) (int64, time.Time, bool, error) {
	atStart := off == 0
	for off < f.Size {
		b, err := dir.Read(ctx, f.Name, off, serverlogProbe)
		if err != nil || len(b) == 0 {
			return 0, time.Time{}, false, err
		}
		i := 0
		if !atStart {
			j := bytes.IndexByte(b, '\n')
			if j < 0 { // the whole probe is inside one line
				off += int64(len(b))
				continue
			}
			i = j + 1
		}
		atStart = false
		cut := false
		for i < len(b) {
			e := bytes.IndexByte(b[i:], '\n')
			if e < 0 && i > 0 { // a line cut by the probe's end: read it again from its start
				off, atStart, cut = off+int64(i), true, true
				break
			}
			line := b[i:]
			if e >= 0 {
				line = b[i : i+e]
			}
			if m := lp.re.FindStringSubmatch(strings.TrimRight(string(line), "\r")); m != nil {
				if t, ok := lp.timeOf(m, z); ok {
					return off + int64(i), t, true, nil
				}
			}
			if e < 0 {
				break
			}
			i += e + 1
		}
		if !cut {
			off += int64(len(b))
		}
	}
	return 0, time.Time{}, false, nil
}

// logZone reads the times of the log: the server's log_timezone where the collector can load it (a zone
// abbreviation of the line picks the side of a DST change), else the server's pg_timezone_abbrevs.
type logZone struct {
	name    string
	loc     *time.Location // nil when log_timezone is not a zone the collector can load ("localtime", a POSIX rule)
	abbrevs map[string]int // abbreviation -> UTC offset in seconds
	misses  int            // lines whose time could not be read, this run
}

func serverZone(ctx context.Context, conn *pgx.Conn, name string) (*logZone, error) {
	z := &logZone{name: name, abbrevs: map[string]int{}}
	if l, err := time.LoadLocation(name); err == nil {
		z.loc = l
	}
	rows, err := conn.Query(ctx, `SELECT abbrev, extract(epoch FROM utc_offset)::int FROM pg_timezone_abbrevs`)
	if err != nil {
		return nil, fmt.Errorf("pg_timezone_abbrevs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		var off int
		if err := rows.Scan(&a, &off); err != nil {
			return nil, err
		}
		z.abbrevs[a] = off
	}
	return z, rows.Err()
}

// parse reads a time text (no zone) written in the zone abbreviation abbr.
func (z *logZone) parse(layout, text, abbr string) (time.Time, bool) {
	if abbr == "UTC" || abbr == "GMT" {
		t, err := time.ParseInLocation(layout, text, time.UTC)
		return t, err == nil
	}
	if m := zoneOffsetRE.FindStringSubmatch(abbr); m != nil {
		h, _ := strconv.Atoi(m[2])
		mi, _ := strconv.Atoi(m[3])
		off := h*3600 + mi*60
		if m[1] == "-" {
			off = -off
		}
		t, err := time.ParseInLocation(layout, text, time.FixedZone(abbr, off))
		return t, err == nil
	}
	if z.loc != nil {
		t, err := time.ParseInLocation(layout, text, z.loc)
		if err != nil {
			return time.Time{}, false
		}
		if n, _ := t.Zone(); n == abbr {
			return t, true
		}
		for _, d := range []time.Duration{-time.Hour, time.Hour} { // the repeated hour of a DST change
			if u := t.Add(d); u.Format(layout) == text {
				if n, _ := u.Zone(); n == abbr {
					return u, true
				}
			}
		}
		if _, ok := z.abbrevs[abbr]; !ok {
			return t, true // an abbreviation neither knows: the zone's own reading
		}
	}
	if off, ok := z.abbrevs[abbr]; ok {
		t, err := time.ParseInLocation(layout, text, time.FixedZone(abbr, off))
		return t, err == nil
	}
	z.misses++
	return time.Time{}, false
}

// fixedZone is a logZone of one location (tests).
func fixedZone(loc *time.Location) *logZone {
	return &logZone{name: loc.String(), loc: loc, abbrevs: map[string]int{}}
}

// linePrefix matches a server's log_line_prefix and rewrites its lines into the RDS prefix
// '%t:%r:%u@%d:[%p]:' that logparse reads.
type linePrefix struct {
	re                                 *regexp.Regexp
	tm, epoch, pid, user, db, rem, hst int // submatch indexes; 0 = not in the prefix
	level, msg                         int
	// userAtDB: the prefix writes '%u@%d', so its own match splits a name holding '@' at the first '@' as logparse
	// would; the span then goes on whole for the collector's split. Otherwise the prefix's own text delimits the user
	// and the database, and rewrite keeps that split exactly (logparse.SpanSep).
	userAtDB bool
	// userWidth: a padded %u right before '@%d' (%-25u, %25u): a line whose user field holds its padding names the
	// user exactly, as a prefix that delimits the two does; a name as long as the width or longer is a '%u@%d' span.
	userWidth int
	// userLeft: that %u is left-justified (%-25u), its padding after the name; a %25u pads before it
	userLeft bool
	// tail matches the prefix's own text after its last %u or %d followed by a level: a message holding it may be a
	// name that held it, cut where the prefix's match ended, so rewrite marks the line in doubt (logparse.SpanDoubt).
	tail *regexp.Regexp
	// placeUnread: a field the reader matches lazily stands before the first %u (%d, %a, %b, %i or an escape a later
	// release adds): a client can type such a field (an application name, a database) to move where the first reading
	// puts the user, so the user's place cannot be read off the line and the quoted-user test does not run (rewriteRead)
	placeUnread bool
}

// atDB says whether a log_line_prefix's text right after a %u is '@%d', any padding of the %d allowed (%u@%-20d).
func atDB(s string) bool {
	s, ok := strings.CutPrefix(s, "@%")
	if !ok {
		return false
	}
	s = strings.TrimLeft(strings.TrimPrefix(s, "-"), "0123456789")
	return strings.HasPrefix(s, "d")
}

// logLevels are the severities a stderr line carries after its prefix.
const logLevels = logparse.Levels

var errPrefix = errors.New("log_line_prefix")

// compilePrefix turns a log_line_prefix into a matcher. It needs a time (%m, %t or %n) and the pid (%p):
// without them the lines of one entry cannot be put together or placed in time, and the reader says so.
func compilePrefix(p string) (*linePrefix, error) {
	lp := &linePrefix{}
	var b strings.Builder
	b.WriteString("^")
	group, optional := 0, false
	// nameEnd is where the pattern stands after the prefix's last %u or %d (its padding included), optAt where %q
	// opened the optional part: the text after nameEnd is the prefix's own tail before the level (linePrefix.tail)
	nameEnd, optAt, pendingName := -1, -1, false
	capture := func(dst *int, pat string) {
		if *dst != 0 { // a repeated escape matches again without capturing
			b.WriteString("(?:" + pat + ")")
			return
		}
		group++
		*dst = group
		b.WriteString("(" + pat + ")")
	}
	for i := 0; i < len(p); i++ {
		if p[i] != '%' || i+1 >= len(p) {
			b.WriteString(regexp.QuoteMeta(p[i : i+1]))
			continue
		}
		i++
		padStart := i
		for i < len(p) && (p[i] == '-' || p[i] >= '0' && p[i] <= '9') { // padding: %-10u
			i++
		}
		padded := i > padStart
		if i >= len(p) {
			break
		}
		// a padded %u right before '@%d': the field is at least its width in bytes, so the user ends at the first '@'
		// at that byte offset or after - exact while the name is shorter than the width (rewrite cuts and tells per
		// line), never a lazy guess
		userWidth := 0
		if p[i] == 'u' && padded && atDB(p[i+1:]) {
			if w, err := strconv.Atoi(strings.TrimPrefix(p[padStart:i], "-")); err == nil && w > 0 && w <= 1000 {
				userWidth = w
			}
		}
		if padded && userWidth == 0 { // the value is padded with spaces on one side
			b.WriteString(` *`)
		}
		const stamp = `\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}`
		switch p[i] {
		case 'm':
			capture(&lp.tm, stamp+`\.\d{3} \S+`)
		case 't':
			capture(&lp.tm, stamp+` \S+`)
		case 'n':
			capture(&lp.epoch, `\d+\.\d+`)
		case 'p':
			capture(&lp.pid, `\d+`)
		case 'u':
			if lp.user == 0 { // a %u later in the prefix matches again and says nothing of the split
				lp.userAtDB, lp.userWidth = atDB(p[i+1:]), userWidth
				lp.userLeft = strings.HasPrefix(p[padStart:i], "-")
			}
			capture(&lp.user, `.*?`) // a padded one keeps its padding: rewrite cuts it by bytes
			pendingName = true
		case 'd':
			if lp.user == 0 {
				lp.placeUnread = true
			}
			capture(&lp.db, `.*?`)
			pendingName = true
		case 'r':
			capture(&lp.rem, `\[local\]|\S*?\(\d+\)|`)
		case 'h':
			capture(&lp.hst, `\S*`)
		case 's':
			b.WriteString(stamp + ` \S+`)
		case 'P', 'l', 'x':
			b.WriteString(`\d*`)
		case 'Q':
			b.WriteString(`-?\d*`)
		case 'c':
			b.WriteString(`[0-9a-f]*\.?[0-9a-f]*`)
		case 'e':
			b.WriteString(`[0-9A-Z]{5}`)
		case 'v', 'L':
			b.WriteString(`\S*`)
		case 'q':
			if !optional { // the rest is printed only by session processes
				optAt = b.Len()
				b.WriteString("(?:")
				optional = true
			}
		case '%':
			b.WriteString("%")
		default: // %a, %b, %i and any escape a later release adds
			if lp.user == 0 {
				lp.placeUnread = true
			}
			b.WriteString(`.*?`)
		}
		if padded && userWidth == 0 {
			b.WriteString(` *`)
		}
		if pendingName {
			nameEnd, pendingName = b.Len(), false
		}
	}
	if nameEnd >= 0 {
		tail := b.String()[nameEnd:]
		if optional && optAt >= nameEnd {
			tail += ")?"
		}
		lp.tail, _ = regexp.Compile(`(?:` + tail + `)(?:` + logLevels + `):\s`) // nil (no tail test) if it cannot compile
	}
	if optional {
		b.WriteString(")?")
	}
	group += 2
	lp.level, lp.msg = group-1, group
	b.WriteString(`(` + logLevels + `):\s+(.*)$`)
	if lp.tm == 0 && lp.epoch == 0 {
		return nil, fmt.Errorf("%w %q has no time (%%m, %%t or %%n): the reader cannot place its lines", errPrefix, p)
	}
	if lp.pid == 0 {
		return nil, fmt.Errorf("%w %q has no %%p: the reader cannot join an entry's lines", errPrefix, p)
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("%w %q: %v", errPrefix, p, err)
	}
	lp.re = re
	return lp, nil
}

// tailAt is where the prefix's tail first matches in a message, or -1 (no tail, or no match).
func tailAt(tail *regexp.Regexp, msg string) int {
	if tail == nil {
		return -1
	}
	if loc := tail.FindStringIndex(msg); loc != nil {
		return loc[0]
	}
	return -1
}

// nameMax is the longest name the server writes: NAMEDATALEN-1 (63) bytes, so at most 63 characters.
const nameMax = 63

// serverBytes is how many bytes the server wrote for s: its bytes, a U+FFFD counted as the one byte the reader replaced
// (a name's byte the reader could not decode arrives as U+FFFD, three bytes here), so a bound in the server's bytes
// is never shortened by the reader's decoding.
func serverBytes(s string) int {
	return len(s) - (utf8.RuneLen(utf8.RuneError)-1)*strings.Count(s, string(utf8.RuneError))
}

// tailFailedLogin reads a message at each place the prefix's tail and a level start within its first nameMax
// characters (where a cut name can end), and returns the message after the first such FATAL that is a failed login.
func tailFailedLogin(tail *regexp.Regexp, msg string) (string, bool) {
	if tail == nil {
		return "", false
	}
	win := msg
	if n := nameMax*utf8.UTFMax + 512; len(win) > n {
		win = win[:n]
	}
	for off := 0; off < len(win); {
		loc := tail.FindStringIndex(win[off:])
		if loc == nil {
			break
		}
		s, e := off+loc[0], off+loc[1]
		if utf8.RuneCountInString(msg[:s]) >= nameMax {
			break
		}
		hit := strings.TrimSuffix(msg[s:e-1], ":") // the match ends in ':' and one blank
		if rest := strings.TrimLeft(msg[e:], " \t"); strings.HasSuffix(hit, "FATAL") && logparse.IsAuthFail(rest) {
			return rest, true
		}
		if e <= off {
			e = off + 1
		}
		off = e
	}
	return "", false
}

// failedLoginTails returns, at each place the prefix's tail holds a FATAL in a message's first bytes a user and a
// database name can reach, the message after it when that message is a failed login; s is where the tail starts.
func failedLoginTails(tail *regexp.Regexp, msg string) (s []int, rest []string) {
	if tail == nil {
		return nil, nil
	}
	win := msg
	if n := 2*nameMax*utf8.UTFMax + 512; len(win) > n {
		win = win[:n]
	}
	for off := 0; off < len(win); {
		loc := tail.FindStringIndex(win[off:])
		if loc == nil {
			break
		}
		a, e := off+loc[0], off+loc[1]
		hit := strings.TrimSuffix(msg[a:e-1], ":") // the match ends in ':' and one blank
		if r := strings.TrimLeft(msg[e:], " \t"); strings.HasSuffix(hit, "FATAL") && logparse.IsAuthFail(r) {
			s, rest = append(s, a), append(rest, r)
		}
		if e <= off {
			e = off + 1
		}
		off = e
	}
	return s, rest
}

// quotedUsers returns the readings of the one user a failed login's message quotes - 'for user "U"', 'role "U"',
// or a pg_hba message's 'user "U"' - from its opening quote to each '"' after it, so a typed name that holds '"' is
// one of them; a reading longer than a name the server keeps is none.
func quotedUsers(msg string) []string {
	open := ""
	switch {
	case strings.HasPrefix(msg, `role "`):
		open = `role "`
	case strings.HasPrefix(msg, "no pg_hba.conf entry") || strings.HasPrefix(msg, "pg_hba.conf rejects"):
		open = `, user "`
	default:
		open = `for user "`
	}
	i := strings.Index(msg, open)
	if i < 0 {
		return nil
	}
	i += len(open)
	var out []string
	for j := i; j < len(msg); j++ {
		if msg[j] != '"' {
			continue
		}
		u := msg[i:j]
		if serverBytes(u) > nameMax {
			break
		}
		out = append(out, u)
	}
	return out
}

// quotedRead is the quoted-user test on one line read first as mi: at each failed login a tail holds, whether one of
// its quoted users is written at the user's place followed by the text the line holds between the user and the
// database. It is read at FATAL when that user reaches past the first reading's level (a typed user name holding a
// level: the line's names become that user and the database written after it), or when it is the first reading's
// user itself and the tail stands within a database name's reach of the database's place: NAMEDATALEN-1 = 63 bytes
// (serverBytes), PostgreSQL's default; a server built with another NAMEDATALEN is not read (a typed database name
// holding a level: the names stay the first reading's, since the message does not say where the database ends). No
// user is quoted at the user's place: the line is not read again.
func (lp *linePrefix) quotedRead(line string, mi []int, msg string) (user, db, r string, moved, ok bool) {
	if lp.placeUnread || lp.user == 0 || lp.db == 0 {
		return "", "", "", false, false
	}
	us, ue, ds, ls, ms := mi[2*lp.user], mi[2*lp.user+1], mi[2*lp.db], mi[2*lp.level], mi[2*lp.msg]
	if us < 0 || ds < 0 || ue > ds {
		return "", "", "", false, false
	}
	lit := line[ue:ds] // what the server writes between the user and the database ('@' for '%u@%d')
	starts, rests := failedLoginTails(lp.tail, msg)
	for k, s := range starts {
		for _, u := range quotedUsers(rests[k]) {
			p := us
			if lp.userWidth > 0 && !lp.userLeft { // %25u: the padding stands before the name
				p += len(line[us:]) - len(strings.TrimLeft(line[us:], " "))
			}
			if !strings.HasPrefix(line[p:], u) {
				continue
			}
			after := p + len(u)
			gap := line[after:]
			if lp.userWidth > 0 { // a padded %u: its padding between the name and the '@'
				gap = strings.TrimLeft(gap, " ")
			}
			if !strings.HasPrefix(gap, lit) || after > ms+s {
				continue
			}
			dbStart := len(line) - len(gap) + len(lit)
			switch {
			case after > ls && dbStart <= ms+s:
				return u, line[dbStart : ms+s], rests[k], true, true
			case len(line)-len(gap) == ue && serverBytes(strings.TrimSpace(line[ds:ms+s])) <= nameMax:
				return "", "", rests[k], false, true
			}
		}
	}
	return "", "", "", false, false
}

func sub(m []string, i int) string {
	if i == 0 || i >= len(m) {
		return ""
	}
	return strings.TrimSpace(m[i])
}

// timeOf reads a matched line's time: %m / %t through the zone (logZone.parse), %n as Unix seconds.
func (lp *linePrefix) timeOf(m []string, z *logZone) (time.Time, bool) {
	if lp.tm != 0 {
		v := sub(m, lp.tm)
		sp := strings.LastIndexByte(v, ' ')
		if sp < 0 {
			return time.Time{}, false
		}
		layout := "2006-01-02 15:04:05"
		if strings.Contains(v[:sp], ".") {
			layout += ".000"
		}
		return z.parse(layout, v[:sp], v[sp+1:])
	}
	f, err := strconv.ParseFloat(sub(m, lp.epoch), 64)
	if err != nil {
		return time.Time{}, false
	}
	sec := int64(f)
	return time.Unix(sec, int64((f-float64(sec))*1e9)).UTC(), true
}

var zoneOffsetRE = regexp.MustCompile(`^([+-])(\d{2})(\d{2})?$`)

// rewrite turns the lines of a stderr log into the RDS prefix shape with the time in UTC (so logparse reads
// it without the server's zone, and a re-read line keeps its key), keeping the tab-led continuation lines and
// dropping lines that match neither and lines whose time zone it cannot read (with their continuation lines;
// logZone counts them); it returns the text and the newest line time it read.
func (lp *linePrefix) rewrite(text string, z *logZone) (string, time.Time) {
	return lp.rewriteRead(text, z, true)
}

// rewriteAudit is rewrite for pgaudit's read (pgauditServerlog): a pgaudit row is written only by a session that
// signed in (logparse.ScanAudit), so no line is read at a level its message holds - a statement that quotes a
// failed login stays the audited statement it is. A message holding the prefix's tail and a level is still marked in
// doubt.
func (lp *linePrefix) rewriteAudit(text string, z *logZone) (string, time.Time) {
	return lp.rewriteRead(text, z, false)
}

// rewriteRead is rewrite; tails says whether a line in doubt may be read at the level its tail names.
func (lp *linePrefix) rewriteRead(text string, z *logZone, tails bool) (string, time.Time) {
	var b strings.Builder
	var newest time.Time
	skipping := false
	// ent is the message the line before belongs to: an ERROR or a WARNING entry and the continuation lines written
	// with it. elog.c writes a message's lines in one write, each with its prefix and one formatted time, so a server
	// continuation of that entry stands right after it with the same pid and names (logparse's joins). Its time: %m and
	// %n format the message's one saved time on each line (the same text on every line; elog.c's 'm' and 'n' cases at
	// 13 and 18); %t calls time() on each line, so a message's lines can cross a second's edge - its second or the next.
	type entry struct {
		ok            bool
		pid, user, db string
		tm            string    // the time field's text
		at            time.Time // the line's time
	}
	sameTime := func(a, b entry) bool {
		if lp.epoch != 0 || strings.Contains(a.tm, ".") {
			return a.tm == b.tm
		}
		d := b.at.Truncate(time.Second).Sub(a.at.Truncate(time.Second))
		return d == 0 || d == time.Second
	}
	var ent entry
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "\t") {
			if skipping {
				continue
			}
			b.WriteString(line)
			b.WriteByte('\n')
			continue
		}
		mi := lp.re.FindStringSubmatchIndex(line)
		if mi == nil {
			skipping = true
			ent.ok = false
			continue
		}
		m := make([]string, len(mi)/2)
		for i := range m {
			if mi[2*i] >= 0 {
				m[i] = line[mi[2*i]:mi[2*i+1]]
			}
		}
		t, ok := lp.timeOf(m, z)
		if !ok {
			skipping = true
			ent.ok = false
			continue
		}
		// this line as its first reading names it, to compare with the entry before it
		// its time text: %n's alone where the prefix holds it (the message's one saved time; a %t beside it is each
		// line's own and may cross a second's edge), else %m's or %t's
		tmText := sub(m, lp.tm)
		if lp.epoch != 0 {
			tmText = sub(m, lp.epoch)
		}
		here := entry{true, sub(m, lp.pid), sub(m, lp.user), sub(m, lp.db), tmText, t}
		cont := ent.ok && logparse.JoinsLevel(m[lp.level]) && here.pid == ent.pid && here.user == ent.user &&
			here.db == ent.db && sameTime(ent, here)
		skipping = false
		if t.After(newest) {
			newest = t
		}
		stamp := t.UTC().Format("2006-01-02 15:04:05.000")
		client := sub(m, lp.rem)
		if client == "" && lp.hst != 0 && sub(m, lp.hst) != "" && sub(m, lp.hst) != "[local]" {
			client = sub(m, lp.hst) + "(0)" // %h without %r: the host, no port
		}
		// a name's ':' is written as logparse.SpanColon, so the span ends at the anchor written here whatever a name
		// holds; an '@' inside a name as logparse.SpanSep where this line delimits the two itself (a prefix that
		// does, or a padded %u whose padding shows), so the split is not guessed again; a message holding the
		// prefix's own tail and a level is marked in doubt (logparse.SpanDoubt)
		user, db := sub(m, lp.user), sub(m, lp.db)
		known := !lp.userAtDB
		if lp.userWidth > 0 && lp.user != 0 && lp.db != 0 && mi[2*lp.user] >= 0 && mi[2*lp.db+1] >= mi[2*lp.user] {
			// the server pads %u in bytes (elog.c's "%*s"): the user field ends at the first '@' at a byte offset of
			// the width or more. The field names the user exactly only where it holds its padding: the '@' right at
			// the width (a field longer than the width holds none, so a space at its end is the name's own), or past
			// it only where a byte the server padded as one reached the reader as U+FFFD; and the padding on its own
			// side (after the name for %-25u, before it for %25u). The span is the line's own text from the user's
			// start to the database's end, so a padded %d's leading spaces stay in it.
			span := line[mi[2*lp.user]:mi[2*lp.db+1]]
			// a field with no padding is the name as typed, a space at either end its own: the '%u@%d' span goes on
			// as the line holds it
			user, db = m[lp.user], m[lp.db]
			if len(span) > lp.userWidth {
				if k := strings.IndexByte(span[lp.userWidth:], '@'); k >= 0 {
					f := span[:lp.userWidth+k]
					name := strings.TrimLeft(f, " ")
					if lp.userLeft {
						name = strings.TrimRight(f, " ")
					}
					if name != f && (k == 0 || strings.ContainsRune(f, utf8.RuneError)) {
						user, db, known = name, strings.TrimSpace(span[lp.userWidth+k+1:]), true
					}
				}
			}
			if !known {
				// the split is not known: the span goes on cut at its first '@', as the line holds it - never rebuilt from
				// the captures, whose padded %d may have taken a space of the name's own
				if i := strings.IndexByte(span, '@'); i >= 0 {
					user, db = span[:i], span[i+1:]
				}
			}
		}
		// a name cut where the prefix's match ended leaves at most 63 bytes (NAMEDATALEN-1, at most 63 characters
		// whatever the reader replaced) before the server's own tail, so a tail further into the message is the
		// message's own
		level, msg := m[lp.level], m[lp.msg]
		loc := tailAt(lp.tail, msg)
		doubt := loc >= 0 && utf8.RuneCountInString(msg[:loc]) < nameMax
		// the line read at a tail's level: a failed login the server wrote after a name typed to hold a level is the
		// one written, so a crafted name cannot hide it - unless the line is a server continuation of the ERROR or
		// WARNING right before it (cont: the same pid, names and time text), whose message quotes another server's
		// FATAL (a foreign server's failed connect). Where the prefix writes %u before %d and no field a client types
		// stands before the %u, the quoted-user test decides (quotedRead): a user typed to hold a level moves the
		// line's names to the quoted user and the database written after it. Any other prefix keeps the read of a
		// tail within a name's reach of the message's start (tailFailedLogin).
		if loc >= 0 && tails && (level != "FATAL" || !logparse.IsAuthFail(msg)) && !cont {
			if !lp.placeUnread && lp.user != 0 && lp.db != 0 {
				if u, d, r, moved, ok := lp.quotedRead(line, mi, msg); ok {
					level, msg = "FATAL", r
					if moved {
						user, db, known = u, d, true
					}
				}
			} else if doubt {
				if r, ok := tailFailedLogin(lp.tail, msg); ok {
					level, msg = "FATAL", r
				}
			}
		}
		if known {
			user = strings.ReplaceAll(user, "@", logparse.SpanSep)
			db = strings.ReplaceAll(db, "@", logparse.SpanSep)
		}
		user = strings.ReplaceAll(user, ":", logparse.SpanColon)
		db = strings.ReplaceAll(db, ":", logparse.SpanColon)
		if doubt {
			user = logparse.SpanDoubt + user
		}
		switch {
		case cont:
			// the entry goes on
		case !logparse.JoinsLevel(level) && (level == "ERROR" || level == "WARNING"):
			ent = here
		default:
			ent.ok = false
		}
		fmt.Fprintf(&b, "%s UTC:%s:%s@%s:[%s]:%s:  %s\n", stamp, client, user, db, sub(m, lp.pid), level, msg)
	}
	return b.String(), newest
}
