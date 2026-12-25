package export

import (
	"strings"
	"testing"
)

// TestRowsOutWordsInTheManifest: action_requests.rows_out's note in the manifest says what its NULL is - a run whose
// result was withheld, not a count - so no reader of the file takes it for 0; a column's words come first, then the
// form's own note.
func TestRowsOutWordsInTheManifest(t *testing.T) {
	var words map[string]string
	for _, tb := range tables {
		if tb.Name == "action_requests" {
			words = tb.Words
		}
	}
	if n := manifestNote(words, "rows_out", ""); !strings.Contains(n, "NULL = not shown: the run's result was withheld") {
		t.Errorf("ENDROWS: red - action_requests.rows_out's note reads %q", n)
	}
	if n := manifestNote(map[string]string{"c": "its words"}, "c", "as text"); n != "its words; as text" {
		t.Errorf("ENDROWS: red - a column's words and its form's note read %q, want %q", n, "its words; as text")
	}
}
