package collect

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/jobmask"
	"github.com/aachaemenes/pgvigil/internal/platform"
)

// jobsCollector is the Agent Jobs page of Postgres: pg_cron's job table and its
// run history, and pgAgent's jobs and log where that is installed instead. It
// applies only where one of them exists in the connected database; OS cron is
// invisible to SQL and stays out of scope. Every minute, so a failed run shows
// within the minute; run rows are stored once by (jobid, runid) and the import
// skips the ones already there.
type jobsCollector struct{}

func init() { Register(jobsCollector{}) }

func (jobsCollector) Name() string                   { return "jobs" }
func (jobsCollector) DefaultInterval() time.Duration { return time.Minute }
func (jobsCollector) Applies(info platform.Info) (bool, string) {
	if !info.HasPgCron && !info.HasPgAgent {
		return false, "neither pg_cron nor pgAgent is installed in the connected database (pg_cron lives in cron.database_name, usually postgres)"
	}
	return true, ""
}

// pg_cron: cron.job (jobname from 1.3) and cron.job_run_details (1.4+); the
// last day of runs, so a run that started over an hour ago and then ends is
// still read once more and closed; the import de-duplicates.
// pg_cron's row-level security shows a non-superuser only its own jobs: the
// monitoring login needs bypassrls or superuser-equivalent rights to see all.
// A job's command, a run's command and its return_message take the password mask statements and activity get (maskSQL)
// at the server, in every query_text mode, before MaskJobText and the job text policy.

// jobTextMax is the bound on a job's own text that holds a password word (maskSQLBound): a job's command is one row a
// job, kept with its versions and made into its script, so it is read longer than a statement's 2,048 characters. A
// run's command keeps the statements' bound: a day of runs is many rows of the same text.
const jobTextMax = 16384

// jobTextSQL is maskSQL with a job text's bound.
func jobTextSQL(expr string) string { return maskSQLBound(expr, jobTextMax) }

// cronJobsSQLFor and cronRunsSQLFor are pg_cron's two reads with their text columns made by textCol: the password mask,
// or notReadSQL for its fallback (maskfallback.go) - there a run's message is the constant too (it can quote the
// command's words), and no text is fetched.
func cronJobsSQLFor(textCol func(string) string) string {
	return `
SELECT 'job' AS kind, 'pg_cron' AS scheduler, j.jobid::bigint AS job_id, %s AS job_name, j.schedule, ` + textCol("j.command") + ` AS command,
       j.database::text AS datname, j.username::text AS run_as, j.active, j.nodename, j.nodeport
  FROM cron.job j`
}

func cronRunsSQLFor(textCol func(string) string) string {
	msg := cronMessageSQL("r.command", "r.return_message")
	if textCol("") == notReadSQL("") {
		msg = notReadSQL("r.return_message")
	}
	return `
SELECT 'run' AS kind, 'pg_cron' AS scheduler, r.jobid::bigint AS job_id, r.runid::bigint AS run_id, r.job_pid,
       r.database::text AS datname, r.username::text AS run_as, ` + textCol("r.command") + ` AS command, r.status,
       ` + msg + ` AS return_message,
       r.start_time, r.end_time, extract(epoch FROM r.end_time - r.start_time) AS duration_secs
  FROM cron.job_run_details r
 WHERE r.start_time > now() - interval '1 day' OR r.end_time IS NULL`
}

// cronMessageWordRE is a pg_cron command the password pass picks: the pass's own words, read from the one list
// (pwPickWords in stored_pwpass.go) and never copied here, so a command whose password the mask can change is always one
// of them, and a word added to the pick reaches the run's message with it. The stored rewrite reads it too.
var cronMessageWordRE = pwPickWordsSQL

// regexEscape is r as the server's regular expression escape for one character by its code: a backslash (0x5c), 'u'
// and four hexadecimal digits.
func regexEscape(r rune) string { return fmt.Sprintf("%cu%04x", 0x5c, r) }

// cronMessageSQL is a run's return_message in SQL, given its command's and its message's expressions: '<masked>' whole
// beside a command that holds one of the password mask's words (cronMessageWordRE), since the server's message can quote
// any word of the command - a refused command's 'syntax error at or near "<word>"', a cast's 'invalid input syntax for
// type integer: "<value>"' - and the masked message beside any other.
func cronMessageSQL(cmd, msg string) string {
	return `(CASE WHEN ` + msg + ` IS NOT NULL AND ` + cmd + ` ~* ` + sqlLit(cronMessageWordRE) + ` THEN '<masked>' ELSE ` + maskSQL(msg) + ` END)`
}

// pgagentOutputSQL is a pgAgent step's output in SQL, given its step's kind and code: an SQL step's as a pg_cron run's
// message is (the output is the server's own message), a batch step's masked by its own words alone.
func pgagentOutputSQL(kind, code, out string) string {
	return `(CASE WHEN ` + out + ` IS NOT NULL AND ` + kind + ` = 's' AND ` + code + ` ~* ` + sqlLit(pwPickWordsSQL) + ` THEN '<masked>' ELSE ` + jobTextSQL(out) + ` END)`
}

// pgagentStepCodeSQL is an SQL step's code where it may set a setting (rowStepCode): the settings mask decides, in Go, and
// the code goes no further.
const pgagentStepCodeSQL = `CASE WHEN st.jstkind = 's' AND (strpos(lower(st.jstcode), 'set') > 0 OR strpos(lower(st.jstcode), 'u&') > 0) THEN st.jstcode END AS ` + rowStepCode

const pgagentJobsSQL = `
SELECT 'job' AS kind, 'pgagent' AS scheduler, j.jobid::bigint AS job_id, j.jobname AS job_name,
       NULL::text AS schedule, NULL::text AS command, NULL::text AS datname, NULL::text AS run_as,
       j.jobenabled AS active, j.jobhostagent AS nodename, NULL::int AS nodeport,
       j.jobnextrun AS next_run, j.joblastrun AS last_run,
       -- the definition whose versions are kept (task 110): the job, each schedule and each step; a step's code
       -- and connection string masked as a statement's text is
       jsonb_build_object('name', j.jobname, 'enabled', j.jobenabled, 'description', nullif(j.jobdesc, ''),
         'host agent', nullif(j.jobhostagent, ''),
         'schedules', coalesce((SELECT jsonb_object_agg(sc.jscname || ' #' || sc.jscid, jsonb_build_object(
             'enabled', sc.jscenabled, 'start', to_char(sc.jscstart AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || ' UTC',
             'end', to_char(sc.jscend AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || ' UTC',
             'minutes', pgvigil_bits(sc.jscminutes, 0), 'hours', pgvigil_bits(sc.jschours, 0),
             'weekdays', pgvigil_bits(sc.jscweekdays, 1), 'month days', regexp_replace(pgvigil_bits(sc.jscmonthdays, 1), '(^|,)32$', '\1last'),
             'months', pgvigil_bits(sc.jscmonths, 1)))
           FROM pgagent.pga_schedule sc WHERE sc.jscjobid = j.jobid), '{}'::jsonb),
         'steps', coalesce((SELECT jsonb_object_agg(st.jstname || ' #' || st.jstid, jsonb_build_object(
             'enabled', st.jstenabled, 'kind', CASE st.jstkind WHEN 's' THEN 'SQL' WHEN 'b' THEN 'batch' ELSE st.jstkind::text END,
             'database', nullif(st.jstdbname, ''), 'connection', nullif(%[1]s, ''),
             'on error', CASE st.jstonerror WHEN 'f' THEN 'fail' WHEN 's' THEN 'succeed' WHEN 'i' THEN 'ignore' ELSE st.jstonerror::text END,
             'command', %[2]s))
           FROM pgagent.pga_jobstep st WHERE st.jstjobid = j.jobid), '{}'::jsonb)) AS definition
  FROM pgagent.pga_job j`

// MaskJobText is a job's text with every password it carries replaced by <masked>: MaskCredentials first (textpolicy.go,
// task 415: the one literal-aware mask of every stored text - a value in doubled quotes inside a literal is one value,
// a named argument's '=>'), then jobmask.Stored (S16 / S16b: widen, then the job rules of package jobmask, CREATE /
// ALTER ROLE ... PASSWORD among them; the function 0272's re-mask of stored rows uses). Neither order of the two masks
// alone hides what each hides alone (TestMaskJobTextComposed, J16 JOBMASK LEAK): MaskCredentials masks only the start
// of some Red Gate values (a doubled value's N and opening quotes read as an empty literal, a bracketed value cut at
// its space or comma), and jobmask.Text then reads its mark as a value already masked and keeps the key after it
// (j16d5's mssqljobmask rg2 / rg3 / rg6); jobmask.Text first reads 'p_password =>' as 'p_password =' and masks only
// the '>', and MaskCredentials then keeps the key as already masked. MaskCredentials now reads a doubled value with an
// escaped quote and a bracketed value whole (innerValue); a doubled value with an N before it (rg2's) is still read
// as the N alone, and Stored's widen drops its rest before the job rules run. widen only ever
// drops text, and it can drop more than a value's rest in three branches, each when the character after the mark is
// neither a quote nor in its markEnds (a letter, '.', '|', '=', '-', '?', ':'): after '<masked>' its restQ1 drops up to
// the next doubled quote or the text's end, after a mark in doubled quotes its restQ2 up to the next four quotes or the end, and
// after a bare mark restQ1 again (a lone quote before the closing pair stops the match: nothing is dropped) -
// over-masking, never a key (a j17 row for package jobmask).
func MaskJobText(s string) string { return jobmask.Stored(MaskCredentials(s)) }

// maskTree masks every string of a decoded jsonb value (a job's definition) in place.
func maskTree(v any) any {
	switch x := v.(type) {
	case string:
		return MaskJobText(x)
	case map[string]any:
		for k, e := range x {
			x[k] = maskTree(e)
		}
	case []any:
		for i, e := range x {
			x[i] = maskTree(e)
		}
	}
	return v
}

// pgagentCodeSQL is a pgAgent step's code in SQL: an SQL step's through the password mask, a batch step's through the
// two rules that end where the value ends (a password in a literal of its own, a connection pair up to its closing quote
// or, unquoted, its blank: of the pair's forms the server takes the longest). A
// batch step is a script of lines, and the mask's command line rule cuts a text from sqlcmd's -P to its end;
// MaskJobText reads the switch's own value after it.
func pgagentCodeSQL(kind, code string) string {
	return `CASE WHEN ` + kind + ` = 'b' THEN regexp_replace(regexp_replace(` + code +
		`, ` + sqlLit(`((PASSWORD|IDENTIFIED\s+BY)\s+)('(?:[^']|'')*'|E'(?:[^']|'')*'|\$[0-9]+)`) + `, ` + sqlLit(`\1'<masked>'`) + `, 'gi')` +
		`, ` + sqlLit(`(`+pwPairNames+`)=(''[^']*''|'(?:[^'\\]|\\.)*'|"[^"]*"|\S+)`) + `, ` + sqlLit(`\1=<masked>`) + `, 'gi')` +
		` ELSE ` + jobTextSQL(code) + ` END`
}

// pgagentBits is the positions of the true elements of a pgAgent schedule array, from base, as text (” = all
// false: pgAgent reads an all-false array as "any").
func pgagentBits(s string) string {
	return bitsRE.ReplaceAllStringFunc(s, func(m string) string {
		parts := bitsRE.FindStringSubmatch(m)
		return "(SELECT coalesce(string_agg((i - 1 + " + parts[2] + ")::text, ',' ORDER BY i), 'any') FROM unnest(" + parts[1] + ") WITH ORDINALITY u(b, i) WHERE b)"
	})
}

var bitsRE = regexp.MustCompile(`pgvigil_bits\(([a-z.]+), ([01])\)`)

// pgAgent's runs with the step that ended the run: a failed run's first failed step (its result and output), else
// the last step that ran.
const pgagentRunsSQL = `
SELECT 'run' AS kind, 'pgagent' AS scheduler, l.jlgjobid::bigint AS job_id, l.jlgid::bigint AS run_id, NULL::int AS job_pid,
       NULL::text AS datname, NULL::text AS run_as, NULL::text AS command,
       CASE l.jlgstatus WHEN 's' THEN 'succeeded' WHEN 'f' THEN 'failed' WHEN 'i' THEN 'internal error'
                        WHEN 'd' THEN 'aborted' WHEN 'r' THEN 'running' ELSE l.jlgstatus END AS status,
       left(fs.jsloutput, 4000) AS return_message, fs.jstname AS failed_step, fs.jslresult AS step_result, l.jlgstart AS start_time,
       CASE WHEN l.jlgstatus = 'r' THEN NULL ELSE l.jlgstart + l.jlgduration END AS end_time,
       extract(epoch FROM l.jlgduration) AS duration_secs, fs.` + rowStepCode + `
  FROM pgagent.pga_joblog l
  LEFT JOIN LATERAL (SELECT st.jstname, sl.jslresult, %s AS jsloutput, ` + pgagentStepCodeSQL + `
                       FROM pgagent.pga_jobsteplog sl
                       LEFT JOIN pgagent.pga_jobstep st ON st.jstid = sl.jsljstid
                      WHERE sl.jsljlgid = l.jlgid
                      ORDER BY (sl.jslstatus IN ('f', 'i')) DESC, sl.jslstart DESC LIMIT 1) fs
         ON l.jlgstatus IN ('f', 'i', 'd')
 WHERE l.jlgstart > now() - interval '1 day' OR l.jlgstatus = 'r'`

func (jobsCollector) Run(ctx context.Context, conn *pgx.Conn, info platform.Info) ([]Row, error) {
	out := []Row{}
	// the texts through the password mask; on its time-out or regular-expression error a read is made once more with the
	// text '<masked: not read>' (maskfallback.go)
	run := func(label, sql, notRead string) error {
		r, err := readMasked(ctx, conn, label, sql, notRead)
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		out = append(out, r...)
		return nil
	}
	if info.HasPgCron {
		cols, err := viewColumns(ctx, conn, "cron.job")
		if err != nil {
			return nil, err
		}
		jobName := col(cols, "j", "jobname", "text")
		if err := run("cron.job", fmt.Sprintf(cronJobsSQLFor(jobTextSQL), jobName), fmt.Sprintf(cronJobsSQLFor(notReadSQL), jobName)); err != nil {
			return nil, err
		}
		if err := run("cron.job_run_details", cronRunsSQLFor(maskSQL), cronRunsSQLFor(notReadSQL)); err != nil {
			return nil, err
		}
		cs := ReadCronSettings(ctx, conn) // the server's clock rides in cs.Now: the runs' start_time is on it
		AddCronTimes(out, cs.Now, cs)
	}
	defer func() {
		for _, r := range out {
			for _, k := range []string{"command", "return_message"} {
				if t, ok := r[k].(string); ok {
					r[k] = MaskJobText(t)
				}
			}
			if d, ok := r["definition"]; ok {
				r["definition"] = maskTree(d)
			}
			// the job's script, from the masked row
			if r["kind"] == "job" {
				r["script"], r["script_format"] = jobScript(r, "full"), JobScriptFormat
			}
		}
	}()
	if info.HasPgAgent {
		if err := run("pgagent.pga_job", pgagentBits(fmt.Sprintf(pgagentJobsSQL, jobTextSQL("st.jstconnstr"), pgagentCodeSQL("st.jstkind", "st.jstcode"))),
			pgagentBits(fmt.Sprintf(pgagentJobsSQL, notReadSQL("st.jstconnstr"), notReadSQL("st.jstcode")))); err != nil {
			return nil, err
		}
		if err := run("pgagent.pga_joblog", fmt.Sprintf(pgagentRunsSQL, pgagentOutputSQL("st.jstkind", "st.jstcode", "sl.jsloutput")), fmt.Sprintf(pgagentRunsSQL, notReadSQL("sl.jsloutput"))); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// The job as one script (task 154; what DBA Dash keeps as a job's DDL): every job row carries 'script', the
// statements that make the job again, built from the row as it leaves the collector (so a password is <masked> in
// the script too). The repository stores it with every version of the job, and two versions compare as text.
//   pg_cron   one cron.schedule_in_database call, a named argument per line (a job without a name: cron.schedule,
//             which takes the schedule and the command only; its database, user and state follow as a comment)
//   pgAgent   the DO block pgAdmin writes for a job: the job, then an INSERT per step and per schedule, the
//             schedule's minutes, hours, weekdays, month days and months as pgAgent's boolean arrays

// JobScriptFormat numbers the way jobScript writes a script: a change to the builder takes the next number, so the
// repository rewrites the newest version's script in place instead of storing a version of every job (0094).
const JobScriptFormat = 1

// sqlLit is a text as a PostgreSQL string literal that reads the same with standard_conforming_strings on or off: a
// text with a backslash is written E'...' with each doubled. With the setting off a server reads a backslash inside a
// plain '...' literal as an escape ('\s' as 's'), so a pattern of the password mask sent that way would match otherwise.
func sqlLit(s string) string {
	if strings.Contains(s, `\`) {
		return "E'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// dollarQuoted is a text between dollar quotes whose tag the text does not hold.
func dollarQuoted(s, tag string) string {
	t := "$" + tag + "$"
	// a text that holds the tag, or ends in it without its last '$' (that end and the closing tag would make one)
	for i := 1; strings.Contains(s, t) || strings.HasSuffix(s, t[:len(t)-1]); i++ {
		t = fmt.Sprintf("$%s%d$", tag, i)
	}
	return t + s + t
}

func textOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// cronScript is a pg_cron job row as its script; under a setting that cuts the command (applyJobTextPolicy) its words
// stand before the call and a command not stored is NULL.
func cronScript(r Row, mode string) string {
	var b strings.Builder
	name, words := textOf(r["job_name"]), JobCommandWords(mode, true, r["command"])
	cmd := dollarQuoted(textOf(r["command"]), "cmd")
	if words != "" && r["command"] == nil {
		cmd = "NULL"
	}
	active := "true"
	if a, ok := r["active"].(bool); ok && !a {
		active = "false"
	}
	if name == "" {
		fmt.Fprintf(&b, "-- pg_cron job %v (no name)\n", r["job_id"])
		b.WriteString(words + "SELECT cron.schedule(\n    schedule => " + sqlLit(textOf(r["schedule"])) + ",\n    command  => " + cmd + ");\n")
		b.WriteString("-- as read: database " + sqlLit(textOf(r["datname"])) + ", username " + sqlLit(textOf(r["run_as"])) + ", active " + active + "\n")
		return b.String()
	}
	b.WriteString("-- pg_cron job: " + strings.NewReplacer("\r", " ", "\n", " ").Replace(name) + "\n")
	b.WriteString(words + "SELECT cron.schedule_in_database(\n")
	b.WriteString("    job_name => " + sqlLit(name) + ",\n")
	b.WriteString("    schedule => " + sqlLit(textOf(r["schedule"])) + ",\n")
	b.WriteString("    command  => " + cmd + ",\n")
	b.WriteString("    database => " + sqlLit(textOf(r["datname"])) + ",\n")
	b.WriteString("    username => " + sqlLit(textOf(r["run_as"])) + ",\n")
	b.WriteString("    active   => " + active + ");\n")
	return b.String()
}

// keyed is one named part of a pgAgent definition: the key is "<name> #<id>".
type keyed struct {
	name string
	id   int
	v    map[string]any
}

// partsOf is the steps or the schedules of a pgAgent definition in the order of their ids.
func partsOf(v any) []keyed {
	m, _ := v.(map[string]any)
	out := make([]keyed, 0, len(m))
	for k, e := range m {
		p := keyed{name: k}
		if i := strings.LastIndex(k, " #"); i >= 0 {
			p.name = k[:i]
			p.id, _ = strconv.Atoi(k[i+2:])
		}
		p.v, _ = e.(map[string]any)
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].id != out[j].id {
			return out[i].id < out[j].id
		}
		return out[i].name < out[j].name
	})
	return out
}

// bitsArray is pgAgent's boolean array of n elements from the positions the collector read ("0,30", "any" = none
// set; base = the position of the first element; "last" = the 32nd month day).
func bitsArray(v any, n, base int) string {
	set := make([]bool, n)
	for _, p := range strings.Split(textOf(v), ",") {
		p = strings.TrimSpace(p)
		i := -1
		if p == "last" {
			i = n - 1
		} else if x, err := strconv.Atoi(p); err == nil {
			i = x - base
		}
		if i >= 0 && i < n {
			set[i] = true
		}
	}
	var b strings.Builder
	b.WriteString("'{")
	for i, s := range set {
		if i > 0 {
			b.WriteByte(',')
		}
		if s {
			b.WriteByte('t')
		} else {
			b.WriteByte('f')
		}
	}
	b.WriteString("}'::boolean[]")
	return b.String()
}

// agentJobScript is a pgAgent job's definition as its script.
func agentJobScript(def map[string]any, mode string) string {
	var b strings.Builder
	yes := func(v any) string {
		if x, ok := v.(bool); ok && !x {
			return "false"
		}
		return "true"
	}
	// a time the collector wrote as 'YYYY-MM-DD HH24:MI:SS UTC', NULL where the definition has none
	ts := func(v any) string {
		if s := textOf(v); s != "" {
			return sqlLit(s) + "::timestamptz"
		}
		return "NULL"
	}
	b.WriteString("-- pgAgent job: " + strings.NewReplacer("\r", " ", "\n", " ").Replace(textOf(def["name"])) + "\n")
	head := b.String()
	b.Reset()
	b.WriteString("\nDECLARE\n    jid integer;\nBEGIN\n")
	b.WriteString("INSERT INTO pgagent.pga_job (jobjclid, jobname, jobdesc, jobhostagent, jobenabled)\nVALUES (\n")
	b.WriteString("    1,\n    " + sqlLit(textOf(def["name"])) + ",\n    " + sqlLit(textOf(def["description"])) + ",\n    " +
		sqlLit(textOf(def["host agent"])) + ",\n    " + yes(def["enabled"]) + ")\nRETURNING jobid INTO jid;\n")
	for _, st := range partsOf(def["steps"]) {
		kind := map[string]string{"SQL": "s", "batch": "b"}[textOf(st.v["kind"])]
		if kind == "" {
			kind = textOf(st.v["kind"])
		}
		onerr := map[string]string{"fail": "f", "succeed": "s", "ignore": "i"}[textOf(st.v["on error"])]
		if onerr == "" {
			onerr = textOf(st.v["on error"])
		}
		// a step's command the setting cuts (applyJobTextPolicy): its words before the step, NULL for one not stored
		words, code := JobCommandWords(mode, kind == "s", st.v["command"]), dollarQuoted(textOf(st.v["command"]), "code")
		if words != "" && st.v["command"] == nil {
			code = "NULL"
		}
		b.WriteString("\n-- step: " + strings.NewReplacer("\r", " ", "\n", " ").Replace(st.name) + "\n" + words)
		b.WriteString("INSERT INTO pgagent.pga_jobstep (jstjobid, jstname, jstenabled, jstkind, jstdbname, jstconnstr, jstonerror, jstcode)\nVALUES (\n")
		b.WriteString("    jid,\n    " + sqlLit(st.name) + ",\n    " + yes(st.v["enabled"]) + ",\n    " + sqlLit(kind) + ",\n    " +
			sqlLit(textOf(st.v["database"])) + ",\n    " + sqlLit(textOf(st.v["connection"])) + ",\n    " + sqlLit(onerr) + ",\n    " +
			code + ");\n")
	}
	for _, sc := range partsOf(def["schedules"]) {
		b.WriteString("\n-- schedule: " + strings.NewReplacer("\r", " ", "\n", " ").Replace(sc.name) + "\n")
		b.WriteString("INSERT INTO pgagent.pga_schedule (jscjobid, jscname, jscenabled, jscstart, jscend, jscminutes, jschours, jscweekdays, jscmonthdays, jscmonths)\nVALUES (\n")
		b.WriteString("    jid,\n    " + sqlLit(sc.name) + ",\n    " + yes(sc.v["enabled"]) + ",\n    " + ts(sc.v["start"]) + ",\n    " + ts(sc.v["end"]) + ",\n")
		b.WriteString("    " + bitsArray(sc.v["minutes"], 60, 0) + ",\n    " + bitsArray(sc.v["hours"], 24, 0) + ",\n    " +
			bitsArray(sc.v["weekdays"], 7, 1) + ",\n    " + bitsArray(sc.v["month days"], 32, 1) + ",\n    " + bitsArray(sc.v["months"], 12, 1) + ");\n")
	}
	b.WriteString("END\n")
	// the block's own quote, never one its text holds (a step that carries a script copied from this page)
	return head + "DO " + dollarQuoted(b.String(), "pgagent") + ";\n"
}

// jobScript is the script of one job row (kind 'job'), by its scheduler.
func jobScript(r Row, mode string) string {
	if textOf(r["scheduler"]) == "pgagent" {
		def, _ := r["definition"].(map[string]any)
		return agentJobScript(def, mode)
	}
	return cronScript(r, mode)
}
