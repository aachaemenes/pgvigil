package advisor

import (
	"strconv"
	"strings"
)

// A pg_qualstats older than 2.1 names its own functions and types without a schema inside its index advisor
// (pg_qualstats--2.0.4.sql: 'FROM pg_qualstats() q', pg_qualstats_get_idx_col, '::qual'; 2.1.0 is the first to name
// them through @extschema@), so under pgvigil's fixed path (pgdsn.InstancePath) that advisor stops on 'function
// pg_qualstats() does not exist'. pgvigil does not put the extension's schema in the path for it: the body's catalog
// calls made with no schema would then take an exact match standing there over pg_catalog's own (shown on PostgreSQL
// 14.25 with 2.0.4: a public.array_append(text[], text) made by a role that is no superuser ran as the monitoring
// login), and such an object can outlast every right the schema's ACL shows - left after the right to CREATE is
// revoked, given to a superuser with its SET search_path kept, or standing behind an operator or an aggregate. So the
// run is refused before any call, in words naming the version read and the one cure. At 2.1 and later the call is made
// under the fixed path, where a function another role makes in pg_qualstats' schema is never taken by pg_qualstats'
// own calls: each passes values of exactly its own function's parameter types.

// qualstatsBefore21 says whether a pg_qualstats extversion is older than 2.1, by its first two parts' leading digits.
// A version whose first two parts do not begin with digits is not taken as older.
func qualstatsBefore21(v string) bool {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return false
	}
	num := func(s string) (int, bool) {
		end := 0
		for end < len(s) && s[end] >= '0' && s[end] <= '9' {
			end++
		}
		n, err := strconv.Atoi(s[:end])
		return n, err == nil
	}
	major, ok1 := num(parts[0])
	minor, ok2 := num(parts[1])
	if !ok1 || !ok2 {
		return false
	}
	return major < 2 || major == 2 && minor < 1
}

// qualstatsNeedsAdvType says whether a pg_qualstats extversion is one whose index advisor casts to the extension's type
// adv_quals: 2.1 (pg_qualstats--2.1.0.sql and --2.1.4.sql L551). A later version may need no such type.
func qualstatsNeedsAdvType(v string) bool {
	return v == "2.1" || strings.HasPrefix(v, "2.1.")
}

// qualstatsCure is the one cure, the end of both refusals.
const qualstatsCure = ": DROP EXTENSION pg_qualstats, then CREATE EXTENSION pg_qualstats with the server's pg_qualstats package at 2.1 or later - ALTER EXTENSION UPDATE from 2.0 leaves its advisor broken"

// qualstatsRefusal is the run's words where pg_qualstats' index advisor cannot run, "" where it can: its version v is
// older than 2.1, or it is a 2.1 that does not own the type adv_quals (advType false) - CREATE EXTENSION makes that
// type, no update script from 2.0 does, and the call would only fail with the server's 'type does not exist'. A version
// that does not read as one is not refused: the call is then the fixed path's, where a pg_qualstats older than 2.1 can
// only fail with the server's own error.
func qualstatsRefusal(v string, advType bool) string {
	switch {
	case qualstatsBefore21(v):
		return "this pg_qualstats is " + v + "; the advisor needs 2.1 or later" + qualstatsCure
	case !advType && qualstatsNeedsAdvType(v):
		return "this pg_qualstats is " + v + " without its type adv_quals, as an update from 2.0 leaves it; its advisor cannot run" + qualstatsCure
	}
	return ""
}
