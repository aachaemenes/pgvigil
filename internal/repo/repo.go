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
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/aachaemenes/pgvigil/internal/pgdsn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed sql/*.sql
var migrations embed.FS

// Repo is an open repository.
type Repo struct {
	pool *pgxpool.Pool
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
	// not an older release's name (oldRepoName): migrate tells this release's sessions from theirs by it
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

// Migrate applies pending migration files in name order; returns how many ran.
// The whole run holds a session advisory lock on one dedicated connection, so a
// second migrate waits and then finds nothing to do.
func (r *Repo) Migrate(ctx context.Context) (int, error) {
	c, err := r.pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("migrate: %w", err)
	}
	defer c.Release()
	if _, err := c.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrateLockKey); err != nil {
		return 0, fmt.Errorf("migrate lock: %w", err)
	}
	defer func() { _, _ = c.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, migrateLockKey) }()

	if _, err := c.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS pgvigil;
CREATE TABLE IF NOT EXISTS pgvigil.schema_version (
  version    text PRIMARY KEY,
  applied_at timestamptz NOT NULL DEFAULT now()
);`); err != nil {
		return 0, fmt.Errorf("schema_version: %w", err)
	}
	entries, err := fs.ReadDir(migrations, "sql")
	if err != nil {
		return 0, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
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

// SchemaCurrent reports whether every embedded migration is applied, through a
// SECURITY DEFINER function the collector role may call; `pgvigil run` checks
// this instead of migrating, so the daemon runs with the collector login.
func (r *Repo) SchemaCurrent(ctx context.Context) (bool, string, error) {
	latest, err := LatestMigration()
	if err != nil {
		return false, "", err
	}
	var have *string
	if err := r.pool.QueryRow(ctx, `SELECT pgvigil.schema_latest()`).Scan(&have); err != nil {
		return false, latest, fmt.Errorf("schema check (run 'pgvigil migrate' as the repository owner first): %w", err)
	}
	return have != nil && *have >= latest, latest, nil
}

// TextSettings is one instance's query_text and mask_settings as a configuration file states them.
type TextSettings struct {
	Name         string `json:"name"`
	QueryText    string `json:"query_text"`
	MaskSettings string `json:"mask_settings"`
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

// EnsureInstance upserts the instance row and returns its id. It names this binary's newest embedded migration: the
// repository refuses a collector whose newest migration is older than its own (0062), so a collector of an older release
// writes nothing to a repository a newer one migrated.
func (r *Repo) EnsureInstance(ctx context.Context, name, platform, serverVersion string, versionNum int, isReplica bool, tags []string) (int, error) {
	latest, err := LatestMigration()
	if err != nil {
		return 0, err
	}
	var id int
	err = r.pool.QueryRow(ctx, `SELECT pgvigil.ensure_instance($1, $2, $3, $4, $5, $6, 'postgres', $7::text)`,
		name, platform, serverVersion, versionNum, isReplica, tags, latest).Scan(&id)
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
	_, err = r.pool.Exec(ctx, q, args...)
	return err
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

// LogCollection records when a collection ran and how it ended.
func (r *Repo) LogCollection(ctx context.Context, instanceID int, collection string, snapshotAt time.Time, d time.Duration, status, note string) error {
	_, err := r.pool.Exec(ctx, `SELECT pgvigil.log_collection($1, $2, $3, $4, $5, $6)`,
		instanceID, collection, snapshotAt, int(d.Milliseconds()), status, nullIfEmpty(note))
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

// PurgeCandidates lists the monthly partitions under schema pgvigil that purge(days) would drop,
// by the function's own rule: the month after the partition's (UTC) lies before now minus days.
// It takes every partitioned series in the schema, so a series the function does not yet name
// would be listed though kept.
func (r *Repo) PurgeCandidates(ctx context.Context, days int) ([]string, error) {
	rows, err := r.pool.Query(ctx, `
SELECT c.relname
  FROM pg_inherits i
  JOIN pg_class c ON c.oid = i.inhrelid
  JOIN pg_class p ON p.oid = i.inhparent
  JOIN pg_namespace ns ON ns.oid = p.relnamespace
 WHERE ns.nspname = 'pgvigil'
   AND c.relname ~ '_[0-9]{6}$'
   AND (to_date(right(c.relname, 6) || '01', 'YYYYMMDD') + interval '1 month') AT TIME ZONE 'UTC' < now() - make_interval(days => $1)
 ORDER BY c.relname`, days)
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
