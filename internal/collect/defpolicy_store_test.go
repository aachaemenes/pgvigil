package collect

// The store row of definitions under query_text. Instance A reads a monitored server through a login of its own
// (pg_monitor) under the policy; instance B reads it as the superuser under full. A's databases hold a marked literal
// in each place a definition carries one (a view's query, a column default and a generated expression, a check, an
// index's predicate, a trigger's WHEN, a partition bound, a function's settings; the indexes collection's index
// definition, covering index, undo script and key columns); B's database holds its own mark.
//
// PGVIGIL_REPO_DSN is a throwaway repository, PGVIGIL_DEFPOLICY_SERVER_DSN a superuser's keyword-form dsn of the
// monitored server (the row makes the databases defpol_<key>*, a login defpol_<key>_login, and removes them). The
// phases, by PGVIGIL_DEFPOLICY_PHASE: A makes everything, reads both instances under full (the store a build before
// this one leaves under every policy: none kept definitions out), drops a view, an index, a partition and a whole
// database of A's and reads again (A's own rows must hold the mark in each column), and sets one more database's
// connection limit to 0 so A's login can no longer enter it; B reads A once under PGVIGIL_DEFPOLICY_MODE (none or
// normalized) - that database a read error of A's schema read, A's rows still holding the mark - and B under full,
// runs the owner's statements (PGVIGIL_DEFPOLICY_STATEMENTS, scripts/clear-stored-definitions.sql by default) with A
// listed and A's name with a blank at its end listed too, and wants A's mark in no column of A's rows (B, the
// superuser on full, reads every database and keeps it), B's text byte-equal and the blank name named; then the
// statements again (a line each: A changed nothing, the blank name is no instance), as they stand (their placeholder
// named, no listed name an instance), a changed view still recorded and a dropped partition still no drop warning -
// each read of A's changes on A's own rows. With no phase given the row runs A then B in one process.
// PGVIGIL_DEFPOLICY_KEY names the run (both phases). Two of its checks were written after the code they hold to, so
// each shows red only where a run lays the earlier file under this row: B's rows byte-equal (a clearing of every
// instance) and the function whose argument's default holds a line break (the settings clause found across it).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
	"github.com/jackc/pgx/v5"
)

// defPolicyListed is the statements file's placeholder for the instance names a site lists.
const defPolicyListed = "'replace-with-an-instance-name'"

// defPolicyQuoted is a name as the statements print it, quoted (format %L), so a blank at its end shows.
func defPolicyQuoted(n string) string { return "'" + strings.ReplaceAll(n, "'", "''") + "'" }

// defPolicyNothing is the statements file's output row (what, instance, rows) of a listed instance it changed no row
// of - every such instance has its own line, whether or not another listed instance changed.
func defPolicyNothing(n string) string {
	return "listed, nothing of it changed " + defPolicyQuoted(n) + " 0"
}

// defPolicyNoInstance is the output row of a listed name no instance has - named whether or not another name matched.
func defPolicyNoInstance(n string) string {
	return "listed, no instance of that name, nothing changed " + defPolicyQuoted(n) + " 0"
}

// defPolicyNoMatch is the output row when no listed name is an instance.
const defPolicyNoMatch = "nothing changed: no listed name is an instance - 0"

// defPolicyLines compares the statements' output rows with want, line for line.
func defPolicyLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

func TestDefinitionsUnderThePolicyOnAStore(t *testing.T) {
	repoDSN := os.Getenv("PGVIGIL_REPO_DSN")
	serverDSN := os.Getenv("PGVIGIL_DEFPOLICY_SERVER_DSN")
	if repoDSN == "" || serverDSN == "" {
		t.Skip("PGVIGIL_REPO_DSN and PGVIGIL_DEFPOLICY_SERVER_DSN not both set")
	}
	key := os.Getenv("PGVIGIL_DEFPOLICY_KEY")
	if key == "" {
		b := make([]byte, 4)
		if _, err := rand.Read(b); err != nil {
			t.Fatal(err)
		}
		key = hex.EncodeToString(b)
	}
	mode := os.Getenv("PGVIGIL_DEFPOLICY_MODE")
	if mode == "" {
		mode = "none"
	}
	phase := os.Getenv("PGVIGIL_DEFPOLICY_PHASE")
	stmts := os.Getenv("PGVIGIL_DEFPOLICY_STATEMENTS")
	if stmts == "" {
		stmts = "../../scripts/clear-stored-definitions.sql"
	}
	mark, markB := "Mk7Q2"+key, "Mk8B"+key
	dbA, dbGone, dbShut, dbB := "defpol_"+key, "defpol_"+key+"_gone", "defpol_"+key+"_shut", "defpol_"+key+"_b"
	login := "defpol_" + key + "_login"
	ctx := context.Background()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	r, err := repo.Open(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	rc, err := pgx.Connect(ctx, repoDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rc.Close(ctx) })
	admin, err := pgx.Connect(ctx, serverDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(ctx) })

	// A's string names its own login in place of the superuser's: a key given twice is refused
	inA := config.Instance{Name: "defpol-a-" + key, DSNRaw: defPolicyWithout(serverDSN, "user") + " user=" + login + " dbname=" + dbA}
	inB := config.Instance{Name: "defpol-b-" + key, DSNRaw: serverDSN + " dbname=" + dbB, QueryText: "full"}
	read := func(in config.Instance, qt string) {
		t.Helper()
		in.QueryText = qt
		for _, c := range []string{"schema", "indexes"} {
			res := RunOnce(ctx, quiet, r, in, c)
			if res.Err != nil {
				t.Fatalf("%s's %s under %s: %v", in.Name, c, qt, res.Err)
			}
			t.Logf("%s's %s under %s: %d rows%s", in.Name, c, qt, res.Rows, res.Note)
		}
	}
	on := func(db string, sqls ...string) {
		t.Helper()
		c, err := pgx.Connect(ctx, serverDSN+" dbname="+db)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close(ctx) }()
		for _, s := range sqls {
			if _, err := c.Exec(ctx, s); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
	}
	lit := "'" + mark + "'"

	if phase == "" || phase == "A" {
		for _, s := range []string{
			"CREATE ROLE " + login + " LOGIN IN ROLE pg_monitor",
			"CREATE DATABASE " + dbA, "CREATE DATABASE " + dbGone, "CREATE DATABASE " + dbShut, "CREATE DATABASE " + dbB,
		} {
			if _, err := admin.Exec(ctx, s); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
		on(dbA,
			"CREATE TABLE t (id int PRIMARY KEY, region text DEFAULT "+lit+" CHECK (region <> "+lit+"), "+
				"tag text GENERATED ALWAYS AS ("+lit+" || region) STORED)",
			"CREATE INDEX t_part ON t (region) WHERE region = "+lit,
			"CREATE INDEX t_part_dup ON t (region) WHERE region = "+lit,
			"CREATE INDEX t_gone_ix ON t (tag) WHERE tag = "+lit,
			"CREATE VIEW v AS SELECT id FROM t WHERE region = "+lit,
			"CREATE VIEW v_gone AS SELECT id FROM t WHERE region = "+lit,
			"CREATE FUNCTION trg() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'",
			"CREATE TRIGGER g BEFORE INSERT ON t FOR EACH ROW WHEN (NEW.region = "+lit+") EXECUTE FUNCTION trg()",
			"CREATE FUNCTION fs() RETURNS int LANGUAGE sql SET app.tag = "+lit+" AS 'SELECT 1'",
			// an argument's default holding a line break: the server prints it byte for byte
			"CREATE FUNCTION fs2(sep text DEFAULT E'\\n') RETURNS int LANGUAGE sql SET app.tag = "+lit+" AS 'SELECT 1'",
			"CREATE TABLE p (region text) PARTITION BY LIST (region)",
			"CREATE TABLE p_m PARTITION OF p FOR VALUES IN ("+lit+")",
			"CREATE TABLE p_gone PARTITION OF p FOR VALUES IN ('"+mark+"x')",
		)
		on(dbGone, "CREATE VIEW in_gone AS SELECT 1 AS n WHERE 'a' <> "+lit)
		on(dbShut, "CREATE VIEW in_shut AS SELECT 1 AS n WHERE 'a' <> "+lit)
		on(dbB, "CREATE TABLE b (id int, k text CHECK (k <> '"+markB+"'))", "CREATE VIEW bv AS SELECT id FROM b WHERE k = '"+markB+"'",
			"CREATE VIEW bv_gone AS SELECT id FROM b WHERE k = '"+markB+"'")
		read(inA, "full")
		read(inB, "full")
		on(dbA, "DROP VIEW v_gone", "DROP INDEX t_gone_ix", "DROP TABLE p_gone")
		// B too holds a gone object and a recorded drop: rows a clearing of every instance would reach
		on(dbB, "DROP VIEW bv_gone")
		if _, err := admin.Exec(ctx, "DROP DATABASE "+dbGone+" WITH (FORCE)"); err != nil {
			t.Fatal(err)
		}
		read(inA, "full")
		read(inB, "full")
		var fs2 string
		if err := rc.QueryRow(ctx, `SELECT definition FROM pgvigil.schema_objects WHERE instance_id = $2 AND datname = $1 AND identity LIKE 'public.fs2(%'`,
			dbA, defPolicyInstance(ctx, t, rc, inA.Name)).Scan(&fs2); err != nil {
			t.Fatal(err)
		}
		t.Logf("phase A: fs2's definition as the server printed it: %q", fs2)
		// A's own rows: B, the superuser on full, reads every database and keeps A's mark in its rows too, so a search
		// of every row would pass on B's rows alone when A's read stored nothing
		hits := defPolicySearchOf(ctx, t, rc, defPolicyInstance(ctx, t, rc, inA.Name), mark)
		t.Logf("phase A: the mark in %d column(s) of A's rows: %s", len(hits), strings.Join(hits, ", "))
		for _, col := range []string{"schema_objects.definition", "schema_changes.before", "index_inventory.columns",
			"index_inventory.index_def", "index_state.index_def", "index_state.undo_sql", "index_state.covered_by_def"} {
			if !defPolicyHas(hits, col) {
				t.Errorf("phase A stored no marked text in %s of A's rows: the row would not prove it cleared", col)
			}
		}
		// A's login can no longer enter its database: the next read of it fails and keeps its rows as they were. A
		// connection limit of 0 refuses every login but a superuser's, while the database stays on the read's list
		// (internal/collect/tables.go L49-53: datallowconn and the CONNECT right, both unchanged); a REVOKE of
		// CONNECT would take it off that list, so it would read as a dropped database, not as one in error
		if _, err := admin.Exec(ctx, "ALTER DATABASE "+dbShut+" CONNECTION LIMIT 0"); err != nil {
			t.Fatal(err)
		}
		if phase == "A" {
			return
		}
	}

	defer func() {
		if os.Getenv("PGVIGIL_DEFPOLICY_KEEP") == "" {
			for _, db := range []string{dbA, dbGone, dbShut, dbB} {
				_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)")
			}
			_, _ = admin.Exec(ctx, "DROP ROLE IF EXISTS "+login)
		}
	}()

	// one read of each instance after the upgrade: A under the policy, B under full
	read(inA, mode)
	read(inB, "full")
	hits := defPolicySearch(ctx, t, rc, mark)
	t.Logf("after one read under %s: the mark in %d column(s): %s", mode, len(hits), strings.Join(hits, ", "))
	// A's own rows: B, the superuser on full, reads every database of the server and keeps dbA's objects whole too
	aid := defPolicyInstance(ctx, t, rc, inA.Name)
	// the statements are judged on A's text stored before: with none of it left in A's rows here, nothing below can tell
	// a clearing from a read that never stored it
	if hitsA := defPolicySearchOf(ctx, t, rc, aid, mark); len(hitsA) == 0 {
		t.Fatalf("after A's read under %s A's rows hold no mark: the row cannot judge the statements", mode)
	}
	// the database A's login can no longer enter is a read error of that database, recorded before the statements run
	// (its rows kept as they were), never a database left out of the read as if dropped
	var schemaStatus, schemaNote string
	if err := rc.QueryRow(ctx, `SELECT status, coalesce(note, '') FROM pgvigil.collection_dates WHERE instance_id = $1 AND collection = 'schema'`,
		aid).Scan(&schemaStatus, &schemaNote); err != nil {
		t.Fatal(err)
	}
	t.Logf("A's schema read under %s: %s - %s", mode, schemaStatus, schemaNote)
	if schemaStatus != "partial" || !strings.Contains(schemaNote, "schema:"+dbShut+":") {
		t.Errorf("A's schema read recorded no read error of %s (status %q, note %q): the database it cannot enter was not read as one in error",
			dbShut, schemaStatus, schemaNote)
	}
	if mode == "normalized" {
		var def string
		if err := rc.QueryRow(ctx, `SELECT definition FROM pgvigil.schema_objects WHERE instance_id = $2 AND datname = $1 AND identity = 'public.v' AND is_present`,
			dbA, aid).Scan(&def); err != nil {
			t.Fatal(err)
		}
		t.Logf("the view's stored definition under normalized: %q", def)
		if !strings.Contains(def, "?") {
			t.Errorf("normalized: the view's literal is not ?: %q", def)
		}
	}
	var fs2 string
	if err := rc.QueryRow(ctx, `SELECT definition FROM pgvigil.schema_objects WHERE instance_id = $2 AND datname = $1 AND identity LIKE 'public.fs2(%' AND is_present`,
		dbA, aid).Scan(&fs2); err != nil {
		t.Fatal(err)
	}
	t.Logf("fs2's stored definition under %s: %q", mode, fs2)
	if strings.Contains(fs2, mark) {
		t.Errorf("a function whose argument's default holds a line break kept its setting's value under %s: %q", mode, fs2)
	}
	idB, idA := defPolicyInstance(ctx, t, rc, inB.Name), defPolicyInstance(ctx, t, rc, inA.Name)
	beforeB, beforeA := defPolicyTexts(ctx, t, rc, idB), defPolicyTexts(ctx, t, rc, idA)

	// the owner's statements with A listed, as a site runs them
	text, err := os.ReadFile(stmts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text), defPolicyListed) {
		t.Errorf("the statements hold no list of instances (%s): run as they stand", defPolicyListed)
	}
	// A listed, and A's name with a blank at its end: a name that differs from an instance's by a blank is no instance,
	// named (quoted, so the blank shows) beside the matched instance's counts
	blankA := inA.Name + " "
	listed := strings.Replace(string(text), defPolicyListed, defPolicyQuoted(inA.Name)+"), ("+defPolicyQuoted(blankA), 1)
	first := defPolicyRun(ctx, t, rc, listed)
	t.Logf("the statements' first run: %s", strings.Join(first, " | "))
	changedA, namedBlank := false, false
	for _, l := range first {
		if strings.Contains(l, inB.Name) {
			t.Errorf("the statements changed rows of an instance they were not given: %s", l)
		}
		if strings.Contains(l, " "+defPolicyQuoted(inA.Name)+" ") && !strings.HasPrefix(l, "listed,") {
			changedA = true
		}
		if l == defPolicyNoInstance(blankA) {
			namedBlank = true
		}
		if strings.HasPrefix(l, "nothing changed") {
			t.Errorf("the statements' first run says nothing changed though A matched: %s", l)
		}
	}
	if !changedA {
		t.Errorf("the statements changed no row of the instance they were given: %v", first)
	}
	if !namedBlank {
		t.Errorf("the statements' first run does not name the listed name that is no instance (%q) beside the one that matched: %v",
			defPolicyNoInstance(blankA), first)
	}
	// A's rows only: B reads under full as the superuser, so the schema and indexes collections read every database
	// of the server, A's among them, and B's rows hold A's mark as full keeps it (B's rows are byte-equal below)
	hits = defPolicySearchOf(ctx, t, rc, idA, mark)
	t.Logf("after the statements: the mark in %d column(s) of A's rows: %s", len(hits), strings.Join(hits, ", "))
	for _, h := range hits {
		t.Errorf("the mark still stored in A's rows in %s", h)
	}
	if got := defPolicyTexts(ctx, t, rc, idB); got != beforeB {
		t.Errorf("an instance not listed (on full) had its stored text changed by the statements")
	}
	// the second run lists A twice: a name listed twice is one name - it is cleared once and named in one line, and the
	// list's key never refuses the file (a refusal would roll the whole run back with a page of errors)
	listedTwice := strings.Replace(string(text), defPolicyListed,
		defPolicyQuoted(inA.Name)+"), ("+defPolicyQuoted(inA.Name)+"), ("+defPolicyQuoted(blankA), 1)
	defPolicyLines(t, "the statements' second run (A listed twice)", defPolicyRun(ctx, t, rc, listedTwice),
		[]string{defPolicyNothing(inA.Name), defPolicyNoInstance(blankA)})
	afterA := defPolicyTexts(ctx, t, rc, idA)
	if afterA == beforeA {
		t.Errorf("the listed instance's stored text did not change")
	}
	empty := defPolicyRun(ctx, t, rc, string(text))
	t.Logf("the statements with no instance listed: %s", strings.Join(empty, " | "))
	defPolicyLines(t, "the statements as they stand (their placeholder listed)", empty,
		[]string{defPolicyNoInstance(strings.Trim(defPolicyListed, "'")), defPolicyNoMatch})
	if defPolicyTexts(ctx, t, rc, idA) != afterA || defPolicyTexts(ctx, t, rc, idB) != beforeB {
		t.Errorf("the statements with no instance listed changed stored text")
	}

	// a change is still seen, and a partition's drop is still no drop warning; an object the statements cleared and
	// nothing changed records no change at the next read
	others := func() []string {
		t.Helper()
		// A's own rows: B, the superuser on full, reads dbA too and records its own changes of the same objects
		rows, err := rc.Query(ctx, `SELECT identity || ' ' || change FROM pgvigil.schema_changes WHERE datname = $1 AND instance_id = $2
		                             AND identity NOT IN ('public.v', 'public.p', 'public.p_m') ORDER BY 1`, dbA, aid)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := others()
	mark2 := mark + "b"
	on(dbA, "CREATE OR REPLACE VIEW v AS SELECT id FROM t WHERE region = '"+mark2+"'", "DROP TABLE p_m")
	read(inA, mode)
	if after := others(); len(after) != len(before) {
		t.Errorf("the read after the statements recorded changes of objects nothing changed: %d rows before, %d after: %v",
			len(before), len(after), after)
	}
	var changed int
	if err := rc.QueryRow(ctx, `SELECT count(*) FROM pgvigil.schema_changes WHERE datname = $1 AND instance_id = $2 AND identity = 'public.v'
	                               AND change = 'changed' AND attribute = 'definition'`, dbA, aid).Scan(&changed); err != nil {
		t.Fatal(err)
	}
	t.Logf("the view's changed rows: %d", changed)
	if changed != 1 {
		t.Errorf("the view's change: %d 'changed' rows of its definition, want 1", changed)
	}
	var partWords bool
	if err := rc.QueryRow(ctx, `SELECT coalesce(bool_and(before LIKE '% partition of %'), false) FROM pgvigil.schema_changes
	                             WHERE datname = $1 AND instance_id = $2 AND identity = 'public.p_m' AND change = 'dropped'`, dbA, aid).Scan(&partWords); err != nil {
		t.Fatal(err)
	}
	if !partWords {
		t.Errorf("the partition's drop lost its 'partition of' words (it would read as a drop warning)")
	}
	if hits := defPolicySearch(ctx, t, rc, mark2); len(hits) > 0 {
		t.Errorf("the changed view's new literal stored in %s", strings.Join(hits, ", "))
	}

	// the statements again after A's next read, as a site lists an instance again after a later narrowing: under none
	// that read stored fixed words alone, so they change no definition; under normalized it stored normalized forms,
	// which are no fixed form, so they clear them (the present objects come back at the next read; the recorded changes
	// and the gone objects do not) - the header's and docs/schema.md's sentence, shown
	read(inA, mode)
	relisted := defPolicyRun(ctx, t, rc, listed)
	t.Logf("the statements after A's next read under %s: %s", mode, strings.Join(relisted, " | "))
	switch mode {
	case "none":
		defPolicyLines(t, "the statements after A's next read under none", relisted,
			[]string{defPolicyNothing(inA.Name), defPolicyNoInstance(blankA)})
	case "normalized":
		// what they clear of the recorded changes: since the first run A's reads recorded two changes of A's own - the
		// view's (its before the cleared words, its after the new definition's normalized form) and the partition's drop
		// (its before the cleared partition's fixed words) - so the second run clears the view's change alone: one row
		objs, chg := false, -1
		for _, l := range relisted {
			if strings.HasPrefix(l, "schema_objects "+defPolicyQuoted(inA.Name)+" ") {
				objs = true
			}
			if p := "schema_changes " + defPolicyQuoted(inA.Name) + " "; strings.HasPrefix(l, p) {
				if _, err := fmt.Sscan(strings.TrimPrefix(l, p), &chg); err != nil {
					t.Errorf("the statements' schema_changes line of A holds no count: %q", l)
				}
			}
		}
		if !objs {
			t.Errorf("the statements after A's next read under normalized cleared no schema_objects row of A: %v", relisted)
		}
		if chg != changed {
			t.Errorf("the statements after A's next read under normalized cleared %d recorded change(s) of A, want %d - the view's change, its after a normalized form (no schema_changes line of A reads -1): %v",
				chg, changed, relisted)
		}
	}
}

// defPolicyWithout is a keyword-form dsn without its key k (the row's dsns hold no quoted value).
func defPolicyWithout(dsn, k string) string {
	var kept []string
	for _, f := range strings.Fields(dsn) {
		if !strings.HasPrefix(f, k+"=") {
			kept = append(kept, f)
		}
	}
	return strings.Join(kept, " ")
}

// defPolicyHas says whether hits names table.column.
func defPolicyHas(hits []string, col string) bool {
	for _, h := range hits {
		if strings.HasPrefix(h, col+" (") {
			return true
		}
	}
	return false
}

// defPolicyInstance is the instance_id of a name.
func defPolicyInstance(ctx context.Context, t *testing.T, c *pgx.Conn, name string) int {
	t.Helper()
	var id int
	if err := c.QueryRow(ctx, `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, name).Scan(&id); err != nil {
		t.Fatalf("instance %s: %v", name, err)
	}
	return id
}

// defPolicyTexts is one md5 over every definition text the repository holds for an instance, in all four tables.
func defPolicyTexts(ctx context.Context, t *testing.T, c *pgx.Conn, id int) string {
	t.Helper()
	var sum string
	if err := c.QueryRow(ctx, `
SELECT coalesce(md5(string_agg(x, '|' ORDER BY x)), '-') FROM (
  SELECT 'o' || o.dbid || o.kind || o.identity || coalesce(o.definition, '') AS x FROM pgvigil.schema_objects o WHERE o.instance_id = $1
  UNION ALL SELECT 'c' || c.snapshot_at || c.dbid || c.identity || c.change || coalesce(c.attribute, '') || coalesce(c.before, '') || coalesce(c.after, '')
    FROM pgvigil.schema_changes c WHERE c.instance_id = $1
  UNION ALL SELECT 'i' || v.dbid || v.indexrelid || coalesce(v.columns, '') || coalesce(v.index_def, '') FROM pgvigil.index_inventory v WHERE v.instance_id = $1
  UNION ALL SELECT 's' || s.dbid || s.indexrelid || s.problem || coalesce(s.index_def, '') || coalesce(s.covered_by_def, '') || coalesce(s.undo_sql, '')
    FROM pgvigil.index_state s WHERE s.instance_id = $1) t`, id).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	return sum
}

// defPolicyRun runs the statements as one script and returns its last result's rows ('<what> <instance> <rows>').
func defPolicyRun(ctx context.Context, t *testing.T, c *pgx.Conn, script string) []string {
	t.Helper()
	res, err := c.PgConn().Exec(ctx, script).ReadAll()
	if err != nil {
		t.Fatalf("the statements: %v", err)
	}
	// the output is the last statement that returns columns (the file's SELECT; its COMMIT after it returns none)
	last := -1
	for i, x := range res {
		if len(x.FieldDescriptions) > 0 {
			last = i
		}
	}
	var out []string
	if last >= 0 {
		for _, row := range res[last].Rows {
			var f []string
			for _, v := range row {
				f = append(f, string(v))
			}
			out = append(out, strings.Join(f, " "))
		}
	}
	return out
}

// defPolicySearchOf is every table.column of the repository's own tables that name an instance (an instance_id column;
// a partitioned table once, by its parent) whose text, json, jsonb, character or text array values hold s in a row of
// instance id. It is this file's own (the upgrade leg lays this file alone into an earlier tree).
func defPolicySearchOf(ctx context.Context, t *testing.T, c *pgx.Conn, id int, s string) []string {
	t.Helper()
	rows, err := c.Query(ctx, `
SELECT cl.relname::text, a.attname::text
  FROM pg_class cl
  JOIN pg_namespace n ON n.oid = cl.relnamespace
  JOIN pg_attribute a ON a.attrelid = cl.oid AND a.attnum > 0 AND NOT a.attisdropped
 WHERE n.nspname = 'pgvigil' AND cl.relkind IN ('r', 'p') AND NOT cl.relispartition
   AND a.atttypid IN ('text'::regtype, 'varchar'::regtype, 'bpchar'::regtype, 'json'::regtype, 'jsonb'::regtype,
                      'text[]'::regtype, 'varchar[]'::regtype, 'name'::regtype)
   AND EXISTS (SELECT 1 FROM pg_attribute i WHERE i.attrelid = cl.oid AND i.attname = 'instance_id' AND NOT i.attisdropped)`)
	if err != nil {
		t.Fatal(err)
	}
	var cols [][2]string
	for rows.Next() {
		var x [2]string
		if err := rows.Scan(&x[0], &x[1]); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, x)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var hits []string
	for _, x := range cols {
		var n int
		q := fmt.Sprintf(`SELECT count(*) FROM pgvigil.%s WHERE instance_id = $2 AND strpos(%s::text, $1) > 0`,
			pgx.Identifier{x[0]}.Sanitize(), pgx.Identifier{x[1]}.Sanitize())
		if err := c.QueryRow(ctx, q, s, id).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if n > 0 {
			hits = append(hits, fmt.Sprintf("%s.%s (%d)", x[0], x[1], n))
		}
	}
	sort.Strings(hits)
	return hits
}

// defPolicySearch is every table.column of the repository's own tables (a partitioned table once, by its parent)
// whose text, json, jsonb, character or text array values hold s.
func defPolicySearch(ctx context.Context, t *testing.T, c *pgx.Conn, s string) []string {
	t.Helper()
	rows, err := c.Query(ctx, `
SELECT cl.relname::text, a.attname::text
  FROM pg_class cl
  JOIN pg_namespace n ON n.oid = cl.relnamespace
  JOIN pg_attribute a ON a.attrelid = cl.oid AND a.attnum > 0 AND NOT a.attisdropped
 WHERE n.nspname = 'pgvigil' AND cl.relkind IN ('r', 'p') AND NOT cl.relispartition
   AND a.atttypid IN ('text'::regtype, 'varchar'::regtype, 'bpchar'::regtype, 'json'::regtype, 'jsonb'::regtype,
                      'text[]'::regtype, 'varchar[]'::regtype, 'name'::regtype)`)
	if err != nil {
		t.Fatal(err)
	}
	type col struct{ rel, att string }
	var cols []col
	for rows.Next() {
		var x col
		if err := rows.Scan(&x.rel, &x.att); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, x)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var hits []string
	for _, x := range cols {
		var n int
		q := fmt.Sprintf(`SELECT count(*) FROM pgvigil.%s WHERE strpos(%s::text, $1) > 0`,
			pgx.Identifier{x.rel}.Sanitize(), pgx.Identifier{x.att}.Sanitize())
		if err := c.QueryRow(ctx, q, s).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if n > 0 {
			hits = append(hits, fmt.Sprintf("%s.%s (%d)", x.rel, x.att, n))
		}
	}
	sort.Strings(hits)
	t.Logf("searched %d column(s) of the repository for the mark", len(cols))
	return hits
}
