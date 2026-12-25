package web

import (
	"regexp"
	"testing"

	"github.com/aachaemenes/pgvigil/internal/community/kits"
)

// TestCensusNamesTheReadsColumns: pgvigil's own PostgreSQL reads (the community list's queries) hold no pinned run in
// shapes.json, so the census's entries for them are read against their own SQL here: every column the census names
// for a read stands in that read's SQL as its output name (a column or an alias), and every read is named in the
// census (a read it does not name would be withheld whole under normalized and none). A GUARD: green when written.
func TestCensusNamesTheReadsColumns(t *testing.T) {
	n := 0
	for _, tool := range communityTools {
		if tool.Kind != "query" {
			continue
		}
		n++
		if !kits.CensusKnows(tool.ID) {
			t.Errorf("CENSUSREADS: red - the read %s is not in the census: it would be withheld whole", tool.ID)
			continue
		}
		for _, col := range kits.CensusColumns(tool.ID) {
			q := regexp.QuoteMeta(col)
			re := regexp.MustCompile(`(?:\bAS "?` + q + `"?\b|\.` + q + `\b|\bSELECT\s+` + q + `\b|[(,]\s*` + q + `\b)`)
			if !re.MatchString(tool.SQL) {
				t.Errorf("CENSUSREADS: red - the census names %s's %s, which its SQL does not return", tool.ID, col)
			}
		}
	}
	if n != 10 {
		t.Errorf("CENSUSREADS: red - %d reads in the community list, want the ten the census was read from", n)
	}
}
