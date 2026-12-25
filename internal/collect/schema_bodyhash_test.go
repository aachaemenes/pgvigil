package collect

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/repo"
)

// TestSchemaReadAfterTheBodyMask (PGVIGIL_REPO_DSN): a function whose body sets a covered setting, stored by v0.3.0's
// read (its body's hash prefix over the raw body), then migrate's rewrite, then the schema reads as v0.3.2's collector
// makes them (schemaMaskTexts, schemaFinish) under mask_settings on, through the schema import:
//   - the first read after the migrate writes 0 history rows, and a second read 0;
//   - a real change to the body before the value still writes its one row (one after it is cut with the value);
//   - the read sends the hash the row would have had over the unmasked body for that function alone - none for a
//     function whose body the mask does not change - and no stored row holds it: not the objects, their history, the
//     databases' rows, nor the DDL log and its cursor the same import writes.
func TestSchemaReadAfterTheBodyMask(t *testing.T) {
	ctx, r, conn, id := storeForRows(t, "schema-bodyhash")
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.schema_changes WHERE instance_id = $1`, id)
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.schema_ddl_log WHERE instance_id = $1`, id)
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_cursor WHERE instance_id = $1`, id)
	})
	at := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	// a change to such a body shows only before the value: the mask cuts from the value to the text's end
	body := func(extra string) string {
		return "BEGIN" + extra + " PERFORM set_config('app.api_token', 'pgvbody1', false); END"
	}
	fn := func(identity, b string) Row {
		return Row{"kind": "obj", "dbid": int64(1), "datname": "app", "object_kind": "function", "identity": identity,
			"schema_name": "public", "object_name": strings.TrimSuffix(strings.TrimPrefix(identity, "public."), "()"),
			"definition": "CREATE FUNCTION " + identity + " RETURNS void LANGUAGE plpgsql", "owner": "app", "acl": "", "body": b}
	}
	read := func(when time.Time, mask bool, b string) []Row {
		t.Helper()
		objs := []Row{fn("public.f()", b), fn("public.g()", "BEGIN PERFORM 1; END")}
		if mask {
			schemaMaskTexts(objs, true)
		}
		schemaFinish(objs)
		rows := append([]Row{{"kind": "db", "dbid": int64(1), "datname": "app", "read_at": when, "objects": len(objs)}}, objs...)
		// the same import writes the DDL log and its cursor: one row of each in every read, so the search below reads them
		rows = append(rows, Row{"kind": "ddl", "dbid": int64(1), "log_id": when.Unix(), "datname": "app", "logged_at": when,
			"event": "ddl_command_end", "command_tag": "CREATE FUNCTION", "object_type": "function", "schema_name": "public",
			"object_identity": "public.f()", "role_name": "app", "statement": "CREATE FUNCTION public.f() RETURNS void LANGUAGE plpgsql"},
			Row{"kind": "ddl_cursor", "datname": "app", "read_to": when})
		if err := r.Import(ctx, id, "schema", when, append(rows, Row{"kind": "end"})); err != nil {
			t.Fatal(err)
		}
		return objs
	}
	changes := func() int64 {
		var n int64
		_ = conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.schema_changes WHERE instance_id = $1`, id).Scan(&n)
		return n
	}
	read(at, false, body("")) // v0.3.0's read: the baseline, the hash prefix over the raw body
	if _, err := RewriteStored(ctx, conn, id, config.Instance{QueryText: "full", MaskSettings: "on"}); err != nil {
		t.Fatal(err)
	}
	objs := read(at.Add(time.Hour), true, body(""))
	sent, has := objs[0]["unmasked_hash"].([]string)
	if !has || len(sent) == 0 {
		t.Errorf("BODYHASH: red - the function whose body the mask changed sends no hash over its unmasked body")
	}
	if _, other := objs[1]["unmasked_hash"]; other {
		t.Errorf("BODYHASH: red - a function whose body the mask does not change sends a hash")
	}
	if n := changes(); n != 0 {
		t.Errorf("BODYHASH: red - the first read after the migrate wrote %d history rows, want 0", n)
	}
	read(at.Add(2*time.Hour), true, body(""))
	if n := changes(); n != 0 {
		t.Errorf("BODYHASH: red - the second read wrote %d history rows, want 0", n)
	}
	read(at.Add(3*time.Hour), true, body(" PERFORM 2;"))
	if n := changes(); n != 1 {
		t.Errorf("BODYHASH: red - a real change to the body wrote %d history rows, want ONE", n)
	}
	sentDef, _ := objs[0]["unmasked_def_hash"].([]string)
	if len(sentDef) != len(sent) {
		t.Errorf("BODYHASH: red - %d hashes and %d definition's own hashes sent", len(sent), len(sentDef))
	}
	for _, v := range slices.Concat(sent, sentDef) {
		if v == "" {
			t.Errorf("BODYHASH: red - the function whose body the mask changed sends an empty hash over its unmasked text")
			continue
		}
		var kept int64
		_ = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.schema_objects o WHERE o.instance_id = $1 AND strpos(row_to_json(o)::text, $2) > 0)
		     + (SELECT count(*) FROM pgvigil.schema_changes c WHERE c.instance_id = $1 AND strpos(row_to_json(c)::text, $2) > 0)
		     + (SELECT count(*) FROM pgvigil.schema_databases s WHERE s.instance_id = $1 AND strpos(row_to_json(s)::text, $2) > 0)
		     + (SELECT count(*) FROM pgvigil.schema_ddl_log l WHERE l.instance_id = $1 AND strpos(row_to_json(l)::text, $2) > 0)
		     + (SELECT count(*) FROM pgvigil.log_cursor u WHERE u.instance_id = $1 AND strpos(row_to_json(u)::text, $2) > 0)`,
			id, v).Scan(&kept)
		if kept != 0 {
			t.Errorf("BODYHASH: red - %d stored rows hold a hash over the unmasked text", kept)
		}
	}
}

// TestSchemaBodyHashOnALabServer (PGVIGIL_LAB_PG_DSNS, PGVIGIL_REPO_DSN; skipped without either): on each lab server a
// function whose body sets a covered setting, its schema read run twice through RunOnce under mask_settings on with the
// service log kept at debug: the log of the reads holds no 64-hex value and no word 'unmasked', and the second read
// writes no history row for the function.
func TestSchemaBodyHashOnALabServer(t *testing.T) {
	dsns, dsn := os.Getenv("PGVIGIL_LAB_PG_DSNS"), os.Getenv("PGVIGIL_REPO_DSN")
	if dsns == "" || dsn == "" {
		t.Skip("PGVIGIL_LAB_PG_DSNS or PGVIGIL_REPO_DSN not set")
	}
	ctx := context.Background()
	r, err := repo.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	store, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close(ctx) }()
	hex64 := regexp.MustCompile(`[0-9a-f]{64}`)
	for i, lab := range strings.Split(dsns, "|") {
		c, err := pgx.Connect(ctx, lab)
		if err != nil {
			t.Fatal(err)
		}
		var ver string
		_ = c.QueryRow(ctx, `SELECT current_setting('server_version')`).Scan(&ver)
		fn := "pgv_bodyhash_" + strconv.Itoa(i)
		if _, err := c.Exec(ctx, `CREATE OR REPLACE FUNCTION public.`+fn+`() RETURNS void LANGUAGE plpgsql AS $b$
		  BEGIN PERFORM set_config('app.api_token', 'pgvbodylab', false); END $b$`); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		name := "bodyhash-" + strconv.Itoa(i) + "-" + time.Now().UTC().Format("150405.000")
		in := config.Instance{Name: name, DSNRaw: lab, QueryText: "full", MaskSettings: "on"}
		for n := 0; n < 2; n++ {
			if res := RunOnce(ctx, log, r, in, "schema"); res.Err != nil {
				t.Errorf("BODYHASHLAB %s: the schema read failed: %v", ver, res.Err)
			}
		}
		var id int
		_ = store.QueryRow(ctx, `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, name).Scan(&id)
		var changed int64
		_ = store.QueryRow(ctx, `SELECT count(*) FROM pgvigil.schema_changes WHERE instance_id = $1 AND identity LIKE $2`, id, "%"+fn+"%").Scan(&changed)
		t.Logf("BODYHASHLAB %s: %d log bytes, %d history rows for the function", ver, buf.Len(), changed)
		if hex64.MatchString(buf.String()) || strings.Contains(buf.String(), "unmasked") {
			t.Errorf("BODYHASHLAB %s: red - the service log of the read holds a 64-hex value or the word 'unmasked'", ver)
		}
		if changed != 0 {
			t.Errorf("BODYHASHLAB %s: red - the second read wrote %d history rows for the function", ver, changed)
		}
		_, _ = c.Exec(ctx, `DROP FUNCTION IF EXISTS public.`+fn+`()`)
		_ = c.Close(ctx)
		if id != 0 {
			_, _ = store.Exec(ctx, `DELETE FROM pgvigil.schema_changes WHERE instance_id = $1`, id)
			dropStored(ctx, store, id)
		}
	}
}
