// Package repo writes to the pgvigil repository database.
//
// The schema lives in repo/sql as numbered migration files embedded in the
// binary; Migrate applies the ones not yet recorded in pgvigil.schema_version.
// Each collection has an import function pgvigil.import_<name>(instance_id,
// snapshot_at, payload jsonb) that unpacks a JSONB array of rows into its
// tables, so the collector never knows the table shapes.
package repo

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aachaemenes/pgvigil/internal/config"
	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/aachaemenes/pgvigil/internal/secrets"
)

//go:embed sql/*.sql
var migrations embed.FS

// Repo is an open repository.
type Repo struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

// SetLog names the logger Migrate writes its warnings to (slog's default when none is set).
func (r *Repo) SetLog(l *slog.Logger) { r.log = l }

func (r *Repo) logger() *slog.Logger {
	if r.log != nil {
		return r.log
	}
	return slog.Default()
}

// Open connects to the repository.
func Open(ctx context.Context, dsn string) (*Repo, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("repository dsn is empty (env or file indirection resolved to nothing)")
	}
	cfg, err := pgdsn.ParsePool(dsn, "the repository dsn")
	if err != nil {
		return nil, err
	}
	// not an older release's name (oldNames): migrate tells this release's sessions from theirs by it
	cfg.ConnConfig.RuntimeParams["application_name"] = ownRepoName
	pool, err := pgdsn.NewPool(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("repository: %w", err)
	}
	return &Repo{pool: pool}, nil
}

// Close releases the pool.
func (r *Repo) Close() { r.pool.Close() }

// migrateLockKey is the advisory lock that serialises concurrent migrates
// (a collector restarted by systemd while an operator runs `pgvigil migrate`).
const migrateLockKey int64 = 7265471133001

// schemaVersionDDL is the bootstrap every migrate runs before the files (and 'migrate -print' prints).
const schemaVersionDDL = `CREATE SCHEMA IF NOT EXISTS pgvigil;
CREATE TABLE IF NOT EXISTS pgvigil.schema_version (
  version    text PRIMARY KEY,
  applied_at timestamptz NOT NULL DEFAULT now()
);`

// Migrate applies pending migration files in name order; returns how many ran.
// The whole run holds a session advisory lock on one dedicated connection, so a
// second migrate waits and then finds nothing to do. Then the partitions ahead (0271, N4),
// once that connection is back in the pool (a one-connection pool needs it).
func (r *Repo) Migrate(ctx context.Context) (int, error) {
	applied, err := r.migrateFiles(ctx)
	if err != nil {
		return applied, err
	}
	r.aheadAfterMigrate(ctx)
	return applied, nil
}

// migrateFiles is Migrate's files under its lock, on one connection it releases on return.
func (r *Repo) migrateFiles(ctx context.Context) (int, error) {
	c, err := r.pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("migrate: %w", err)
	}
	defer c.Release()
	if _, err := c.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrateLockKey); err != nil {
		return 0, fmt.Errorf("migrate lock: %w", err)
	}
	defer func() { _, _ = c.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, migrateLockKey) }()

	if _, err := c.Exec(ctx, schemaVersionDDL); err != nil {
		return 0, fmt.Errorf("schema_version: %w", err)
	}
	info, warn, err := repositoryJITOff(ctx, c.Conn())
	if err != nil {
		return 0, fmt.Errorf("repository jit setting: %w", err)
	}
	if info != "" {
		r.logger().Info(info)
	}
	if warn != "" {
		r.logger().Warn(warn)
	}
	names, err := migrationNames()
	if err != nil {
		return 0, err
	}
	applied := 0
	for _, n := range names {
		var exists bool
		if err := c.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pgvigil.schema_version WHERE version = $1)`, n).Scan(&exists); err != nil {
			return applied, err
		}
		if exists {
			continue
		}
		body, err := migrations.ReadFile("sql/" + n)
		if err != nil {
			return applied, err
		}
		tx, err := c.Begin(ctx)
		if err != nil {
			return applied, err
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			_ = tx.Rollback(ctx)
			return applied, fmt.Errorf("migration %s: %w", n, err)
		}
		// the file's Go step (remask.go's goSteps), in the same transaction, before the file is recorded
		if step := goSteps[n]; step != nil {
			if err := step(ctx, tx); err != nil {
				_ = tx.Rollback(ctx)
				return applied, fmt.Errorf("migration %s, its Go step: %w", n, err)
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pgvigil.schema_version (version) VALUES ($1)`, n); err != nil {
			_ = tx.Rollback(ctx)
			return applied, err
		}
		// re-apply the access contract inside the same transaction: CREATE OR REPLACE resets
		// SECURITY DEFINER, so an import function replaced by this file must not commit without it
		var hasRoles bool
		if err := tx.QueryRow(ctx, `SELECT to_regprocedure('pgvigil.apply_roles()') IS NOT NULL`).Scan(&hasRoles); err != nil {
			_ = tx.Rollback(ctx)
			return applied, err
		}
		if hasRoles {
			if _, err := tx.Exec(ctx, `SELECT pgvigil.apply_roles()`); err != nil {
				_ = tx.Rollback(ctx)
				return applied, fmt.Errorf("apply_roles after %s: %w", n, err)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return applied, err
		}
		applied++
	}
	return applied, nil
}

// jitOffStatement is the statement that turns jit off for every new session of the repository database db.
func jitOffStatement(db string) string {
	return "ALTER DATABASE " + pgx.Identifier{db}.Sanitize() + " SET jit = off"
}

// repositoryJITOff runs on every migrate, before the files: it sets jit = off on the repository database, so every
// NEW session there plans without jit - Grafana's login, psql, a BI tool and pgvigil's own processes alike. The
// findings view (a union of many arms) and the heavy functions cross jit_above_cost even on a near-empty store, and
// each read then spends its time compiling with LLVM (a 55 s read against 0.5 s without jit, PostgreSQL 18). Serve's
// own pool already starts with jit off, and the sender's heavy functions carry SET jit = off; this covers the rest.
// A database-level jit entry already there is the site's own choice and is left alone: off in any spelling
// PostgreSQL takes (off, false, no, 0, any case) is nothing to do; any other value is kept and named in an info line
// with pgvigil's statement. With no entry it writes one when the current role owns the database (or is a
// superuser) and says so in an info line; otherwise it returns the warning that prints the statement for the
// database's owner - unless no session would compile here anyway (the server's own jit off, or no LLVM module). A
// login role's own setting or a session's startup parameter still wins over the database's (a site that wants jit
// on for a login sets it there). The setting reaches NEW sessions only: an open connection keeps its jit until it
// reconnects. PostgreSQL before 11 has no jit: nothing to do. A refused ALTER is a warning, never a failed migrate.
func repositoryJITOff(ctx context.Context, c *pgx.Conn) (info, warn string, err error) {
	var db string
	var version int
	var mayAlter bool
	var entry *string
	if err := c.QueryRow(ctx, `SELECT d.datname,
       current_setting('server_version_num')::int,
       pg_has_role(current_user, d.datdba, 'USAGE') OR coalesce((SELECT r.rolsuper FROM pg_roles r WHERE r.rolname = current_user), false),
       (SELECT substr(x, 5) FROM pg_db_role_setting s, unnest(s.setconfig) x
         WHERE s.setdatabase = d.oid AND s.setrole = 0 AND x LIKE 'jit=%' LIMIT 1)
  FROM pg_database d
 WHERE d.datname = current_database()`).Scan(&db, &version, &mayAlter, &entry); err != nil {
		return "", "", err
	}
	if version < 110000 {
		return "", "", nil
	}
	stmt := jitOffStatement(db)
	if entry != nil {
		if on, ok := pgBool(*entry); ok && !on {
			return "", "", nil
		}
		return fmt.Sprintf("the repository database %s sets jit = %s itself: migrate leaves a database's own setting alone; with jit on, its findings and other heavy reads compile with LLVM (seconds each) in every session that does not turn jit off. pgvigil's default is %s;", db, *entry, stmt), "", nil
	}
	if !mayAlter {
		compiles, err := jitCompiles(ctx, c)
		if err != nil {
			return "", "", err
		}
		if !compiles {
			return "", "", nil
		}
		return "", fmt.Sprintf("the repository database %s runs its sessions with the server's jit setting: this login does not own it, so migrate cannot turn jit off there; the findings and other heavy reads of other logins (Grafana, psql) may spend seconds compiling each read. The database's owner runs once: %s;", db, stmt), nil
	}
	if _, err := c.Exec(ctx, stmt); err != nil {
		return "", fmt.Sprintf("the repository database %s: %s was refused (%v); the database's owner runs it once", db, stmt, err), nil
	}
	return fmt.Sprintf("the repository database %s: jit set off for its new sessions (%s); a connection already open keeps its setting until it reconnects", db, stmt), "", nil
}

// jitCompiles: whether a session that sets no jit of its own could compile with jit on this server - its LLVM module
// loads (pg_jit_available() asked with jit on for the transaction alone: it answers true only while jit is on in the asking
// session) and the server's own jit is on. The server's value is known only when this session's value comes from the
// server (its source default, configuration file, command line, environment variable or override); a value from a
// role, a database or a startup parameter hides it, and then the answer is yes (the warning is kept).
func jitCompiles(ctx context.Context, c *pgx.Conn) (bool, error) {
	tx, err := c.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var source, val string
	if err := tx.QueryRow(ctx, `SELECT source, reset_val FROM pg_settings WHERE name = 'jit'`).Scan(&source, &val); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('jit', 'on', true)`); err != nil { // SET LOCAL's effect, on the repository
		return false, err
	}
	var available bool
	if err := tx.QueryRow(ctx, `SELECT pg_jit_available()`).Scan(&available); err != nil {
		return false, err
	}
	if !available {
		return false, nil
	}
	switch source {
	case "default", "configuration file", "command line", "environment variable", "override":
		on, ok := pgBool(val)
		return !ok || on, nil
	}
	return true, nil
}

// pgBool reads a setting's value as PostgreSQL's parse_bool does: on / off, true / false, yes / no, 1 / 0, the
// unique prefixes of true, false, yes and no ("t", "fa", "n"), "of" for off, any case and surrounding space; ok is
// false for anything else ("o" alone is ambiguous).
func pgBool(v string) (val, ok bool) {
	s := strings.ToLower(strings.TrimSpace(v))
	switch {
	case s == "":
		return false, false
	case s == "on", s == "1":
		return true, true
	case s == "0", len(s) >= 2 && prefixOf(s, "off"):
		return false, true
	case prefixOf(s, "true"), prefixOf(s, "yes"):
		return true, true
	case prefixOf(s, "false"), prefixOf(s, "no"):
		return false, true
	}
	return false, false
}

// prefixOf: s is a leading part of word ("fa" of "false").
func prefixOf(s, word string) bool { return len(s) <= len(word) && word[:len(s)] == s }

// migrationNames is the embedded migration files in name order, the order Migrate applies them in.
func migrationNames() ([]string, error) {
	entries, err := fs.ReadDir(migrations, "sql")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// schemaState is SchemaCurrent's answer from the embedded names (in name order) and the names the store lacks:
// current when none of them is missing, else false and the first missing one in name order; a missing name this
// binary does not carry is not counted. Current names the newest embedded migration.
func schemaState(names, missing []string) (bool, string) {
	lacks := make(map[string]bool, len(missing))
	for _, m := range missing {
		lacks[m] = true
	}
	for _, n := range names {
		if lacks[n] {
			return false, n
		}
	}
	if len(names) == 0 {
		return true, ""
	}
	return true, names[len(names)-1]
}

// LatestMigration is the newest migration this binary carries (the last embedded file in name order).
func LatestMigration() (string, error) {
	names, err := migrationNames()
	if err != nil || len(names) == 0 {
		return "", err
	}
	return names[len(names)-1], nil
}

// schemaMissingFile is the embedded migration that creates pgvigil.schema_missing ("" when none does).
func schemaMissingFile(names []string) string {
	for _, n := range names {
		if b, err := migrations.ReadFile("sql/" + n); err == nil && strings.Contains(string(b), "FUNCTION pgvigil.schema_missing(") {
			return n
		}
	}
	return ""
}

// SchemaCurrent reports whether every embedded migration is applied, through SECURITY DEFINER functions the
// collector role may call; `pgvigil run` checks this instead of migrating, so the daemon runs with the collector
// login. It asks the store which embedded names schema_version lacks, so a lower-numbered file that arrives after a
// higher one was applied reads behind (Migrate applies every missing file, not only the ones above the newest); the
// name is then the first missing migration, and the newest embedded one when the store is current.
// A store from before the file that creates schema_missing() cannot say which files it lacks (the collector cannot
// read schema_version): it is behind by that file alone, and the name is the newest embedded migration, as it always
// was. A store that records that file but has no such function (one migrated by an earlier build of it) is an error
// that names the repair.
func (r *Repo) SchemaCurrent(ctx context.Context) (bool, string, error) {
	return SchemaCurrentWith(ctx, r.pool)
}

// sqlSchemaMissingRead: schema_missing's own body over schema_version, for a login that reads the tables (serve's
// pgvigil_reader has SELECT on schema_version but no EXECUTE on schema_missing: apply_roles gives that to the collector)
const sqlSchemaMissingRead = `SELECT coalesce(array_agg(u.n ORDER BY u.n), '{}'::text[])
  FROM unnest($1::text[]) AS u(n)
 WHERE NOT EXISTS (SELECT 1 FROM pgvigil.schema_version v WHERE v.version = u.n)`

// SchemaCurrentRead is SchemaCurrentWith for a login that reads the tables and may not call the collector's
// functions: serve's UI login (B6.2 part c #1: /readyz on the UI pool). The same answer: current, or the first
// embedded name the store lacks.
func SchemaCurrentRead(ctx context.Context, q RowQuerier) (bool, string, error) {
	names, err := migrationNames()
	if err != nil {
		return false, "", err
	}
	var missing []string
	if err := q.QueryRow(ctx, sqlSchemaMissingRead, names).Scan(&missing); err != nil {
		latest := ""
		if len(names) > 0 {
			latest = names[len(names)-1]
		}
		return false, latest, fmt.Errorf("schema check (pgvigil.schema_version): %w", err)
	}
	ok, name := schemaState(names, missing)
	return ok, name, nil
}

// RowQuerier is what SchemaCurrentWith reads through: a pool, a connection or a transaction
type RowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// SchemaCurrentWith is SchemaCurrent over any pool or connection (B6.4: serve's /readyz reads it on the UI pool)
func SchemaCurrentWith(ctx context.Context, q RowQuerier) (bool, string, error) {
	names, err := migrationNames()
	if err != nil {
		return false, "", err
	}
	latest := ""
	if len(names) > 0 {
		latest = names[len(names)-1]
	}
	var missing []string
	err = q.QueryRow(ctx, `SELECT pgvigil.schema_missing($1::text[])`, names).Scan(&missing)
	if err == nil {
		ok, name := schemaState(names, missing)
		return ok, name, nil
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42883" { // 42883: undefined_function
		return false, latest, fmt.Errorf("schema check (run 'pgvigil migrate' as the repository owner first): %w", err)
	}
	var have *string
	if err := q.QueryRow(ctx, `SELECT pgvigil.schema_latest()`).Scan(&have); err != nil {
		return false, latest, fmt.Errorf("schema check (run 'pgvigil migrate' as the repository owner first): %w", err)
	}
	defines := schemaMissingFile(names)
	if have == nil || defines == "" || *have < defines {
		return false, latest, nil
	}
	return false, latest, fmt.Errorf("schema check: pgvigil.schema_missing() does not exist although %s is applied (a store migrated by an earlier build of that file): "+
		"as the repository owner run DELETE FROM pgvigil.schema_version WHERE version = '%s' and then 'pgvigil migrate' to run it again", defines, defines)
}

// InventoryGeneration is the page's instance list's generation (0122; config.WatchInventory polls it).
func (r *Repo) InventoryGeneration(ctx context.Context) (int64, error) {
	var g int64
	err := r.pool.QueryRow(ctx, `SELECT pgvigil.admin_inventory_generation()`).Scan(&g)
	return g, err
}

// JobExclusion is a live command exclusion that reaches an instance: its id and its pattern as typed (F8's road).
type JobExclusion struct {
	ID      int64
	Pattern string
}

// JobCommandExclusions reads the live command exclusions that reach an instance - its own and the fleet's (0741's
// import_job_command_exclusions, SECURITY DEFINER: the collector's door) - for the collector to match each job's command as
// read, before the instance's text policy cuts it.
func (r *Repo) JobCommandExclusions(ctx context.Context, instanceID int) ([]JobExclusion, error) {
	rows, err := r.pool.Query(ctx, `SELECT exclusion_id, pattern FROM pgvigil.import_job_command_exclusions($1)`, instanceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobExclusion
	for rows.Next() {
		var e JobExclusion
		if err := rows.Scan(&e.ID, &e.Pattern); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// NamesHeld answers, for one instance, whether each name is held under its type ('role': a role its roles collection
// read; 'database': a database its databases collection read), in order - the store's membership function
// pgvigil.import_names_held, SECURITY DEFINER: the collector's door, which answers held or not and never hands back a list.
// The collector's mask of a failed login's user and database (collect.FailedLoginNames) is its caller.
func (r *Repo) NamesHeld(ctx context.Context, instanceID int, types, names []string) ([]bool, error) {
	var held []bool
	err := r.pool.QueryRow(ctx, `SELECT pgvigil.import_names_held($1, $2, $3)`, instanceID, types, names).Scan(&held)
	return held, err
}

// Inventory is the page's instance list and its generation, read in one statement (0193's admin_inventory(),
// SECURITY DEFINER: the collector holds no SELECT; one row of NULLs beside the generation when the list is empty) and
// one scan shared with serve's reader (config.InventorySQL / ScanInventory), with each instance's own
// settings (0263's admin_instance_settings(), ST5a) in the same snapshot.
func (r *Repo) Inventory(ctx context.Context) ([]config.PageInstance, int64, error) {
	rows, err := r.pool.Query(ctx, config.InventorySQL)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	return config.ScanInventory(rows)
}

// TextSettings is one instance's query_text and mask_settings as a configuration file states them.
type TextSettings struct {
	Name         string `json:"name"`
	QueryText    string `json:"query_text"`
	MaskSettings string `json:"mask_settings"`
}

// TextSettingsOf is an instance's query_text and mask_settings as its configuration states them, the defaults where it is
// silent (config.Validate fills both for a file's instance; a page's, or one built in code, may not say them).
func TextSettingsOf(in config.Instance) TextSettings {
	ts := TextSettings{Name: in.Name, QueryText: in.QueryText, MaskSettings: in.MaskSettings}
	if ts.QueryText == "" {
		ts.QueryText = config.DefaultQueryText
	}
	if ts.MaskSettings == "" {
		ts.MaskSettings = "on"
	}
	return ts
}

// TextSettingsOwed asks the store, through the collector's door pgvigil.import_text_settings (0062), which of the
// file's instances may not be collected: one line per instance, its name and the reason in words. An instance first
// seen after the upgrade and holding no settings row gets one from want.
func (r *Repo) TextSettingsOwed(ctx context.Context, want []TextSettings) ([]string, error) {
	b, err := json.Marshal(want)
	if err != nil {
		return nil, err
	}
	rows, err := r.pool.Query(ctx, `SELECT instance_name, owed FROM pgvigil.import_text_settings($1::jsonb)`, string(b))
	if err != nil {
		return nil, fmt.Errorf("the stored-text check (run 'pgvigil migrate' as the repository owner first): %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n, why string
		if err := rows.Scan(&n, &why); err != nil {
			return nil, err
		}
		out = append(out, n+": "+why)
	}
	return out, rows.Err()
}

// EnsureInstance upserts a PostgreSQL instance's row and returns its id.
func (r *Repo) EnsureInstance(ctx context.Context, name, platform, serverVersion string, versionNum int, isReplica bool, tags []string) (int, error) {
	return r.EnsureInstanceEngine(ctx, "postgres", name, platform, serverVersion, versionNum, isReplica, tags)
}

// EnsureInstanceEngine is EnsureInstance for an instance of a named engine ("postgres" or "sqlserver"); the repository
// refuses a name already stored under the other engine. It names this binary's newest embedded migration: the repository
// refuses a collector whose newest is older than its own (0763), so a collector of an older release writes nothing to a
// repository a newer one migrated.
func (r *Repo) EnsureInstanceEngine(ctx context.Context, engine, name, platform, serverVersion string, versionNum int, isReplica bool, tags []string) (int, error) {
	latest, err := LatestMigration()
	if err != nil {
		return 0, err
	}
	var id int
	err = r.pool.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, $2, $3, $4, $5, $6, $7, $8::text)`,
		name, platform, serverVersion, versionNum, isReplica, tags, engine, latest).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("ensure_instance %s: %w", name, err)
	}
	return id, nil
}

// Import hands a collection's rows to its import function. The server log reader's read goes in parts
// (importLogReadParts): one read of its whole budget of short lines can pass what one jsonb array may hold.
func (r *Repo) Import(ctx context.Context, instanceID int, collection string, snapshotAt time.Time, rows []map[string]any) error {
	if collection == "serverlog" {
		_, err := r.importLogReadParts(ctx, instanceID, collection, snapshotAt, rows, ImportPartMaxJSON)
		return err
	}
	return r.importCall(ctx, instanceID, collection, snapshotAt, rows)
}

// importCall hands rows to the collection's import function in one call: one transaction.
func (r *Repo) importCall(ctx context.Context, instanceID int, collection string, snapshotAt time.Time, rows []map[string]any) error {
	payload, err := json.Marshal(rows)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", collection, err)
	}
	if !validIdent(collection) {
		return fmt.Errorf("collection name %q is not a valid identifier", collection)
	}
	q, args, err := ImportCall(collection, instanceID, snapshotAt, string(payload))
	if err != nil {
		return err
	}
	for attempt := 1; ; attempt++ {
		if attempt > 1 {
			countRetry(ctx) // the run's counter (retries.go): collector_runs.retries (N4); not counted when a cancel cut the pause
		}
		_, err = r.pool.Exec(ctx, q, args...)
		if err == nil || attempt == ImportDeadlockTries || !IsDeadlock(err) || ctx.Err() != nil {
			return err
		}
		// An import that makes a new month's partition holds the parent table's lock until it ends, and another
		// import that already holds a shared row (query_text) can wait on it: PostgreSQL ends one of the two
		// with 40P01 and rolls it back whole, so taking it again is safe and stores it once.
		r.logger().Warn("an import was ended by a deadlock; taking it again", "collection", collection,
			"instance_id", instanceID, "snapshot_at", snapshotAt, "attempt", attempt)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt) * 150 * time.Millisecond):
		}
	}
}

// ImportDeadlockTries is how many times Import (and the demo seed's importer) runs one import that PostgreSQL ends with a deadlock.
const ImportDeadlockTries = 3

// IsDeadlock reports whether PostgreSQL ended the statement's transaction as a deadlock's victim (SQLSTATE 40P01).
func IsDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40P01"
}

// MSSQLSettings returns the settings a SQL Server collection reads by (task 408): pgvigil.<fn>(instance_id), fn an
// import_ function of the collection (0159's import_mssql_security_parts), as JSON.
func (r *Repo) MSSQLSettings(ctx context.Context, instanceID int, fn string) ([]byte, error) {
	if !validIdent(fn) {
		return nil, fmt.Errorf("settings function %q is not a valid identifier", fn)
	}
	var b []byte
	if err := r.pool.QueryRow(ctx, fmt.Sprintf(`SELECT pgvigil.%s($1)::text`, fn), instanceID).Scan(&b); err != nil {
		return nil, fmt.Errorf("%s: %w", fn, err)
	}
	return b, nil
}

// writerImports are the import functions whose three-argument form 0062 refuses - the writes a web process (serve)
// makes by instance id, never through ensure_instance, into places the password pass rewrites: their four-argument
// form names the writer's newest embedded migration (LatestMigration).
var writerImports = map[string]bool{"plans": true, "actions_log": true}

// ImportCall is the call of collection's import function with its arguments: the instance id, the time and the payload,
// and for a writer import (writerImports) the writer's newest embedded migration as the fourth. collection is the
// caller's own constant, never input.
func ImportCall(collection string, instanceID int, at time.Time, payload string) (string, []any, error) {
	if !writerImports[collection] {
		return fmt.Sprintf(`SELECT pgvigil.import_%s($1, $2, $3::jsonb)`, collection), []any{instanceID, at, payload}, nil
	}
	w, err := LatestMigration()
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf(`SELECT pgvigil.import_%s($1, $2, $3::jsonb, $4::text)`, collection), []any{instanceID, at, payload, w}, nil
}

// LogCursor returns how far a log source was read for an instance (false: never).
func (r *Repo) LogCursor(ctx context.Context, instanceID int, source string) (time.Time, bool, error) {
	var t *time.Time
	if err := r.pool.QueryRow(ctx, `SELECT pgvigil.log_cursor($1, $2)`, instanceID, source).Scan(&t); err != nil {
		return time.Time{}, false, fmt.Errorf("log_cursor: %w", err)
	}
	if t == nil {
		return time.Time{}, false, nil
	}
	return *t, true, nil
}

// MSSQLCursor returns how far a SQL Server source was read for an instance (pgvigil.mssql_cursor; found false: never).
func (r *Repo) MSSQLCursor(ctx context.Context, instanceID int, source string) (fileName string, fileOffset int64, lastEventAt time.Time, lastSeq int64, found bool, err error) {
	var f *string
	var off, seq *int64
	var at *time.Time
	rows, err := r.pool.Query(ctx, `SELECT file_name, file_offset, last_event_at, last_seq FROM pgvigil.import_mssql_cursor($1, $2)`, instanceID, source)
	if err != nil {
		return "", 0, time.Time{}, 0, false, fmt.Errorf("mssql_cursor: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return "", 0, time.Time{}, 0, false, rows.Err()
	}
	if err := rows.Scan(&f, &off, &at, &seq); err != nil {
		return "", 0, time.Time{}, 0, false, fmt.Errorf("mssql_cursor: %w", err)
	}
	if f != nil {
		fileName = *f
	}
	if off != nil {
		fileOffset = *off
	}
	if at != nil {
		lastEventAt = *at
	}
	if seq != nil {
		lastSeq = *seq
	}
	return fileName, fileOffset, lastEventAt, lastSeq, true, nil
}

// MSSQLSeqCursor returns how far a one-number cursor source of a SQL Server instance was read (pgvigil.mssql_hadr_cursor;
// false: never). The Agent job history reads on from it.
func (r *Repo) MSSQLSeqCursor(ctx context.Context, instanceID int, source string) (int64, bool, error) {
	var n *int64
	if err := r.pool.QueryRow(ctx, `SELECT pgvigil.mssql_hadr_cursor($1, $2)`, instanceID, source).Scan(&n); err != nil {
		return 0, false, fmt.Errorf("mssql_hadr_cursor: %w", err)
	}
	if n == nil {
		return 0, false, nil
	}
	return *n, true, nil
}

// MSSQLCounterList returns an instance's SQL Server counter list (pgvigil.import_mssql_counter_list, task 401): the
// defaults, pgvigil.yaml's lines (yaml, a JSON array the runner builds) and Admin's rows, the narrowest scope winning.
func (r *Repo) MSSQLCounterList(ctx context.Context, instanceID int, yaml []byte) ([]byte, error) {
	var b []byte
	if err := r.pool.QueryRow(ctx, `SELECT pgvigil.import_mssql_counter_list($1, $2::jsonb)::text`, instanceID, string(yaml)).Scan(&b); err != nil {
		return nil, fmt.Errorf("import_mssql_counter_list: %w", err)
	}
	return b, nil
}

// LogCollection records when a collection ran and how it ended.
func (r *Repo) LogCollection(ctx context.Context, instanceID int, collection string, snapshotAt time.Time, d time.Duration, status, note string) error {
	_, err := r.pool.Exec(ctx, `SELECT pgvigil.log_collection($1, $2, $3, $4, $5, $6)`,
		instanceID, collection, snapshotAt, int(d.Milliseconds()), status, nullIfEmpty(note))
	return err
}

// LogCollectionStage is LogCollection with where the run failed (0198): 'import' when the write into the repository
// failed, a batch collection's refused part included; "" names none (the stage is then read from the note).
func (r *Repo) LogCollectionStage(ctx context.Context, instanceID int, collection string, snapshotAt time.Time, d time.Duration, status, note, stage string) error {
	_, err := r.pool.Exec(ctx, `SELECT pgvigil.log_collection($1, $2, $3, $4, $5, $6, $7::text)`,
		instanceID, collection, snapshotAt, int(d.Milliseconds()), status, nullIfEmpty(note), nullIfEmpty(stage))
	return err
}

// LogConnectFailure records a collection that could not connect to its instance (task 177 D30, the 'server unreachable'
// finding of 0118): the instance found by its name, the collection's row an error noted 'connect: <err>'. An instance
// with no row (one of pgvigil.yaml never reached) gets it with the configuration's engine, platform and tags, so it is
// recorded from its first read as a page instance is (0122 makes that row at the add); an inactive one is left alone
// (pgvigil.import_connect_failure).
func (r *Repo) LogConnectFailure(ctx context.Context, name, engine, platform string, tags []string, collection string, at time.Time, d time.Duration, cause error) error {
	if tags == nil {
		tags = []string{}
	}
	_, err := r.pool.Exec(ctx, `SELECT pgvigil.import_connect_failure($1, $2, $3, $4, $5, $6, $7, $8)`, name, collection, at, int(d.Milliseconds()), cause.Error(),
		engine, platform, tags)
	return err
}

// LogSecretFailure records a run whose login's password could not be read from AWS Secrets Manager, or whose secret
// the connect's rule refused (task B24e): the collection's error on the instance (made first when it has no row
// yet), never a connect failure - the server was not asked, so 'server unreachable' must not count it. The note is
// 'secret: ' and the *secrets.ReadError's own words (never the connect's 'connect <name>:' wrapping, which
// 0192's view would cut wrongly).
func (r *Repo) LogSecretFailure(ctx context.Context, name, engine, platform string, tags []string, collection string, at time.Time, d time.Duration, cause error) error {
	if tags == nil {
		tags = []string{}
	}
	if platform == "" {
		platform = "auto"
	}
	note := cause.Error()
	var se *secrets.ReadError
	if errors.As(cause, &se) {
		note = se.Error()
	}
	var id int
	err := r.pool.QueryRow(ctx, `SELECT instance_id FROM pgvigil.instances WHERE name = $1`, name).Scan(&id)
	if err != nil {
		latest, err := LatestMigration()
		if err != nil {
			return err
		}
		if err := r.pool.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, $2, NULL::text, NULL::int, false, $3::text[], $4, $5::text)`, name, platform, tags, engine, latest).Scan(&id); err != nil {
			return err
		}
	}
	return r.LogCollection(ctx, id, collection, at, d, "error", "secret: "+note)
}

// LogRunFailure records a run that connected but failed before the instance's row was read (the server's version read,
// Detect) as that collection's error noted 'detect: <err>' (the run status and Collection Health see it as
// they see any failed run; 0118's 'server unreachable' reads only 'connect: ' notes). An instance with no row of this
// engine, or an inactive one, is left alone (pgvigil.import_run_failure, 0166).
func (r *Repo) LogRunFailure(ctx context.Context, name, engine, collection string, at time.Time, d time.Duration, cause error) error {
	_, err := r.pool.Exec(ctx, `SELECT pgvigil.import_run_failure($1, $2, $3, $4, $5, $6)`, name, engine, collection, at, int(d.Milliseconds()), cause.Error())
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// validIdent allows only lower-case letters, digits and underscores (collection names).
func validIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c == '_':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// Purge calls pgvigil.purge(days) as the connected login (the owner's: the function is granted to
// nobody else) and returns the count it reports, partitions dropped plus rows deleted.
func (r *Repo) Purge(ctx context.Context, days int) (int64, error) {
	var n int64
	if err := r.pool.QueryRow(ctx, `SELECT pgvigil.purge($1)`, days).Scan(&n); err != nil {
		return 0, fmt.Errorf("purge: %w", err)
	}
	return n, nil
}

// SetHoursRetention sets an hours table's own retention (pgvigil.hours_retention, 0139): the days its monthly
// partitions are kept, apart from purge's -days. Only a table the store already lists is set (an unknown name is
// refused with the known ones).
func (r *Repo) SetHoursRetention(ctx context.Context, table string, days int) error {
	tag, err := r.pool.Exec(ctx, `UPDATE pgvigil.hours_retention SET days = $2, changed_at = now() WHERE table_name = $1`, table, days)
	if err != nil {
		return fmt.Errorf("hours retention: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var known string
		_ = r.pool.QueryRow(ctx, `SELECT coalesce(string_agg(table_name, ', ' ORDER BY table_name), 'none') FROM pgvigil.hours_retention`).Scan(&known)
		return fmt.Errorf("hours retention: no hours table %q (the store has: %s)", table, known)
	}
	return nil
}

// HoursRetention is every hours table of pgvigil.hours_retention (0139) with its days; empty on a store without it.
func (r *Repo) HoursRetention(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	var have bool
	if err := r.pool.QueryRow(ctx, `SELECT to_regclass('pgvigil.hours_retention') IS NOT NULL`).Scan(&have); err != nil || !have {
		return out, err
	}
	rows, err := r.pool.Query(ctx, `SELECT table_name, days FROM pgvigil.hours_retention`)
	if err != nil {
		return nil, fmt.Errorf("hours retention: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		var d int
		if err := rows.Scan(&n, &d); err != nil {
			return nil, err
		}
		out[n] = d
	}
	return out, rows.Err()
}

// PurgeCandidates lists the monthly partitions under schema pgvigil that purge(days) would drop,
// by the function's own rule: the month after the partition's (UTC) lies before now minus days - an hours table's
// (pgvigil.hours_retention, 0139) by its own days, or by hours[table] when given (purge -hours, before it is set).
// It takes every partitioned series in the schema, so a series the function does not yet name
// would be listed though kept. The month is parsed only from a name that ends in one, inside a CASE: the server may test
// a WHERE's conditions on every pg_class row before the join, in any order, and a TOAST table pg_toast_<six digits>
// ending in no month (the database past OID 100,000) failed the whole list with 22008 (proof-purge's OID row).
// purge()'s floor is the function's rule too: the alert log is kept 90 days at least and the findings history
// findings_history_days() at least, whatever days says (task 403a, S2) - a store with findings_history_days() (0154)
// has that purge() (the release migration 0300_join_release3.sql; both arrive with v0.4.0), an older store neither.
func (r *Repo) PurgeCandidates(ctx context.Context, days int, hours map[string]int) ([]string, error) {
	var have, floor bool
	if err := r.pool.QueryRow(ctx, `SELECT to_regclass('pgvigil.hours_retention') IS NOT NULL,
	                                       to_regprocedure('pgvigil.findings_history_days()') IS NOT NULL`).Scan(&have, &floor); err != nil {
		return nil, fmt.Errorf("purge candidates: %w", err)
	}
	base := `$1::int`
	if floor {
		base = `CASE p.relname WHEN 'alert_log' THEN greatest($1::int, 90)
                            WHEN 'findings_history' THEN greatest($1::int, pgvigil.findings_history_days()) ELSE $1::int END`
	}
	age := base
	if have { // a store from before 0139 has no hours tables
		age = `coalesce((SELECT o.d FROM unnest($2::text[], $3::int[]) o(t, d) WHERE o.t = p.relname),
                    (SELECT h.days FROM pgvigil.hours_retention h WHERE h.table_name = p.relname), ` + base + `)`
	}
	names, ages := []string{}, []int{}
	for t, d := range hours {
		names, ages = append(names, t), append(ages, d)
	}
	rows, err := r.pool.Query(ctx, `
SELECT c.relname
  FROM pg_inherits i
  JOIN pg_class c ON c.oid = i.inhrelid
  JOIN pg_class p ON p.oid = i.inhparent
  JOIN pg_namespace ns ON ns.oid = p.relnamespace
 WHERE ns.nspname = 'pgvigil'
   AND c.relname ~ '_[0-9]{4}(0[1-9]|1[0-2])$'
   AND (CASE WHEN c.relname ~ '_[0-9]{4}(0[1-9]|1[0-2])$' THEN to_date(right(c.relname, 6) || '01', 'YYYYMMDD') END
        + interval '1 month') AT TIME ZONE 'UTC'
       < now() - make_interval(days => `+age+`)
   AND cardinality($2::text[]) = cardinality($3::int[])
 ORDER BY c.relname`, days, names, ages)
	if err != nil {
		return nil, fmt.Errorf("purge candidates: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// JobStatsHeal builds the job statistics' hours (0139) of every instance still waiting - a failed rollup, a lapsed
// history import, the first build after the upgrade (pgvigil.job_stats_pending) - each instance in its own statement
// and transaction (job_stats_heal_one), never all in one. It returns the instances built, their hour rows and the
// instances that failed (they stay for the next run; the failure goes to the collection log as a trigger's does). A
// store without 0139 heals nothing.
func (r *Repo) JobStatsHeal(ctx context.Context) (instances int, hourRows int64, failed int, err error) {
	var have bool
	if err := r.pool.QueryRow(ctx, `SELECT to_regprocedure('pgvigil.job_stats_pending()') IS NOT NULL`).Scan(&have); err != nil || !have {
		return 0, 0, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT i FROM pgvigil.job_stats_pending() i`)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("job statistics pending: %w", err)
	}
	var ids []int32
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, 0, 0, fmt.Errorf("job statistics pending: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, 0, fmt.Errorf("job statistics pending: %w", err)
	}
	for _, id := range ids {
		var n int64
		if err := r.pool.QueryRow(ctx, `SELECT pgvigil.job_stats_heal_one($1)`, id).Scan(&n); err != nil {
			if ctx.Err() != nil {
				return instances, hourRows, failed, ctx.Err()
			}
			failed++
			// recorded as a trigger's failure is (0139's job_stats_failed: per source, merged into the instance's dirty
			// range, a 'rollup failed' row at most once an hour - the Collector page's finding reads it); an instance
			// whose first build failed has no range yet: its whole range is queued again
			_, _ = r.pool.Exec(ctx, `SELECT pgvigil.job_stats_failed($1, s.source, s.from_at, s.to_at, 'in pgvigil purge: ' || $2)
			                           FROM (SELECT d.source, d.from_at, d.to_at FROM pgvigil.job_stats_dirty d WHERE d.instance_id = $1
			                                 UNION ALL
			                                 SELECT x, '-infinity'::timestamptz, 'infinity'::timestamptz FROM unnest(ARRAY['mssql_job_runs', 'job_runs']) x
			                                  WHERE NOT EXISTS (SELECT 1 FROM pgvigil.job_stats_dirty d WHERE d.instance_id = $1)) s`,
				id, err.Error())
			continue
		}
		instances++
		hourRows += n
	}
	return instances, hourRows, failed, nil
}

// ReplicationHourlyHeal builds the replication hours (0150) of every instance still waiting - a dirty range, or
// samples and no first build queued (pgvigil.replication_hourly_pending) - each instance in its own statements and
// transactions, never all in one: first its month partitions (replication_hourly_months, committed by itself: making
// a partition locks the whole hours table, and inside a build's long transaction that lock would hold every other
// instance's rollup), then replication_hourly_heal_one (no budget: the instance's imports meanwhile mark their hours
// and go on). It returns the instances built, their hour rows and the instances that failed (they stay for the next
// run; the failure goes to the collection log as a trigger's does). A store without 0150 heals nothing.
func (r *Repo) ReplicationHourlyHeal(ctx context.Context) (instances int, hourRows int64, failed int, err error) {
	var have bool
	if err := r.pool.QueryRow(ctx, `SELECT to_regprocedure('pgvigil.replication_hourly_pending()') IS NOT NULL`).Scan(&have); err != nil || !have {
		return 0, 0, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT i FROM pgvigil.replication_hourly_pending() i`)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("replication hours pending: %w", err)
	}
	var ids []int32
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, 0, 0, fmt.Errorf("replication hours pending: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, 0, fmt.Errorf("replication hours pending: %w", err)
	}
	for _, id := range ids {
		var n int64
		_, herr := r.pool.Exec(ctx, `SELECT pgvigil.replication_hourly_months($1)`, id)
		if herr == nil {
			herr = r.pool.QueryRow(ctx, `SELECT pgvigil.replication_hourly_heal_one($1)`, id).Scan(&n)
		}
		if herr != nil {
			if ctx.Err() != nil {
				return instances, hourRows, failed, ctx.Err()
			}
			failed++
			// recorded as a trigger's failure is (0150's replication_hourly_failed: merged into the instance's 'mark'
			// range, a 'rollup failed' row at most once an hour); an instance whose first build failed has no range
			// yet: the range of its stored samples is marked (the next run then builds that range as the first build
			// and once more as this mark - accepted: a second pass costs time only, and a failed first build is rare)
			_, _ = r.pool.Exec(ctx, `SELECT pgvigil.replication_hourly_failed($1, s.from_at, s.to_at, 'in pgvigil purge: ' || $2)
			                           FROM (SELECT d.from_at, d.to_at FROM pgvigil.replication_hourly_dirty d WHERE d.instance_id = $1
			                                 UNION ALL
			                                 SELECT min(x.snapshot_at), max(x.snapshot_at) FROM pgvigil.replication_sample x
			                                  WHERE x.instance_id = $1
			                                    AND NOT EXISTS (SELECT 1 FROM pgvigil.replication_hourly_dirty d WHERE d.instance_id = $1)
			                                 HAVING min(x.snapshot_at) IS NOT NULL) s`,
				id, herr.Error())
			continue
		}
		instances++
		hourRows += n
	}
	return instances, hourRows, failed, nil
}

// AzureDBHourMonths makes this month's and the next month's partition of the Azure SQL Database hours (0167) for
// 'pgvigil purge', whether or not an instance waits for a heal, in one transaction under lock_timeout 5 s: a CREATE
// ... PARTITION OF takes ACCESS EXCLUSIVE on the hours' parent, so it is made here, never by an import's trigger
// waiting behind a long reader. A month not made now (the error, for the caller's warning)
// is made by a later run - a month ahead leaves about 30 - or, failing every run, by the trigger itself. A store
// without 0167 makes nothing.
func (r *Repo) AzureDBHourMonths(ctx context.Context) error {
	var have bool
	if err := r.pool.QueryRow(ctx, `SELECT to_regprocedure('pgvigil.mssql_azuredb_hour_partition(timestamp with time zone)') IS NOT NULL`).Scan(&have); err != nil || !have {
		return err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT pgvigil.mssql_azuredb_hour_partition(now()), pgvigil.mssql_azuredb_hour_partition(now() + interval '1 month')`); err != nil {
		return fmt.Errorf("azure hours' months: %w", err)
	}
	return tx.Commit(ctx)
}

// AzureDBHoursHeal builds the hours of Azure SQL Database's resource minutes (0167, task B2a-N2) of every instance
// still waiting - the first build after the upgrade (minutes stored before 0167), a failed rollup
// (pgvigil.mssql_azuredb_hour_pending) - each instance in its own statement and transaction
// (mssql_azuredb_hour_heal_one), never all in one, so no import waits on one long transaction. It returns the
// instances built, their hour rows and the instances that failed (they stay for the next run, recorded as a trigger's
// failure is). A store without 0167 heals nothing.
func (r *Repo) AzureDBHoursHeal(ctx context.Context) (instances int, hourRows int64, failed int, err error) {
	var have bool
	if err := r.pool.QueryRow(ctx, `SELECT to_regprocedure('pgvigil.mssql_azuredb_hour_pending()') IS NOT NULL`).Scan(&have); err != nil || !have {
		return 0, 0, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT i FROM pgvigil.mssql_azuredb_hour_pending() i`)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("azure hours pending: %w", err)
	}
	var ids []int32
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, 0, 0, fmt.Errorf("azure hours pending: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, 0, fmt.Errorf("azure hours pending: %w", err)
	}
	for _, id := range ids {
		var n int64
		if err := r.pool.QueryRow(ctx, `SELECT pgvigil.mssql_azuredb_hour_heal_one($1)`, id).Scan(&n); err != nil {
			if ctx.Err() != nil {
				return instances, hourRows, failed, ctx.Err()
			}
			failed++
			_, _ = r.pool.Exec(ctx, `SELECT pgvigil.mssql_azuredb_hour_failed($1, coalesce(d.from_at, '-infinity'), coalesce(d.to_at, 'infinity'), 'in pgvigil purge: ' || $2)
			                           FROM (SELECT 1) one LEFT JOIN pgvigil.mssql_azuredb_hour_dirty d ON d.instance_id = $1`, id, err.Error())
			continue
		}
		instances++
		hourRows += n
	}
	return instances, hourRows, failed, nil
}
