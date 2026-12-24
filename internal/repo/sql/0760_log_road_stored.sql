-- 0760: the road's mark on a stored log event (the personal data mask's road, its read rule).
--
-- Under the query-text policies normalized and none the collector stores a PostgreSQL log event's message, and a
-- message kind's detail, by the road: the form of the one listed sentence that takes the event's first line whole,
-- read with the event's writer at hand (its level, whether it came from a client session, its pid). The web's read rule
-- applies the instance's policy as it stands at the read, and a stored form cannot be told from a line stored as read
-- under full. So the collector marks the rows it stored by the road, and the import stores that mark:
--
--   log_events.road_stored: true where the capture stored the row's message and detail by the road; NULL on every row
--   stored before this file, under full, or by a collector that sends no mark.
--
-- The read rule reads a marked detail as itself and an unmarked one with no writer at hand: a sentence only a process
-- with no client session writes, or one with a slot that must be the writer's own pid, then keeps no detail.
--
-- The import_logs that stands when this file runs is renamed import_logs_pre0760 and wrapped, never written whole
-- again: the standing function stores the events as before, then the wrapper sets the mark on the payload's events that
-- carry it, by the place the standing function stores them under (instance, second, event_key). An event the payload
-- marks and the store already held (a second read of the same entry) is marked too: its stored text is the same form.
-- The collector's grant on import_logs_pre0760 comes off at the join (apply_roles' import_ pattern).
--
-- No literal in the body holds a backslash.

ALTER TABLE pgvigil.log_events ADD COLUMN IF NOT EXISTS road_stored boolean;

COMMENT ON COLUMN pgvigil.log_events.road_stored IS 'True where the collector stored this event''s message and detail by the road (the form of a listed sentence, read with the event''s writer at hand); NULL otherwise. The read rule reads a marked detail as itself.';

DO $$ BEGIN
  IF to_regprocedure('pgvigil.import_logs_pre0760(int, timestamptz, jsonb)') IS NULL THEN
    ALTER FUNCTION pgvigil.import_logs(int, timestamptz, jsonb) RENAME TO import_logs_pre0760;
  END IF;
END $$;

CREATE OR REPLACE FUNCTION pgvigil.import_logs(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pgvigil.import_logs_pre0760(p_instance_id, p_snapshot_at, p_payload);

  UPDATE pgvigil.log_events e
     SET road_stored = true
    FROM (SELECT DISTINCT (r->>'at')::timestamptz AS at, r->>'event_key' AS event_key
            FROM jsonb_array_elements(p_payload) r
           WHERE r->>'kind' = 'event' AND r->>'road_stored' = 'true') m
   WHERE e.instance_id = p_instance_id AND e.snapshot_at = m.at AND e.event_key = m.event_key
     AND e.road_stored IS DISTINCT FROM true;
END $$;

COMMENT ON FUNCTION pgvigil.import_logs(int, timestamptz, jsonb) IS 'The logs import (the standing one renamed import_logs_pre0760) and the road''s mark: the payload''s events marked road_stored are marked in the store.';
