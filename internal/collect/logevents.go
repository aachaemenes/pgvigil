package collect

import (
	"crypto/md5"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/aachaemenes/pgvigil/internal/logparse"
)

// logEventRow is one parsed log entry as the log readers store it (logs.go for a cloud log stream, serverlog.go for a
// server's file), stream the stream's or the file's name; its key is logEventKey's over the entry's first line with
// the password mask applied on the whole line (maskPasswordsWhole, as the statement and the detail take it, and as the
// upgrade's pass does: the Go collector alone writes these, so no server copy's word-holding bound applies; no key is
// a digest of an unmasked password; a line the mask leaves keeps
// v0.3.0's key byte for byte). Where the settings mask changes that line further, the key over it rides beside it
// (logEventMaskedKey, a key, never text): applySettingsMask takes it under mask_settings on and drops it in every mode.
func logEventRow(p logparse.Event, source, stream string) Row {
	first := maskPasswordsWhole(p.Key)
	r := Row{
		"kind": "event", "kind_of": string(p.Kind), "at": p.At.UTC(), "pid": p.PID, "client": p.Client,
		"usename": p.User, "datname": p.Database, "duration_ms": nilIfZero(p.DurationMS),
		"statement": nilIfEmpty(maskTextWhole(p.Statement)), "detail": nilIfEmpty(maskTextWhole(p.Detail)),
		"source": source + ":" + stream, "event_key": logEventKey(string(p.Kind), stream, first),
	}
	if m, did := maskCoveredSettings(first); did {
		r[logEventMaskedKey] = logEventKey(string(p.Kind), stream, m)
	}
	if p.Kind == logparse.Slow {
		// a slow statement's first line holds the statement ('duration: ... ms  statement: ...'): the keys under
		// normalized and none ride beside it for applyTextPolicy, so no key is a digest of a literal the policy drops
		// normalized by its statement alone, its head kept as splitSlowHead gives it (the duration and the verb, no
		// statement or portal name), so two statements of one pid and one second whose durations differ keep two keys
		pre, msg := splitFirstLine(first)
		head, stmt := splitSlowHead(msg)
		r[logEventNormKey] = logEventKey(string(p.Kind), stream, pre+head+normalizeSQL(stmt))
		if m, did := maskCoveredSettings(first); did {
			mpre, mmsg := splitFirstLine(m)
			mhead, mstmt := splitSlowHead(mmsg)
			r[logEventNormMaskedKey] = logEventKey(string(p.Kind), stream, mpre+mhead+normalizeSQL(mstmt))
		}
		r[logEventNoneKey] = logEventKey(string(p.Kind), stream, pre+head)
	}
	return r
}

// logEventMaskedKey is the row field that carries an event's key over its masked first line to applySettingsMask.
const logEventMaskedKey = "event_key_masked"

// The keys of a slow statement's event under the text policy, carried to applyTextPolicy (keys, never text): over the
// first line with its statement normalized after the message's head (and over the settings mask's line so, where that
// mask changes it), and over the line's time, level, pid and message head - the duration and the verb (statement,
// execute fetch from, execute, parse or bind) with no prepared statement's or portal's name, which hold no statement
// text and nothing made from it.
const (
	logEventNormKey       = "event_key_normalized"
	logEventNormMaskedKey = "event_key_normalized_masked"
	logEventNoneKey       = "event_key_none"
)

// splitFirstLine cuts a first line (logparse's Key: time text, level, pid, message, joined by '|') before its message.
// A line with fewer parts is all message.
func splitFirstLine(first string) (pre, msg string) {
	parts := strings.SplitN(first, "|", 4)
	if len(parts) < 4 {
		return "", first
	}
	return first[:len(first)-len(parts[3])], parts[3]
}

// slowHeadRE is a slow statement's message head as logparse's durationRE reads it: 'duration: <n> ms', the verb
// ('statement', or 'execute fetch from', 'execute', 'parse' or 'bind' - postgres.c's words for the extended protocol's
// steps), the prepared statement's name and the portal's after an extended verb, and the ': ' postgres.c writes after
// them - the first ': ', since a name may itself hold ':' (node-postgres takes the name it is given).
var slowHeadRE = regexp.MustCompile(`^(duration: [0-9.]+ ms\s+)(statement|execute fetch from|execute|parse|bind)(?: .*?)?(:(?: |$))`)

// splitSlowHead cuts a slow statement's message after its head (slowHeadRE) and returns the head as a key keeps it: the
// duration and the verb, never the statement's or the portal's name (a driver can make the name from the statement's
// text: pgx v5's statement cache names it 'stmtcache_' and a SHA-256 of the SQL in hex). A message with no such head is
// all statement.
func splitSlowHead(msg string) (head, stmt string) {
	m := slowHeadRE.FindStringSubmatchIndex(msg)
	if m == nil {
		return "", msg
	}
	return msg[m[2]:m[3]] + msg[m[4]:m[5]] + msg[m[6]:m[7]], msg[m[1]:]
}

// policyEventKey sets a slow statement's event key to the one its text policy allows and drops the carriers, in every
// mode: under normalized the key over its first line with the statement normalized (the settings mask's variant handed on
// to applySettingsMask in the masked key's place); under none the key over the line's time, level, pid and the head's
// duration and verb (splitSlowHead: never a statement's or a portal's name), with the masked
// key dropped so no key over the line comes back; under full the reader's key as before.
func policyEventKey(r Row, mode string) {
	nk, has := r[logEventNormKey].(string)
	nmk, hasMasked := r[logEventNormMaskedKey].(string)
	ek, _ := r[logEventNoneKey].(string)
	delete(r, logEventNormKey)
	delete(r, logEventNormMaskedKey)
	delete(r, logEventNoneKey)
	if !has {
		return
	}
	switch mode {
	case "normalized":
		r["event_key"] = nk
		if hasMasked {
			r[logEventMaskedKey] = nmk
		} else {
			delete(r, logEventMaskedKey)
		}
	case "none":
		r["event_key"] = ek
		delete(r, logEventMaskedKey)
	}
}

// logEventKey is a log event's key: md5 over its kind, its stream and its first line (logparse's Key: time text,
// level, pid, message), so an entry read once without its DETAIL or STATEMENT lines and again with them keeps one key
// (0013's fill-in). Under mask_settings on the first line is the masked one: where the mask changes nothing in it the
// key is v0.3.0's byte for byte, and no later line of the entry (STATEMENT, DETAIL) enters it. Its limit: two entries
// equal in time text, level, pid and every byte of the first line before the value make one key.
func logEventKey(kind, stream, firstLine string) string {
	sum := md5.Sum([]byte(kind + "\x00" + stream + "\x00" + firstLine))
	return hex.EncodeToString(sum[:])
}
