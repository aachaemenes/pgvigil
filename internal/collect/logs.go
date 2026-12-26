package collect

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/platform"
)

// logsCollector reads the server log for slow statements, lock waits, deadlocks and failed
// logins. RDS and Aurora: the postgresql log exported to CloudWatch Logs (the instance's aws:
// block names the cluster or instance). Each run reads from the stored cursor minus an overlap
// (CloudWatch can deliver late), so a re-read event is dropped by the repository's event key.
type logsCollector struct{}

func init() { Register(logsCollector{}) }

const (
	logsOverlap   = 5 * time.Minute // re-read window behind the cursor
	logsFirstRead = time.Hour       // how far back the very first read goes
	logsMaxEvents = 20000           // per run; the rest is read on the next run
)

func (logsCollector) Name() string                   { return "logs" }
func (logsCollector) DefaultInterval() time.Duration { return time.Minute }
func (logsCollector) Applies(info platform.Info) (bool, string) {
	if info.Kind == platform.Aurora || info.Kind == platform.RDS {
		return true, ""
	}
	return false, "the log reader covers RDS and Aurora (CloudWatch Logs) so far"
}

func (logsCollector) Run(context.Context, *pgx.Conn, platform.Info) ([]Row, error) {
	return nil, fmt.Errorf("logs needs the instance config: %w", ErrSkip)
}

// Configured: the reader needs an aws: block naming the cluster, the instance or the log group.
func (logsCollector) Configured(in config.Instance) (bool, string) {
	if in.AWS == nil || in.AWS.PostgresLogGroup() == "" {
		return false, "no aws: block with cluster or db_instance in the config"
	}
	return true, ""
}

// cwEvent is one CloudWatch log event, the part the reader uses.
type cwEvent struct {
	Stream  string
	Time    time.Time
	Message string
}

// logFetcher reads events of a log group from a start time; the CloudWatch client in production,
// a recorded set in tests.
type logFetcher func(ctx context.Context, group string, from time.Time, limit int) ([]cwEvent, error)

// fetchers keeps one CloudWatch client per profile and region across runs.
var (
	fetchersMu sync.Mutex
	fetchers   = map[string]logFetcher{}
)

func fetcherFor(ctx context.Context, a config.AWS) (logFetcher, error) {
	k := a.Profile + "|" + a.Region
	fetchersMu.Lock()
	defer fetchersMu.Unlock()
	if f, ok := fetchers[k]; ok {
		return f, nil
	}
	f, err := newFetcher(ctx, a)
	if err == nil {
		fetchers[k] = f
	}
	return f, err
}

// loadAWS resolves the SDK configuration for an instance's AWS door: the region and profile of the
// aws: block over the SDK's usual chain (environment, shared config incl. an `aws login` session, a role).
func loadAWS(ctx context.Context, a config.AWS) (aws.Config, error) {
	opts := []func(*awsconfig.LoadOptions) error{}
	if a.Region != "" {
		opts = append(opts, awsconfig.WithRegion(a.Region))
	}
	if a.Profile != "" {
		opts = append(opts, awsconfig.WithSharedConfigProfile(a.Profile))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return aws.Config{}, fmt.Errorf("aws config: %w", err)
	}
	return cfg, nil
}

var newFetcher = func(ctx context.Context, a config.AWS) (logFetcher, error) {
	cfg, err := loadAWS(ctx, a)
	if err != nil {
		return nil, err
	}
	cl := cloudwatchlogs.NewFromConfig(cfg)
	return func(ctx context.Context, group string, from time.Time, limit int) ([]cwEvent, error) {
		var out []cwEvent
		p := cloudwatchlogs.NewFilterLogEventsPaginator(cl, &cloudwatchlogs.FilterLogEventsInput{
			LogGroupName: aws.String(group),
			StartTime:    aws.Int64(from.UnixMilli()),
		})
		for p.HasMorePages() && len(out) < limit {
			page, err := p.NextPage(ctx)
			if err != nil {
				return nil, fmt.Errorf("FilterLogEvents %s: %w", group, err)
			}
			for _, e := range page.Events {
				out = append(out, cwEvent{Stream: aws.ToString(e.LogStreamName), Time: time.UnixMilli(aws.ToInt64(e.Timestamp)), Message: aws.ToString(e.Message)})
			}
		}
		return out, nil
	}, nil
}

func (logsCollector) RunInstance(ctx context.Context, conn *pgx.Conn, _ platform.Info, in config.Instance, cursor CursorFunc) ([]Row, error) {
	if in.AWS == nil || in.AWS.PostgresLogGroup() == "" {
		return nil, fmt.Errorf("no aws: block with cluster or db_instance in the config: %w", ErrSkip)
	}
	group := in.AWS.PostgresLogGroup()
	source := "cloudwatch:" + group
	from, err := readFrom(ctx, cursor, source, time.Now())
	if err != nil {
		return nil, err
	}
	loc := time.UTC
	var tz string
	if err := conn.QueryRow(ctx, "SELECT current_setting('log_timezone')").Scan(&tz); err == nil {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	fetch, err := fetcherFor(ctx, *in.AWS)
	if err != nil {
		return nil, err
	}
	evs, err := fetch(ctx, group, from, logsMaxEvents)
	if err != nil {
		return nil, err
	}
	return logRows(evs, source, from, loc, len(evs) >= logsMaxEvents), nil
}

// logRows parses the events stream by stream (an entry's lines stay together) and returns
// the event rows plus one cursor row. The cursor is the earliest of the streams' latest events,
// so a stream that delivers behind the others is re-read from there (within the overlap). A full
// batch (the limit reached) puts the cursor one overlap past its last event: the next run then
// starts at that event instead of re-reading the same window for ever. Lines delivered later
// than the overlap behind the cursor are not read (a stated limit).
func logRows(evs []cwEvent, source string, from time.Time, loc *time.Location, full bool) []Row {
	byStream := map[string][]cwEvent{}
	latest := map[string]time.Time{}
	var last time.Time
	for _, e := range evs {
		byStream[e.Stream] = append(byStream[e.Stream], e)
		if e.Time.After(latest[e.Stream]) {
			latest[e.Stream] = e.Time
		}
		if e.Time.After(last) {
			last = e.Time
		}
	}
	readTo := from
	if full {
		readTo = last.Add(logsOverlap)
	} else {
		first := true
		for _, t := range latest {
			if first || t.Before(readTo) {
				readTo, first = t, false
			}
		}
		if readTo.Before(from) {
			readTo = from
		}
	}
	streams := make([]string, 0, len(byStream))
	for s := range byStream {
		streams = append(streams, s)
	}
	sort.Strings(streams)
	var rows []Row
	for _, s := range streams {
		list := byStream[s]
		sort.SliceStable(list, func(i, j int) bool { return list[i].Time.Before(list[j].Time) })
		var b strings.Builder
		for _, e := range list {
			b.WriteString(strings.TrimRight(e.Message, "\n"))
			b.WriteByte('\n')
		}
		parsed, _ := logparse.ParseIn(strings.NewReader(b.String()), loc)
		for _, p := range parsed {
			rows = append(rows, LogEventRow(p, source, s))
		}
	}
	rows = append(rows, logsFormRow())
	rows = append(rows, Row{"kind": "cursor", "source": source, "read_from": from.UTC(), "read_to": readTo.UTC()})
	return rows
}

// LogEventRow is the row both log readers make for one parsed event (logRows for CloudWatch, serverlogRows for the
// server's own files), so a reader of the stored events can be tested on the rows the collector makes: source is the
// reader's source, stream the CloudWatch stream or the log file's name. Its key hashes the kind, the stream and the
// entry's key; road_form carries the matcher's result to the text policy's store step (roadText) and is never imported.
// The statement and a detail that can quote one are as the server wrote them, their passwords too: ApplyTextPolicy masks
// them by the policy and gives the rows the repository's import is handed. No row goes to the store without it.
//
// The key is made over the entry's first line with the password mask applied ('duration: ... statement: ALTER ROLE ...
// PASSWORD ...', 'syntax error at or near "<the password>"'), so no stored key is a digest of a password; a line the mask
// leaves keeps the key it always had. The cost: two entries of one session in one printed second whose lines differ in
// what the mask took alone, the duration too the same, are one event.
func LogEventRow(p logparse.Event, source, stream string) Row {
	line := maskPasswordsWhole(p.Key)
	if m := maskLogText(p.Statement); m != p.Statement {
		line = maskQuotedWords(line, p.Statement, m)
	}
	detail := p.Detail
	if logparse.DetailIsMessage(p.Kind) {
		detail = maskText(detail)
	}
	r := Row{
		"kind": "event", "kind_of": string(p.Kind), "at": p.At.UTC(), "pid": p.PID, "client": p.Client,
		"usename": p.User, "datname": p.Database, "duration_ms": nilIfZero(p.DurationMS),
		"statement": nilIfEmpty(p.Statement), "detail": nilIfEmpty(detail),
		"source": source + ":" + stream, "event_key": logEventKey(string(p.Kind), stream, line),
		"level": nilIfEmpty(p.Level), "message": nilIfEmpty(maskText(p.Message)),
		"road_form": nilIfEmpty(p.Road),
	}
	// where the settings mask changes that line further, the key over it rides beside it (a key, never text):
	// applySettingsMask takes it under mask_settings on and drops it in every mode, and the road, which keys an event
	// over its stored columns under normalized and none, drops it first (roadText)
	m, _ := maskCoveredSettings(line)
	if settingsTouch(p.Statement) { // the line can quote the value of the statement below it (maskMessageWords)
		stmt := maskLogText(p.Statement)
		cut, _ := maskCoveredSettings(stmt)
		m = maskMessageWords(m, stmt, cut)
	}
	if m != line {
		r[logEventMaskedKey] = logEventKey(string(p.Kind), stream, m)
	}
	// the session span when it holds more than one '@', and a doubt about where the prefix ends: the session-columns
	// step (FailedLoginNames) reads and removes both before the text policy; neither is imported
	if p.Span != "" {
		r[rowSpan] = p.Span
	}
	if p.Doubt {
		r[rowDoubt] = true
	}
	return r
}

var (
	maskConnRE    = regexp.MustCompile(`(?i)` + pwPairREGo)
	maskURLRE     = regexp.MustCompile(`(?i)` + pwURLRE)
	maskURLHostRE = regexp.MustCompile(`(?i)` + pwURLHostTailRE)
	maskURLTailRE = regexp.MustCompile(`(?i)` + pwURLTailRE)
	maskURLUserRE = regexp.MustCompile(`(?i)` + pwURLUserTailRE)
	maskTSQLRE    = regexp.MustCompile(`(?i)` + pwTSQLRE)
	maskCmdLineRE = regexp.MustCompile(`(?i)` + pwCmdLineRE)
	maskVerbRE    = regexp.MustCompile(`(?i)` + pwVerbWord)
	maskRoleRE    = regexp.MustCompile(`(?i)` + pwRoleWord)
	// the key block's two rules read upper case alone, as the server's copy does (no 'i' flag there)
	pwKeyBlockRegexp     = regexp.MustCompile(pwKeyBlockRE)
	pwKeyBlockOpenRegexp = regexp.MustCompile(pwKeyBlockOpenRE)

	// a plan's two rules (maskPlanText): a password in a literal of its own, one the text ends inside of too, and a
	// connection pair up to its blank or to the quote that closes the text around it. A value whose quotes are doubled stands inside another literal (a condition on a
	// statement's text: note = 'ALTER ROLE r PASSWORD ''x'''): it is read first (group 3), to its own doubled close
	planPasswordRE    = regexp.MustCompile(`(?i)((PASSWORD|IDENTIFIED\s+BY)\s+)(?:(E''(?:[^'\\]|''''|\\+(?:''|[^']))+''|''(?:[^']|'''')+'')|'(?:[^']|'')*'|E'(?:[^'\\]|''|\\(?s:.))*'|\$[0-9]+)`)
	planPasswordCutRE = regexp.MustCompile(`(?i)((PASSWORD|IDENTIFIED\s+BY)\s+)(?:(E''(?:[^'\\]|''''|\\+(?:''|[^']))+(?:''|\z)|''(?:[^']|'''')+(?:''|\z))|E'(?:[^'\\]|''|\\(?s:.))*(?:'|\z)|'(?:[^']|'')*(?:'|\z)|\$[0-9]+)`)
	planConnRE        = regexp.MustCompile(`(?i)(password|passfile|sslkey|sslpassword|pwd)=(?:[^\s'"]|''|"")+`)
)

// maskText applies maskSQL's rules to text the collector reads (a log's, a check's cell), in maskSQL's order
// (maskPasswords), then the statements text cap.
func maskText(s string) string { return capStatement(maskPasswords(s)) }

// maskTextWhole is maskText with the token read on the whole text (maskPasswordsWhole, no word-holding bound), then
// the statements text cap: a text the Go collector alone writes, so no server copy's bound applies.
func maskTextWhole(s string) string { return capStatement(maskPasswordsWhole(s)) }

// maskPasswords is maskSQL's rules in Go, in maskSQL's order: the word rules on the token read within its bound
// (masktoken.go's maskWords, the twin of maskWordsSQL), then the pair, URL, T-SQL and key rules on the whole text.
func maskPasswords(s string) string { return maskPasswordRules(maskWords(s)) }

// maskPasswordsWhole is maskPasswords with the token read on the whole text (maskWordsWhole, no bound): a text the Go
// collector alone writes, where no server copy's bound applies.
func maskPasswordsWhole(s string) string { return maskPasswordRules(maskWordsWhole(s)) }

// maskPasswordRules is the pair and URL rules, then the T-SQL forms' and the key-taking calls' cut, then a client tool's
// command line's, then the private key block's two rules, after the token read, on the whole text.
func maskPasswordRules(s string) string {
	s = maskConnRE.ReplaceAllString(s, "${1}=<masked>")
	s = maskURLRE.ReplaceAllString(s, "${1}<masked>@")
	s = maskURLHostRE.ReplaceAllString(s, "${1}<masked>")
	s = maskURLTailRE.ReplaceAllString(s, "${1}<masked>")
	s = maskURLUserRE.ReplaceAllString(s, "${1}<masked>")
	s = maskTSQLRE.ReplaceAllString(s, "${1}${2}${3}${4}<masked>")
	s = maskCmdLineRE.ReplaceAllString(s, "${1}<masked>")
	s = pwKeyBlockRegexp.ReplaceAllString(s, "${1}<masked>${2}")
	s = pwKeyBlockOpenRegexp.ReplaceAllString(s, "${1}<masked>")
	return s
}

// maskLogText is the credential mask of a statement of the log under full: PostgreSQL's password rules on the whole text
// first, since they read a value to its end, then the mask that reads literals over what they leave.
func maskLogText(s string) string { return maskStored(maskPasswordsWhole(s)) }

// maskPlanText is the credential mask of a plan's own text and of the strings of its JSON form: the literal-aware mask
// between a plan's two rules. PostgreSQL's password rules cut a text from a value whose end they cannot tell, and a
// plan's filter on a column named password (Filter: (password = 'x'::text)) reads as one: the rest of the plan would go.
func maskPlanText(s string) string {
	s = maskStored(maskPlanPassword(planPasswordCutRE, s))
	s = maskPlanPassword(planPasswordRE, s)
	return planConnRE.ReplaceAllString(s, "${1}=<masked>")
}

// maskPlanPassword puts the mark in the place of each value re reads, in the value's own quotes: doubled ones stay
// doubled, so the literal around them still closes where it did.
func maskPlanPassword(re *regexp.Regexp, s string) string {
	return re.ReplaceAllStringFunc(s, func(m string) string {
		g := re.FindStringSubmatch(m)
		if g[3] != "" {
			return g[1] + "''" + masked + "''"
		}
		return g[1] + "'" + masked + "'"
	})
}

// maskQuotedWords is the server's message beside a statement the mask changed (raw, and stmt as it is stored): the
// message can quote any word of the statement ('syntax error at or near "<word>"', 'invalid input syntax for type
// integer: "<value>"'), the password too. A word it quotes stays where the stored statement shows it as a whole word, or
// where it is a plain name the statement never held (a constraint, an index) - not when the statement holds escapes,
// which the message can show decoded. A message whose quotes do not pair off, or stand side by side ('at or near
// ""x""'), quotes a word that holds one: everything from the first quote to the last is taken. A server whose messages
// are translated can quote with its language's own marks (« », “ ”, „ “): such a message is taken whole.
func maskQuotedWords(msg, raw, stmt string) string {
	if strings.ContainsAny(msg, "«»‹›“”„‘’‚「」『』") {
		return masked
	}
	first, last := strings.IndexByte(msg, '"'), strings.LastIndexByte(msg, '"')
	switch {
	case first < 0:
		return msg
	case first == last:
		return msg[:first+1] + masked
	case strings.Count(msg, `"`)%2 == 1 || strings.Contains(msg, `""`):
		return msg[:first+1] + masked + msg[last:]
	}
	raw = strings.ToLower(raw)
	stmt = strings.ToLower(strings.ReplaceAll(stmt, masked, " "))
	escapes := strings.Contains(raw, `\`) || strings.Contains(raw, "&'") || strings.Contains(raw, `&"`)
	parts := strings.Split(msg, `"`)
	for i := 1; i < len(parts); i += 2 {
		w := strings.ToLower(parts[i])
		if wholeWord(stmt, w) || (!escapes && plainNameRE.MatchString(w) && !strings.Contains(raw, w)) {
			continue
		}
		parts[i] = masked
	}
	return strings.Join(parts, `"`)
}

var plainNameRE = regexp.MustCompile(`^[a-z_][a-z0-9_$.]*$`)

// wholeWord: w stands in s with no identifier character beside it.
func wholeWord(s, w string) bool {
	if w == "" {
		return false
	}
	for at := 0; ; {
		k := strings.Index(s[at:], w)
		if k < 0 {
			return false
		}
		i, j := at+k, at+k+len(w)
		if (i == 0 || !identByte(s[i-1]) || !identByte(w[0])) && (j == len(s) || !identByte(s[j]) || !identByte(w[len(w)-1])) {
			return true
		}
		at = i + 1
	}
}

// maskLogEvent is that mask over a log event's own texts, each whole before it is cut to the size kept.
func maskLogEvent(r Row) {
	if _, ok := r["road_form"]; !ok {
		return // not a row of LogEventRow's
	}
	if s, ok := r["statement"].(string); ok {
		m := maskLogText(s)
		if m != s && r["kind_of"] != string(logparse.Deadlock) {
			for _, k := range []string{"message", "detail"} {
				if t, ok := r[k].(string); ok {
					r[k] = maskQuotedWords(t, s, m)
				}
			}
		}
		r["statement"] = capStatement(m)
	}
	if s, ok := r["detail"].(string); ok {
		if r["kind_of"] == string(logparse.Deadlock) {
			s = maskDeadlock(s, maskLogText)
		} else {
			s = maskLogText(s)
		}
		r["detail"] = capStatement(s)
	}
}

// capLog is a log event's text cut to the size kept, another row's as it is.
func capLog(r Row, s string) string {
	if _, ok := r["road_form"]; ok {
		return capStatement(s)
	}
	return s
}

func capStatement(s string) string {
	if len(s) > statementsTextMax {
		s = strings.ToValidUTF8(s[:statementsTextMax], "")
	}
	return s
}

func nilIfZero(f float64) any {
	if f == 0 {
		return nil
	}
	return f
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
