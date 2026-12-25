-- 0759: the store's membership function, the collector's door for the names a server log line names (design 5 of the
-- personal data mask, the stored name's first slice). Under the query-text policies normalized and none a failed
-- login's user and database are stored as written only when the instance holds that name; the collector asks the
-- store, name by name, and never reads a list. The failed sign-ins rule's view (pgaudit_rule_hits) is re-made at the
-- end so an object_like pattern never takes the stored mark '<role>'.
--
--   pgvigil.import_names_held(instance_id, types[], names[]): for each (type, name) in order, whether the instance
--   holds the name under that type - a role = a present rolname of pgvigil.role_attributes, a database = a present
--   datname of pgvigil.databases - byte for byte (no case folding, no trimming). Any other type is never held. Two
--   lists of different lengths are refused.
--
-- ITS REACH: a collector login learns whether a name it passes is a held role or database name of an instance id it
-- passes - never a list and never another column; another instance's names only by guessing them, any number in one
-- call, for any instance id.
--
-- THE DOOR: the collector's door by its name. apply_roles' 'import\_%' branch makes every such function SECURITY
-- DEFINER with the pinned search_path and grants EXECUTE to pgvigil_collector alone at every migrate; the reader is on
-- no grant of it (its rule is failed_login_shown, which never calls this one). The lines below give the same at this
-- file's own run. No literal in the body holds a backslash.

CREATE OR REPLACE FUNCTION pgvigil.import_names_held(p_instance_id int, p_types text[], p_names text[])
RETURNS boolean[] LANGUAGE plpgsql STABLE AS $fn$
BEGIN
  IF coalesce(cardinality(p_types), 0) <> coalesce(cardinality(p_names), 0) THEN
    RAISE EXCEPTION 'import_names_held: % types for % names', coalesce(cardinality(p_types), 0), coalesce(cardinality(p_names), 0);
  END IF;
  RETURN coalesce((
    SELECT array_agg(CASE n.t
                       WHEN 'role' THEN EXISTS (SELECT 1 FROM pgvigil.role_attributes r
                                                 WHERE r.instance_id = p_instance_id AND r.rolname = n.nm AND r.is_present)
                       WHEN 'database' THEN EXISTS (SELECT 1 FROM pgvigil.databases d
                                                     WHERE d.instance_id = p_instance_id AND d.datname = n.nm AND d.is_present)
                       ELSE false END ORDER BY n.i)
      FROM unnest(p_types, p_names) WITH ORDINALITY AS n(t, nm, i)), '{}'::boolean[]);
END
$fn$;
ALTER FUNCTION pgvigil.import_names_held(int, text[], text[]) SECURITY DEFINER SET search_path = pgvigil, pg_catalog, pg_temp;
REVOKE ALL ON FUNCTION pgvigil.import_names_held(int, text[], text[]) FROM PUBLIC;
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pgvigil_collector') THEN
    GRANT EXECUTE ON FUNCTION pgvigil.import_names_held(int, text[], text[]) TO pgvigil_collector;
  END IF;
END $$;

-- pgvigil.failed_login_shown(instance_id, type, name, all_full, full_ids): THE READ RULE of a failed login's user
-- ('role') or database ('database') - the same held test as import_names_held - for every reader that shows them (the Audit
-- page, the report's failed logins, the Logs page). The instance's query_text policy NOW is serve's (its door set), so
-- the reader passes it: all_full true when every instance is under full, else full_ids the instances under full. The
-- name as stored where the instance is under full, or holds the name, or the name is empty; '<role>' / '<database>'
-- otherwise - so a name stored while the instance was under full shows as its mark once the instance is moved to
-- normalized or none, and a reader that groups by the name puts every unheld name in one row. An instance in neither
-- list, and a NULL flag, read as not full (the mask fails closed). Not a door: the reader reads both tables already.
CREATE OR REPLACE FUNCTION pgvigil.failed_login_shown(p_instance_id int, p_type text, p_name text, p_all_full boolean, p_full int[])
RETURNS text LANGUAGE sql STABLE AS $fn$
  SELECT CASE
           WHEN p_name IS NULL OR p_name = '' THEN p_name
           WHEN coalesce(p_all_full, false) OR p_instance_id = ANY (coalesce(p_full, '{}'::int[])) THEN p_name
           WHEN p_type = 'role' AND EXISTS (SELECT 1 FROM pgvigil.role_attributes r
                                             WHERE r.instance_id = p_instance_id AND r.rolname = p_name AND r.is_present) THEN p_name
           WHEN p_type = 'database' AND EXISTS (SELECT 1 FROM pgvigil.databases d
                                                 WHERE d.instance_id = p_instance_id AND d.datname = p_name AND d.is_present) THEN p_name
           WHEN p_type = 'database' THEN '<database>'
           ELSE '<role>' END
$fn$;

-- pgaudit_rule_hits, re-made from its one maker's text (0100_pg_audit.sql L334-361; no other file of any branch makes
-- it) with one change in its AUTH_FAIL arm: an object_like pattern never takes the stored mark '<role>' (a failed
-- login's user under normalized and none when the instance does not hold the name typed), so a pattern such as
-- '%role%' counts no unheld sign-in. A rule with no object_like still counts every failed login.
CREATE OR REPLACE VIEW pgvigil.pgaudit_rule_hits AS
SELECT i.instance_id, r.rule_id, r.name, r.what, r.severity, r.min_count, r.window_minutes, h.hits, h.last_at, h.sample
  FROM pgvigil.instances i
  CROSS JOIN pgvigil.pgaudit_rules r
  CROSS JOIN LATERAL (
    SELECT count(*)::bigint AS hits, max(e.at) AS last_at,
           (array_agg(e.line ORDER BY e.at DESC))[1:5] AS sample
      FROM (
        SELECT a.snapshot_at AS at,
               to_char(a.snapshot_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || ' UTC ' || coalesce(nullif(a.usename, ''), '?') || '@' || coalesce(nullif(a.datname, ''), '?')
                 || ' ' || a.command || coalesce(' ' || a.object_name, '') || coalesce(' -> ' || a.target_role, '') AS line
          FROM pgvigil.pgaudit_events a
         WHERE r.what <> 'AUTH_FAIL' AND a.instance_id = i.instance_id AND a.class = r.what
           AND a.snapshot_at > now() - make_interval(mins => r.window_minutes)
           AND (r.command_like IS NULL OR a.command ILIKE r.command_like)
           AND (r.object_like IS NULL OR a.object_name ILIKE r.object_like OR a.target_role ILIKE r.object_like
                OR EXISTS (SELECT 1 FROM unnest(string_to_array(a.target_role, ', ')) g(n) WHERE g.n ILIKE r.object_like))
        UNION ALL
        SELECT l.snapshot_at,
               to_char(l.snapshot_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || ' UTC ' || coalesce(nullif(l.usename, ''), '?') || '@' || coalesce(nullif(l.datname, ''), '?')
                 || coalesce(' from ' || nullif(l.client, ''), '')
          FROM pgvigil.log_events l
         WHERE r.what = 'AUTH_FAIL' AND l.instance_id = i.instance_id AND l.kind = 'auth_fail'
           AND l.snapshot_at > now() - make_interval(mins => r.window_minutes)
           AND (r.object_like IS NULL OR (l.usename ILIKE r.object_like AND l.usename IS DISTINCT FROM '<role>'))
      ) e
  ) h
 WHERE i.is_active AND i.engine = 'postgres' AND r.is_enabled;
