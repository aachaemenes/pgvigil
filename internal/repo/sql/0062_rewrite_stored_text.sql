-- 0062_rewrite_stored_text: v0.3.2's patch-line file. Its row in schema_version is newer than every v0.3.0 file, so the
-- v0.3.2 binary refuses 'pgvigil run' on a store until 'pgvigil migrate' has run once, and that migrate - as the
-- repository's owner, after the files - rewrites what the store already holds of each instance its configuration names
-- to the instance's settings: its pg_cron text to query_text and, under mask_settings on, the stored copies of a
-- setting's value (collect.RewriteStored). The rewrite reads the configuration, which no SQL file can, so it runs in the
-- binary. The name sorts after 0062_phase3f_join.sql byte by byte and under a collation that skips '_' and '.' alike (the
-- store's schema_latest() orders by the repository database's collation; a name with a letter after its number would
-- sort before v0.3.0's newest file under en_US and never count as applied), and before 0063.
--
-- instance_text_settings holds, per instance, the query_text and mask_settings its stored text is in: migrate writes the
-- row last in the instance's own transaction, after its rewrite; the collector's door writes it at its first sight of
-- an instance first seen after this file was applied (nothing of v0.3.0 is stored for it). run and collect are refused
-- for an instance of their own file that has no row and was first seen before this file (its rewrite is owed), whose
-- row differs from the file's settings (migrate rewrites it under the new ones first), or that the file names normalized
-- and that holds a text-format plan, whatever its row says (migrate removes such plans); serve is refused while any stored
-- instance owes its rewrite. The pages read the row as the instance's settings ('not known on this host' without one).
CREATE TABLE IF NOT EXISTS pgvigil.instance_text_settings (
  instance_id   int PRIMARY KEY REFERENCES pgvigil.instances ON DELETE CASCADE,
  query_text    text NOT NULL CHECK (query_text IN ('full', 'normalized', 'none')),
  mask_settings text NOT NULL CHECK (mask_settings IN ('on', 'off')),
  since         timestamptz NOT NULL DEFAULT now(),
  set_by        text NOT NULL CHECK (set_by IN ('migrate', 'collector'))
);

-- passwords_masked: true once migrate's password pass over the instance's stored text has finished (the pass runs at
-- each migrate while no row stands or this is false, before the settings rewrite, and the row is written after both),
-- or when the collector's door wrote the row (first seen after this file: nothing older is stored). run, collect and
-- serve stay refused for an instance whose row says false.
ALTER TABLE pgvigil.instance_text_settings ADD COLUMN IF NOT EXISTS passwords_masked boolean NOT NULL DEFAULT false;

-- plans_text_idx: the text-format plans by instance, so the door and migrate ask in one probe whether an instance holds
-- one (under normalized none is kept: migrate removes each one that stands, at every migrate).
CREATE INDEX IF NOT EXISTS plans_text_idx ON pgvigil.plans (instance_id) WHERE format = 'text';

-- import_text_settings is the collector's door (its import_ name gives it apply_roles' collector grant and SECURITY
-- DEFINER): p_want is the file's instances as [{"name", "query_text", "mask_settings"}]; one row comes back per stored
-- instance that may not be collected, with the reason in words. An instance first seen after this file and holding no
-- row gets its row here, from the file's settings. An instance the file names normalized that holds a text-format plan
-- is refused first, whatever its row says, and gets no row: migrate removes such plans (a collector that ran through
-- migrate stores them again; a first run under full stored them before a move to normalized).
CREATE OR REPLACE FUNCTION pgvigil.import_text_settings(p_want jsonb)
RETURNS TABLE (instance_name text, owed text) LANGUAGE plpgsql AS $$
DECLARE
  w record;
  v_id int;
  v_first timestamptz;
  v_qt text;
  v_ms text;
  v_pm boolean;
  v_cut timestamptz := coalesce((SELECT v.applied_at FROM pgvigil.schema_version v WHERE v.version = '0062_rewrite_stored_text.sql'),
                                '-infinity');
BEGIN
  FOR w IN SELECT e->>'name' AS n, e->>'query_text' AS qt, e->>'mask_settings' AS ms
             FROM jsonb_array_elements(coalesce(p_want, '[]'::jsonb)) e LOOP
    v_id := NULL;
    SELECT i.instance_id, i.first_seen INTO v_id, v_first FROM pgvigil.instances i WHERE i.name = w.n;
    CONTINUE WHEN v_id IS NULL; -- not stored yet: nothing of it to rewrite
    IF w.qt = 'normalized' AND EXISTS (SELECT 1 FROM pgvigil.plans p WHERE p.instance_id = v_id AND p.format = 'text') THEN
      instance_name := w.n;
      owed := 'it holds a text-format plan, which query_text normalized does not keep (migrate removes it; stop the service before migrate)';
      RETURN NEXT;
      CONTINUE;
    END IF;
    v_qt := NULL;
    v_ms := NULL;
    v_pm := NULL;
    SELECT s.query_text, s.mask_settings, s.passwords_masked INTO v_qt, v_ms, v_pm FROM pgvigil.instance_text_settings s WHERE s.instance_id = v_id;
    IF v_qt IS NULL THEN
      IF v_first <= v_cut THEN
        instance_name := w.n;
        owed := 'its stored text has not been rewritten since the upgrade';
        RETURN NEXT;
      ELSE
        INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by, passwords_masked)
        VALUES (v_id, w.qt, w.ms, 'collector', true) ON CONFLICT (instance_id) DO NOTHING;
      END IF;
    ELSIF NOT v_pm THEN
      instance_name := w.n;
      owed := 'its stored text has not had its password pass since the upgrade';
      RETURN NEXT;
    ELSIF v_qt IS DISTINCT FROM w.qt OR v_ms IS DISTINCT FROM w.ms THEN
      instance_name := w.n;
      owed := format('its stored text is under query_text %s and mask_settings %s, and the file now says query_text %s and mask_settings %s',
                     v_qt, v_ms, w.qt, w.ms);
      RETURN NEXT;
    END IF;
  END LOOP;
END $$;

-- import_schema, re-made from 0058 (frozen in a tagged release) with one change: an object row may carry unmasked_hash
-- and unmasked_def_hash, the hash and the definition's own hash the row would have had over its unmasked text, which
-- v0.3.2's collector sends where the settings mask changed a definition or a function's body (collect.schemaFinish). A
-- stored row whose hash equals the first - stored before the mask, by v0.3.0 or by a read under mask_settings off -
-- takes the masked row as it is, before the diff; a stored row whose definition's own hash equals the second takes the
-- masked definition and that hash alone, so an owner or ACL changed in the same read is recorded by itself, and a
-- definition masked past the stored text's cut writes no row. No history row is written for the mask alone; a real
-- change to the text still differs and is recorded. The values are compared in the import's temporary table and never
-- stored. A collector that sends none (an older one) meets 0058's rule unchanged. Every other line is 0058's.
CREATE OR REPLACE FUNCTION pgvigil.import_schema(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
  d        record;
  v_db     pgvigil.schema_databases%ROWTYPE;
  v_found  boolean;
  v_base   boolean;
  m        timestamptz;
BEGIN
  PERFORM pg_advisory_xact_lock(hashtext('pgvigil.import_schema'), p_instance_id);

  -- the event trigger's rows: kept once (the read overlaps by an hour); the cursor moves forward only
  FOR m IN SELECT DISTINCT date_trunc('month', (r->>'logged_at')::timestamptz AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
             FROM jsonb_array_elements(p_payload) r WHERE r->>'kind' = 'ddl' AND r->>'logged_at' IS NOT NULL LOOP
    PERFORM pgvigil.ensure_month_partition('schema_ddl_log', m);
  END LOOP;
  INSERT INTO pgvigil.schema_ddl_log (instance_id, snapshot_at, dbid, log_id, datname, event, command_tag, object_type,
                                      schema_name, object_identity, role_name, statement)
  SELECT p_instance_id, (r->>'logged_at')::timestamptz, (r->>'dbid')::bigint, (r->>'log_id')::bigint, r->>'datname',
         r->>'event', r->>'command_tag', r->>'object_type', r->>'schema_name', r->>'object_identity', r->>'role_name',
         r->>'statement'
    FROM jsonb_array_elements(p_payload) r
   WHERE r->>'kind' = 'ddl' AND r->>'logged_at' IS NOT NULL AND r->>'log_id' IS NOT NULL AND r->>'dbid' IS NOT NULL
  ON CONFLICT DO NOTHING;
  INSERT INTO pgvigil.log_cursor AS c (instance_id, source, read_to)
  SELECT p_instance_id, 'schema_ddl:' || (r->>'datname'),
         max(CASE r->>'kind' WHEN 'ddl' THEN (r->>'logged_at')::timestamptz ELSE (r->>'read_to')::timestamptz END)
    FROM jsonb_array_elements(p_payload) r
   WHERE ((r->>'kind' = 'ddl' AND r->>'logged_at' IS NOT NULL) OR (r->>'kind' = 'ddl_cursor' AND r->>'read_to' IS NOT NULL))
     AND r->>'datname' IS NOT NULL
   GROUP BY r->>'datname'
  ON CONFLICT (instance_id, source) DO UPDATE SET read_to = greatest(c.read_to, EXCLUDED.read_to), updated_at = now();

  CREATE TEMP TABLE pgv_schema_in ON COMMIT DROP AS
  SELECT DISTINCT ON (dbid, kind, identity)
         (r->>'dbid')::bigint AS dbid, r->>'datname' AS datname, r->>'object_kind' AS kind, r->>'identity' AS identity,
         r->>'schema_name' AS schema_name, r->>'object_name' AS object_name, r->>'parent' AS parent,
         r->>'definition' AS definition, r->>'owner' AS owner, r->>'acl' AS acl, r->>'hash' AS hash,
         r->>'def_hash' AS def_hash, r->>'unmasked_hash' AS unmasked_hash, r->>'unmasked_def_hash' AS unmasked_def_hash
    FROM jsonb_array_elements(p_payload) r
   WHERE r->>'kind' = 'obj' AND r->>'dbid' IS NOT NULL AND r->>'object_kind' IS NOT NULL AND r->>'identity' IS NOT NULL
     AND r->>'hash' IS NOT NULL
   ORDER BY dbid, kind, identity;
  -- a new database's objects are not in schema_objects' statistics yet: without these the diff's joins run as nested
  -- loops over the whole snapshot (minutes at the object cap)
  CREATE INDEX ON pgv_schema_in (dbid, kind, identity);
  ANALYZE pgv_schema_in;
  CREATE TEMP TABLE pgv_schema_diff (LIKE pgvigil.schema_changes) ON COMMIT DROP;

  FOR d IN SELECT (r->>'dbid')::bigint AS dbid, r->>'datname' AS datname, (r->>'read_at')::timestamptz AS read_at,
                  (r->>'objects')::int AS objects,
                  coalesce(r->>'ddl_log', 'not installed') AS ddl_log, r->>'ddl_log_table' AS ddl_log_table,
                  r->>'ddl_log_note' AS ddl_log_note
             FROM jsonb_array_elements(p_payload) r WHERE r->>'kind' = 'db' AND r->>'dbid' IS NOT NULL LOOP
    SELECT * INTO v_db FROM pgvigil.schema_databases s WHERE s.instance_id = p_instance_id AND s.dbid = d.dbid;
    v_found := FOUND;
    IF v_found AND v_db.snapshot_at >= p_snapshot_at THEN
      CONTINUE;   -- a late or repeated read: the snapshot is newer already
    END IF;
    v_base := NOT v_found OR NOT v_db.is_present;
    INSERT INTO pgvigil.schema_databases AS s (instance_id, dbid, datname, snapshot_at, read_at, first_read, objects,
                                               ddl_log, ddl_log_table, ddl_log_note, is_present)
    VALUES (p_instance_id, d.dbid, d.datname, p_snapshot_at, d.read_at, p_snapshot_at, d.objects, d.ddl_log,
            d.ddl_log_table, d.ddl_log_note, true)
    ON CONFLICT (instance_id, dbid) DO UPDATE SET datname = EXCLUDED.datname, snapshot_at = EXCLUDED.snapshot_at,
      read_at = EXCLUDED.read_at,
      first_read = CASE WHEN v_base THEN EXCLUDED.first_read ELSE s.first_read END, objects = EXCLUDED.objects,
      ddl_log = EXCLUDED.ddl_log, ddl_log_table = EXCLUDED.ddl_log_table, ddl_log_note = EXCLUDED.ddl_log_note,
      is_present = true;

    -- 0062: a stored row whose hash is the one its function's unmasked body made takes the masked row as it is, so the
    -- diff below sees no change for the settings mask alone
    UPDATE pgvigil.schema_objects o SET definition = i.definition, hash = i.hash, def_hash = i.def_hash
      FROM pgv_schema_in i
     WHERE o.instance_id = p_instance_id AND o.dbid = d.dbid AND i.dbid = d.dbid AND o.kind = i.kind
       AND o.identity = i.identity AND o.is_present AND i.unmasked_hash IS NOT NULL AND o.hash = i.unmasked_hash
       AND o.hash <> i.hash;
    -- and a stored row whose definition's own hash is the one the unmasked text made takes the masked definition and
    -- its hash alone: an owner or ACL that changed in the same read still differs, so the diff writes that row alone
    UPDATE pgvigil.schema_objects o SET definition = i.definition, def_hash = i.def_hash
      FROM pgv_schema_in i
     WHERE o.instance_id = p_instance_id AND o.dbid = d.dbid AND i.dbid = d.dbid AND o.kind = i.kind
       AND o.identity = i.identity AND o.is_present AND i.unmasked_def_hash IS NOT NULL
       AND o.def_hash = i.unmasked_def_hash AND o.def_hash <> i.def_hash;

    IF NOT v_base THEN
      TRUNCATE pgv_schema_diff;
      -- added: not in the stored snapshot, or stored as dropped
      INSERT INTO pgv_schema_diff (instance_id, snapshot_at, prev_at, read_at, prev_read_at, dbid, datname, kind, identity, schema_name,
                                   object_name, parent, change, attribute, before, after)
      SELECT p_instance_id, p_snapshot_at, v_db.snapshot_at, d.read_at, v_db.read_at, i.dbid, i.datname, i.kind, i.identity, i.schema_name,
             i.object_name, i.parent, 'added', NULL, NULL, i.definition
        FROM pgv_schema_in i
        LEFT JOIN pgvigil.schema_objects o
          ON o.instance_id = p_instance_id AND o.dbid = i.dbid AND o.kind = i.kind AND o.identity = i.identity
       WHERE i.dbid = d.dbid AND (o.identity IS NULL OR NOT o.is_present);
      -- dropped: present in the stored snapshot, not in this read
      INSERT INTO pgv_schema_diff (instance_id, snapshot_at, prev_at, read_at, prev_read_at, dbid, datname, kind, identity, schema_name,
                                   object_name, parent, change, attribute, before, after)
      SELECT p_instance_id, p_snapshot_at, v_db.snapshot_at, d.read_at, v_db.read_at, o.dbid, coalesce(d.datname, o.datname), o.kind, o.identity,
             o.schema_name, o.object_name, o.parent, 'dropped', NULL, o.definition, NULL
        FROM pgvigil.schema_objects o
       WHERE o.instance_id = p_instance_id AND o.dbid = d.dbid AND o.is_present
         AND NOT EXISTS (SELECT 1 FROM pgv_schema_in i WHERE i.dbid = o.dbid AND i.kind = o.kind AND i.identity = o.identity);
      -- changed: one row per attribute that differs
      INSERT INTO pgv_schema_diff (instance_id, snapshot_at, prev_at, read_at, prev_read_at, dbid, datname, kind, identity, schema_name,
                                   object_name, parent, change, attribute, before, after)
      SELECT p_instance_id, p_snapshot_at, v_db.snapshot_at, d.read_at, v_db.read_at, i.dbid, i.datname, i.kind, i.identity, i.schema_name,
             i.object_name, i.parent, 'changed', a.attribute, a.before, a.after
        FROM pgv_schema_in i
        JOIN pgvigil.schema_objects o
          ON o.instance_id = p_instance_id AND o.dbid = i.dbid AND o.kind = i.kind AND o.identity = i.identity AND o.is_present
        CROSS JOIN LATERAL (VALUES ('definition', o.definition, i.definition), ('owner', o.owner, i.owner),
                                   ('acl', o.acl, i.acl)) a(attribute, before, after)
       WHERE i.dbid = d.dbid AND o.hash <> i.hash AND a.before IS DISTINCT FROM a.after;
      -- a definition past the cut changed beyond the stored text: its own hash differs, its text does not (whatever
      -- the owner and ACL did); a row stored without def_hash falls back to the whole hash with owner and ACL equal
      INSERT INTO pgv_schema_diff (instance_id, snapshot_at, prev_at, read_at, prev_read_at, dbid, datname, kind, identity, schema_name,
                                   object_name, parent, change, attribute, before, after)
      SELECT p_instance_id, p_snapshot_at, v_db.snapshot_at, d.read_at, v_db.read_at, i.dbid, i.datname, i.kind, i.identity, i.schema_name,
             i.object_name, i.parent, 'changed', 'definition', o.definition, i.definition
        FROM pgv_schema_in i
        JOIN pgvigil.schema_objects o
          ON o.instance_id = p_instance_id AND o.dbid = i.dbid AND o.kind = i.kind AND o.identity = i.identity AND o.is_present
       WHERE i.dbid = d.dbid AND o.hash <> i.hash AND o.definition IS NOT DISTINCT FROM i.definition
         AND CASE WHEN o.def_hash IS NOT NULL AND i.def_hash IS NOT NULL THEN o.def_hash <> i.def_hash
                  ELSE o.owner IS NOT DISTINCT FROM i.owner AND o.acl IS NOT DISTINCT FROM i.acl END;
      -- a table's columns, indexes, constraints, triggers and owned sequences, a view's triggers and a materialized
      -- view's indexes come and go with it: one row, the parent's
      DELETE FROM pgv_schema_diff c
       WHERE c.change IN ('added', 'dropped') AND c.parent IS NOT NULL
         AND EXISTS (SELECT 1 FROM pgv_schema_diff t WHERE t.kind IN ('table', 'view', 'materialized view')
                        AND t.identity = c.parent AND t.change = c.change);
      IF EXISTS (SELECT 1 FROM pgv_schema_diff) THEN
        PERFORM pgvigil.ensure_month_partition('schema_changes', p_snapshot_at);
        INSERT INTO pgvigil.schema_changes SELECT * FROM pgv_schema_diff;
      END IF;
    END IF;

    INSERT INTO pgvigil.schema_objects AS o (instance_id, dbid, kind, identity, datname, schema_name, object_name, parent,
                                             definition, owner, acl, hash, def_hash, first_seen, last_changed, snapshot_at, is_present)
    SELECT p_instance_id, i.dbid, i.kind, i.identity, i.datname, i.schema_name, i.object_name, i.parent, i.definition,
           i.owner, i.acl, i.hash, i.def_hash, p_snapshot_at, CASE WHEN v_base THEN NULL ELSE p_snapshot_at END, p_snapshot_at, true
      FROM pgv_schema_in i WHERE i.dbid = d.dbid
    ON CONFLICT (instance_id, dbid, kind, identity) DO UPDATE SET datname = EXCLUDED.datname,
      schema_name = EXCLUDED.schema_name, object_name = EXCLUDED.object_name, parent = EXCLUDED.parent,
      definition = EXCLUDED.definition, owner = EXCLUDED.owner, acl = EXCLUDED.acl,
      first_seen = CASE WHEN o.is_present AND NOT v_base THEN o.first_seen ELSE EXCLUDED.first_seen END,
      last_changed = CASE WHEN v_base THEN o.last_changed
                          WHEN NOT o.is_present OR o.hash <> EXCLUDED.hash THEN EXCLUDED.snapshot_at
                          ELSE o.last_changed END,
      hash = EXCLUDED.hash, def_hash = EXCLUDED.def_hash, snapshot_at = EXCLUDED.snapshot_at, is_present = true;
    UPDATE pgvigil.schema_objects o SET is_present = false, snapshot_at = p_snapshot_at
     WHERE o.instance_id = p_instance_id AND o.dbid = d.dbid AND o.is_present
       AND NOT EXISTS (SELECT 1 FROM pgv_schema_in i WHERE i.dbid = o.dbid AND i.kind = o.kind AND i.identity = o.identity);
  END LOOP;

  -- the run's last call ('end'): a database neither read nor in error is dropped, or no longer connectable; its next
  -- read is a new baseline (a database imported by this run's earlier call carries this snapshot_at already)
  IF NOT EXISTS (SELECT 1 FROM jsonb_array_elements(p_payload) r WHERE r->>'kind' = 'end') THEN
    RETURN;
  END IF;
  UPDATE pgvigil.schema_databases s SET is_present = false, snapshot_at = p_snapshot_at
   WHERE s.instance_id = p_instance_id AND s.is_present AND s.snapshot_at < p_snapshot_at
     AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(p_payload) r
                      WHERE r->>'kind' IN ('db', 'seen') AND (r->>'dbid')::bigint = s.dbid)
     AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(p_payload) r
                      WHERE r->>'kind' = 'collector_error' AND r->>'source' = 'schema:' || s.datname);
END $$;

-- ensure_instance is the first call of every collection a collector makes, before any import, at every run (a
-- collection whose call fails stores nothing). From this file on the call names the collector's newest embedded
-- migration, and a collector older than the repository writes nothing to it: one of an older release that ran through
-- migrate, one started after it (every release admits a newer schema at its start) and one on a host not upgraded alike.
-- Its own log says why at every run. The six-argument form is the call of every release before v0.3.2 and is refused
-- whole; the eight-argument form names the engine and the collector's newest migration, and is refused when the
-- collector names no migration or one older than the repository's newest. The names are compared byte by byte, the
-- order the binary applies the files in (Migrate's sort) and the order its start reads the schema in (SchemaCurrent);
-- the store's schema_latest() orders by the database's collation, which agrees on every name shipped so far (this
-- file's header), and is used for the words alone. A newer collector is taken here: its own start refuses a repository
-- older than it. The seven-argument signature is left free: the later line's 0063 makes ensure_instance(... p_engine
-- text) by CREATE OR REPLACE, which a seven-argument form of this file under another parameter name would stop on every
-- store upgraded from this release; this release stores PostgreSQL instances alone, so the engine is postgres or
-- refused. apply_roles grants ensure_instance by name, every form, to the collector role, SECURITY DEFINER.
CREATE OR REPLACE FUNCTION pgvigil.ensure_instance(
  p_name text, p_platform text, p_server_version text, p_version_num int, p_is_replica boolean, p_tags text[])
RETURNS int LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'a pgvigil collector older than this repository may not write to it (the repository''s newest migration is %, the collector names none: every release before v0.3.2): upgrade the collector to the release that migrated this repository',
    pgvigil.schema_latest();
END $$;

CREATE OR REPLACE FUNCTION pgvigil.ensure_instance(
  p_name text, p_platform text, p_server_version text, p_version_num int, p_is_replica boolean, p_tags text[],
  p_engine text, p_writer text)
RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  v_id int;
  v_store text := (SELECT max(v.version COLLATE "C") FROM pgvigil.schema_version v);
BEGIN
  IF p_engine IS DISTINCT FROM 'postgres' THEN
    RAISE EXCEPTION 'ensure_instance: this repository''s release stores PostgreSQL instances alone (engine %)', coalesce(p_engine, '(null)');
  ELSIF p_writer IS NULL THEN
    RAISE EXCEPTION 'a pgvigil collector older than this repository may not write to it (the repository''s newest migration is %, the collector names none): upgrade the collector to the release that migrated this repository',
      v_store;
  ELSIF p_writer COLLATE "C" < v_store THEN
    RAISE EXCEPTION 'a pgvigil collector older than this repository may not write to it (the repository''s newest migration is %, the collector''s is %): upgrade the collector to the release that migrated this repository',
      v_store, p_writer;
  END IF;
  INSERT INTO pgvigil.instances AS i (name, platform, server_version, server_version_num, is_replica, tags)
  VALUES (p_name, p_platform, p_server_version, p_version_num, p_is_replica, coalesce(p_tags, '{}'))
  ON CONFLICT (name) DO UPDATE
     SET platform = EXCLUDED.platform,
         server_version = EXCLUDED.server_version,
         server_version_num = EXCLUDED.server_version_num,
         is_replica = EXCLUDED.is_replica,
         tags = EXCLUDED.tags,
         last_seen = now(),
         is_active = true
  RETURNING instance_id INTO v_id;
  RETURN v_id;
END $$;

-- The web process's door writes (serve's action door: an EXPLAIN ANALYZE's plan and every attempt's audit row) go by
-- instance id through import_plans and import_actions_log, never through ensure_instance, into places the password
-- pass rewrites (plans, actions_log.statement); the collector writes plans through import_plans too. Their
-- three-argument forms are the call of every release before v0.3.2 and are refused whole (import_actions_log's but for
-- the statement-less rows below), nothing written, in words
-- that say what to do: an older web process (serve) - or collector - keeps running after migrate unless it is stopped,
-- and stored in its release's form what the pass rewrites. The four-argument forms name the writer's newest embedded
-- migration and are refused, as ensure_instance's eight-argument form is, when it names none or one older than the
-- repository's newest (byte order); their bodies are 0029's. apply_roles grants each by its import_ name, every form,
-- to the collector role, SECURITY DEFINER.
CREATE OR REPLACE FUNCTION pgvigil.import_plans(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'a pgvigil older than this repository may not write a plan to it (the repository''s newest migration is %, the writer names none: every release before v0.3.2): stop that pgvigil web process (serve) or collector, or upgrade it to the release that migrated this repository',
    pgvigil.schema_latest();
END $$;

-- The three-argument import_actions_log is the exception to that whole refusal: an older web process runs a cancel or a
-- terminate on the monitored instance BEFORE it writes its audit row, so refusing that row would leave an action done
-- with no row (0028: every attempt keeps one). Its cancel and terminate rows carry no statement (v0.3.1's
-- actions.LogRow: at, instance_name, ui_user, client, action, pid, backend_start, target_user, target_app, reason,
-- outcome, detail) and are written as 0029 wrote them; a payload with any row that carries a statement key, or is an
-- EXPLAIN ANALYZE's, is refused whole, nothing written: no text reaches the store by this road.
CREATE OR REPLACE FUNCTION pgvigil.import_actions_log(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM jsonb_array_elements(p_payload) r
              WHERE jsonb_typeof(r) <> 'object' OR r ? 'statement' OR r->>'action' = 'explain_analyze') THEN
    RAISE EXCEPTION 'a pgvigil web process (serve) older than this repository may not write the actions log a row that carries a statement (the repository''s newest migration is %, the serve names none: every release before v0.3.2): its EXPLAIN ANALYZE may have run and its audit row is refused, nothing written; its cancel and terminate rows are still written: stop it, or upgrade it to the release that migrated this repository',
      pgvigil.schema_latest();
  END IF;
  INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, client, action, pid, backend_start,
                                   target_user, target_app, reason, outcome, detail, datname, statement)
  SELECT p_instance_id, x.instance_name, coalesce(x.at, p_snapshot_at), x.ui_user, nullif(x.client, ''), x.action, x.pid,
         x.backend_start, nullif(x.target_user, ''), nullif(x.target_app, ''), x.reason, x.outcome, nullif(x.detail, ''),
         NULL, NULL
    FROM jsonb_to_recordset(p_payload) AS x(instance_name text, at timestamptz, ui_user text, client text, action text,
                                            pid int, backend_start timestamptz, target_user text, target_app text,
                                            reason text, outcome text, detail text);
END $$;

CREATE OR REPLACE FUNCTION pgvigil.import_plans(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb, p_writer text)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
  v_store text := (SELECT max(v.version COLLATE "C") FROM pgvigil.schema_version v);
BEGIN
  IF p_writer IS NULL OR p_writer COLLATE "C" < v_store THEN
    RAISE EXCEPTION 'a pgvigil older than this repository may not write a plan to it (the repository''s newest migration is %, the writer''s is %): stop that pgvigil web process (serve) or collector, or upgrade it to the release that migrated this repository',
      v_store, coalesce(p_writer, 'none');
  END IF;
  INSERT INTO pgvigil.plans AS p (instance_id, plan_key, source, first_seen, captured_at, queryid, planid, datname, usename, query,
                                  duration_ms, calls, total_ms, analyzed, format, plan_text, plan, plan_note)
  SELECT DISTINCT ON (x.plan_key)
         p_instance_id, x.plan_key, x.source, coalesce(x.captured_at, p_snapshot_at), coalesce(x.captured_at, p_snapshot_at),
         x.queryid, x.planid, nullif(x.datname, ''), nullif(x.usename, ''), x.query, x.duration_ms, x.calls, x.total_ms,
         coalesce(x.analyzed, false), x.format, x.plan_text, CASE WHEN jsonb_typeof(x.plan) = 'object' THEN x.plan END, nullif(x.plan_note, '')
    FROM jsonb_to_recordset(p_payload) AS x(plan_key text, source text, captured_at timestamptz, queryid bigint, planid bigint,
                                            datname text, usename text, query text, duration_ms float8, calls bigint,
                                            total_ms float8, analyzed boolean, format text, plan_text text, plan jsonb, plan_note text)
   WHERE x.plan_key IS NOT NULL AND x.plan_text IS NOT NULL
   ORDER BY x.plan_key, x.captured_at DESC NULLS LAST
  ON CONFLICT (instance_id, plan_key) DO UPDATE
     SET captured_at = greatest(p.captured_at, EXCLUDED.captured_at),
         queryid = coalesce(EXCLUDED.queryid, p.queryid), datname = coalesce(EXCLUDED.datname, p.datname),
         usename = coalesce(EXCLUDED.usename, p.usename), query = coalesce(EXCLUDED.query, p.query),
         duration_ms = coalesce(EXCLUDED.duration_ms, p.duration_ms), calls = coalesce(EXCLUDED.calls, p.calls),
         total_ms = coalesce(EXCLUDED.total_ms, p.total_ms), analyzed = EXCLUDED.analyzed, format = EXCLUDED.format,
         plan_text = EXCLUDED.plan_text, plan = EXCLUDED.plan, plan_note = EXCLUDED.plan_note;
END $$;

CREATE OR REPLACE FUNCTION pgvigil.import_actions_log(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb, p_writer text)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
  v_store text := (SELECT max(v.version COLLATE "C") FROM pgvigil.schema_version v);
BEGIN
  IF p_writer IS NULL OR p_writer COLLATE "C" < v_store THEN
    RAISE EXCEPTION 'a pgvigil web process (serve) older than this repository may not write the actions log (the repository''s newest migration is %, the serve''s is %): stop it, or upgrade it to the release that migrated this repository',
      v_store, coalesce(p_writer, 'none');
  END IF;
  INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, client, action, pid, backend_start,
                                   target_user, target_app, reason, outcome, detail, datname, statement)
  SELECT p_instance_id, x.instance_name, coalesce(x.at, p_snapshot_at), x.ui_user, nullif(x.client, ''), x.action,
         CASE WHEN x.action = 'explain_analyze' THEN NULL ELSE x.pid END,   -- a refused cancel keeps its pid 0, as before
         x.backend_start, nullif(x.target_user, ''), nullif(x.target_app, ''), x.reason, x.outcome, nullif(x.detail, ''),
         nullif(x.datname, ''), nullif(x.statement, '')
    FROM jsonb_to_recordset(p_payload) AS x(instance_name text, at timestamptz, ui_user text, client text, action text,
                                            pid int, backend_start timestamptz, target_user text, target_app text,
                                            reason text, outcome text, detail text, datname text, statement text);
END $$;
