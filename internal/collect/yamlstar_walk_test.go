package collect_test

import (
	"strings"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/alerts"
	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
)

// The two other readers of the configuration file's text - the alerts: block's and the custom: checks' - give the
// same words as Load for a value written after '*' with no anchor, and never the value.
func TestStarErrorThroughEveryReader(t *testing.T) {
	file := []byte("repository:\n  dsn: *W0walkmk\n")
	_, aerr := alerts.Parse(file)
	_, _, cerr := collect.ParseCustomChecks(file, nil)
	for name, err := range map[string]error{"alerts.Parse": aerr, "collect.ParseCustomChecks": cerr} {
		if err == nil {
			t.Errorf("%s took a value written after '*' with no anchor", name)
			continue
		}
		got := err.Error()
		if strings.Contains(got, "W0walkmk") {
			t.Errorf("%s: the error holds the value: %q", name, got)
		}
		if !strings.Contains(got, "yaml: line 2: "+config.StarWords) {
			t.Errorf("%s: got %q, want line 2 and the words", name, got)
		}
	}
}
