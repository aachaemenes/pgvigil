package collect

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
	"github.com/aachaemenes/pgvigil/internal/plans"
)

// settingsMaskSample is one row of each shape the step reads, each with its own marker in a covered setting's value.
func settingsMaskSample() []Row {
	at := time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)
	plan := plans.Row{Source: plans.AutoExplain, CapturedAt: at, Query: "SELECT set_config('app.api_token', 'pgvsetm5', true)", Format: "text",
		PlanText: "Result\n  Output: set_config('app.api_token'::text, 'pgvsetm5'::text, true)"}
	plan.PlanKey = plans.DigestKey(plan.Source, "", plan.Query, plan.PlanText, at)
	return []Row{
		{"query": "SET app.api_token = 'pgvsetm1'", "query_hash": int64(42)},
		{"query": "ALTER SYSTEM SET archive_command = 'sshpass -p pgvsetm2 scp %p h:'", "queryid": int64(7)},
		logEventRow(logparse.Event{Kind: logparse.Slow, At: at, PID: 10, Statement: "SET app.db_pwd TO 'pgvsetm3'",
			Key: "2026-12-05 01:00:00 UTC|LOG|10|duration: 1.000 ms  statement: SET app.db_pwd TO 'pgvsetm3'"}, "s", "f"),
		{"kind": "job", "scheduler": "pg_cron", "command": "SELECT set_config('app.api_token', 'pgvsetm4', false)"},
		plan.Map(),
		{"query": "SELECT 1", "query_hash": int64(5)},
	}
}

// TestApplySettingsMaskRows: under mask_settings on no row of any shape keeps a covered setting's value - activity's
// and the statements' text, a log event's statement, a pg_cron command, a plan's query, text and JSON - and each key
// pgvigil made from a changed text is made again from the text as stored (query_hash, event_key, the plan's digest
// key); a server's id and a row with nothing covered are untouched. Under off every row is byte for byte as it came.
func TestApplySettingsMaskRows(t *testing.T) {
	rows := settingsMaskSample()
	applySettingsMask(rows, "on")
	b, _ := json.Marshal(rows)
	for i := 1; i <= 5; i++ {
		if m := fmt.Sprintf("pgvsetm%d", i); strings.Contains(string(b), m) {
			t.Errorf("SETROWS: red - %s stands in the rows after the step: %s", m, b)
		}
	}
	if h := rows[0]["query_hash"]; h == int64(42) || h != textHash(rows[0]["query"].(string)) {
		t.Errorf("SETROWS: red - the activity row's query_hash is %v, want the hash of the masked text", h)
	}
	if rows[1]["queryid"] != int64(7) {
		t.Errorf("SETROWS: red - the server's queryid changed: %v", rows[1]["queryid"])
	}
	plainKey := logEventKey("slow", "f", "2026-12-05 01:00:00 UTC|LOG|10|duration: 1.000 ms  statement: SET app.db_pwd TO 'pgvsetm3'")
	maskedKey := logEventKey("slow", "f", "2026-12-05 01:00:00 UTC|LOG|10|duration: 1.000 ms  statement: SET app.db_pwd TO <masked>")
	if k := rows[2]["event_key"]; k == plainKey || k != maskedKey {
		t.Errorf("SETROWS: red - the log event's key is %v, want the key over its masked first line (%s)", k, maskedKey)
	}
	if _, has := rows[2][logEventMaskedKey]; has {
		t.Errorf("SETROWS: red - the masked key's carrier field goes on to the import")
	}
	if pk, _ := rows[4]["plan_key"].(string); pk == settingsMaskSample()[4]["plan_key"] {
		t.Errorf("SETROWS: red - the plan keeps the digest key of its unmasked text: %s", pk)
	}
	if rows[5]["query"] != "SELECT 1" || rows[5]["query_hash"] != int64(5) {
		t.Errorf("SETROWS: red - a row with nothing covered changed: %v", rows[5])
	}
	off, want := settingsMaskSample(), settingsMaskSample()
	delete(want[2], logEventMaskedKey) // the carrier is dropped in every mode; the plain key stays under off
	applySettingsMask(off, "off")
	if !reflect.DeepEqual(off, want) || off[2]["event_key"] != plainKey {
		t.Errorf("SETROWS: red - under off the rows changed")
	}
}

// TestSchemaMaskSettingsBeforeHashes: a function whose settings list holds a covered name after a plain one, and whose
// body sets a covered setting: under on neither value stands in the stored definition, and the body's hash prefix and
// the definition's hash are made from the masked text.
func TestSchemaMaskSettingsBeforeHashes(t *testing.T) {
	rawBody := "select set_config('app.secret_key', 'pgvsetm7', false)"
	objs := []Row{{"object_kind": "function", "definition": "function f() language sql set search_path=app, app.api_token=pgvsetm6",
		"body": rawBody, "owner": "o", "acl": ""}}
	schemaMaskTexts(objs, true)
	schemaFinish(objs)
	def, _ := objs[0]["definition"].(string)
	if strings.Contains(def, "pgvsetm6") || strings.Contains(def, "pgvsetm7") {
		t.Errorf("SCHEMASET: red - a covered value stands in the stored definition: %q", def)
	}
	raw := sha256.Sum256([]byte(rawBody))
	if strings.Contains(def, hex.EncodeToString(raw[:])[:16]) {
		t.Errorf("SCHEMASET: red - the body's hash prefix is made from the unmasked body: %q", def)
	}
	dh := sha256.Sum256([]byte(def))
	if objs[0]["def_hash"] != hex.EncodeToString(dh[:]) {
		t.Errorf("SCHEMASET: the definition's hash is not over the stored definition")
	}
}
