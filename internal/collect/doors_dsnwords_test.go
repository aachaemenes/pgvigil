package collect

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/aachaemenes/pgvigil/internal/actions"
)

// The collector's own doors that parse a PostgreSQL connection string - the heartbeat's pool, serve's collector
// watchdog (whose words the Collector page shows) and a job action's monitoring login - refuse a string pgvigil cannot
// use in pgdsn's words, never in the driver's message (dsnWordsForms: the tails a space, an '&' or an '@' leave).
func TestCollectorDoorsDSNWords(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, f := range dsnWordsForms {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		wait, err := StartHeartbeat(ctx, log, f.dsn, HeartbeatInfo{})
		if wait != nil {
			cancel()
			wait()
		}
		wantDSNWords(t, f.form+": the heartbeat", "the repository dsn", f.words, "", err)

		SetWatchdogOff("")
		Watchdog(ctx, log, f.dsn, func(context.Context) error { return nil })
		wantDSNWords(t, f.form+": the watchdog's words", "the repository dsn", f.words, WatchdogStatus(), nil)

		res := ExecuteJobAction(ctx, actions.Door{Monitor: f.dsn, Actions: "host=127.0.0.1 port=1 user=a dbname=x"}, JobActionRequest{
			InstanceID: 1, Instance: "t", Kind: JobDisable, Scheduler: "pgagent", JobID: 1, JobName: "j",
			Reason: "a row of the test", User: "u",
		})
		wantDSNWords(t, f.form+": a job action", "the monitoring dsn", f.words, res.Detail, nil)
		cancel()
	}
}
