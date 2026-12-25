package repo

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Writer is a session in the repository's database that carries a name every pgvigil release before this one gives its
// connections to the repository: a collector's (run, collect) or a web process's (serve: its read pool and its action
// door's audit pool).
type Writer struct {
	PID   int
	App   string     // the session's application_name: which older pgvigil it is
	User  *string    // nil when the server does not show it
	Addr  *string    // nil for a local socket, or when the server does not show it (Start is then nil too)
	Start *time.Time // nil when the server does not show the session's details to this login
}

// The application names of the repository connections: oldNames are every release's before this one (the repository
// connection, serve's read pool, serve's audit pool), forced over the DSN by each; this release's own names differ, so
// a session of an old name in the repository's database is an older release's.
const (
	ownRepoName = "pgvigil-repo 0062t"
	// ServeName is serve's read pool, ServeAuditName its action door's audit pool, which writes plans and the actions log
	ServeName      = "pgvigil-serve 0062t"
	ServeAuditName = "pgvigil-serve-audit 0062t"
)

var oldNames = []string{"pgvigil-repo", "pgvigil-serve", "pgvigil-serve-audit",
	"pgvigil-repo 0062", "pgvigil-serve 0062", "pgvigil-serve-audit 0062"} // v0.3.2's

// olderWriterWords are in every refusal of a writer older than the repository (0062: ensure_instance, import_plans,
// import_actions_log).
const olderWriterWords = "older than this repository may not write"

// OlderWriterRefused says whether err is the repository's refusal of a writer older than it - that refusal alone, as
// the server raised it, never another error that quotes its words.
func OlderWriterRefused(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "P0001" && strings.Contains(pe.Message, olderWriterWords)
}

// what is the older process a session's name says it is.
func (w Writer) what() string {
	if strings.HasPrefix(w.App, "pgvigil-repo") {
		return "a collector"
	}
	return "a web process (serve)"
}

// Words is the session as a line names it: its pid and user, and its address and start where the server shows them.
// For a session whose details the server does not show this login (another role's, read without pg_read_all_stats)
// backend_start reads NULL, and the address and start are said to be not shown, never printed empty; a session whose
// start is shown and whose address is NULL came over a local socket.
func (w Writer) Words() string {
	user := "user not shown"
	if w.User != nil {
		user = "user " + *w.User
	}
	if w.Start == nil {
		return fmt.Sprintf("pid %d, %s named %s, %s (its address and start are not shown to this login)", w.PID, w.what(), w.App, user)
	}
	from := "a local socket"
	if w.Addr != nil {
		from = *w.Addr
	}
	return fmt.Sprintf("pid %d, %s named %s, %s, from %s, connected since %s", w.PID, w.what(), w.App, user, from,
		w.Start.UTC().Format("2006-01-02 15:04:05")+" UTC")
}

// olderWritersSQL is every session in this database named as an older release's connection to the repository, this one
// aside.
const olderWritersSQL = `
SELECT pid, application_name, usename::text, host(client_addr), backend_start
  FROM pg_stat_activity
 WHERE datname = current_database() AND application_name = ANY ($1) AND pid <> pg_backend_pid()
 ORDER BY pid`

// OlderWriters is every session of an older release's connection to the repository in this database: a collector or
// a web process (serve) of a release before this one, which writes in that release's form what migrate rewrites. It sees a
// direct connection; behind a pooler it sees the pooler's own connections to the repository, and an older pgvigil that
// holds none at that moment is not seen (its writes then meet the 0062 refusals once that file has committed).
func (r *Repo) OlderWriters(ctx context.Context) ([]Writer, error) {
	rows, err := r.pool.Query(ctx, olderWritersSQL, oldNames)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Writer
	for rows.Next() {
		var w Writer
		if err := rows.Scan(&w.PID, &w.App, &w.User, &w.Addr, &w.Start); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// ReopenPasswordPasses marks every instance's password pass owed again (instance_text_settings.passwords_masked false),
// so run, collect and serve are refused at their next start until migrate has run the pass again on every host whose
// file names the instance; it returns how many records it reopened. migrate calls it, as the repository's owner, when
// an older release's session connected while it ran: such a collector can have stored a row after the pass read its
// range.
func (r *Repo) ReopenPasswordPasses(ctx context.Context) (int64, error) {
	tag, err := r.pool.Exec(ctx, `UPDATE pgvigil.instance_text_settings SET passwords_masked = false WHERE passwords_masked`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// Now is the repository server's clock (now()), the time migrate's start read is taken at.
func (r *Repo) Now(ctx context.Context) (time.Time, error) {
	var at time.Time
	err := r.pool.QueryRow(ctx, `SELECT now()`).Scan(&at)
	return at, err
}

// reopenWrittenSinceSQL is every instance whose row an ensure_instance call moved at or after $1 (its last_seen, which
// every form of ensure_instance sets to now()), by name, with how many of their finished password passes it reopened.
const reopenWrittenSinceSQL = `
WITH w AS (SELECT instance_id, name FROM pgvigil.instances WHERE last_seen >= $1),
     u AS (UPDATE pgvigil.instance_text_settings s SET passwords_masked = false
             FROM w WHERE s.instance_id = w.instance_id AND s.passwords_masked RETURNING s.instance_id)
SELECT w.name, (SELECT count(*) FROM u) FROM w ORDER BY w.name`

// ReopenWrittenSince marks owed again the password pass of every instance an ensure_instance call moved at or after
// since, and returns their names with how many records it reopened. migrate calls it with the time of its start read:
// an older collector that called the six-argument ensure_instance before the guard's file committed, and left before
// migrate's last read (a one-shot collect), leaves no session to see, but its call moved the instance's last_seen, and
// its rows can land after the pass read their range. A later call of this release moves it too, which only adds an
// instance; the read is blind to a write that moves no last_seen.
func (r *Repo) ReopenWrittenSince(ctx context.Context, since time.Time) ([]string, int64, error) {
	rows, err := r.pool.Query(ctx, reopenWrittenSinceSQL, since)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var names []string
	var n int64
	for rows.Next() {
		var name string
		if err := rows.Scan(&name, &n); err != nil {
			return nil, 0, err
		}
		names = append(names, name)
	}
	return names, n, rows.Err()
}

// LatestMigration is the newest migration file this binary embeds, by byte order (the order Migrate applies them in).
func LatestMigration() (string, error) {
	entries, err := fs.ReadDir(migrations, "sql")
	if err != nil {
		return "", err
	}
	latest := ""
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") && e.Name() > latest {
			latest = e.Name()
		}
	}
	return latest, nil
}
