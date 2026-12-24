package collect

import (
	"context"
	"time"
)

// logsPayloadForm names the form a logs payload's events were stored by: the road of the personal data mask.
const logsPayloadForm = "road"

// logsFormRow is the form element every logs payload of both readers carries, read or not a single event, so the
// import tells a payload whose events took the road from one a collector made before it.
func logsFormRow() Row { return Row{"kind": "form", "form": logsPayloadForm} }

// readFrom is where a log reader's run starts (both readers: the CloudWatch reader and the server-log reader): the
// stored cursor less the overlap, or the first read's span back from now when no cursor is stored, cut down to its
// whole second in UTC. A stored event's time is then read again whenever any part of its second is, so the import can
// claim a re-read row by its place; a run reads at most one second more. The reader's cursor row carries this start
// as read_from.
func readFrom(ctx context.Context, cursor CursorFunc, source string, now time.Time) (time.Time, error) {
	from := now.Add(-logsFirstRead)
	if t, ok, err := cursor(ctx, source); err != nil {
		return time.Time{}, err
	} else if ok {
		from = t.Add(-logsOverlap)
	}
	return from.UTC().Truncate(time.Second), nil
}
