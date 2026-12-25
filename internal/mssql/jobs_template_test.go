package mssql

import (
	"strings"
	"testing"
)

// TestJobHistoryReadsTheTemplate (B2 of the personal data mask): the job history read takes each row's message
// template from sys.messages in the same read - the server's own text for its number, 1 to 49999, English (1033),
// never the filled text - so the policy can keep it under normalized; a user-defined number (50000 or more) or none
// takes no template. Read on the statement's text, both orders.
func TestJobHistoryReadsTheTemplate(t *testing.T) {
	for _, forward := range []bool{true, false} {
		q := jobHistorySQL(forward)
		for _, want := range []string{"AS message_template", "sys.messages", "language_id = 1033", "BETWEEN 1 AND 49999"} {
			if !strings.Contains(q, want) {
				t.Errorf("JOBTMPL: red - the history read (forward %v) holds no %q", forward, want)
			}
		}
	}
}
