package collect

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// TestPasswordPassKeepsLongTextsWithNoValue (PGVIGIL_REPO_DSN): the upgrade's password pass over a stored plan and a
// stored definition of 3,000 characters that name a password_hash column and hold no password - each comes through
// unchanged (its plan text, query and plan, the definition and its hashes), and the pass changes 0 rows. The bound on a
// word-holding text is the statement read's; no value is in these texts, so nothing in them is the pass's to change.
func TestPasswordPassKeepsLongTextsWithNoValue(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "pwpass-long")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	long := func(head, unit, tail string) string {
		var b strings.Builder
		b.WriteString(head)
		for k := 1; b.Len() < 3000-len(tail); k++ {
			fmt.Fprintf(&b, unit, k)
		}
		return b.String() + tail
	}
	query := long("SELECT id, name, password_hash FROM public.users WHERE id > 0", " AND c%d > 1", ";")
	planText := long("Seq Scan on public.users  (cost=0.00..35.50 rows=10 width=68)\n  Output: id, name, password_hash\n  Filter: ((id > 0)", " AND (c%d > 1)", ")")
	plan := `{"Plan": {"Node Type": "Seq Scan", "Relation Name": "users", "Output": ["id", "name", "password_hash"], "Filter": ` +
		fmt.Sprintf("%q", planText[strings.Index(planText, "Filter: ")+8:]) + `}, "Query Text": ` + fmt.Sprintf("%q", query) + `}`
	def := long("CREATE TABLE public.users (id integer NOT NULL, name text, password_hash text", ", c%d integer", ")")
	t.Logf("PWLONG the plan text %d characters, the query %d, the definition %d", len(planText), len(query), len(def))
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.plans (instance_id, plan_key, source, first_seen, captured_at, format, plan_text, query, datname, plan)
	   VALUES ($1, 'pwlong:1', 'auto_explain', $2, $2, 'text', $3, $4, 'app', $5::jsonb)`, id, at, planText, query, plan); err != nil {
		t.Fatalf("PWLONG: the plan's plant: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.schema_objects (instance_id, dbid, kind, identity, hash, def_hash, first_seen, snapshot_at, definition)
	   VALUES ($1, 1, 'table', 'public.users', 'hlong', 'dlong', $2, $2, $3)`, id, at, def); err != nil {
		t.Fatalf("PWLONG: the definition's plant: %v", err)
	}
	read := func() (string, string, string, string, string) {
		var pt, q, p, d, h string
		if err := conn.QueryRow(ctx, `SELECT coalesce(plan_text, ''), coalesce(query, ''), coalesce(plan::text, '') FROM pgvigil.plans WHERE instance_id = $1 AND plan_key = 'pwlong:1'`, id).Scan(&pt, &q, &p); err != nil {
			t.Fatal(err)
		}
		if err := conn.QueryRow(ctx, `SELECT coalesce(definition, ''), hash || '|' || def_hash FROM pgvigil.schema_objects WHERE instance_id = $1 AND identity = 'public.users'`, id).Scan(&d, &h); err != nil {
			t.Fatal(err)
		}
		return pt, q, p, d, h
	}
	pt0, q0, p0, d0, h0 := read()
	w, err := PasswordPass(ctx, conn, id, nil)
	if err != nil {
		t.Fatalf("PWLONG: red - the password pass failed: %v", err)
	}
	pt, q, p, d, h := read()
	t.Logf("PWLONG the pass changed %d rows; the plan text %d to %d characters, the query %d to %d, the definition %d to %d", w.Total(),
		len(pt0), len(pt), len(q0), len(q), len(d0), len(d))
	for _, c := range []struct{ what, was, now string }{{"the plan text", pt0, pt}, {"the query", q0, q}, {"the plan", p0, p},
		{"the definition", d0, d}, {"the definition's hashes", h0, h}} {
		if c.now != c.was {
			t.Errorf("PWLONG %s: red - the pass changed it (%d characters to %d, ending %q)", c.what, len(c.was), len(c.now), maskBoundTail(c.now))
		}
	}
	if w.Total() != 0 {
		t.Errorf("PWLONG: red - the pass changed %d rows, want 0", w.Total())
	}
	// the upgrade's own check: a second pass over the same two texts changes 0 rows and leaves them as they are
	w2, err := PasswordPass(ctx, conn, id, nil)
	if err != nil {
		t.Fatalf("PWLONG: red - the second pass failed: %v", err)
	}
	pt2, q2, p2, d2, h2 := read()
	t.Logf("PWLONG a second pass changed %d", w2.Total())
	if w2.Total() != 0 || pt2 != pt || q2 != q || p2 != p || d2 != d || h2 != h {
		t.Errorf("PWLONG: red - a second pass changed %d rows (want 0), the texts equal to the first pass's: %v", w2.Total(),
			pt2 == pt && q2 == q && p2 == p && d2 == d && h2 == h)
	}
}

// pwLongLogText is a 3,000-character statement that names a password_hash column and holds no password.
func pwLongLogText(head string) string {
	var b strings.Builder
	b.WriteString(head + "CREATE TABLE public.users (id integer NOT NULL, name text, password_hash text")
	for k := 1; b.Len() < 2999; k++ {
		fmt.Fprintf(&b, ", c%d integer", k)
	}
	return b.String() + ")"
}

// TestLogEventRowKeepsLongTextWithNoValue: a log event whose statement, detail and first line are 3,000 characters
// that name password_hash and hold no password is stored by the log readers as it came - its statement and detail
// whole, its key the one over its raw first line. A log event's texts are written by the Go collector alone, so no
// server copy's bound applies to them.
func TestLogEventRowKeepsLongTextWithNoValue(t *testing.T) {
	stmt, det := pwLongLogText(""), pwLongLogText("the statement was ")
	key := pwLongLogText("2026-12-09 10:00:00 UTC [41]: LOG:  duration: 3000.1 ms  statement: ")
	r := logEventRow(logparse.Event{Kind: logparse.Slow, At: time.Now(), PID: 41, DurationMS: 3000.1, Statement: stmt, Detail: det, Key: key}, "serverlog", "f")
	for _, c := range []struct{ what, was string }{{"statement", stmt}, {"detail", det}} {
		if got, _ := r[c.what].(string); got != c.was {
			t.Errorf("PWLONGLOG %s: red - stored %d characters of %d, ending %q", c.what, len(got), len(c.was), maskBoundTail(got))
		}
	}
	if r["event_key"] != logEventKey(string(logparse.Slow), "f", key) {
		t.Errorf("PWLONGLOG: red - the key is not the one over the raw first line")
	}
}

// TestDMSTextTakesTheWholeMask: a DMS failure text, which the Go collector alone writes, takes the password mask on the
// whole text before its 2,000-byte cap - a literal that opens before the cap and closes past the word-holding bound
// (2,048 characters) is read closed, so the text after it is kept up to the cap, as a whole read gives it.
func TestDMSTextTakesTheWholeMask(t *testing.T) {
	s := strings.Repeat("x ", 700) + "'password note " + strings.Repeat("y", 700) + "' then the task stopped " + strings.Repeat("z ", 400)
	want := maskPasswordsWhole(s)
	if len(want) > dmsTextMax {
		want = strings.ToValidUTF8(want[:dmsTextMax], "")
	}
	if got := dmsText(s); got != want {
		t.Errorf("DMSWHOLE: red - the DMS text read with the word-holding bound: %d characters, ending %q", len(got), maskBoundTail(got))
	}
}

// TestPasswordPassChangesAnAuditStatementAlone (PGVIGIL_REPO_DSN): the upgrade's password pass over the audit table
// (actions_log, whose statement only the web's EXPLAIN ANALYZE door writes) masks a stored statement's password as the
// door now masks it (AuditStatement's maskPasswordsWhole) and stores the attempt's detail '<masked>' whole beside a
// statement or a detail the pick reads, as the door now does (AuditDetail: the server's message can quote the
// statement's literal); it changes no other byte of the row. A 3,000-character statement that names password_hash and
// holds no password is kept whole (its detail '<masked>', the pick reading the name: the rule's cost); an attempt with
// no pick word, and a cancel's row whose detail names a password failure (no statement: its detail is the server's
// message for a pid), are kept whole; a failed attempt whose stored statement shows '?' placeholders (normalized) or no
// text (none) has its detail '<masked>' whole; a second pass changes 0 rows.
func TestPasswordPassChangesAnAuditStatementAlone(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "pwpass-audit")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	var b strings.Builder
	b.WriteString("SELECT id, name, password_hash FROM public.users WHERE id > 0")
	for k := 1; b.Len() < 2999; k++ {
		fmt.Fprintf(&b, " AND c%d > 1", k)
	}
	const det = `invalid input syntax for type integer: "host=h password=Ex41ad"`
	rows := []struct{ reason, stmt, detail, want, wantDetail string }{
		{"pwaudit-pair", `SELECT dblink_connect('host=h password=Ex41ap')`, det, maskPasswordsWhole(`SELECT dblink_connect('host=h password=Ex41ap')`), "<masked>"},
		{"pwaudit-url", `SELECT * FROM dblink('postgresql://u:Ex41aq@h/db', 'select 1') AS t(x int)`, "the detail as the server gave it",
			maskPasswordsWhole(`SELECT * FROM dblink('postgresql://u:Ex41aq@h/db', 'select 1') AS t(x int)`), "<masked>"},
		{"pwaudit-long", b.String(), "the detail as the server gave it", b.String(), "<masked>"},
		{"pwaudit-plain", `SELECT 'abc'::int`, `invalid input syntax for type integer: "abc"`, `SELECT 'abc'::int`, `invalid input syntax for type integer: "abc"`},
		// a statement stored under normalized (every literal a '?') or none (no
		// text) no longer shows what the attempt typed, so its failed detail is '<masked>' whole whatever it reads - the
		// attempt 'SELECT ''host=h password='' || ''Ex41an''::int' as v0.3.0 and v0.3.1 stored it under normalized
		{"pwaudit-normalized", `SELECT ? || ?::int`, `invalid input syntax for type integer: "Ex41an"`, `SELECT ? || ?::int`, "<masked>"},
		{"pwaudit-none", ``, `invalid input syntax for type integer: "Ex41ao"`, ``, "<masked>"},
	}
	for _, r := range rows {
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, client, action, reason, outcome, detail, datname, statement)
		   VALUES ($1, 'pwaudit-i', $2, 'pwaudit-u', '10.0.0.7', 'explain_analyze', $3, 'failed', $4, 'app', $5)`,
			id, at, r.reason, r.detail, r.stmt); err != nil {
			t.Fatalf("PWAUDIT: the plant (%s): %v", r.reason, err)
		}
	}
	const cancelDetail = `FATAL: password authentication failed for user "pgvigil_actions"`
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, action, pid, reason, outcome, detail)
	   VALUES ($1, 'pwaudit-i', $2, 'pwaudit-u', 'cancel', 4141, 'pwaudit-cancel', 'failed', $3)`, id, at, cancelDetail); err != nil {
		t.Fatalf("PWAUDIT: the plant (a cancel's row): %v", err)
	}
	rows = append(rows, struct{ reason, stmt, detail, want, wantDetail string }{"pwaudit-cancel", "", cancelDetail, "", cancelDetail})
	read := func(reason string) (string, string, string) {
		var rest, stmt, d string
		if err := conn.QueryRow(ctx, `SELECT (to_jsonb(a) - 'statement' - 'detail')::text, coalesce(a.statement, ''), coalesce(a.detail, '')
		   FROM pgvigil.actions_log a WHERE a.instance_id = $1 AND a.reason = $2`, id, reason).Scan(&rest, &stmt, &d); err != nil {
			t.Fatal(err)
		}
		return rest, stmt, d
	}
	before := map[string]string{}
	for _, r := range rows {
		before[r.reason], _, _ = read(r.reason)
	}
	for pass := 1; pass <= 2; pass++ {
		w, err := PasswordPass(ctx, conn, id, nil)
		if err != nil {
			t.Fatalf("PWAUDIT: red - pass %d failed: %v", pass, err)
		}
		t.Logf("PWAUDIT pass %d changed %d rows", pass, w.Total())
		if want := map[int]int64{1: 5, 2: 0}[pass]; w.Total() != want {
			t.Errorf("PWAUDIT pass %d: red - changed %d rows, want %d", pass, w.Total(), want)
		}
		for _, r := range rows {
			rest, stmt, d := read(r.reason)
			if rest != before[r.reason] {
				t.Errorf("PWAUDIT %s pass %d: red - a byte of the row outside its statement and detail changed: %s against %s", r.reason, pass, rest, before[r.reason])
			}
			if stmt != r.want {
				t.Errorf("PWAUDIT %s pass %d: red - the statement is %d characters, ending %q; want %d, ending %q", r.reason, pass,
					len(stmt), maskBoundTail(stmt), len(r.want), maskBoundTail(r.want))
			}
			if d != r.wantDetail {
				t.Errorf("PWAUDIT %s pass %d: red - the detail is %q, want %q", r.reason, pass, d, r.wantDetail)
			}
			if strings.Contains(stmt+d, "Ex41a") {
				t.Errorf("PWAUDIT %s pass %d: red - the row keeps a password: %q | %q", r.reason, pass, stmt, d)
			}
		}
	}
}

// TestPasswordPassMasksAuditDetailUnderRecordedNormalized (PGVIGIL_REPO_DSN): an instance whose recorded query_text
// (instance_text_settings) is normalized or none stored no attempt's statement as typed, so the pass stores a failed
// attempt's detail '<masked>' whole even beside a statement with no '?' and no pick word;
// a refused attempt's detail (the door's own words) is kept; a second pass changes 0 rows.
func TestPasswordPassMasksAuditDetailUnderRecordedNormalized(t *testing.T) {
	for _, qt := range []string{"normalized", "none"} {
		ctx, _, conn, id := storeForRows(t, "pwpass-auditqt")
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by) VALUES ($1, $2, 'off', 'migrate')`,
			id, qt); err != nil {
			t.Fatalf("PWAUDITQT %s: the settings row: %v", qt, err)
		}
		at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		rows := []struct{ reason, outcome, stmt, detail, wantDetail string }{
			{"pwauditqt-failed", "failed", `SELECT n FROM t`, `invalid input syntax for type integer: "Ex41ar"`, "<masked>"},
			{"pwauditqt-refused", "refused", `SELECT n FROM t`, `the typed confirmation is not "analyze"`, `the typed confirmation is not "analyze"`},
		}
		for _, r := range rows {
			if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, client, action, reason, outcome, detail, datname, statement)
			   VALUES ($1, 'pwauditqt-i', $2, 'pwauditqt-u', '10.0.0.7', 'explain_analyze', $3, $4, $5, 'app', $6)`,
				id, at, r.reason, r.outcome, r.detail, r.stmt); err != nil {
				t.Fatalf("PWAUDITQT %s: the plant (%s): %v", qt, r.reason, err)
			}
		}
		for pass := 1; pass <= 2; pass++ {
			w, err := PasswordPass(ctx, conn, id, nil)
			if err != nil {
				t.Fatalf("PWAUDITQT %s: red - pass %d failed: %v", qt, pass, err)
			}
			if want := map[int]int64{1: 1, 2: 0}[pass]; w.Total() != want {
				t.Errorf("PWAUDITQT %s pass %d: red - changed %d rows, want %d", qt, pass, w.Total(), want)
			}
			for _, r := range rows {
				var stmt, d string
				if err := conn.QueryRow(ctx, `SELECT coalesce(statement, ''), coalesce(detail, '') FROM pgvigil.actions_log WHERE instance_id = $1 AND reason = $2`,
					id, r.reason).Scan(&stmt, &d); err != nil {
					t.Fatal(err)
				}
				if d != r.wantDetail || stmt != r.stmt {
					t.Errorf("PWAUDITQT %s %s pass %d: red - the row reads %q | %q, want %q | %q", qt, r.reason, pass, stmt, d, r.stmt, r.wantDetail)
				}
			}
		}
	}
}

// TestPasswordPassKeepsLongLogEvents (PGVIGIL_REPO_DSN): the upgrade's password pass over a stored log event whose
// statement and detail are 3,000 characters that name password_hash and hold no password leaves both and the key as
// they are, and changes 0 rows; a second pass the same.
func TestPasswordPassKeepsLongLogEvents(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "pwpass-longlog")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	stmt, det := pwLongLogText(""), pwLongLogText("the statement was ")
	// the event's month partition first: run alone, no earlier test of the package has made it
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
		t.Fatalf("PWLONGLOG: the event's partition: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key, statement, detail)
	   VALUES ($1, $2, 'slow', 41, 'serverlog:f', 'klonglog', $3, $4)`, id, at, stmt, det); err != nil {
		t.Fatalf("PWLONGLOG: the event's plant: %v", err)
	}
	read := func() (string, string, string) {
		var s, d, k string
		if err := conn.QueryRow(ctx, `SELECT coalesce(statement, ''), coalesce(detail, ''), event_key FROM pgvigil.log_events WHERE instance_id = $1 AND pid = 41`, id).Scan(&s, &d, &k); err != nil {
			t.Fatal(err)
		}
		return s, d, k
	}
	for pass := 1; pass <= 2; pass++ {
		w, err := PasswordPass(ctx, conn, id, nil)
		if err != nil {
			t.Fatalf("PWLONGLOG: red - pass %d failed: %v", pass, err)
		}
		s, d, k := read()
		t.Logf("PWLONGLOG pass %d changed %d rows; the statement %d characters, the detail %d", pass, w.Total(), len(s), len(d))
		if s != stmt || d != det || k != "klonglog" || w.Total() != 0 {
			t.Errorf("PWLONGLOG pass %d: red - changed %d rows (want 0), the statement kept %v, the detail kept %v, the key kept %v (ending %q)",
				pass, w.Total(), s == stmt, d == det, k == "klonglog", maskBoundTail(s))
		}
	}
}
