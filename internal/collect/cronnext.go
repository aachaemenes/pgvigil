package collect

// The job report's schedule arithmetic (task 38): pg_cron's schedule strings parsed by our own code (no
// module), the next run after a time and the scheduled runs before it. pg_cron's cron.job has no next-run
// column, so the jobs collection adds two values to each pg_cron job row: next_run (the first scheduled
// time after the read) and prior_due (the scheduled time before the latest one); the repository's job
// report calls a job missed when no run started at or after prior_due, two scheduled runs without one.
// pgAgent computes its own next run (pga_job.jobnextrun, from pga_schedule), which the collection already
// reads; its rows are left as they are.
//
// The grammar is pg_cron's (its entry parser comes from Vixie cron):
//   - five fields: minute 0-59, hour 0-23, day of month 1-31, month 1-12 or jan-dec, day of week 0-7 or
//     sun-sat (0 and 7 are Sunday); each a comma list of *, n, n-m, */step or n-m/step (pg_cron refuses a
//     step on a single value, n/step, and so does this parser); '$' as the whole day-of-month field is the
//     month's last day (pg_cron 1.5+); fields after the fifth are ignored, as pg_cron's parser does
//   - when both day fields are restricted (neither starts with '*') a day matches either one; when one
//     starts with '*' both must match (Vixie's rule); with pg_cron's cron.match_dom_and_dow on (1.6.8+)
//     both must always match
//   - the named shortcuts @yearly @annually @monthly @weekly @daily @midnight @hourly, and @reboot or
//     @restart (no scheduled time: runs at server start only)
//   - 'N seconds' (1-59, pg_cron 1.5+): every N seconds, no fixed phase
// The times are in pg_cron's cron.timezone (GMT unless set); ReadCronSettings reads it and the day rule.
// The zone database is embedded (time/tzdata): a Windows host has none of its own.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	_ "time/tzdata" // the zone database for hosts without one (Windows)
)

// CronSpec is one parsed pg_cron schedule.
type CronSpec struct {
	minute, hour, dom, month, dow uint64 // bit n set = value n matches
	domStar, dowStar              bool   // the field starts with '*' (Vixie's day rule)
	matchBoth                     bool   // cron.match_dom_and_dow: both day fields must match
	lastDOM                       bool   // '$' in the day of month
	every                         time.Duration
	reboot                        bool
}

var cronShortcuts = map[string]string{
	"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *", "@monthly": "0 0 1 * *", "@weekly": "0 0 * * 0",
	"@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@hourly": "0 * * * *",
}

var cronSeconds = regexp.MustCompile(`^(\d+)\s*seconds?$`)

var cronMonths = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
var cronDays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// ParseCron parses a pg_cron schedule string.
func ParseCron(expr string) (*CronSpec, error) {
	e := strings.ToLower(strings.TrimSpace(expr))
	if e == "@reboot" || e == "@restart" {
		return &CronSpec{reboot: true}, nil
	}
	if m := cronSeconds.FindStringSubmatch(e); m != nil {
		n, _ := strconv.Atoi(m[1])
		if n < 1 || n > 59 {
			return nil, fmt.Errorf("%q: seconds must be 1 to 59", expr)
		}
		return &CronSpec{every: time.Duration(n) * time.Second}, nil
	}
	if s, ok := cronShortcuts[e]; ok {
		e = s
	}
	f := strings.Fields(e)
	if len(f) > 5 { // pg_cron reads five fields and ignores the rest
		f = f[:5]
	}
	if len(f) != 5 {
		return nil, fmt.Errorf("%q: want five fields (minute hour day-of-month month day-of-week), a @shortcut or 'N seconds'", expr)
	}
	s := &CronSpec{domStar: strings.HasPrefix(f[2], "*"), dowStar: strings.HasPrefix(f[4], "*")}
	var err error
	if s.minute, err = cronField(f[0], 0, 59, nil); err != nil {
		return nil, fmt.Errorf("%q minute: %w", expr, err)
	}
	if s.hour, err = cronField(f[1], 0, 23, nil); err != nil {
		return nil, fmt.Errorf("%q hour: %w", expr, err)
	}
	if f[2] == "$" { // pg_cron takes '$' only as the whole field
		s.lastDOM = true
	} else if s.dom, err = cronField(f[2], 1, 31, nil); err != nil {
		return nil, fmt.Errorf("%q day of month: %w", expr, err)
	}
	if s.month, err = cronField(f[3], 1, 12, cronMonths); err != nil {
		return nil, fmt.Errorf("%q month: %w", expr, err)
	}
	if s.dow, err = cronField(f[4], 0, 7, cronDays); err != nil {
		return nil, fmt.Errorf("%q day of week: %w", expr, err)
	}
	if s.dow&(1<<7) != 0 { // 7 is Sunday too
		s.dow |= 1
	}
	if s.minute == 0 || s.hour == 0 || (s.dom == 0 && !s.lastDOM) || s.month == 0 {
		return nil, fmt.Errorf("%q: a field matches nothing", expr)
	}
	return s, nil
}

// cronField parses one comma list into a bit set over lo..hi; names (index 0 = the first value) are the
// three-letter month or day names.
func cronField(field string, lo, hi int, names []string) (uint64, error) {
	var bits uint64
	val := func(v string) (int, error) {
		for i, n := range names {
			if v == n {
				return i + lo, nil
			}
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			return 0, fmt.Errorf("%q is not a value in %d-%d", v, lo, hi)
		}
		return n, nil
	}
	for _, item := range strings.Split(field, ",") {
		if item == "" {
			return 0, errors.New("an empty list item")
		}
		rng, step := item, 1
		if i := strings.IndexByte(item, '/'); i >= 0 {
			rng = item[:i]
			n, err := strconv.Atoi(item[i+1:])
			if err != nil || n < 1 || n > hi {
				return 0, fmt.Errorf("step %q", item[i+1:])
			}
			step = n
		}
		a, b := lo, hi
		switch {
		case rng == "*":
		case strings.Contains(rng, "-"):
			p := strings.SplitN(rng, "-", 2)
			var err error
			if a, err = val(p[0]); err != nil {
				return 0, err
			}
			if b, err = val(p[1]); err != nil {
				return 0, err
			}
			if a > b {
				return 0, fmt.Errorf("range %q runs backwards", rng)
			}
		default:
			if step != 1 { // pg_cron: "Step specified without range"
				return 0, fmt.Errorf("%q: a step needs a range (n-m/step or */step)", item)
			}
			v, err := val(rng)
			if err != nil {
				return 0, err
			}
			a, b = v, v
		}
		for v := a; v <= b; v += step {
			bits |= 1 << uint(v)
		}
	}
	return bits, nil
}

// dayMatches applies Vixie's rule: both day fields restricted = either matches; otherwise both.
func (s *CronSpec) dayMatches(t time.Time) bool {
	d := s.dom&(1<<uint(t.Day())) != 0
	if s.lastDOM && t.AddDate(0, 0, 1).Day() == 1 {
		d = true
	}
	w := s.dow&(1<<uint(t.Weekday())) != 0
	if s.domStar || s.dowStar || s.matchBoth {
		return d && w
	}
	return d || w
}

// cronLookYears bounds a search: every valid five-field schedule fires within four years (29 February).
const cronLookYears = 5

// cronMaxSteps bounds a search's steps whatever the clock does (a variable for the tests). The longest search of a
// valid schedule takes about a thousand (TestCronLongestSearch prints them), so a search that reaches the bound has
// gone wrong, and its row says that pgvigil could not work the time out.
var cronMaxSteps = 100000

// cronFound is one search's answer: the time (zero for none), the steps it took and whether the step bound cut it.
type cronFound struct {
	at    time.Time
	steps int
	cut   bool
}

// The searches run a schedule as pg_cron's scheduler does: it reads every minute of the absolute clock once, on
// cron.timezone's wall clock, and runs the jobs whose fields match that wall time - so a wall minute that a clock
// change skips never runs, and one that it repeats runs in each copy. Between two clock changes (Time.ZoneBounds) the
// wall clock is the absolute clock moved by one fixed offset, so a search jumps over whole months, days and hours on
// that fixed wall clock, and at the stretch's end carries on from the next stretch's first or last minute. Every step
// moves the search on the absolute clock and passes over no wall minute that exists. Go's own zone rules (a host
// without fat zone data, every Windows host) can answer a stretch's end at or before the time asked (a leap year's
// last day, past a zone's last listed change), so an end that is not after it is not trusted: the stretch then runs to
// the next UTC midnight when the offset holds to it, else for one minute - and the move to the next stretch always
// goes forward.

// Next is the first scheduled time strictly after t, in loc; the zero time for @reboot or none within the reach.
// The 'N seconds' form has no fixed phase: t plus N seconds.
func (s *CronSpec) Next(t time.Time, loc *time.Location) time.Time { return s.nextFound(t, loc).at }

func (s *CronSpec) nextFound(t time.Time, loc *time.Location) cronFound {
	var f cronFound
	if s.reboot {
		return f
	}
	if s.every > 0 {
		f.at = t.Add(s.every)
		return f
	}
	t = t.Truncate(time.Minute).Add(time.Minute)
	limit := t.In(loc).Year() + cronLookYears
	for f.steps < cronMaxSteps {
		_, end := t.In(loc).ZoneBounds() // zero: no clock change ahead
		_, off := t.In(loc).Zone()
		if !end.IsZero() && !end.After(t) {
			u := t.UTC()
			end = time.Date(u.Year(), u.Month(), u.Day()+1, 0, 0, 0, 0, time.UTC)
			if _, eo := end.Add(-time.Minute).In(loc).Zone(); eo != off {
				end = t.Add(time.Minute)
			}
		}
		fixed := time.FixedZone("", off)
		w := t.In(fixed)
		for ; f.steps < cronMaxSteps; f.steps++ {
			if w.Year() > limit {
				return f
			}
			if !end.IsZero() && !w.Before(end) {
				break
			}
			y, mo, d := w.Date()
			switch {
			case s.month&(1<<uint(mo)) == 0:
				w = time.Date(y, mo+1, 1, 0, 0, 0, 0, fixed)
			case !s.dayMatches(w):
				w = time.Date(y, mo, d+1, 0, 0, 0, 0, fixed)
			case s.hour&(1<<uint(w.Hour())) == 0:
				w = time.Date(y, mo, d, w.Hour()+1, 0, 0, 0, fixed)
			case s.minute&(1<<uint(w.Minute())) == 0:
				w = w.Add(time.Minute)
			default:
				f.at = w.In(loc)
				return f
			}
		}
		if f.steps >= cronMaxSteps {
			break
		}
		t = end // the next stretch, from its first minute
		f.steps++
	}
	f.cut = true
	return f
}

// Prev is the latest scheduled time at or before t, in loc; the zero time for @reboot or none within the
// look-back. The 'N seconds' form: t itself.
func (s *CronSpec) Prev(t time.Time, loc *time.Location) time.Time { return s.prevFound(t, loc).at }

func (s *CronSpec) prevFound(t time.Time, loc *time.Location) cronFound {
	var f cronFound
	if s.reboot {
		return f
	}
	if s.every > 0 {
		f.at = t
		return f
	}
	t = t.Truncate(time.Minute)
	limit := t.In(loc).Year() - cronLookYears
	for f.steps < cronMaxSteps {
		start, _ := t.In(loc).ZoneBounds() // zero: no clock change behind
		_, off := t.In(loc).Zone()
		fixed := time.FixedZone("", off)
		w := t.In(fixed)
		for ; f.steps < cronMaxSteps; f.steps++ {
			if w.Year() < limit {
				return f
			}
			if !start.IsZero() && w.Before(start) {
				break
			}
			y, mo, d := w.Date()
			switch {
			case s.month&(1<<uint(mo)) == 0:
				w = time.Date(y, mo, 1, 0, 0, 0, 0, fixed).Add(-time.Minute)
			case !s.dayMatches(w):
				w = time.Date(y, mo, d, 0, 0, 0, 0, fixed).Add(-time.Minute)
			case s.hour&(1<<uint(w.Hour())) == 0:
				w = time.Date(y, mo, d, w.Hour(), 0, 0, 0, fixed).Add(-time.Minute)
			case s.minute&(1<<uint(w.Minute())) == 0:
				w = w.Add(-time.Minute)
			default:
				f.at = w.In(loc)
				return f
			}
		}
		if f.steps >= cronMaxSteps {
			break
		}
		t = start.Add(-time.Minute) // the stretch before, from its last minute
		f.steps++
	}
	f.cut = true
	return f
}

// PriorDue is the scheduled time before the latest one at or before t: a job with no run started at or
// after it has missed two scheduled runs. The 'N seconds' form: t minus two periods.
func (s *CronSpec) PriorDue(t time.Time, loc *time.Location) time.Time {
	return s.priorDueFound(t, loc).at
}

func (s *CronSpec) priorDueFound(t time.Time, loc *time.Location) cronFound {
	if s.every > 0 {
		return cronFound{at: t.Add(-2 * s.every)}
	}
	last := s.prevFound(t, loc)
	if last.at.IsZero() {
		return last
	}
	f := s.prevFound(last.at.Add(-time.Minute), loc)
	f.steps += last.steps
	return f
}

// CronSettings are the pg_cron settings the schedule arithmetic needs; Err is a failed read.
type CronSettings struct {
	Timezone  string    // cron.timezone ("GMT" when the setting is not there: pg_cron before 1.5, or not loaded)
	DomAndDow bool      // cron.match_dom_and_dow (pg_cron 1.6.8+): both day fields must match
	Now       time.Time // the server's clock at the read (the collector host's when the read failed): the runs' start_time is on that clock
	Err       error
}

// ReadCronSettings reads the server's clock, cron.timezone and cron.match_dom_and_dow on the connected server.
// The two settings are superuser-only and pg_read_all_settings (in pg_monitor) may read them; a failed read is
// returned in Err, and AddCronTimes then judges nothing (a wrong zone would call jobs missed that are not). The
// clock is the server's so that next_run and prior_due sit on the same clock as the runs' start_time: a collector
// host ahead of the server by more than a schedule interval would otherwise call a healthy minute job missed.
func ReadCronSettings(ctx context.Context, conn *pgx.Conn) CronSettings {
	var tz, both *string
	var now time.Time
	err := conn.QueryRow(ctx, `SELECT now(), current_setting('cron.timezone', true), current_setting('cron.match_dom_and_dow', true)`).Scan(&now, &tz, &both)
	if err != nil {
		return CronSettings{Timezone: "GMT", Now: time.Now(), Err: err}
	}
	cs := CronSettings{Timezone: "GMT", Now: now}
	if tz != nil && *tz != "" {
		cs.Timezone = *tz
	}
	cs.DomAndDow = both != nil && (*both == "on" || *both == "true")
	return cs
}

// AddCronTimes adds next_run and prior_due to every pg_cron job row of a jobs read taken at now, under pg_cron's
// settings cs; a schedule the parser does not take, @reboot, an unknown time zone or a failed settings read
// leaves a schedule_note instead (a job with a note is never called missed), and so does a time the search does
// not find - the note says which time is missing and why. A next_run the row already carries is kept.
func AddCronTimes(rows []Row, now time.Time, cs CronSettings) {
	loc, tzErr := time.LoadLocation(cs.Timezone)
	if tzErr != nil {
		loc = time.UTC
	}
	for _, r := range rows {
		if r["kind"] != "job" || r["scheduler"] != "pg_cron" {
			continue
		}
		expr, _ := r["schedule"].(string)
		spec, err := ParseCron(expr)
		switch {
		case err != nil:
			r["schedule_note"] = "schedule not parsed: " + err.Error()
			continue
		case spec.reboot:
			r["schedule_note"] = "@reboot: runs at server start only"
			continue
		case cs.Err != nil:
			r["schedule_note"] = "pg_cron settings not read (" + cs.Err.Error() + "): next run and missed runs not computed"
			continue
		}
		spec.matchBoth = cs.DomAndDow
		var missing []string
		if r["next_run"] == nil {
			switch n := spec.nextFound(now, loc); {
			case !n.at.IsZero():
				r["next_run"] = n.at.UTC()
			case n.cut:
				missing = append(missing, fmt.Sprintf("pgvigil could not work out this job's next run (its search stopped after %d steps)", cronMaxSteps))
			default:
				missing = append(missing, fmt.Sprintf("this job's next run is not within %d years of the server's clock", cronLookYears))
			}
		}
		if tzErr != nil {
			missing = append(missing, fmt.Sprintf("cron.timezone %q is not known here: the times are UTC", cs.Timezone))
		} else {
			switch p := spec.priorDueFound(now, loc); {
			case !p.at.IsZero():
				r["prior_due"] = p.at.UTC()
			case p.cut:
				missing = append(missing, fmt.Sprintf("pgvigil could not work out the scheduled times before the read (its search stopped after %d steps)", cronMaxSteps))
			default:
				missing = append(missing, fmt.Sprintf("fewer than two scheduled times in the %d years before the read", cronLookYears))
			}
		}
		if len(missing) > 0 { // any note turns the missed check off, so each one says so
			r["schedule_note"] = strings.Join(missing, "; ") + "; missed runs are not judged"
		}
	}
}
