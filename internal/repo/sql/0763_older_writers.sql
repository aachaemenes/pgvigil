-- 0763: a pgvigil older than the repository stores no collection and no statement text in it, on every store of this
-- release: one v0.3.2 migrated and one made fresh.
--
-- v0.3.2 (0062_rewrite_stored_text.sql, its header has the reasons) refuses three writes of a release that names no
-- migration of its own, so a collector or a web process (serve) left running through an upgrade, or on a host nobody
-- upgraded, stores no text without that release's password mask. Later files of this line, written before v0.3.2 was,
-- re-made two of the three without the refusal: 0063 the six-argument ensure_instance, 0078 the three-argument
-- import_actions_log. This file puts the refusal back over this line's own forms:
--
--   ensure_instance (6 arguments)      every release before v0.3.2: refused whole, as in v0.3.2.
--   ensure_instance (7, the engine)    0063's, not changed. No release calls it; the eight-argument form does.
--   ensure_instance (8)                the engine and the collector's newest migration: refused when it names none or
--                                      one older than the repository's newest, else 0063's seven-argument form.
--                                      v0.3.2's own body took PostgreSQL instances alone.
--   import_actions_log (3 arguments)   v0.3.2's: a cancel or terminate row, which carries no statement, is written (the
--                                      action was made before the row, and every attempt keeps one); a payload with a
--                                      statement is refused whole.
--   import_actions_log (4)             the writer's newest migration, as above; the row as 0078 stores it (a
--                                      hypothetical-index check has no pid). An older writer is refused an empty
--                                      payload (serve's ask before an action: the action is then not made) and a
--                                      statement; its cancel or terminate row is written, since that action was already
--                                      made: the ask had failed on a timeout, or migrate ran between the ask and the row.
--   import_plans (3 and 4 arguments)   stand as v0.3.2 made them: no file of this line re-makes them.
--
-- Names are compared byte by byte, the order migrate applies the files in. The refusals keep v0.3.2's words 'older than
-- this repository may not write': serve reads them before an action (repo.OlderWriterRefused).
--
-- import_replication_pre0062 is dropped: 0062_subscription_state.sql renamed 0006's importer to it and wrapped it, and
-- 0141 re-made import_replication whole, so nothing calls it. The state that wrapper sets ('not known', for a
-- subscription whose flag PostgreSQL 13 does not show the login) has no row to stand on here: this line's collector
-- reads no subscription where it cannot read its flag, and says so in the logical collection.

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
  v_store text := (SELECT max(v.version COLLATE "C") FROM pgvigil.schema_version v);
BEGIN
  IF p_writer IS NULL OR p_writer COLLATE "C" < v_store THEN
    RAISE EXCEPTION 'a pgvigil collector older than this repository may not write to it (the repository''s newest migration is %, the collector''s is %): upgrade the collector to the release that migrated this repository',
      v_store, coalesce(p_writer, 'none');
  END IF;
  RETURN pgvigil.ensure_instance(p_name, p_platform, p_server_version, p_version_num, p_is_replica, p_tags, p_engine);
END $$;

CREATE OR REPLACE FUNCTION pgvigil.import_actions_log(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb, p_writer text)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
  v_store text := (SELECT max(v.version COLLATE "C") FROM pgvigil.schema_version v);
BEGIN
  IF (p_writer IS NULL OR p_writer COLLATE "C" < v_store)
     AND (coalesce(jsonb_array_length(p_payload), 0) = 0   -- serve's ask before an action
          OR EXISTS (SELECT 1 FROM jsonb_array_elements(p_payload) r
                      WHERE jsonb_typeof(r) <> 'object' OR r ? 'statement' OR r->>'action' IN ('explain_analyze', 'hypo_index'))) THEN
    RAISE EXCEPTION 'a pgvigil web process (serve) older than this repository may not write the actions log (the repository''s newest migration is %, the serve''s is %): stop it, or upgrade it to the release that migrated this repository',
      v_store, coalesce(p_writer, 'none');
  END IF;
  INSERT INTO pgvigil.actions_log (instance_id, instance_name, at, ui_user, client, action, pid, backend_start,
                                   target_user, target_app, reason, outcome, detail, datname, statement)
  SELECT p_instance_id, x.instance_name, coalesce(x.at, p_snapshot_at), x.ui_user, nullif(x.client, ''), x.action,
         CASE WHEN x.action IN ('explain_analyze', 'hypo_index') THEN NULL ELSE x.pid END,   -- a refused cancel keeps its pid 0, as before
         x.backend_start, nullif(x.target_user, ''), nullif(x.target_app, ''), x.reason, x.outcome, nullif(x.detail, ''),
         nullif(x.datname, ''), nullif(x.statement, '')
    FROM jsonb_to_recordset(p_payload) AS x(instance_name text, at timestamptz, ui_user text, client text, action text,
                                            pid int, backend_start timestamptz, target_user text, target_app text,
                                            reason text, outcome text, detail text, datname text, statement text);
END $$;

-- 0078's form was LANGUAGE sql; CREATE OR REPLACE takes the language with the body
CREATE OR REPLACE FUNCTION pgvigil.import_actions_log(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM jsonb_array_elements(p_payload) r
              WHERE jsonb_typeof(r) <> 'object' OR r ? 'statement' OR r->>'action' IN ('explain_analyze', 'hypo_index')) THEN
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

DROP FUNCTION IF EXISTS pgvigil.import_replication_pre0062(int, timestamptz, jsonb);

SELECT pgvigil.apply_roles();
