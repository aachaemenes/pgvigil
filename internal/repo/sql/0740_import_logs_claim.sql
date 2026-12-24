-- 0740: the claim - a log entry read again across the upgrade takes the stored row it reads again by its place, never
-- by its key, so the upgrade stores no event twice.
--
-- The upgrade's rewrite re-keys every stored log event of an instance under query_text normalized or none with the
-- tag 'road-rekeyed' (0739's pgvigil.road_event_key over the row's own columns), so a stored row shows by its columns
-- alone that the rewrite re-keyed it. An upgraded collector reads the same entry again inside its overlap and keys it
-- with the tag 'road' over its stored form and its real level, which no re-keyed row holds. The import_logs that stands
-- when this file runs is renamed import_logs_pre0740 and wrapped, never written whole again. Before it runs, the
-- wrapper takes the payload's entries whose event_key the store does not hold and pairs them with the re-keyed rows of
-- the same instance, source and second:
--
--   1. first inside each (source, second, pid), entries and rows each ranked by event_key;
--   2. then the entries and rows left inside each (source, second), ranked the same way.
--
-- A stored row is a candidate only when its second is not before the payload's read_from for its cursor source (an
-- event row's source is '<cursor source>:<stream or file>'); a payload with no read_from claims nothing. Each paired
-- row is rewritten whole from its entry - every column the insert writes, the key and the level among them - and keeps
-- its snapshot_at, so it stays in its month's partition; the standing function then finds the entry stored under its
-- own key and inserts the unpaired entries as before. A row the rewrite did not re-key is never claimed, so a row of
-- this release is never taken by a later entry of its second. Its cost: one ranked pairing per import over the stored
-- rows of the payload's own seconds, and the key recomputed for those rows alone.
--
-- No literal in the body holds a backslash.

DO $$ BEGIN
  IF to_regprocedure('pgvigil.import_logs_pre0740(int, timestamptz, jsonb)') IS NULL THEN
    ALTER FUNCTION pgvigil.import_logs(int, timestamptz, jsonb) RENAME TO import_logs_pre0740;
  END IF;
END $$;

CREATE OR REPLACE FUNCTION pgvigil.import_logs(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtext('pgvigil.import_logs'), p_instance_id);

  CREATE TEMP TABLE pgv_log_claim_in ON COMMIT DROP AS
  SELECT DISTINCT ON (r->>'at', r->>'event_key')
         (r->>'at')::timestamptz AS at, r->>'kind_of' AS kind, (r->>'pid')::int AS pid, r->>'client' AS client,
         r->>'usename' AS usename, r->>'datname' AS datname, (r->>'duration_ms')::float8 AS duration_ms,
         r->>'statement' AS statement, r->>'detail' AS detail, r->>'source' AS source, r->>'event_key' AS event_key,
         r->>'level' AS level, r->>'message' AS message
    FROM jsonb_array_elements(p_payload) r WHERE r->>'kind' = 'event'
   ORDER BY r->>'at', r->>'event_key', length(coalesce(r->>'statement', '') || coalesce(r->>'detail', '')) DESC;

  CREATE TEMP TABLE pgv_log_claim_ent ON COMMIT DROP AS
  SELECT i.at, i.source, i.pid, i.event_key
    FROM pgv_log_claim_in i
    JOIN (SELECT r->>'source' AS source, (r->>'read_from')::timestamptz AS read_from
            FROM jsonb_array_elements(p_payload) r
           WHERE r->>'kind' = 'cursor' AND r->>'read_from' IS NOT NULL) c
      ON starts_with(i.source, c.source || ':') AND i.at >= c.read_from
   WHERE NOT EXISTS (SELECT 1 FROM pgvigil.log_events e
                      WHERE e.instance_id = p_instance_id AND e.snapshot_at = i.at AND e.event_key = i.event_key);

  -- a stored row is named by its partition and its place in it: two re-keyed rows can share one key
  CREATE TEMP TABLE pgv_log_claim_row ON COMMIT DROP AS
  SELECT e.snapshot_at AS at, e.source, e.pid, e.event_key, e.tableoid AS part, e.ctid AS place
    FROM pgvigil.log_events e
   WHERE e.instance_id = p_instance_id
     AND (e.snapshot_at, e.source) IN (SELECT DISTINCT n.at, n.source FROM pgv_log_claim_ent n)
     AND e.event_key = pgvigil.road_event_key('road-rekeyed', e.kind, e.source, e.snapshot_at, e.pid, e.level,
                                              e.duration_ms, e.message);

  -- 1. inside each (source, second, pid)
  CREATE TEMP TABLE pgv_log_claim_pair ON COMMIT DROP AS
  SELECT n.at, n.event_key AS new_key, w.part, w.place
    FROM (SELECT x.*, row_number() OVER (PARTITION BY x.source, x.at, x.pid ORDER BY x.event_key) AS k
            FROM pgv_log_claim_ent x) n
    JOIN (SELECT y.*, row_number() OVER (PARTITION BY y.source, y.at, y.pid ORDER BY y.event_key) AS k
            FROM pgv_log_claim_row y) w
      ON w.source = n.source AND w.at = n.at AND w.pid IS NOT DISTINCT FROM n.pid AND w.k = n.k;

  -- 2. the entries and rows left, inside each (source, second)
  INSERT INTO pgv_log_claim_pair (at, new_key, part, place)
  SELECT n.at, n.event_key, w.part, w.place
    FROM (SELECT x.*, row_number() OVER (PARTITION BY x.source, x.at ORDER BY x.event_key) AS k
            FROM pgv_log_claim_ent x
           WHERE NOT EXISTS (SELECT 1 FROM pgv_log_claim_pair p WHERE p.at = x.at AND p.new_key = x.event_key)) n
    JOIN (SELECT y.*, row_number() OVER (PARTITION BY y.source, y.at ORDER BY y.event_key) AS k
            FROM pgv_log_claim_row y
           WHERE NOT EXISTS (SELECT 1 FROM pgv_log_claim_pair p WHERE p.part = y.part AND p.place = y.place)) w
      ON w.source = n.source AND w.at = n.at AND w.k = n.k;

  UPDATE pgvigil.log_events e
     SET kind = i.kind, pid = i.pid, client = i.client, usename = i.usename, datname = i.datname,
         duration_ms = i.duration_ms, statement = i.statement, detail = i.detail, source = i.source,
         event_key = i.event_key, level = i.level, message = i.message
    FROM pgv_log_claim_pair p
    JOIN pgv_log_claim_in i ON i.at = p.at AND i.event_key = p.new_key
   WHERE e.instance_id = p_instance_id AND e.snapshot_at = p.at AND e.tableoid = p.part AND e.ctid = p.place;

  DROP TABLE pgv_log_claim_pair, pgv_log_claim_row, pgv_log_claim_ent, pgv_log_claim_in;

  PERFORM pgvigil.import_logs_pre0740(p_instance_id, p_snapshot_at, p_payload);
END $$;

COMMENT ON FUNCTION pgvigil.import_logs(int, timestamptz, jsonb) IS 'The logs import (0079''s, renamed import_logs_pre0740) wrapped by the claim: an entry read again across the upgrade takes the re-keyed stored row it reads again by its place (source, second, pid; then source, second), from the payload''s read_from on, before the standing import runs.';
