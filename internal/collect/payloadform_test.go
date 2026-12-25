package collect

import (
	"context"
	"testing"
	"time"
)

// TestLogsPayloadCarriesTheForm: every logs payload of both readers carries exactly one form element, {"kind": "form",
// "form": "road"}, under every setting and on a read that found no event, so the import can tell a payload whose
// events took the road from one made before it. The text policy leaves the element as it is.
func TestLogsPayloadCarriesTheForm(t *testing.T) {
	red := func(f string, a ...any) { t.Errorf("PAYLOADFORM: red - "+f, a...) }
	forms := func(rows []Row) int {
		n := 0
		for _, r := range rows {
			if r["kind"] != "form" {
				continue
			}
			if r["form"] != "road" || len(r) != 2 {
				red("a form element reads %v, want exactly kind form and form road", r)
			}
			n++
		}
		return n
	}
	from := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	lp, err := compilePrefix("%m [%p] %q%u@%d ")
	if err != nil {
		t.Fatal(err)
	}
	line := "2026-12-15 02:00:08.123 PST [4242] app@shop ERROR:  invalid page in block 7 of relation base/16384/16385\n"
	end := time.Date(2026, 12, 15, 2, 0, 8, 123e6, pst)
	for _, mode := range []string{"full", "normalized", "none"} {
		cw := logRows(roadBatch(), "cloudwatch:/g", from, time.UTC, false)
		applyTextPolicy(cw, mode)
		if n := forms(cw); n != 1 {
			red("%s: the CloudWatch reader's payload carries %d form elements, want 1", mode, n)
		}
		d := &memDir{files: map[string]string{"a.log": line}, mod: map[string]time.Time{"a.log": end}}
		sl, err := serverlogRows(context.Background(), d, lp, fixedZone(pst), "serverlog:log", from, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		applyTextPolicy(sl, mode)
		if n := forms(sl); n != 1 {
			red("%s: the server-log reader's payload carries %d form elements, want 1", mode, n)
		}
	}
	if n := forms(logRows(nil, "cloudwatch:/g", from, time.UTC, false)); n != 1 {
		red("a read that found no event: the payload carries %d form elements, want 1", n)
	}
}
