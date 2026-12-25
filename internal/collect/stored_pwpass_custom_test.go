package collect

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestPasswordPassCustomRows (PGVIGIL_REPO_DSN; skipped without): a custom check's kept rows (custom_results.rows) are
// the cells a monitored server returned, each string cell stored as the collector's mask of its day left it, so a row
// v0.3.0 or v0.3.1 kept can hold a password the mask reads now. One result is planted with a row for each text of
// pwdForms (its value cell beside a number, a null and a figure), one result with plain cells alone and one with two
// cells cut at 1,000 characters inside a value; then the password pass: no planted value is readable, each text's cell
// reads as the mask writes it now (the form's want, the guards too), a cut cell is masked from its value to its end,
// every other cell and the plain result stand as planted, the first pass counts the two results it changed, and a
// second pass changes nothing.
func TestPasswordPassCustomRows(t *testing.T) {
	ctx, _, conn, id := storeForRows(t, "pwpass-custom")
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('custom_results', $1)`, at); err != nil {
		t.Fatal(err)
	}
	forms := pwdForms()
	var cells [][]any
	for i, f := range forms {
		cells = append(cells, []any{i + 1, f.text, nil, 1.5})
	}
	plain := [][]any{{1, "SELECT a FROM t", nil, true}, {2, "host=h dbname=d", 2.25, false}}
	// the cut cells: a cell v0.3.0 or v0.3.1 cut at its 1,000 characters inside a
	// PASSWORD literal and inside a URL's password - masked from the value to the cell's end, as a text that ends there.
	// The cell's 1,000 characters are within the bound on a word-holding text (pwWordTextMax, 2,048), so it is read
	// whole with its word near its end, as those versions stored it, and the open tail masks the literal to the end; a
	// word past the bound is the bound's own row (maskbound_test.go).
	pad := "SELECT 1 /* " + strings.Repeat("p", 900) + " */; "
	cutPw := (pad + "ALTER ROLE app PASSWORD 'Pw17cell" + strings.Repeat("y", 200))[:1000]
	cutURL := (pad + "SELECT dblink_connect('postgresql://app:Pw17url" + strings.Repeat("y", 200))[:1000]
	cutCells := [][]any{{1, cutPw, nil, 1.5}, {2, cutURL, nil, 1.5}}
	cutWant := []string{pad + "ALTER ROLE app PASSWORD '<masked>'", pad + "SELECT dblink_connect('postgresql://app:<masked>"}
	for i, r := range [][][]any{cells, plain, cutCells} {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.custom_results (instance_id, snapshot_at, check_name, status, row_count, columns, rows, rows_kept)
		  VALUES ($1, $2, $3, 'ok', $4, '["n", "text", "none", "figure"]', $5::jsonb, true)`, id, at, fmt.Sprintf("pw%d", i), len(r), string(b)); err != nil {
			t.Fatalf("CUSTOMROWS: the plant: %v", err)
		}
	}
	stored := func(name string) string {
		var s string
		if err := conn.QueryRow(ctx, `SELECT rows::text FROM pgvigil.custom_results WHERE instance_id = $1 AND check_name = $2`, id, name).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	plainBefore := stored("pw1")
	for pass, want := range []int64{2, 0} { // the forms' result and the cut cells' result
		w, err := PasswordPass(ctx, conn, id, nil)
		if err != nil {
			t.Fatalf("CUSTOMROWS: red - the password pass %d failed: %v", pass+1, err)
		}
		if w.Total() != want {
			t.Errorf("CUSTOMROWS: red - the password pass %d changed %d rows, want %d", pass+1, w.Total(), want)
		}
	}
	var got [][]any
	if err := json.Unmarshal([]byte(stored("pw0")), &got); err != nil || len(got) != len(forms) {
		t.Fatalf("CUSTOMROWS: red - the stored rows read back as %d rows (err %v), want %d", len(got), err, len(forms))
	}
	for i, f := range forms {
		s, _ := got[i][1].(string)
		if f.secret != "" && strings.Contains(s, f.secret) {
			t.Errorf("CUSTOMROWS %s: red - the value stands in the stored cell: %q", f.name, s)
		} else if s != f.want {
			t.Errorf("CUSTOMROWS %s: red - the stored cell reads %q, want %q", f.name, s, f.want)
		}
		if got[i][0] != float64(i+1) || got[i][2] != nil || got[i][3] != 1.5 {
			t.Errorf("CUSTOMROWS %s: red - the other cells of the row read %v, want %d, null and 1.5", f.name, got[i], i+1)
		}
	}
	if after := stored("pw1"); after != plainBefore {
		t.Errorf("CUSTOMROWS: red - the plain result changed: %s, was %s", after, plainBefore)
	}
	var cut [][]any
	if err := json.Unmarshal([]byte(stored("pw2")), &cut); err != nil || len(cut) != len(cutWant) {
		t.Fatalf("CUSTOMROWS: red - the cut cells read back as %d rows (err %v), want %d", len(cut), err, len(cutWant))
	}
	for i, want := range cutWant {
		s, _ := cut[i][1].(string)
		if strings.Contains(s, "Pw17") || s != want {
			t.Errorf("CUSTOMROWS cut cell %d: red - the stored cell reads %q, want %q", i+1, s, want)
		}
	}
}
