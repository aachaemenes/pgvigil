package collect

import (
	"crypto/md5"
	"encoding/hex"
)

// logEventMaskedKey is the row field that carries an event's key over its settings-masked first line (LogEventRow) to
// applySettingsMask.
const logEventMaskedKey = "event_key_masked"

// logEventKey is a log event's key: md5 over its kind, its stream and its first line (logparse's Key: time text,
// level, pid, message), so an entry read once without its DETAIL or STATEMENT lines and again with them keeps one key
// (0013's fill-in). Under mask_settings on the first line is the masked one: where the mask changes nothing in it the
// key is v0.3.0's byte for byte, and no later line of the entry (STATEMENT, DETAIL) enters it. Its limit: two entries
// equal in time text, level, pid and every byte of the first line before the value make one key.
func logEventKey(kind, stream, firstLine string) string {
	sum := md5.Sum([]byte(kind + "\x00" + stream + "\x00" + firstLine))
	return hex.EncodeToString(sum[:])
}
