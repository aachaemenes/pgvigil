-- 0739: the road's event key, in SQL - the duplicate guard of a log event stored under the query-text policies
-- normalized and none. This file's second part, migrate's rewrite of the rows stored before this version, comes after
-- the maker and calls it.
--
--   1. pgvigil.road_event_key(tag, kind, source, at, pid, level, duration_ms, form): the md5, as 32 hexadecimal digits,
--      of the fields joined by chr(31) in this order - the tag ('road' or 'road-rekeyed'); the kind; the stored source
--      column whole; the time in UTC as YYYY-MM-DD"T"HH24:MI:SS.US, six fraction digits always; the pid in decimal,
--      empty for none; the level, empty for none; the duration as whole microseconds, round(duration_ms * 1000), empty
--      for none; the message form the tag names ('road': the stored form with every OPEN slot as its type's token;
--      'road-rekeyed': the message column as stored). logparse.RoadKey is the same key in Go; the two are its only
--      makers, and a store row reads them equal over a row's stored columns (internal/repo/road_key_test.go).
--
--      THE ROUNDING: Go rounds half to even (math.RoundToEven). PostgreSQL 18's page on the math functions says of
--      round(double precision): "For double precision, the tie-breaking behavior is platform dependent, but 'round to
--      nearest even' is the most common rule." The store row's two ties decide it for the host it runs on, and for no
--      other.
--
--      md5() reads the text's bytes in the database's encoding, so the two makers agree on a UTF8 repository; Go's
--      bytes are UTF-8.
--
-- No literal in the body holds a backslash, so a migrate that pins a function whose source holds one passes this by.
-- EXECUTE follows apply_roles' rules by the function's name.

-- 1.
CREATE OR REPLACE FUNCTION pgvigil.road_event_key(p_tag text, p_kind text, p_source text, p_at timestamptz,
                                                  p_pid int, p_level text, p_duration_ms double precision, p_form text)
RETURNS text LANGUAGE sql STABLE PARALLEL SAFE AS $fn$
  SELECT md5(concat_ws(chr(31),
               coalesce(p_tag, ''),
               coalesce(p_kind, ''),
               coalesce(p_source, ''),
               to_char(p_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US'),
               coalesce(p_pid::text, ''),
               coalesce(p_level, ''),
               coalesce(round(p_duration_ms * 1000)::bigint::text, ''),
               coalesce(p_form, '')))
$fn$;
