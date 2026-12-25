package collect

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// An auto_explain message the log read cut
// short (a run's byte budget, or the newest file's end while the plan is still being written), so the head's
// node-shaped line is the last root the text holds and the real root never arrives - a bound value over several lines
// (input 1, PostgreSQL 16 and later) and a dollar-quoted statement (input 2). Under normalized no plan row the log
// reader makes of it holds either constant: v0.3.2 keeps no text-format plan under normalized. Under full the row is
// kept as read (logged, not judged: full keeps the text as the server wrote it).
func TestCutPlanMessageKeepsNoConstantUnderNormalized(t *testing.T) {
	at := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	lit, pw := "zq-"+"lit", "zq-"+"pw"
	for _, c := range []struct{ name, msg string }{
		{"input 1: a bound value over several lines", "Query Text: INSERT INTO kb (body, owner) VALUES ($1, $2)\n" +
			"Query Parameters: $1 = 'Slow query today:\nSeq Scan on t  (cost=0.00..1.00 rows=1 width=4)\n  ask Dana about " + lit + "\n" +
			"Execution Time: 0.200 ms', $2 = '" + pw + "'"},
		{"input 2: a dollar-quoted statement", "Query Text: INSERT INTO kb (body) VALUES ($b$Slow query:\n" +
			"Seq Scan on t  (cost=0.00..1.00 rows=1 width=4)\n  ask Dana about " + lit + "$b$)"},
	} {
		rows := []Row{{"kind": "event", "kind_of": string(logparse.Plan), "at": at, "duration_ms": 1.5, "datname": "db", "usename": "app", "statement": c.msg}}
		out := planRowsFromLog("serverlog", rows, "normalized")
		for _, r := range out {
			b, _ := json.Marshal(r)
			if strings.Contains(string(b), lit) || strings.Contains(string(b), pw) {
				t.Errorf("F1 ON v0.3.2, %s: kept - a plan row under normalized holds a constant: %s", c.name, b)
			}
		}
		t.Logf("F1 ON v0.3.2, %s: %d plan rows under normalized", c.name, len(out))
		full := planRowsFromLog("serverlog", rows, "full")
		t.Logf("F1 ON v0.3.2, %s: %d plan rows under full", c.name, len(full))
	}
}
