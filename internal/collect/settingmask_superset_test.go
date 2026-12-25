package collect

import (
	"fmt"
	"testing"
)

// TestHeadReaderCutList prints, for each text of the head form rows and of the lab's forms (with a fixed value),
// whether the head reader cuts it: 'HEADCUT cut <text>' or 'HEADCUT kept <text>'. The same file at an earlier commit
// prints that reader's lines; set side by side by text, a text the earlier reader cut and this one keeps is a reading
// lost (none wanted). It fails nothing itself.
func TestHeadReaderCutList(t *testing.T) {
	var texts []string
	for _, c := range headFormCases {
		texts = append(texts, c.text)
	}
	texts = append(texts, headFormPlain...)
	for _, f := range settingTextForms {
		texts = append(texts, fmt.Sprintf(f, "pgvcutlist"))
	}
	for _, s := range texts {
		_, did := maskCoveredSettings(s)
		w := "kept"
		if did {
			w = "cut"
		}
		t.Logf("HEADCUT %s %q", w, s)
	}
}
