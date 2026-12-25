package web

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/actions"
)

// TestExplainAnalyzeDetailMasked: a failed EXPLAIN ANALYZE whose server message quotes the statement's literal - beside
// a statement the credential mask changes - keeps no password in its audit row's detail nor in serve's log line, the two
// from one call (explainAudited), the quoted word masked and the message's own words kept; a statement and a message
// with no password keep the detail as the server gave it. Red before the detail took the mask: the row and the line kept the message whole.
func TestExplainAnalyzeDetailMasked(t *testing.T) {
	at := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)
	cases := []struct{ name, stmt, detail, want string }{
		{"a pair in the statement, the server's message quoting it",
			`SELECT n::int FROM (SELECT 'host=h password=Ex41dt' AS n) s`,
			`invalid input syntax for type integer: "host=h password=Ex41dt" (SQLSTATE 22P02)`, `invalid input syntax for type integer: "<masked>" (SQLSTATE 22P02)`},
		{"a URL in the statement, the message quoting it", `SELECT 'postgresql://u:Ex41du@h/db'::int`,
			`invalid input syntax for type integer: "postgresql://u:Ex41du@h/db" (SQLSTATE 22P02)`, `invalid input syntax for type integer: "<masked>" (SQLSTATE 22P02)`},
		{"a guard: no pick word in the statement or the message", `SELECT 'abc'::int`,
			`invalid input syntax for type integer: "abc" (SQLSTATE 22P02)`, `invalid input syntax for type integer: "abc" (SQLSTATE 22P02)`},
	}
	for _, c := range cases {
		req := actions.ExplainRequest{InstanceID: 1, Instance: "i41", Datname: "app", Statement: c.stmt, Reason: "r", User: "u", Client: "10.0.0.7"}
		res := actions.Result{Outcome: actions.Failed, Detail: c.detail}
		row, logged := explainAudited(at, req, res, "full", false)
		var buf bytes.Buffer
		logExplainAnalyze(slog.New(slog.NewTextHandler(&buf, nil)), "i41", "app", "u", logged)
		line := buf.String()
		if row.Detail != c.want {
			t.Errorf("AUDITDETAIL %s: red - the audit row's detail is %q, want %q", c.name, row.Detail, c.want)
		}
		if !strings.Contains(line, "detail="+quoteIfNeeded(c.want)) {
			t.Errorf("AUDITDETAIL %s: red - serve's log line prints %q, want the detail %q", c.name, strings.TrimSpace(line), c.want)
		}
		if strings.Contains(row.Detail+line+row.Statement, "Ex41d") {
			t.Errorf("AUDITDETAIL %s: red - the row or the line keeps the password: %q | %q | %q", c.name, row.Detail, row.Statement, strings.TrimSpace(line))
		}
		if res.Detail != c.detail {
			t.Errorf("AUDITDETAIL %s: red - the result the reply reads was changed to %q", c.name, res.Detail)
		}
	}
}

// TestExplainDetailMasked: the on-demand EXPLAIN's (no ANALYZE) log line - serve's 'plans: explain' as it is PRINTED -
// keeps no password when the server's message quotes the statement's literal (the parser coerces it while planning:
// 'invalid input syntax for type integer: "host=h password=..."'): the error is masked as the EXPLAIN ANALYZE line's
// detail is (collect.AuditDetail), the message's own words kept; a statement and a message with no password keep the
// message, and a plan made prints no error. Red before the line took the mask: it
// printed the server's message whole.
func TestExplainDetailMasked(t *testing.T) {
	cases := []struct {
		name, stmt string
		err        error
		want       string
	}{
		{"the gate answer's statement: a pair coerced while planning", `SELECT * FROM t WHERE note = 'host=h password=Ex42pa'::int`,
			errors.New(`invalid input syntax for type integer: "host=h password=Ex42pa" (SQLSTATE 22P02)`),
			"err=" + quoteIfNeeded(`invalid input syntax for type integer: "<masked>" (SQLSTATE 22P02)`)},
		{"a URL coerced while planning", `SELECT 'postgresql://u:Ex42pu@h/db'::int`,
			errors.New(`invalid input syntax for type integer: "postgresql://u:Ex42pu@h/db" (SQLSTATE 22P02)`),
			"err=" + quoteIfNeeded(`invalid input syntax for type integer: "<masked>" (SQLSTATE 22P02)`)},
		{"a pick word in the message alone (a value joined from two literals)", `SELECT ('host=h pass' || 'word=Ex42pj')::int`,
			errors.New(`invalid input syntax for type integer: "host=h password=Ex42pj" (SQLSTATE 22P02)`),
			"err=" + quoteIfNeeded(`invalid input syntax for type integer: "host=h password=<masked> (SQLSTATE 22P02)`)},
		{"a guard: no pick word in the statement or the message", `SELECT 'abc'::int`,
			errors.New(`invalid input syntax for type integer: "abc" (SQLSTATE 22P02)`),
			"err=" + quoteIfNeeded(`invalid input syntax for type integer: "abc" (SQLSTATE 22P02)`)},
		{"a guard: the plan was made, no error", `SELECT 1`, nil, "err=<nil>"},
	}
	for _, c := range cases {
		var buf bytes.Buffer
		logExplain(slog.New(slog.NewTextHandler(&buf, nil)), "i42", "app", "u", c.stmt, "full", false, c.err)
		line := strings.TrimSpace(buf.String())
		if !strings.Contains(line, `msg="plans: explain" `) || !strings.HasSuffix(line, " "+c.want) {
			t.Errorf("EXPLAINLINE %s: red - serve's log line prints %q, want it to end %q", c.name, line, c.want)
		}
		if strings.Contains(line, "Ex42p") {
			t.Errorf("EXPLAINLINE %s: red - the printed line keeps the password: %q", c.name, line)
		}
	}
}

// quoteIfNeeded is a value as slog's text handler prints it: quoted when it holds a blank, a quote or an '='.
func quoteIfNeeded(s string) string {
	if strings.ContainsAny(s, " \"=") {
		var b bytes.Buffer
		slog.New(slog.NewTextHandler(&b, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey || a.Key == slog.LevelKey || a.Key == slog.MessageKey {
				return slog.Attr{}
			}
			return a
		}})).Info("", "v", s)
		return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(b.String()), "v="))
	}
	return s
}

// TestExplainDetailUnderThePolicies: the server's message quotes a covered setting's value (mask_settings on) or a plain
// literal (query_text normalized and none): the audit row and serve's log line keep neither, and a message that quotes
// nothing of the statement stays. Red before the detail followed the policy and the settings mask.
func TestExplainDetailUnderThePolicies(t *testing.T) {
	const said = `invalid input syntax for type integer: "Ex43v" (SQLSTATE 22P02)`
	for _, c := range []struct {
		name, stmt, mode string
		settings, gone   bool
	}{
		{"a covered setting's value", `SELECT set_config('app.api_token', 'Ex43v', false)::int`, "full", true, true},
		{"the same, mask_settings off", `SELECT set_config('app.api_token', 'Ex43v', false)::int`, "full", false, false},
		{"a literal under normalized", `SELECT 'Ex43v'::int`, "normalized", true, true},
		{"a literal under none", `SELECT 'Ex43v'::int`, "none", true, true},
		{"a literal under full", `SELECT 'Ex43v'::int`, "full", true, false},
	} {
		row, logged := explainAudited(time.Now(), actions.ExplainRequest{Statement: c.stmt}, actions.Result{Outcome: actions.Failed, Detail: said}, c.mode, c.settings)
		var buf bytes.Buffer
		logExplain(slog.New(slog.NewTextHandler(&buf, nil)), "i43", "app", "u", c.stmt, c.mode, c.settings, errors.New(said))
		for what, s := range map[string]string{"the audit row": row.Detail, "the EXPLAIN ANALYZE line": logged.Detail, "the EXPLAIN line": buf.String()} {
			if strings.Contains(s, "Ex43v") == c.gone || !strings.Contains(s, "invalid input syntax for type integer") {
				t.Errorf("AUDITPOLICY %s: red - %s is %q; the value gone: want %v", c.name, what, s, c.gone)
			}
		}
	}
}
