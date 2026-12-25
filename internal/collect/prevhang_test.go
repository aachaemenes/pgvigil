package collect

import (
	"sort"
	"testing"
	"time"
)

// searchWithin runs one schedule search in its own goroutine and gives it d to answer: a search that goes round for
// ever is reported as such, not left to hang the package (its goroutine keeps spinning until the test binary ends).
func searchWithin(d time.Duration, f func() time.Time) (time.Time, bool) {
	ch := make(chan time.Time, 1)
	go func() { ch <- f() }()
	select {
	case v := <-ch:
		return v, true
	case <-time.After(d):
		return time.Time{}, false
	}
}

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("no time zone data for %s: %v", name, err)
	}
	return loc
}

func berlin(t *testing.T) *time.Location { return zone(t, "Europe/Berlin") }

func rfc(v time.Time) string {
	if v.IsZero() {
		return "no time"
	}
	return v.UTC().Format(time.RFC3339)
}

// cronWalk is pg_cron's own way of running a schedule, kept as the oracle for the searches: its scheduler reads every
// minute of the absolute clock once, on cron.timezone's wall clock, and runs the jobs whose fields match that wall
// time - so a wall minute that a clock change skips never runs, and one it repeats runs in each copy. It answers the
// minutes from..to that run, in order.
func cronWalk(s *CronSpec, loc *time.Location, from, to time.Time) []time.Time {
	var out []time.Time
	for m := from.Truncate(time.Minute); !m.After(to); m = m.Add(time.Minute) {
		w := m.In(loc)
		if s.month&(1<<uint(w.Month())) != 0 && s.dayMatches(w) && s.hour&(1<<uint(w.Hour())) != 0 &&
			s.minute&(1<<uint(w.Minute())) != 0 {
			out = append(out, m)
		}
	}
	return out
}

// walkAnswers reads the three answers off the walk's runs for a search from at: the first run after it, the last at
// or before it and the run before that one; ok is false when the walk's window does not hold one of them.
func walkAnswers(runs []time.Time, at time.Time) (next, prev, prior time.Time, ok bool) {
	i := sort.Search(len(runs), func(i int) bool { return runs[i].After(at) })
	if i >= len(runs) || i < 2 {
		return next, prev, prior, false
	}
	return runs[i], runs[i-1], runs[i-2], true
}

// cronChanges are the instants of a year at which loc's offset from UTC changes, each read to the hour after it.
func cronChanges(loc *time.Location, year int) []time.Time {
	var out []time.Time
	t := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	_, last := t.In(loc).Zone()
	for end := t.AddDate(1, 0, 0); t.Before(end); t = t.Add(time.Hour) {
		if _, off := t.In(loc).Zone(); off != last {
			out = append(out, t)
			last = off
		}
	}
	return out
}

// TestPriorDueThroughTheRepeatedHour: on the day summer time ends a daily pg_cron schedule's prior due is found, both
// for a read on that day after the repeated hour (PH1: the first search crosses it) and for a read the day after
// (PH2: the second search, from that day's due, crosses it) - each within three seconds, never going round.
// Berlin goes back from 03:00 CEST to 02:00 CET at 01:00 UTC on 2027-10-31.
func TestPriorDueThroughTheRepeatedHour(t *testing.T) {
	loc := berlin(t)
	spec, err := ParseCron("30 0 * * *")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, at, prev, prior string
	}{
		{"PH1 a read on the day, 03:30 CET", "2027-10-31T02:30:00Z", "2027-10-30T22:30:00Z", "2027-10-29T22:30:00Z"},
		{"PH2 a read the day after, 01:00 CET", "2027-11-01T00:00:01Z", "2027-10-31T23:30:00Z", "2027-10-30T22:30:00Z"},
	} {
		at := mustUTC(t, c.at)
		p, ok := searchWithin(3*time.Second, func() time.Time { return spec.Prev(at, loc) })
		if !ok {
			t.Errorf("%s: Prev did not answer within 3 s (the search goes round)", c.name)
			continue
		}
		if got := rfc(p); got != c.prev {
			t.Errorf("%s: Prev %s, want %s", c.name, got, c.prev)
		}
		q, ok := searchWithin(3*time.Second, func() time.Time { return spec.PriorDue(at, loc) })
		if !ok {
			t.Errorf("%s: PriorDue did not answer within 3 s (the search goes round)", c.name)
			continue
		}
		if got := rfc(q); got != c.prior {
			t.Errorf("%s: PriorDue %s, want %s", c.name, got, c.prior)
		}
	}
}

// TestCronThroughTheSkippedHour (PH4): on the day summer time starts (Berlin, 2027-03-28: 02:00 CET is 03:00 CEST, so
// 02:30 is no time of that day) a schedule at 02:30 next runs the day after (2027-03-29 02:30 CEST), and its latest
// run before 04:00 CEST that day was the day before (2027-03-27 02:30 CET) - as pg_cron runs it: its scheduler reads
// the absolute clock's minutes, and no minute of that day reads 02:30.
func TestCronThroughTheSkippedHour(t *testing.T) {
	loc := berlin(t)
	spec, err := ParseCron("30 2 * * *")
	if err != nil {
		t.Fatal(err)
	}
	n, ok := searchWithin(3*time.Second, func() time.Time { return spec.Next(mustUTC(t, "2027-03-28T00:00:00Z"), loc) })
	if !ok || rfc(n) != "2027-03-29T00:30:00Z" {
		t.Errorf("PH4 Next from 01:00 CET on the day: %s (answered %v), want 2027-03-29T00:30:00Z", rfc(n), ok)
	}
	p, ok := searchWithin(3*time.Second, func() time.Time { return spec.Prev(mustUTC(t, "2027-03-28T02:00:00Z"), loc) })
	if !ok || rfc(p) != "2027-03-27T01:30:00Z" {
		t.Errorf("PH4 Prev from 04:00 CEST on the day: %s (answered %v), want 2027-03-27T01:30:00Z", rfc(p), ok)
	}
}

// TestCronNamedCases: the clock changes that skip or repeat a midnight, or a wall hour that is not a whole hour from
// UTC, each answered as pg_cron runs the schedule. Each want is worked out by hand and checked against the walk too.
//   - PH7  Santiago skips midnight on Sunday 2027-09-05 (00:00 -04 is 01:00 -03): a Monday 09:00 job, read on Friday
//   - PH8  the Azores skip midnight on Sunday 2027-03-28 (00:00 -01 is 01:00 +00): the same job, read on Friday
//   - PH9  Santiago, a Saturday 23:30 job read on that Sunday: Saturday's last hour exists and ran
//   - PH10 St. John's goes from 02:00 NST to 03:00 NDT on 2027-03-14: a 03:15 job runs that day at 03:15 NDT
//   - PH13 Berlin repeats 02:00-02:59 on 2027-10-31: a 02:30 job's next run from 01:30 CEST is the first copy
//   - PH14 Chatham repeats 02:45-03:44 on 2027-04-04 (03:45 +13:45 is 02:45 +12:45): a 03:15 job ran in both copies
//   - PH15 Berlin, a daily 09:00 job read on 2028-12-30 (a leap year's last days: Go's own zone rules, which a host
//     without fat zone data uses, end the year's last stretch at 2028-12-31T00:00Z, before the time asked)
//   - PH15b the same job read on 2028-12-31 after midday: the next run is on 2029-01-01
//   - PH16 Santiago moved its 2022 change from 2022-09-04 to 2022-09-11: a Monday 09:00 job read on Sunday the 11th
//     ran last on the 5th at 09:00 -04 (a Prev back across a change made off the zone's usual rule)
func TestCronNamedCases(t *testing.T) {
	for _, c := range []struct {
		name, zone, expr, fn, at, want string
	}{
		{"PH7", "America/Santiago", "0 9 * * 1", "next", "2027-09-03T12:00:00Z", "2027-09-06T12:00:00Z"},
		{"PH8", "Atlantic/Azores", "0 9 * * 1", "next", "2027-03-26T12:00:00Z", "2027-03-29T09:00:00Z"},
		{"PH9", "America/Santiago", "30 23 * * 6", "prev", "2027-09-05T15:00:00Z", "2027-09-05T03:30:00Z"},
		{"PH10", "America/St_Johns", "15 3 * * *", "next", "2027-03-14T04:00:00Z", "2027-03-14T05:45:00Z"},
		{"PH13", "Europe/Berlin", "30 2 * * *", "next", "2027-10-30T23:30:00Z", "2027-10-31T00:30:00Z"},
		{"PH14", "Pacific/Chatham", "15 3 * * *", "prior", "2027-04-03T15:15:00Z", "2027-04-03T13:30:00Z"},
		{"PH15", "Europe/Berlin", "0 9 * * *", "next", "2028-12-30T09:00:00Z", "2028-12-31T08:00:00Z"},
		{"PH15b", "Europe/Berlin", "0 9 * * *", "next", "2028-12-31T12:00:00Z", "2029-01-01T08:00:00Z"},
		{"PH16", "America/Santiago", "0 9 * * 1", "prev", "2022-09-11T12:00:00Z", "2022-09-05T13:00:00Z"},
	} {
		loc := zone(t, c.zone)
		spec, err := ParseCron(c.expr)
		if err != nil {
			t.Fatal(err)
		}
		at := mustUTC(t, c.at)
		wn, wp, wq, ok := walkAnswers(cronWalk(spec, loc, at.AddDate(0, 0, -15), at.AddDate(0, 0, 15)), at)
		walk := map[string]time.Time{"next": wn, "prev": wp, "prior": wq}[c.fn]
		if !ok || rfc(walk) != c.want {
			t.Errorf("%s the row's own want %s is not the walk's %s", c.name, c.want, rfc(walk))
		}
		got, answered := searchWithin(3*time.Second, func() time.Time {
			switch c.fn {
			case "next":
				return spec.Next(at, loc)
			case "prev":
				return spec.Prev(at, loc)
			}
			return spec.PriorDue(at, loc)
		})
		switch {
		case !answered:
			t.Errorf("%s %s %q %s from %s: did not answer within 3 s (the search goes round)", c.name, c.zone, c.expr, c.fn, c.at)
		case rfc(got) != c.want:
			t.Errorf("%s %s %q %s from %s: %s, want %s", c.name, c.zone, c.expr, c.fn, c.at, rfc(got), c.want)
		}
	}
}

// TestCronAgainstTheWalk: Next, Prev and PriorDue answer what the walk answers - from every quarter hour of the four
// days either side of each clock change of a year, for five schedules, in zones that skip or repeat a midnight, change
// by half an hour, sit a quarter or half an hour off a whole hour, or never change; and either side of 2028-12-31 in
// Berlin and Santiago. A search that does not answer
// within 3 s is said and its function is not asked again for that change and schedule; past 24 of them the row stops
// (each one leaves a goroutine spinning until the test binary ends).
func TestCronAgainstTheWalk(t *testing.T) {
	zones := []struct {
		name string
		year int
	}{
		{"Europe/Berlin", 2027}, {"America/Santiago", 2027}, {"Atlantic/Azores", 2027}, {"America/Havana", 2028},
		{"America/St_Johns", 2027}, {"Australia/Lord_Howe", 2027}, {"Pacific/Chatham", 2027}, {"Asia/Gaza", 2021},
		{"Asia/Amman", 2021}, {"Asia/Tokyo", 2027}, {"UTC", 2027},
	}
	// one more window each that holds no clock change: a leap year's last day, where Go's own zone rules (a host without
	// fat zone data) end the year's last stretch a day early
	extra := map[string][]time.Time{
		"Europe/Berlin":    {time.Date(2028, 12, 31, 12, 0, 0, 0, time.UTC)},
		"America/Santiago": {time.Date(2028, 12, 31, 12, 0, 0, 0, time.UTC)},
	}
	exprs := []string{"0 9 * * 1", "30 23 * * 6", "15 3 * * *", "30 2 * * *", "30 0 * * *"}
	hung, checked, changes := 0, 0, 0
	for _, z := range zones {
		loc := zone(t, z.name)
		days := cronChanges(loc, z.year)
		if len(days) == 0 { // a zone with no change: one day of its year
			days = []time.Time{time.Date(z.year, 3, 28, 12, 0, 0, 0, time.UTC)}
		}
		days = append(days, extra[z.name]...)
		changes += len(days)
		for _, ch := range days {
			for _, e := range exprs {
				spec, err := ParseCron(e)
				if err != nil {
					t.Fatal(err)
				}
				runs := cronWalk(spec, loc, ch.AddDate(0, 0, -25), ch.AddDate(0, 0, 25))
				done := map[string]bool{}
				for at := ch.AddDate(0, 0, -4); !at.After(ch.AddDate(0, 0, 4)); at = at.Add(15 * time.Minute) {
					wn, wp, wq, ok := walkAnswers(runs, at)
					if !ok {
						t.Fatalf("%s %q from %s: the walk's window holds no answer", z.name, e, rfc(at))
					}
					for _, f := range []struct {
						fn   string
						want time.Time
						run  func() time.Time
					}{
						{"Next", wn, func() time.Time { return spec.Next(at, loc) }},
						{"Prev", wp, func() time.Time { return spec.Prev(at, loc) }},
						{"PriorDue", wq, func() time.Time { return spec.PriorDue(at, loc) }},
					} {
						if done[f.fn] {
							continue
						}
						checked++
						got, answered := searchWithin(3*time.Second, f.run)
						switch {
						case !answered:
							hung++
							done[f.fn] = true
							t.Errorf("%s (change %s) %q %s from %s (%s): did not answer within 3 s, want %s",
								z.name, rfc(ch), e, f.fn, rfc(at), at.In(loc).Format("Mon 15:04 -07:00"), rfc(f.want))
							if hung >= 24 {
								t.Fatalf("stopped: %d searches went round", hung)
							}
						case !got.Equal(f.want):
							done[f.fn] = true
							t.Errorf("%s (change %s) %q %s from %s (%s): %s, want %s (the walk)",
								z.name, rfc(ch), e, f.fn, rfc(at), at.In(loc).Format("Mon 15:04 -07:00"), rfc(got), rfc(f.want))
						}
					}
				}
			}
		}
	}
	t.Logf("the walk: %d zones, %d windows (each clock change and the leap-year days), %d searches checked, %d went round", len(zones), changes, checked, hung)
}

// TestCronSearchBound (PH5): no schedule's search takes more than cronMaxSteps steps - past them it ends with no time,
// whatever the clock does - and the bound does not cut a valid search: a 29 February schedule is found almost a year
// ahead and a year behind.
func TestCronSearchBound(t *testing.T) {
	leap, err := ParseCron("0 0 29 2 *")
	if err != nil {
		t.Fatal(err)
	}
	if n := leap.Next(mustUTC(t, "2027-03-01T00:00:00Z"), time.UTC); rfc(n) != "2028-02-29T00:00:00Z" {
		t.Errorf("PH5 Next of 29 February with the bound as shipped: %s, want 2028-02-29T00:00:00Z", rfc(n))
	}
	if p := leap.Prev(mustUTC(t, "2029-02-28T00:00:00Z"), time.UTC); rfc(p) != "2028-02-29T00:00:00Z" {
		t.Errorf("PH5 Prev of 29 February with the bound as shipped: %s, want 2028-02-29T00:00:00Z", rfc(p))
	}
	// 5 steps: from 2027-06-01 Next reaches 2028-01-01 in 7 month steps and Prev reaches 2027-01-01 in about 35 (five
	// month steps, then the days of January back to its first), so a bound of 5 cuts both
	saved := cronMaxSteps
	cronMaxSteps = 5
	defer func() { cronMaxSteps = saved }()
	yearly, err := ParseCron("0 0 1 1 *")
	if err != nil {
		t.Fatal(err)
	}
	if n := yearly.Next(mustUTC(t, "2027-06-01T00:00:00Z"), time.UTC); !n.IsZero() {
		t.Errorf("PH5 Next past a bound of 5 steps: %s, want no time", rfc(n))
	}
	if p := yearly.Prev(mustUTC(t, "2027-06-01T00:00:00Z"), time.UTC); !p.IsZero() {
		t.Errorf("PH5 Prev past a bound of 5 steps: %s, want no time", rfc(p))
	}
}

// TestCronLongestSearch (PH12): the longest searches a valid schedule makes stay far under the bound, and their
// steps are printed. A day of the month that the month never has (31 in February, April, June, September and
// November) walks every day of those months through the whole reach and finds none; 29 February is found four years
// away. In Santiago, so each year's two clock changes are in the walk.
func TestCronLongestSearch(t *testing.T) {
	loc := zone(t, "America/Santiago")
	for _, c := range []struct {
		name, expr, fn, at, want string
	}{
		{"never, ahead", "0 0 31 2,4,6,9,11 *", "next", "2027-01-01T00:00:00Z", "no time"},
		{"never, behind", "0 0 31 2,4,6,9,11 *", "prev", "2027-01-01T00:00:00Z", "no time"},
		{"29 February, four years ahead", "0 0 29 2 *", "next", "2028-03-01T12:00:00Z", "2032-02-29T03:00:00Z"},
		{"29 February, four years behind", "0 0 29 2 *", "prev", "2032-02-28T12:00:00Z", "2028-02-29T03:00:00Z"},
	} {
		spec, err := ParseCron(c.expr)
		if err != nil {
			t.Fatal(err)
		}
		at := mustUTC(t, c.at)
		var f cronFound
		_, answered := searchWithin(3*time.Second, func() time.Time {
			if c.fn == "next" {
				f = spec.nextFound(at, loc)
			} else {
				f = spec.prevFound(at, loc)
			}
			return f.at
		})
		if !answered {
			t.Errorf("PH12 %s %q: did not answer within 3 s (the search goes round)", c.name, c.expr)
			continue
		}
		t.Logf("PH12 %s %q %s from %s: %s in %d steps (the bound %d), cut %v", c.name, c.expr, c.fn, c.at, rfc(f.at), f.steps, cronMaxSteps, f.cut)
		if rfc(f.at) != c.want || f.cut || f.steps <= 0 || f.steps > cronMaxSteps/20 {
			t.Errorf("PH12 %s %q: %s in %d steps, cut %v; want %s, not cut, in 1 to %d steps", c.name, c.expr, rfc(f.at), f.steps, f.cut, c.want, cronMaxSteps/20)
		}
	}
}

// The notes a pg_cron job's row carries when a time is missing: each says what is missing and why, a search the
// step bound cut is said to be pgvigil's, never blamed on the schedule, and every such note ends by saying that
// missed runs are not judged (a row with a note is never called missed).

// TestAddCronTimesNoRunFound (PH6): a schedule that parses but never runs (30 February) has no next run and no
// scheduled time before the read, and its note says both.
func TestAddCronTimesNoRunFound(t *testing.T) {
	rows := []Row{{"kind": "job", "scheduler": "pg_cron", "job_name": "never", "schedule": "0 0 30 2 *"}}
	AddCronTimes(rows, mustUTC(t, "2027-06-01T00:00:00Z"), CronSettings{Timezone: "GMT"})
	r := rows[0]
	if r["next_run"] != nil || r["prior_due"] != nil {
		t.Errorf("PH6 times on a schedule with no run: next %v, prior %v", r["next_run"], r["prior_due"])
	}
	want := "this job's next run is not within 5 years of the server's clock; fewer than two scheduled times in the 5 years before the read; missed runs are not judged"
	if note, _ := r["schedule_note"].(string); note != want {
		t.Errorf("PH6 the note %q, want %q", note, want)
	}
}

// TestAddCronTimesNoEarlierRuns (PH11): with cron.match_dom_and_dow on, 29 February on a Tuesday next runs on
// 2028-02-29 and ran last in 2000: the next run is kept, and the note says only that missed runs are not judged.
func TestAddCronTimesNoEarlierRuns(t *testing.T) {
	rows := []Row{{"kind": "job", "scheduler": "pg_cron", "job_name": "leap tuesday", "schedule": "0 0 29 2 2"}}
	AddCronTimes(rows, mustUTC(t, "2026-12-05T00:00:00Z"), CronSettings{Timezone: "GMT", DomAndDow: true})
	r := rows[0]
	if n, _ := r["next_run"].(time.Time); rfc(n) != "2028-02-29T00:00:00Z" || r["prior_due"] != nil {
		t.Errorf("PH11 next %v, prior %v; want next 2028-02-29T00:00:00Z and no prior due", r["next_run"], r["prior_due"])
	}
	want := "fewer than two scheduled times in the 5 years before the read; missed runs are not judged"
	if note, _ := r["schedule_note"].(string); note != want {
		t.Errorf("PH11 the note %q, want %q", note, want)
	}
}

// TestAddCronTimesSearchCut (PH11b): a search the step bound cuts leaves no time, and the note says pgvigil could
// not work it out - here a bound of 3 steps cuts both a yearly schedule's searches.
func TestAddCronTimesSearchCut(t *testing.T) {
	saved := cronMaxSteps
	cronMaxSteps = 3
	defer func() { cronMaxSteps = saved }()
	rows := []Row{{"kind": "job", "scheduler": "pg_cron", "job_name": "yearly", "schedule": "0 0 1 1 *"}}
	AddCronTimes(rows, mustUTC(t, "2027-06-01T00:00:00Z"), CronSettings{Timezone: "GMT"})
	r := rows[0]
	if r["next_run"] != nil || r["prior_due"] != nil {
		t.Errorf("PH11b times past the bound: next %v, prior %v", r["next_run"], r["prior_due"])
	}
	want := "pgvigil could not work out this job's next run (its search stopped after 3 steps); pgvigil could not work out the scheduled times before the read (its search stopped after 3 steps); missed runs are not judged"
	if note, _ := r["schedule_note"].(string); note != want {
		t.Errorf("PH11b the note %q, want %q", note, want)
	}
}

// TestAddCronTimesNextOnlyNote (PH11c): a note about the next run alone still says that missed runs are not judged -
// here a bound of 10 steps cuts the next run's search (about 90 steps to the next Monday) while both scheduled times
// before the read are found at once (00:01 and 00:00 that Monday).
func TestAddCronTimesNextOnlyNote(t *testing.T) {
	saved := cronMaxSteps
	cronMaxSteps = 10
	defer func() { cronMaxSteps = saved }()
	rows := []Row{{"kind": "job", "scheduler": "pg_cron", "job_name": "two a week", "schedule": "0,1 0 * * 1"}}
	AddCronTimes(rows, mustUTC(t, "2027-01-04T00:01:30Z"), CronSettings{Timezone: "GMT"})
	r := rows[0]
	if p, _ := r["prior_due"].(time.Time); r["next_run"] != nil || rfc(p) != "2027-01-04T00:00:00Z" {
		t.Errorf("PH11c next %v, prior %v; want no next run and prior due 2027-01-04T00:00:00Z", r["next_run"], r["prior_due"])
	}
	want := "pgvigil could not work out this job's next run (its search stopped after 10 steps); missed runs are not judged"
	if note, _ := r["schedule_note"].(string); note != want {
		t.Errorf("PH11c the note %q, want %q", note, want)
	}
}

// TestAddCronTimesUnknownZoneKeepsParts (PH17): an unknown cron.timezone adds its sentence to what is already said of
// the row, never in its place - 30 February has no next run, on UTC as anywhere.
func TestAddCronTimesUnknownZoneKeepsParts(t *testing.T) {
	rows := []Row{{"kind": "job", "scheduler": "pg_cron", "job_name": "never", "schedule": "0 0 30 2 *"}}
	AddCronTimes(rows, mustUTC(t, "2027-06-01T00:00:00Z"), CronSettings{Timezone: "Mars/Olympus"})
	r := rows[0]
	if r["next_run"] != nil || r["prior_due"] != nil {
		t.Errorf("PH17 times: next %v, prior %v; want neither", r["next_run"], r["prior_due"])
	}
	want := "this job's next run is not within 5 years of the server's clock; cron.timezone \"Mars/Olympus\" is not known here: the times are UTC; missed runs are not judged"
	if note, _ := r["schedule_note"].(string); note != want {
		t.Errorf("PH17 the note %q, want %q", note, want)
	}
}
