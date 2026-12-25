package logparse

import (
	"crypto/md5"
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"time"
)

// The two tags of a road key's first field. 'road' is the key a collector makes for an entry it reads under the
// query-text policies normalized and none, over the message's stored form with every OPEN slot as its type's token.
// 'road-rekeyed' is the key migrate gives a row stored before this version, over the message column as stored, held
// names in place: from a stored row alone no maker can tell which run of the text was an OPEN slot, so the tag says
// which of the two a key is and the import can recompute a re-keyed row's key from the row's own columns.
const (
	RoadTag        = "road"
	RoadRekeyedTag = "road-rekeyed"
)

// roadSep stands between the key's fields: a PostgreSQL text cannot hold the NUL the older keys used.
const roadSep = "\x1f"

// RoadAt is the event's time as the road stores it: in UTC, truncated to the microsecond. The store keeps a
// timestamptz to the microsecond and rounds a longer fraction, so a collector that stores the time it parsed would
// store one value and key another; it stores RoadAt's value instead, and RoadKey reads the same one.
func RoadAt(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// RoadKey is the event key of the road: the md5, as 32 hexadecimal digits, of these fields joined by 0x1F, in this
// order - the tag (RoadTag or RoadRekeyedTag, so no key of this form equals an older key); the kind; the stored source
// column whole (a file's name can hold ':', so a stream is never cut from it); the time as RoadAt stores it, written
// YYYY-MM-DDTHH:MM:SS with six fraction digits always; the pid in decimal, empty for none; the stored level, empty for
// none; the duration as whole microseconds in decimal, rounded half to even, empty for none; and the message form the
// tag names. Nothing the row does not store goes in: never the statement or the detail. pgvigil.road_event_key (0739)
// makes the same key in SQL from a row's columns; these two are the key's only makers.
func RoadKey(tag, kind, source string, at time.Time, pid *int, level string, durationMS *float64, form string) string {
	p, d := "", ""
	if pid != nil {
		p = strconv.Itoa(*pid)
	}
	if durationMS != nil {
		d = strconv.FormatInt(int64(math.RoundToEven(*durationMS*1000)), 10)
	}
	b := strings.Join([]string{tag, kind, source, RoadAt(at).Format("2006-01-02T15:04:05.000000"), p, level, d, form}, roadSep)
	sum := md5.Sum([]byte(b))
	return hex.EncodeToString(sum[:])
}
