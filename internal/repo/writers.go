package repo

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// The writes that carry a monitored server's text name the writer's newest embedded migration, and the repository
// refuses a writer that names none or one older than its own newest (0062_rewrite_stored_text.sql, 0763): a collector or
// a web process of an older release, left running through an upgrade or on a host nobody upgraded, stores nothing the
// newer release masks. ensure_instance carries it for every collection (EnsureInstance, EnsureInstanceEngine);
// import_plans and import_actions_log carry it themselves, since serve calls them by instance id.

// olderWriterWords are in every one of those refusals.
const olderWriterWords = "older than this repository may not write"

// OlderWriterRefused says whether err is the repository's refusal of a writer older than it - that refusal alone, as
// the server raised it, never another error that quotes its words.
func OlderWriterRefused(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "P0001" && strings.Contains(pe.Message, olderWriterWords)
}

// writerImports are the import functions that take the writer's newest migration as a fourth argument.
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
