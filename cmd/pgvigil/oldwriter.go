package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aachaemenes/pgvigil/internal/repo"
)

// migrate and the collectors and web processes of an older release. The repository refuses every collection of a
// collector older than its schema (0062's ensure_instance) and every plan and actions-log write of an older web process
// (serve; 0062's import_plans and import_actions_log), so an older pgvigil stores none of them once migrate has applied
// the files; migrate refuses to start while a session of an older release's connection to the repository stands in the
// repository's database (runMigrate), and reads at its end what can have written in an older release's form while it
// ran (lateWriters): a collector that called ensure_instance before the files committed can have had one collection in
// flight, whose rows can land after a pass read their range.

// migrateEnd runs between migrate's rewrite and its last read of the sessions (a variable so a row can open a session
// there).
var migrateEnd = func(context.Context) {}

// writerList is the sessions as one line names them.
func writerList(ws []repo.Writer) string {
	parts := make([]string, len(ws))
	for i, w := range ws {
		parts[i] = w.Words()
	}
	return strings.Join(parts, "; ")
}

// lateBound is how long lateWriters may take, whatever became of migrate's own context: a SIGINT or SIGTERM during the
// rewrite cancels that context, and the last read and the reopen must still run.
const lateBound = 30 * time.Second

// stampWords is a repository time as a line names it.
func stampWords(at time.Time) string { return at.UTC().Format("2006-01-02 15:04:05.000000") + " UTC" }

// lateWriters reads, after the rewrite, what can have written in an older release's form while migrate ran: the older
// release's sessions, then every instance an ensure_instance call moved at or after since (migrate's start read) - an
// older collector that called ensure_instance before the guard's file committed and left before this read (a one-shot
// collect) leaves no session, but its call moved the instance's last_seen. When a session stands, or a read fails (it
// cannot tell), every instance's password pass is reopened; when only instances were written, theirs; run, collect and
// serve are then refused at their next start until migrate has run on every host whose file names those instances, and
// the error says what to do. The instances are read only when this migrate applied a file (applied): before it the
// repository took the older release's calls, but one that found every file in place was refusing them from its start, so what
// moved an instance since is a collector of this release - another host's, already upgraded. nil when nothing was written. It runs under its own bound (lateBound), detached from ctx's
// cancellation.
func lateWriters(ctx context.Context, r *repo.Repo, since time.Time, applied bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lateBound)
	defer cancel()
	const until = "run, collect and serve are refused at their next start until migrate has run on every host whose file names them"
	late, err := r.OlderWriters(ctx)
	cause, then := "", "run migrate again with no older pgvigil connected"
	switch {
	case err != nil:
		cause = fmt.Sprintf("the older-release sessions could not be read after the rewrite (%v)", err)
	case len(late) > 0:
		cause = "an older pgvigil connected to this repository while migrate ran - " + writerList(late)
		then = "stop it (its pgvigil service, or its web process), then run migrate again"
	case !applied:
		return nil
	default:
		names, n, werr := r.ReopenWrittenSince(ctx, since)
		if werr == nil && len(names) == 0 {
			return nil
		}
		if werr == nil {
			return fmt.Errorf("instance(s) %s written to while migrate ran (each last seen at or after its start, %s): a pgvigil collector "+
				"older than this repository that called it before the guard's file committed can have stored rows after the password pass read "+
				"their range; their password passes are owed again (%d record(s) reopened), so %s: stop every pgvigil collector that writes to "+
				"this repository (the pgvigil service on its host), then run migrate again",
				strings.Join(names, ", "), stampWords(since), n, until)
		}
		cause = fmt.Sprintf("the instances written to while migrate ran could not be read after the rewrite (%v)", werr)
	}
	n, rerr := r.ReopenPasswordPasses(ctx)
	reopened := fmt.Sprintf("every instance's password pass is owed again (%d record(s) reopened), so %s", n, until)
	if rerr != nil {
		reopened = fmt.Sprintf("the password passes could not be reopened (%v): stop every older pgvigil - its collector and its web process - before anything else", rerr)
	}
	return fmt.Errorf("%s; %s: %s", cause, reopened, then)
}
