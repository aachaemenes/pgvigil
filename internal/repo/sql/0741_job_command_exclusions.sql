-- 0741: F8's road (design 5 of the personal data mask) - a job's command is matched against the command exclusions
-- IN THE COLLECTOR, on the command as read, before the instance's query_text policy cuts it, and the RESULT is stored,
-- so no SQL matches a pattern against stored text under normalized or none (the stored command may be cut or gone).
--
--   1. pgvigil.jobs.command_exclusions bigint[]: the exclusion_ids whose pattern took the job's command at its last
--      read. '{}' is 'matched none': the collector read the command and the exclusions, and none took it. NULL is 'not
--      matched': a NULL command (pgAgent's), a read whose exclusions read failed, a collector not yet upgraded, or no
--      read since this migration; the callers then fall back to 0102's match on the stored command. pgvigil.job_runs.
--      command_exclusions bigint[]: the same for a run's own command (M5: a run whose job the jobs read never returned
--      - a pg_cron run row without its job, a pgAgent run whose job was dropped - is taken by its own result).
--   2. pgvigil.import_job_command_exclusions(instance_id): the live command exclusions that reach the instance - its
--      own and the fleet's, match_on 'command', not ended - for the collector to match (collect.JobCommandMatch, as
--      job_pattern_like's ILIKE reads a pattern). The collector's door by its name: apply_roles' 'import\_%' branch
--      makes it SECURITY DEFINER with the pinned search_path and grants EXECUTE to the collector alone at every
--      migrate; the reader is on no grant of it (a name outside that branch would be granted to the reader).
--
--   3. (sections 3 and 4) job_exclusion_ids and 0094's import_jobs: each job's and each run's result stored as the
--      collector sent it.
--   4. (sections 5 to 9) pgvigil.job_exclusion(instance, name, command, the stored result) and its callers moved to it: job_failures,
--      job_report_checks, pg_jobs_running and job_status_view (0137's job_status reads job_status_view), and the
--      exclusions' list job_exclusion_rows, each re-made from its newest maker with its call alone changed. 0102's
--      three-argument job_exclusion stays for a caller not yet moved.
--   5. (section 4b) an edit of an exclusion is one 'replace': job_exclusions.successor_id (a later row, by a CHECK),
--      import_job_exclusion re-made from 0102 with the op, and job_exclusion_live, the live end of an id's chain, by
--      which job_exclusion and job_exclusion_rows read a stored result.
--   6. (section 4c) what an exclusion's row says on an instance: pgvigil.job_exclusions_read, the exclusions the
--      instance's last matching read matched against (import_jobs writes it from that read's own row), and
--      job_exclusion_applied, its words - applied by the read of <time>, waiting for the next read, no result on this
--      instance (a collector not yet upgraded), matched as the page reads (a name pattern).
--
-- WHAT THE UPGRADE DOES: both columns are NULL on every stored row until the instance's next jobs read fills them, and
-- the callers read NULL by 0102's match on the stored command, as before this file: no job an exclusion took is put
-- back into the checks by the upgrade. A collector not yet upgraded stores no result, and its instance stays on that
-- match.

-- 1.
ALTER TABLE pgvigil.jobs ADD COLUMN IF NOT EXISTS command_exclusions bigint[];
ALTER TABLE pgvigil.job_runs ADD COLUMN IF NOT EXISTS command_exclusions bigint[];
COMMENT ON COLUMN pgvigil.jobs.command_exclusions IS 'the command exclusions (job_exclusions.exclusion_id) whose pattern took the job''s command as the collector read it, before the text policy; {} = matched none, NULL = not matched: the callers match the stored command (F8)';
COMMENT ON COLUMN pgvigil.job_runs.command_exclusions IS 'the command exclusions whose pattern took the run''s own command as read; read where the run has no job row (F8 M5)';

-- 2.
CREATE OR REPLACE FUNCTION pgvigil.import_job_command_exclusions(p_instance_id int)
RETURNS TABLE (exclusion_id bigint, pattern text) LANGUAGE sql STABLE AS $fn$
  SELECT x.exclusion_id, x.pattern
    FROM pgvigil.job_exclusions x
   WHERE x.match_on = 'command' AND x.ended_at IS NULL AND (x.level = 'root' OR x.instance_id = p_instance_id)
   ORDER BY x.exclusion_id
$fn$;
ALTER FUNCTION pgvigil.import_job_command_exclusions(int) SECURITY DEFINER SET search_path = pgvigil, pg_catalog, pg_temp;
REVOKE ALL ON FUNCTION pgvigil.import_job_command_exclusions(int) FROM PUBLIC;
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pgvigil_collector') THEN
    GRANT EXECUTE ON FUNCTION pgvigil.import_job_command_exclusions(int) TO pgvigil_collector;
  END IF;
END $$;

-- 3. pgvigil.job_exclusion_ids(payload element): a row's command_exclusions as the collector sent them - a JSON list
-- of exclusion ids, the empty list '{}' ('matched none'); null or anything else NULL ('not matched'). A row with no
-- command_exclusions key at all comes from a read whose exclusions read failed: import_jobs keeps that job's and that
-- run's last result for it (the design's M6), and never calls this for it.
CREATE OR REPLACE FUNCTION pgvigil.job_exclusion_ids(p_row jsonb)
RETURNS bigint[] LANGUAGE sql IMMUTABLE AS $fn$
  SELECT CASE WHEN jsonb_typeof(p_row->'command_exclusions') = 'array'
              THEN ARRAY(SELECT e::bigint FROM jsonb_array_elements_text(p_row->'command_exclusions') e WHERE e ~ '^[0-9]{1,18}$') END
$fn$;

-- 4. 0094's import_jobs, unchanged but for each job's and each run's command_exclusions stored, the read's own
-- exclusions_read row (4c) and each job row's text_setting handed to job_version_track (4d) (its newest maker on
-- every head this branch holds: 0009, 0027, 0072, 0094). A job keeps its stored result when its row has no key; every
-- run the read returns with a key takes it, an ended run too, outside the end_time guard that keeps a stored run's
-- other fields (the design's M6: a new or changed exclusion is applied by the next read to its jobs AND its runs).
CREATE OR REPLACE FUNCTION pgvigil.import_jobs(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
  v_newest boolean := NOT EXISTS (SELECT 1 FROM pgvigil.jobs j WHERE j.instance_id = p_instance_id AND j.snapshot_at > p_snapshot_at);
BEGIN
  INSERT INTO pgvigil.jobs AS j (instance_id, scheduler, job_id, snapshot_at, job_name, schedule, command, datname, run_as,
                                 active, nodename, nodeport, next_run, last_run, first_seen, is_present, prior_due, schedule_note,
                                 command_exclusions)
  SELECT p_instance_id, r->>'scheduler', (r->>'job_id')::bigint, p_snapshot_at, r->>'job_name', r->>'schedule', r->>'command',
         r->>'datname', r->>'run_as', (r->>'active')::boolean, r->>'nodename', (r->>'nodeport')::int,
         (r->>'next_run')::timestamptz, (r->>'last_run')::timestamptz, p_snapshot_at, true,
         (r->>'prior_due')::timestamptz, r->>'schedule_note',
         CASE WHEN r ? 'command_exclusions' THEN pgvigil.job_exclusion_ids(r)
              ELSE (SELECT o.command_exclusions FROM pgvigil.jobs o
                     WHERE o.instance_id = p_instance_id AND o.scheduler = r->>'scheduler' AND o.job_id = (r->>'job_id')::bigint) END
    FROM jsonb_array_elements(p_payload) r WHERE r->>'kind' = 'job'
  ON CONFLICT (instance_id, scheduler, job_id) DO UPDATE SET
    snapshot_at = EXCLUDED.snapshot_at, job_name = EXCLUDED.job_name, schedule = EXCLUDED.schedule, command = EXCLUDED.command,
    datname = EXCLUDED.datname, run_as = EXCLUDED.run_as, active = EXCLUDED.active, nodename = EXCLUDED.nodename,
    nodeport = EXCLUDED.nodeport, next_run = EXCLUDED.next_run, last_run = EXCLUDED.last_run, is_present = true,
    prior_due = EXCLUDED.prior_due, schedule_note = EXCLUDED.schedule_note,
    -- an older read imported after a newer one leaves the newer read's result (its list may predate an add)
    command_exclusions = CASE WHEN v_newest THEN EXCLUDED.command_exclusions ELSE j.command_exclusions END;

  UPDATE pgvigil.jobs j SET is_present = false
   WHERE j.instance_id = p_instance_id AND j.is_present
     AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(p_payload) r
                      WHERE r->>'kind' = 'job' AND r->>'scheduler' = j.scheduler AND (r->>'job_id')::bigint = j.job_id);

  -- a run is stored once; a running row is updated when it ends
  INSERT INTO pgvigil.job_runs AS x (instance_id, scheduler, job_id, run_id, job_pid, datname, run_as, command, status,
                                     return_message, start_time, end_time, duration_secs, snapshot_at, failed_step, step_result,
                                     command_exclusions)
  SELECT p_instance_id, r->>'scheduler', (r->>'job_id')::bigint, (r->>'run_id')::bigint, (r->>'job_pid')::int, r->>'datname',
         r->>'run_as', r->>'command', r->>'status', r->>'return_message', (r->>'start_time')::timestamptz,
         (r->>'end_time')::timestamptz, (r->>'duration_secs')::float8, p_snapshot_at, r->>'failed_step', (r->>'step_result')::int,
         pgvigil.job_exclusion_ids(r)
    FROM jsonb_array_elements(p_payload) r WHERE r->>'kind' = 'run' AND r->>'run_id' IS NOT NULL
  ON CONFLICT (instance_id, scheduler, job_id, run_id) DO UPDATE SET
    status = EXCLUDED.status, return_message = EXCLUDED.return_message, end_time = EXCLUDED.end_time,
    duration_secs = EXCLUDED.duration_secs, snapshot_at = EXCLUDED.snapshot_at,
    failed_step = EXCLUDED.failed_step, step_result = EXCLUDED.step_result
  WHERE x.end_time IS NULL;

  -- every run the newest read returns with a result takes it, an ended one too; a row without one keeps the stored
  -- result, and an older read imported after a newer one changes none
  UPDATE pgvigil.job_runs x SET command_exclusions = pgvigil.job_exclusion_ids(r)
    FROM jsonb_array_elements(p_payload) r
   WHERE v_newest AND r->>'kind' = 'run' AND r->>'run_id' IS NOT NULL AND r ? 'command_exclusions'
     AND x.instance_id = p_instance_id AND x.scheduler = r->>'scheduler' AND x.job_id = (r->>'job_id')::bigint
     AND x.run_id = (r->>'run_id')::bigint
     AND x.command_exclusions IS DISTINCT FROM pgvigil.job_exclusion_ids(r);

  -- the command exclusions this read matched against (4c): only a matching read sends its row, and an older read
  -- imported after a newer one changes nothing
  INSERT INTO pgvigil.job_exclusions_read AS e (instance_id, read_at, seen)
  SELECT p_instance_id, p_snapshot_at, ARRAY(SELECT s::bigint FROM jsonb_array_elements_text(r->'seen') s WHERE s ~ '^[0-9]{1,18}$')
    FROM jsonb_array_elements(p_payload) r
   WHERE r->>'kind' = 'exclusions_read' AND jsonb_typeof(r->'seen') = 'array'
   LIMIT 1
  ON CONFLICT (instance_id) DO UPDATE SET read_at = EXCLUDED.read_at, seen = EXCLUDED.seen
   WHERE e.read_at <= EXCLUDED.read_at;

  -- the definitions of this read against the versions kept (the newest read only)
  IF v_newest THEN
    PERFORM pgvigil.job_version_track(p_instance_id, p_snapshot_at, ARRAY['pg_cron', 'pgagent'],
      (SELECT jsonb_agg(jsonb_build_object('scheduler', r->>'scheduler', 'job_id', r->>'job_id', 'job_name', r->>'job_name', 'script', r->'script', 'script_format', r->'script_format',
                'text_setting', r->'text_setting', 'definition', CASE WHEN jsonb_typeof(r->'definition') = 'object' THEN r->'definition'
                                   ELSE jsonb_build_object('name', r->'job_name', 'schedule', r->'schedule', 'command', r->'command',
                                                           'database', r->'datname', 'username', r->'run_as', 'active', r->'active') END))
         FROM jsonb_array_elements(p_payload) r WHERE r->>'kind' = 'job' AND r->>'scheduler' IS NOT NULL AND r->>'job_id' IS NOT NULL));
  END IF;
END $$;

-- 4b. AN EDIT OF AN EXCLUSION IS ONE 'replace' (the design's M6): the old row is ended and its successor named in the
-- same transaction, the new row on the old one's level and instance. A stored result is read by the live end of each
-- id's chain (job_exclusion_live), so a read that fetched the exclusions before an edit and imported after it keeps the
-- job left out, and a chain whose last row was ended takes nothing. THE STORED SET DECIDES, NO CLOCK. Its two named
-- costs: a successor narrower than the row it replaced keeps a job left out until that job's next read; a vanished job
-- keeps its last result. The successor is always a later row, so a chain has an end.
ALTER TABLE pgvigil.job_exclusions ADD COLUMN IF NOT EXISTS successor_id bigint REFERENCES pgvigil.job_exclusions (exclusion_id);
ALTER TABLE pgvigil.job_exclusions ADD CONSTRAINT "a successor is a later row" CHECK (successor_id > exclusion_id);
COMMENT ON TABLE pgvigil.job_exclusions IS 'pg_cron / pgAgent jobs left out of the job checks by a name or command pattern; written through import_job_exclusion only, ended (with its successor named when an edit replaced it), never otherwise updated.';

-- job_exclusion_live: the live end of an exclusion id's chain of successors - the id itself while it is live, its
-- chain's last row when that row is live, NULL when the chain ends in an ended row or the id is not stored
CREATE OR REPLACE FUNCTION pgvigil.job_exclusion_live(p_exclusion_id bigint)
RETURNS bigint LANGUAGE sql STABLE AS $fn$
  WITH RECURSIVE c AS (
    SELECT x.exclusion_id, x.successor_id, x.ended_at FROM pgvigil.job_exclusions x WHERE x.exclusion_id = p_exclusion_id
    UNION ALL
    SELECT y.exclusion_id, y.successor_id, y.ended_at FROM c JOIN pgvigil.job_exclusions y ON y.exclusion_id = c.successor_id
  )
  SELECT c.exclusion_id FROM c WHERE c.successor_id IS NULL AND c.ended_at IS NULL
$fn$;

-- import_job_exclusion: 0102's (L136-L208, its only maker on every head), with the op 'replace'. p_payload: {op: add |
-- end | replace, level, instance_id, match_on, pattern, note, exclusion_id (end, replace), ui_user, client}. A replace
-- names the live row it ends; the new row takes that row's level and instance (the payload's level and instance_id are
-- not read for it) and the payload's match_on, pattern and note, checked as an add's. Answers {outcome: done |
-- refused, detail, exclusion_id}; a refused attempt writes nothing.
CREATE OR REPLACE FUNCTION pgvigil.import_job_exclusion(p_at timestamptz, p_payload jsonb)
RETURNS jsonb LANGUAGE plpgsql AS $$
DECLARE
  v_op     text := p_payload->>'op';
  v_user   text := nullif(btrim(coalesce(p_payload->>'ui_user', '')), '');
  v_level  text := p_payload->>'level';
  v_match  text := coalesce(p_payload->>'match_on', 'name');
  v_pat    text := nullif(btrim(coalesce(p_payload->>'pattern', '')), '');
  v_note   text := nullif(btrim(coalesce(p_payload->>'note', '')), '');
  v_inst   int;
  v_id     bigint;
  v_new    bigint;
  v_why    text;
  v_old    pgvigil.job_exclusions%ROWTYPE;
BEGIN
  IF v_user IS NULL THEN
    RAISE EXCEPTION 'import_job_exclusion: no ui_user' USING ERRCODE = '22023';
  END IF;
  IF coalesce(p_payload->>'instance_id', '') ~ '^[0-9]{1,9}$' THEN
    v_inst := (p_payload->>'instance_id')::int;
  END IF;
  IF coalesce(p_payload->>'exclusion_id', '') ~ '^[0-9]{1,18}$' THEN
    v_id := (p_payload->>'exclusion_id')::bigint;
  END IF;
  IF v_op = 'replace' THEN
    IF v_id IS NULL THEN
      v_why := 'replace names the exclusion_id';
    ELSE
      -- the row the edit ends, held to this transaction's end so another end or edit of it waits
      SELECT * INTO v_old FROM pgvigil.job_exclusions x WHERE x.exclusion_id = v_id AND x.ended_at IS NULL FOR UPDATE;
      IF NOT FOUND THEN
        v_why := format('no live exclusion %s', v_id);
      ELSE
        v_level := v_old.level;
        v_inst := v_old.instance_id;
      END IF;
    END IF;
  END IF;
  IF v_why IS NOT NULL THEN
    NULL;
  ELSIF v_op IS NULL OR v_op NOT IN ('add', 'end', 'replace') THEN
    v_why := 'op must be add, end or replace';
  ELSIF v_op = 'end' THEN
    IF v_id IS NULL THEN
      v_why := 'end names the exclusion_id';
    ELSIF NOT EXISTS (SELECT 1 FROM pgvigil.job_exclusions x WHERE x.exclusion_id = v_id AND x.ended_at IS NULL) THEN
      v_why := format('no live exclusion %s', v_id);
    END IF;
  ELSIF v_level IS NULL OR v_level NOT IN ('root', 'instance') THEN
    v_why := 'level must be root or instance';
  ELSIF v_level = 'instance' AND (v_inst IS NULL OR NOT EXISTS (SELECT 1 FROM pgvigil.instances i WHERE i.instance_id = v_inst AND i.engine = 'postgres')) THEN
    v_why := format('no PostgreSQL instance %s', coalesce(p_payload->>'instance_id', '(none)'));
  ELSIF v_match NOT IN ('name', 'command') THEN
    v_why := 'match_on must be name or command';
  ELSIF v_pat IS NULL OR length(v_pat) > 300 THEN
    v_why := 'a pattern of 1 to 300 characters is required (* any text, ? one character)';
  ELSIF v_pat ~ '^[*?]*$' THEN
    v_why := 'a pattern of wildcards alone would leave every job out of the checks: name a part of the name or the command';
  ELSIF v_note IS NOT NULL AND length(v_note) > 500 THEN
    v_why := 'the note is longer than 500 characters';
  END IF;
  IF v_why IS NULL AND v_op IN ('add', 'replace') THEN
    IF v_level = 'root' THEN v_inst := NULL; END IF;
    PERFORM pg_advisory_xact_lock(hashtext('pgvigil.job_exclusions'), hashtext(v_level || '|' || coalesce(v_inst, 0) || '|' || v_match || '|' || lower(v_pat)));
    -- the row a replace ends is no conflict of its own edit (a note changed, the pattern kept)
    IF EXISTS (SELECT 1 FROM pgvigil.job_exclusions x
                WHERE x.ended_at IS NULL AND x.level = v_level AND coalesce(x.instance_id, 0) = coalesce(v_inst, 0)
                  AND x.match_on = v_match AND lower(x.pattern) = lower(v_pat)
                  AND (v_op = 'add' OR x.exclusion_id <> v_id)) THEN
      v_why := 'this exclusion is in force already';
    END IF;
  END IF;
  IF v_why IS NOT NULL THEN
    RETURN jsonb_build_object('outcome', 'refused', 'detail', v_why);
  END IF;
  IF v_op = 'end' THEN
    UPDATE pgvigil.job_exclusions SET ended_by = v_user, ended_at = p_at WHERE exclusion_id = v_id AND ended_at IS NULL;
    IF NOT FOUND THEN   -- ended by another user between the check and the update
      RETURN jsonb_build_object('outcome', 'refused', 'detail', format('no live exclusion %s', v_id));
    END IF;
    RETURN jsonb_build_object('outcome', 'done', 'detail', 'ended: the job checks take these jobs again', 'exclusion_id', v_id);
  END IF;
  IF v_op = 'replace' THEN
    -- ended first (the live unique index holds one live row per place and pattern), then the successor, then its name
    -- on the ended row - one transaction, held by the row lock taken above
    UPDATE pgvigil.job_exclusions SET ended_by = v_user, ended_at = p_at WHERE exclusion_id = v_id AND ended_at IS NULL;
    IF NOT FOUND THEN
      RETURN jsonb_build_object('outcome', 'refused', 'detail', format('no live exclusion %s', v_id));
    END IF;
  END IF;
  INSERT INTO pgvigil.job_exclusions (level, instance_id, match_on, pattern, note, created_by, created_at, client)
  VALUES (v_level, v_inst, v_match, v_pat, v_note, v_user, p_at, nullif(p_payload->>'client', ''))
  RETURNING exclusion_id INTO v_new;
  IF v_op = 'replace' THEN
    UPDATE pgvigil.job_exclusions SET successor_id = v_new WHERE exclusion_id = v_id;
    RETURN jsonb_build_object('outcome', 'done', 'exclusion_id', v_new,
      'detail', format('changed: exclusion %s is ended and this one takes its place; the jobs it took stay left out until each instance''s next jobs read applies this one', v_id));
  END IF;
  RETURN jsonb_build_object('outcome', 'done', 'exclusion_id', v_new,
    'detail', CASE WHEN v_match = 'command' THEN 'added (a command pattern takes pg_cron jobs: a pgAgent job has no command of its own)' ELSE 'added' END);
END $$;

-- 4c. WHAT AN EXCLUSION'S ROW SAYS ON AN INSTANCE (the design's M6, form (a) of the lead's 06:53 line of 12-15):
-- pgvigil.job_exclusions_read holds, one row an instance, the command exclusions the instance's last MATCHING jobs read
-- matched against and that read's time. import_jobs writes it only from a read whose payload carries its
-- 'exclusions_read' row (collect's exclusionsRead, sent only where the exclusions were read and the match ran), and
-- an older read imported after a newer one changes nothing - neither this row nor the jobs' and runs' stored results,
-- which import_jobs writes from the newest read only. So the row and the results agree and read no clock but the
-- read's own: a
-- read that fetched the exclusions before an add and imported after it does not name the new one; a read whose
-- exclusions read failed writes nothing (its jobs keep their last result, so the row stays true); a collector not yet
-- upgraded never writes one.
CREATE TABLE IF NOT EXISTS pgvigil.job_exclusions_read (
  instance_id int PRIMARY KEY REFERENCES pgvigil.instances (instance_id) ON DELETE CASCADE,
  read_at     timestamptz NOT NULL,
  seen        bigint[] NOT NULL
);
COMMENT ON TABLE pgvigil.job_exclusions_read IS 'per instance, the command exclusions (job_exclusions.exclusion_id) its last matching jobs read matched against, and that read''s time; written by import_jobs from the read''s exclusions_read row only (0741 4c)';

-- pgvigil.job_exclusion_applied(instance, exclusion, its field): the words an exclusion's row shows on the instance.
-- A command exclusion is read by its OWN id, so an edit's successor waits for a read that saw it, whatever its
-- predecessor's state; a name pattern is matched when the checks are read and keeps no stored result.
CREATE OR REPLACE FUNCTION pgvigil.job_exclusion_applied(p_instance_id int, p_exclusion_id bigint, p_match_on text)
RETURNS text LANGUAGE sql STABLE AS $fn$
  SELECT CASE WHEN p_match_on = 'name' THEN 'matched as the page reads: a name pattern keeps no stored result'
              WHEN r.instance_id IS NULL
              THEN 'no result on this instance: no read of this release has matched its commands yet (an older collector, or no read since the upgrade), so the checks match the stored command'
              WHEN p_exclusion_id = ANY (r.seen)
              THEN 'applied by the read of ' || to_char(r.read_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || ' UTC'
              ELSE 'waiting for the next read' END
    FROM (SELECT 1) one LEFT JOIN pgvigil.job_exclusions_read r ON r.instance_id = p_instance_id
$fn$;

-- 4d. THE JOB TEXT SETTING MARK (form (a) of the lead's 06:53 line of 12-15): each job version carries the query_text
-- setting its read kept the command under (both collectors mark each job row: collect.JobTextSetting), and the version
-- track and the diff grid compare a command only where both sides kept it under ONE setting that keeps it - full (the
-- text) or normalized (the shape). Elsewhere - a move of the setting, none on either side, a NULL ('not known': a
-- version kept before this release, or by a collector not yet upgraded) - the command is 'not compared', never 'same'
-- and never as full: the definitions are compared without their commands and the scripts not at all (a script holds the
-- command, or pgvigil's words in its place). So a move records no version of its own, and a schedule or active change in
-- the move's read records its version with the command 'not compared'. A NAMED LIMIT: under none a change of the
-- command is not seen (nothing of it is kept); under normalized a change only in a literal or a number is not (the
-- shape did not change).
ALTER TABLE pgvigil.job_versions ADD COLUMN IF NOT EXISTS text_setting text
  CONSTRAINT "a job version's text setting is full, normalized or none" CHECK (text_setting IN ('full', 'normalized', 'none'));
COMMENT ON COLUMN pgvigil.job_versions.text_setting IS 'the query_text setting the version''s read kept its command under (full, normalized, none); NULL = not known: kept before 0741 or by a collector not yet upgraded - compared as not compared, never as full';

-- THE READ BASELINE: each job's last read - the setting it kept the command under and the hash of its commands -
-- written by every read the track takes (never by an older read imported late). A read's command is compared with the
-- read before it as well as with the newest version: two reads in a row under one setting that keeps the command
-- always compare, whatever setting the newest version was kept under, so a changed command writes a version after the
-- upgrade (the newest version kept with no setting) and after a move of the setting. A move still records no version
-- of its own: the first read after it sets the baseline, and its command is 'not compared' in that read.
CREATE TABLE IF NOT EXISTS pgvigil.job_read_baseline (
  instance_id   int NOT NULL REFERENCES pgvigil.instances(instance_id) ON DELETE CASCADE,
  scheduler     text NOT NULL,
  job_id        text NOT NULL,
  read_at       timestamptz NOT NULL,
  text_setting  text,
  command_hash  text NOT NULL,
  PRIMARY KEY (instance_id, scheduler, job_id)
);
COMMENT ON TABLE pgvigil.job_read_baseline IS 'Each job''s last read as the version track saw it: the query_text setting it kept the command under (NULL = not known) and the md5 of its commands (job_def_commands); a new read''s command is compared with it. Written by job_version_track only.';

-- pgvigil.job_def_commands(definition): a definition's commands alone - pg_cron's 'command' and each step's - the part
-- the read baseline hashes
CREATE OR REPLACE FUNCTION pgvigil.job_def_commands(p_def jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $fn$
  SELECT jsonb_build_object('command', p_def -> 'command', 'steps',
           CASE WHEN jsonb_typeof(p_def -> 'steps') = 'object'
                THEN (SELECT coalesce(jsonb_object_agg(s.key, CASE WHEN jsonb_typeof(s.value) = 'object' THEN s.value -> 'command' END), '{}'::jsonb)
                        FROM jsonb_each(p_def -> 'steps') s) END)
$fn$;

-- pgvigil.job_text_changed(setting, version's setting): the change entry a version records for a command that changed
-- since the read before, both reads under one setting, where the version before kept it under another (its words, not
-- the old text: the read baseline keeps a hash; the new command is in the version's definition)
CREATE OR REPLACE FUNCTION pgvigil.job_text_changed(p_setting text, p_version_setting text)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $fn$
  SELECT jsonb_build_array(jsonb_build_object('field', 'command',
           'old', 'as read before, under query_text ' || p_setting
                  || ' (the version before kept it under ' || coalesce(p_version_setting, 'a setting not known') || ')',
           'new', 'changed, read under query_text ' || p_setting))
$fn$;

-- pgvigil.job_def_without_command(definition): a job's definition without its commands - pg_cron's 'command' and each
-- step's (pgAgent's and SQL Server's 'steps'): the form two definitions are compared in where a command is not
CREATE OR REPLACE FUNCTION pgvigil.job_def_without_command(p_def jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $fn$
  SELECT CASE WHEN jsonb_typeof(p_def -> 'steps') = 'object'
              THEN (p_def - 'command') || jsonb_build_object('steps',
                     (SELECT coalesce(jsonb_object_agg(s.key, CASE WHEN jsonb_typeof(s.value) = 'object' THEN s.value - 'command' ELSE s.value END), '{}'::jsonb)
                        FROM jsonb_each(p_def -> 'steps') s))
              ELSE p_def - 'command' END
$fn$;

-- pgvigil.job_text_compared(a, b): whether a command kept under the one setting is compared with one kept under the
-- other - both under one setting that keeps it; a NULL is not known
CREATE OR REPLACE FUNCTION pgvigil.job_text_compared(p_a text, p_b text)
RETURNS boolean LANGUAGE sql IMMUTABLE AS $fn$
  SELECT coalesce(p_a = p_b AND p_a IN ('full', 'normalized'), false)
$fn$;

-- pgvigil.job_text_not_compared(old, new): the change entry a version records for its command where it is not compared
CREATE OR REPLACE FUNCTION pgvigil.job_text_not_compared(p_old text, p_new text)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $fn$
  SELECT jsonb_build_array(jsonb_build_object('field', 'command',
           'old', 'not compared: read under query_text ' || coalesce(p_old, 'not known'),
           'new', 'not compared: read under query_text ' || coalesce(p_new, 'not known')))
$fn$;

-- 0094's job_version_track (its newest maker on every head: 0072, 0094), unchanged but for the setting: each read's
-- setting (p_defs' text_setting) stored with its version, and the compare by job_text_compared - where the command is
-- compared, the definitions whole and the scripts as before; elsewhere both definitions without their commands, the
-- command's 'not compared' entry beside any other change, and no script compare.
CREATE OR REPLACE FUNCTION pgvigil.job_version_track(p_instance_id int, p_at timestamptz, p_schedulers text[], p_defs jsonb)
RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  n int;
BEGIN
  IF EXISTS (SELECT 1 FROM pgvigil.job_versions v
              WHERE v.instance_id = p_instance_id AND v.scheduler = ANY (p_schedulers) AND v.valid_from >= p_at) THEN
    RETURN 0;
  END IF;
  WITH d AS (
    SELECT DISTINCT ON (e->>'scheduler', e->>'job_id')
           e->>'scheduler' AS scheduler, e->>'job_id' AS job_id, e->>'job_name' AS job_name,
           coalesce(jsonb_strip_nulls(e->'definition'), '{}'::jsonb) AS def, nullif(e->>'script', '') AS script,
           CASE WHEN e->>'script_format' ~ '^[0-9]{1,6}$' THEN (e->>'script_format')::int END AS script_format,
           CASE WHEN e->>'text_setting' IN ('full', 'normalized', 'none') THEN e->>'text_setting' END AS text_setting
      FROM jsonb_array_elements(coalesce(p_defs, '[]'::jsonb)) e
     WHERE e->>'job_id' IS NOT NULL AND e->>'scheduler' = ANY (p_schedulers)
     ORDER BY e->>'scheduler', e->>'job_id'
  ), cur AS (
    SELECT DISTINCT ON (v.scheduler, v.job_id) v.scheduler, v.job_id, v.job_name, v.version_no, v.def_hash, v.definition, v.dropped,
           v.script, v.script_format, v.valid_from, v.text_setting
      FROM pgvigil.job_versions v
     WHERE v.instance_id = p_instance_id AND v.scheduler = ANY (p_schedulers)
     ORDER BY v.scheduler, v.job_id, v.valid_from DESC
  ), m AS (
    -- each job of the read beside its newest version and its last read: whether the command is compared with the
    -- version's, and whether it changed since the read before, both reads under one setting that keeps it
    SELECT d.*, cur.job_id AS cur_job_id, cur.version_no AS cur_version_no, cur.def_hash AS cur_def_hash, cur.definition AS cur_def,
           cur.dropped AS cur_dropped, cur.script AS cur_script, cur.script_format AS cur_script_format, cur.valid_from AS cur_valid_from,
           cur.text_setting AS cur_setting, pgvigil.job_text_compared(cur.text_setting, d.text_setting) AS compared,
           coalesce(pgvigil.job_text_compared(b.text_setting, d.text_setting)
                    AND b.command_hash <> md5(pgvigil.job_def_commands(d.def)::text), false) AS read_changed
      FROM d LEFT JOIN cur ON cur.scheduler = d.scheduler AND cur.job_id = d.job_id
      LEFT JOIN pgvigil.job_read_baseline b
        ON b.instance_id = p_instance_id AND b.scheduler = d.scheduler AND b.job_id = d.job_id
  ), fill AS (
    -- the newest version's definition is the read's, command and all: (1) it was kept without a script (before 0094,
    -- or by a collector older than the script) or with one of another format - the script is written in place; (2) it
    -- was kept with no setting (before 0741, or by a collector not yet upgraded) - the read's setting is written in
    -- place, so the next read compares with it. Neither is a change.
    UPDATE pgvigil.job_versions v
       SET script = CASE WHEN m.script IS NOT NULL AND (m.cur_script IS NULL OR m.cur_script_format IS DISTINCT FROM m.script_format)
                          AND m.cur_script IS DISTINCT FROM m.script THEN m.script ELSE v.script END,
           script_format = CASE WHEN m.script IS NOT NULL AND (m.cur_script IS NULL OR m.cur_script_format IS DISTINCT FROM m.script_format)
                                 AND m.cur_script IS DISTINCT FROM m.script THEN m.script_format ELSE v.script_format END,
           text_setting = CASE WHEN m.cur_setting IS NULL AND m.text_setting IS NOT NULL THEN m.text_setting ELSE v.text_setting END
      FROM m
     WHERE v.instance_id = p_instance_id AND v.scheduler = m.scheduler AND v.job_id = m.cur_job_id AND v.valid_from = m.cur_valid_from
       AND NOT m.cur_dropped AND m.cur_def_hash = md5(m.def::text)
       AND ((m.script IS NOT NULL AND (m.cur_script IS NULL OR m.cur_script_format IS DISTINCT FROM m.script_format)
             AND m.cur_script IS DISTINCT FROM m.script)
         OR (m.cur_setting IS NULL AND m.text_setting IS NOT NULL))
    RETURNING 1
  )
  INSERT INTO pgvigil.job_versions (instance_id, scheduler, job_id, valid_from, version_no, job_name, def_hash, definition, dropped, changes, script,
                                    script_format, text_setting)
  -- a job seen for the first time, a definition changed in what is compared, another script where the command is
  -- compared, a job that came back
  SELECT p_instance_id, m.scheduler, m.job_id, p_at, coalesce(m.cur_version_no, 0) + 1, m.job_name, md5(m.def::text), m.def, false,
         CASE WHEN m.cur_job_id IS NULL THEN NULL
              WHEN m.compared THEN pgvigil.job_def_diff(m.cur_def, m.def)
                   || CASE WHEN m.cur_dropped THEN '[{"field": "job", "old": "dropped", "new": "present"}]'::jsonb ELSE '[]'::jsonb END
              ELSE pgvigil.job_def_diff(pgvigil.job_def_without_command(m.cur_def), pgvigil.job_def_without_command(m.def))
                   || CASE WHEN m.read_changed THEN pgvigil.job_text_changed(m.text_setting, m.cur_setting)
                           ELSE pgvigil.job_text_not_compared(m.cur_setting, m.text_setting) END
                   || CASE WHEN m.cur_dropped THEN '[{"field": "job", "old": "dropped", "new": "present"}]'::jsonb ELSE '[]'::jsonb END END,
         -- a read without a script (an older collector) keeps the script of the version before while the definition is the same
         coalesce(m.script, CASE WHEN m.cur_def_hash = md5(m.def::text) THEN m.cur_script END),
         CASE WHEN m.script IS NOT NULL THEN m.script_format WHEN m.cur_def_hash = md5(m.def::text) THEN m.cur_script_format END,
         m.text_setting
    FROM m
   WHERE m.cur_job_id IS NULL OR m.cur_dropped
      OR (m.compared AND m.cur_def_hash <> md5(m.def::text))
      OR (NOT m.compared AND pgvigil.job_def_without_command(m.cur_def) <> pgvigil.job_def_without_command(m.def))
      -- the command changed since the read before, both reads under one setting that keeps it, and the read is not
      -- the newest version's definition again (a change back to that version writes its setting in place, the fill
      -- above, never a second version equal to it)
      OR (NOT m.compared AND m.read_changed AND m.cur_def_hash <> md5(m.def::text))
      -- the script alone changed, in the format it was kept in, where the command is compared
      OR (m.compared AND m.cur_script IS NOT NULL AND m.script IS NOT NULL AND m.cur_script <> m.script
          AND m.cur_script_format IS NOT DISTINCT FROM m.script_format)
  UNION ALL
  -- a job this read no longer lists: kept, marked dropped at this read, with the last script and setting seen
  SELECT p_instance_id, cur.scheduler, cur.job_id, p_at, cur.version_no + 1, cur.job_name, cur.def_hash, cur.definition, true,
         '[{"field": "job", "old": "present", "new": "dropped"}]'::jsonb, cur.script, cur.script_format, cur.text_setting
    FROM cur
   WHERE NOT cur.dropped AND NOT EXISTS (SELECT 1 FROM d WHERE d.scheduler = cur.scheduler AND d.job_id = cur.job_id);
  GET DIAGNOSTICS n = ROW_COUNT;
  -- the read baseline: this read is each of its jobs' last read (an older read imported late returned above)
  INSERT INTO pgvigil.job_read_baseline AS b (instance_id, scheduler, job_id, read_at, text_setting, command_hash)
  SELECT DISTINCT ON (e->>'scheduler', e->>'job_id')
         p_instance_id, e->>'scheduler', e->>'job_id', p_at,
         CASE WHEN e->>'text_setting' IN ('full', 'normalized', 'none') THEN e->>'text_setting' END,
         md5(pgvigil.job_def_commands(coalesce(jsonb_strip_nulls(e->'definition'), '{}'::jsonb))::text)
    FROM jsonb_array_elements(coalesce(p_defs, '[]'::jsonb)) e
   WHERE e->>'job_id' IS NOT NULL AND e->>'scheduler' = ANY (p_schedulers)
   ORDER BY e->>'scheduler', e->>'job_id'
  ON CONFLICT (instance_id, scheduler, job_id) DO UPDATE
     SET read_at = EXCLUDED.read_at, text_setting = EXCLUDED.text_setting, command_hash = EXCLUDED.command_hash
   WHERE b.read_at < EXCLUDED.read_at;
  RETURN n;
END $$;

-- 0094's import_mssql_jobs (its newest maker on every head: 0066, 0072, 0094), unchanged but for each job row's
-- text_setting handed to job_version_track.
CREATE OR REPLACE FUNCTION pgvigil.import_mssql_jobs(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
  v_rows jsonb := pgvigil.mssql_rows(p_payload);
  v_newest boolean;
  v_month timestamptz;
  v_cursor bigint;
  v_mark bigint;
  v_from timestamptz;
BEGIN
  v_newest := pgvigil.mssql_hadr_read(p_instance_id, 'mssql_jobs', p_snapshot_at,
                (SELECT count(*)::int FROM jsonb_array_elements(v_rows) r WHERE r->>'kind' = 'job'));

  FOR v_month IN SELECT DISTINCT date_trunc('month', (r->>'run_utc')::timestamptz AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
                   FROM jsonb_array_elements(v_rows) r WHERE r->>'kind' = 'run' AND r->>'run_utc' IS NOT NULL LOOP
    PERFORM pgvigil.ensure_month_partition('mssql_job_runs', v_month);
  END LOOP;
  -- a row is stored once: the same number, job, step and msdb date and time, within three hours of the instant
  -- (the instant itself moves by an hour when the server's offset changes between two reads of one row)
  INSERT INTO pgvigil.mssql_job_runs (instance_id, snapshot_at, history_id, job_id, job_name, step_id, step_name, run_date, run_time,
      run_status, duration_s, sql_message_id, sql_severity, retries, message)
  SELECT DISTINCT ON ((r->>'history_id')::bigint)
         p_instance_id, (r->>'run_utc')::timestamptz, (r->>'history_id')::bigint, r->>'job_id', r->>'job_name', (r->>'step_id')::int,
         r->>'step_name', (r->>'run_date')::int, (r->>'run_time')::int, (r->>'run_status')::int, (r->>'duration_s')::bigint, (r->>'sql_message_id')::int,
         (r->>'sql_severity')::int, (r->>'retries')::int, r->>'message'
    FROM jsonb_array_elements(v_rows) r
   WHERE r->>'kind' = 'run' AND r->>'run_utc' IS NOT NULL AND r->>'history_id' IS NOT NULL AND r->>'job_id' IS NOT NULL
     AND r->>'step_id' IS NOT NULL
     AND NOT EXISTS (SELECT 1 FROM pgvigil.mssql_job_runs x
                      WHERE x.instance_id = p_instance_id
                        AND x.snapshot_at BETWEEN (r->>'run_utc')::timestamptz - interval '3 hours' AND (r->>'run_utc')::timestamptz + interval '3 hours'
                        AND x.history_id = (r->>'history_id')::bigint AND x.job_id = r->>'job_id' AND x.step_id = (r->>'step_id')::int
                        AND x.run_date IS NOT DISTINCT FROM (r->>'run_date')::int AND x.run_time IS NOT DISTINCT FROM (r->>'run_time')::int);

  -- the outcome rows this read touched and that were not looked at yet: the step that failed (the last step row of
  -- the run with the run's own status: failed for a failed run, cancelled for a cancelled one) and the retries of
  -- the run's steps. A run's step rows are the job's rows with a smaller number from the run's start on (the
  -- outcome row carries the job's start and its whole duration).
  SELECT min((r->>'run_utc')::timestamptz) INTO v_from
    FROM jsonb_array_elements(v_rows) r WHERE r->>'kind' = 'run' AND r->>'step_id' = '0' AND r->>'run_utc' IS NOT NULL;
  IF v_from IS NOT NULL THEN
    UPDATE pgvigil.mssql_job_runs o
       SET failed_step_id = f.step_id, failed_step_name = f.step_name, failed_message = f.message,
           failed_sql_message_id = f.sql_message_id, failed_sql_severity = f.sql_severity,
           step_retries = coalesce(t.retries, 0)
      FROM pgvigil.mssql_job_runs r
      LEFT JOIN LATERAL (SELECT x.step_id, x.step_name, x.message, x.sql_message_id, x.sql_severity
                           FROM pgvigil.mssql_job_runs x
                          WHERE x.instance_id = r.instance_id AND x.job_id = r.job_id AND x.step_id > 0
                            AND r.run_status IN (0, 3) AND x.run_status = r.run_status
                            AND x.snapshot_at >= r.snapshot_at - interval '1 second'
                            AND x.snapshot_at <= r.snapshot_at + make_interval(secs => coalesce(r.duration_s, 0) + 60)
                            AND x.history_id < r.history_id
                          ORDER BY x.history_id DESC LIMIT 1) f ON true
      LEFT JOIN LATERAL (SELECT sum(x.retries) AS retries
                           FROM pgvigil.mssql_job_runs x
                          WHERE x.instance_id = r.instance_id AND x.job_id = r.job_id AND x.step_id > 0
                            AND x.snapshot_at >= r.snapshot_at - interval '1 second'
                            AND x.snapshot_at <= r.snapshot_at + make_interval(secs => coalesce(r.duration_s, 0) + 60)
                            AND x.history_id < r.history_id) t ON true
     WHERE r.instance_id = p_instance_id AND r.step_id = 0 AND r.step_retries IS NULL AND r.snapshot_at >= v_from
       AND o.snapshot_at >= v_from   -- bounds the target's partitions too
       AND o.instance_id = r.instance_id AND o.snapshot_at = r.snapshot_at AND o.history_id = r.history_id
       AND o.job_id = r.job_id AND o.step_id = 0;
  END IF;

  SELECT (r->>'last_history_id')::bigint, (r->>'mark')::bigint INTO v_cursor, v_mark
    FROM jsonb_array_elements(v_rows) r WHERE r->>'kind' = 'cursor' LIMIT 1;
  IF v_cursor IS NOT NULL AND v_newest THEN
    INSERT INTO pgvigil.mssql_jobs_cursor (instance_id, last_history_id, mark, updated_at) VALUES (p_instance_id, v_cursor, v_mark, p_snapshot_at)
    ON CONFLICT (instance_id) DO UPDATE SET last_history_id = EXCLUDED.last_history_id, mark = EXCLUDED.mark, updated_at = EXCLUDED.updated_at;
  END IF;

  IF NOT v_newest THEN
    RETURN;
  END IF;
  DELETE FROM pgvigil.mssql_jobs WHERE instance_id = p_instance_id;
  INSERT INTO pgvigil.mssql_jobs (instance_id, job_id, snapshot_at, name, enabled, description, category, owner, created_at,
      modified_at, schedules, enabled_schedules, schedule_names, next_run_at, last_outcome, last_run_at, last_duration_s,
      last_message, running_since, running_after_step, steps, schedule_text)
  SELECT DISTINCT ON (r->>'job_id') p_instance_id, r->>'job_id', p_snapshot_at, r->>'name', (r->>'enabled')::int = 1, r->>'description',
         r->>'category', r->>'owner', (r->>'created_utc')::timestamptz, (r->>'modified_utc')::timestamptz, (r->>'schedules')::int,
         (r->>'enabled_schedules')::int, r->>'schedule_names', (r->>'next_run_utc')::timestamptz, (r->>'last_outcome')::int,
         (r->>'last_run_utc')::timestamptz, (r->>'last_duration_s')::bigint, r->>'last_message',
         (r->>'running_since_utc')::timestamptz, (r->>'running_after_step')::int,
         (SELECT jsonb_agg(s - 'kind' - 'job_id' ORDER BY (s->>'step_id')::int) FROM jsonb_array_elements(v_rows) s
           WHERE s->>'kind' = 'step' AND s->>'job_id' = r->>'job_id'),
         (SELECT string_agg(coalesce(s->>'runs', s->>'schedule_name') || CASE WHEN (s->>'enabled')::int = 0 THEN ' (disabled)' ELSE '' END,
                            '; ' ORDER BY s->>'schedule_key')
            FROM jsonb_array_elements(v_rows) s WHERE s->>'kind' = 'schedule' AND s->>'job_id' = r->>'job_id')
    FROM jsonb_array_elements(v_rows) r
   WHERE r->>'kind' = 'job' AND r->>'job_id' IS NOT NULL AND r->>'name' IS NOT NULL;

  -- each job's definition against the versions kept
  PERFORM pgvigil.job_version_track(p_instance_id, p_snapshot_at, ARRAY['sqlagent'],
    (SELECT jsonb_agg(jsonb_build_object('scheduler', 'sqlagent', 'job_id', r->>'job_id', 'job_name', r->>'name', 'script', r->'script', 'script_format', r->'script_format', 'text_setting', r->'text_setting', 'definition',
        jsonb_build_object(
          'name', r->'name', 'enabled', (r->>'enabled')::int = 1, 'owner', r->'owner', 'category', r->'category',
          'description', r->'description', 'start step', r->'start_step_id',
          'notifications', jsonb_strip_nulls(jsonb_build_object(
              'email', pgvigil.mssql_notify_level((r->>'notify_level_email')::int), 'email operator', r->'notify_email_operator',
              'page', pgvigil.mssql_notify_level((r->>'notify_level_page')::int), 'page operator', r->'notify_page_operator',
              'event log', pgvigil.mssql_notify_level((r->>'notify_level_eventlog')::int),
              'delete the job', pgvigil.mssql_notify_level((r->>'delete_level')::int))),
          'schedules', coalesce((SELECT jsonb_object_agg(coalesce(s->>'schedule_key', s->>'schedule_name'),
                                     jsonb_build_object('enabled', (s->>'enabled')::int = 1, 'runs', s->'runs'))
                                   FROM jsonb_array_elements(v_rows) s
                                  WHERE s->>'kind' = 'schedule' AND s->>'job_id' = r->>'job_id'
                                    AND coalesce(s->>'schedule_key', s->>'schedule_name') IS NOT NULL), '{}'::jsonb),
          'steps', coalesce((SELECT jsonb_object_agg('step ' || CASE WHEN (s->>'step_id')::int < 10 THEN '0' ELSE '' END || (s->>'step_id'),
                                     jsonb_build_object('name', s->'step_name', 'subsystem', s->'subsystem', 'database', s->'database_name',
                                                        'command', s->'command', 'on success', s->'on_success', 'on failure', s->'on_fail',
                                                        'retries', s->'retry_attempts', 'retry interval (minutes)', s->'retry_interval',
                                                        'output file', s->'output_file', 'proxy', s->'proxy'))
                               FROM jsonb_array_elements(v_rows) s
                              WHERE s->>'kind' = 'step' AND s->>'job_id' = r->>'job_id' AND s->>'step_id' IS NOT NULL), '{}'::jsonb))))
       FROM jsonb_array_elements(v_rows) r
      WHERE r->>'kind' = 'job' AND r->>'job_id' IS NOT NULL AND r->>'name' IS NOT NULL));
END $$;

-- M7, THE DIFF GRID by the mark, in the house's rename-and-wrap form: the diff_jobs that stands when this file runs
-- (0086's on this branch; 0331's script compare on a head that holds it) is renamed diff_jobs_pre0741 and wrapped,
-- never written whole again. The wrapper reads each side's version's setting: where the command is compared its row
-- stands as the body gave it (two under normalized beside an entry that names the shape); elsewhere the command's and
-- the script's entries leave the row, an entry says why, and a row with nothing else differing is 'not compared' (a
-- status of its own beside same, different, only a and only b), never 'same'. Across two instances an unnamed pg_cron
-- job read under none on either side has nothing to be paired by: each side is its own 'not compared' row; a side with
-- no version, or one kept with no setting, is no 'none' (every job comes back as a row). An 'info' entry of the body
-- (0331's 'kept in two formats') is no difference. THE JOIN WITH 0331: migrate runs every file not yet recorded in
-- name order, so a store that took this file before a build holding 0331 runs 0331 after it, and 0331's CREATE OR
-- REPLACE of diff_jobs replaces this wrapper; the build that joins the two carries a file after 0331 that renames and
-- wraps again.
DO $$ BEGIN
  IF to_regprocedure('pgvigil.diff_jobs_pre0741(int, timestamptz, int, timestamptz)') IS NULL THEN
    ALTER FUNCTION pgvigil.diff_jobs(int, timestamptz, int, timestamptz) RENAME TO diff_jobs_pre0741;
  END IF;
END $$;

CREATE OR REPLACE FUNCTION pgvigil.diff_jobs(p_a int, p_at_a timestamptz, p_b int, p_at_b timestamptz)
RETURNS TABLE (scheduler text, job_name text, a_job_id text, b_job_id text, status text, fields jsonb,
               a_valid_from timestamptz, b_valid_from timestamptz)
LANGUAGE sql STABLE AS $$
  WITH r AS (
    SELECT o.*, va.text_setting AS sa, vb.text_setting AS sb, pgvigil.job_text_compared(va.text_setting, vb.text_setting) AS compared,
           p_a <> p_b AND o.scheduler = 'pg_cron' AND o.job_name IS NULL
             AND coalesce(va.text_setting = 'none' OR vb.text_setting = 'none', false) AS unpaired
      FROM pgvigil.diff_jobs_pre0741(p_a, p_at_a, p_b, p_at_b) o
      LEFT JOIN pgvigil.job_versions va
        ON va.instance_id = p_a AND va.scheduler = o.scheduler AND va.job_id = o.a_job_id AND va.valid_from = o.a_valid_from
      LEFT JOIN pgvigil.job_versions vb
        ON vb.instance_id = p_b AND vb.scheduler = o.scheduler AND vb.job_id = o.b_job_id AND vb.valid_from = o.b_valid_from
  ), x AS (
    SELECT r.scheduler, r.job_name, r.a_job_id, r.b_job_id, r.a_valid_from, r.b_valid_from, r.unpaired,
           CASE WHEN r.a_job_id IS NULL OR r.b_job_id IS NULL OR (r.compared AND r.sa = 'full') THEN r.status
                WHEN r.compared THEN r.status
                WHEN EXISTS (SELECT 1 FROM jsonb_array_elements(coalesce(r.fields, '[]'::jsonb)) f
                              WHERE NOT (f->>'field' = 'command' OR f->>'field' LIKE '% / command' OR f ? 'script')
                                AND NOT f ? 'info') THEN 'different'
                ELSE 'not compared' END AS status,
           CASE WHEN r.a_job_id IS NULL OR r.b_job_id IS NULL OR (r.compared AND r.sa = 'full') THEN r.fields
                WHEN r.compared
                THEN coalesce(r.fields, '[]'::jsonb) || jsonb_build_array(jsonb_build_object('field', 'command', 'info',
                       'compared by its shape: both sides keep it under query_text normalized, so a change only in a literal or a number is not seen'))
                ELSE coalesce((SELECT jsonb_agg(f ORDER BY k) FROM jsonb_array_elements(coalesce(r.fields, '[]'::jsonb)) WITH ORDINALITY e(f, k)
                                WHERE NOT (f->>'field' = 'command' OR f->>'field' LIKE '% / command' OR f ? 'script')), '[]'::jsonb)
                     || jsonb_build_array(jsonb_build_object('field', 'command', 'info',
                          'not compared: side A read it under query_text ' || coalesce(r.sa, 'not known') || ', side B under '
                          || coalesce(r.sb, 'not known'))) END AS fields
      FROM r
  )
  SELECT x.scheduler, x.job_name, x.a_job_id, x.b_job_id, x.status, x.fields, x.a_valid_from, x.b_valid_from
    FROM x WHERE NOT x.unpaired
  UNION ALL
  SELECT x.scheduler, NULL, x.a_job_id, NULL, 'not compared', NULL, x.a_valid_from, NULL FROM x WHERE x.unpaired AND x.a_job_id IS NOT NULL
  UNION ALL
  SELECT x.scheduler, NULL, NULL, x.b_job_id, 'not compared', NULL, NULL, x.b_valid_from FROM x WHERE x.unpaired AND x.b_job_id IS NOT NULL
   ORDER BY 1, 2, 3, 4
$$;

-- 5. pgvigil.job_exclusion(instance, name, command, the stored result): 0102's job_exclusion with its command branch
-- read from the result the collector's match stored - a live command exclusion that is the live end of an id the
-- result holds (4b: an id an edit replaced is taken by its successor); '{}' takes none. A NULL result ('not matched')
-- falls back to 0102's match on the stored command, so a job a site excluded is not put back into the checks by the
-- upgrade, and a '*' command exclusion still takes a pgAgent job (its command is NULL). 0102's three-argument form
-- stays, unchanged, for a caller not yet moved.
CREATE OR REPLACE FUNCTION pgvigil.job_exclusion(p_instance_id int, p_job_name text, p_command text, p_command_exclusions bigint[])
RETURNS text LANGUAGE sql STABLE AS $fn$
  SELECT CASE x.level WHEN 'root' THEN 'every instance' ELSE 'this instance' END || ': ' || x.match_on || ' like ' || x.pattern
    FROM pgvigil.job_exclusions x
   WHERE x.ended_at IS NULL AND (x.level = 'root' OR x.instance_id = p_instance_id)
     AND CASE WHEN x.match_on = 'name' THEN coalesce(p_job_name, '') ILIKE pgvigil.job_pattern_like(x.pattern)
              WHEN p_command_exclusions IS NULL THEN coalesce(p_command, '') ILIKE pgvigil.job_pattern_like(x.pattern)
              ELSE x.exclusion_id IN (SELECT pgvigil.job_exclusion_live(u) FROM unnest(p_command_exclusions) u) END
   ORDER BY CASE x.level WHEN 'instance' THEN 1 ELSE 2 END, x.exclusion_id
   LIMIT 1
$fn$;

-- 6. 0102's job_exclusion_rows (L210-L223, its only maker), a command exclusion's jobs counted from each job's stored
-- result by the live end of each id it holds (4b), a NULL result by 0102's match on the stored command
-- job_exclusion_rows: the live exclusions an instance's jobs can take, and the jobs each one takes now
CREATE OR REPLACE FUNCTION pgvigil.job_exclusion_rows(p_instance_id int)
RETURNS TABLE (exclusion_id bigint, level text, match_on text, pattern text, note text, created_by text, created_at timestamptz,
               jobs_taken bigint, jobs text)
LANGUAGE sql STABLE AS $$
  SELECT x.exclusion_id, x.level, x.match_on, x.pattern, x.note, x.created_by, x.created_at,
         count(j.job_id), string_agg(coalesce(j.job_name, j.job_id::text), ', ' ORDER BY j.job_name) FILTER (WHERE j.job_id IS NOT NULL)
    FROM pgvigil.job_exclusions x
    LEFT JOIN pgvigil.jobs j ON j.instance_id = p_instance_id AND j.is_present
         AND CASE WHEN x.match_on = 'name' THEN coalesce(j.job_name, j.job_id::text) ILIKE pgvigil.job_pattern_like(x.pattern)
                  WHEN j.command_exclusions IS NULL THEN coalesce(j.command, '') ILIKE pgvigil.job_pattern_like(x.pattern)
                  ELSE x.exclusion_id IN (SELECT pgvigil.job_exclusion_live(u) FROM unnest(j.command_exclusions) u) END
   WHERE x.ended_at IS NULL AND (x.level = 'root' OR x.instance_id = p_instance_id)
   GROUP BY x.exclusion_id
   ORDER BY CASE x.level WHEN 'instance' THEN 1 ELSE 2 END, x.exclusion_id
$$;

-- 7. 0102's job_failures (L225-L232) and job_report_checks (L234-L260), their newest makers (0009 and 0027 made them
-- first): a run is judged by its job's stored result, a run with no job row by its own (M5); job_report_checks reads
-- the job's result by its key, so 0027's job_report keeps its columns
-- the checks without the excluded jobs: the overview's 'jobs' check (0009's view) and the job report's (0027's view)
CREATE OR REPLACE VIEW pgvigil.job_failures AS
  SELECT r.instance_id, r.scheduler, r.job_id, j.job_name, r.run_id, r.status, r.return_message, r.start_time, r.end_time, r.duration_secs
    FROM pgvigil.job_runs r
    LEFT JOIN pgvigil.jobs j ON j.instance_id = r.instance_id AND j.scheduler = r.scheduler AND j.job_id = r.job_id
   WHERE r.start_time > now() - interval '1 day'
     AND r.status IN ('failed', 'internal error', 'aborted')
     AND pgvigil.job_exclusion(r.instance_id, coalesce(j.job_name, r.job_id::text), coalesce(j.command, r.command),
                               CASE WHEN j.job_id IS NULL THEN r.command_exclusions ELSE j.command_exclusions END) IS NULL;

CREATE OR REPLACE VIEW pgvigil.job_report_checks AS
WITH r AS (
  SELECT *, scheduler || ' ' || coalesce(job_name, job_id::text) AS object
    FROM pgvigil.job_report v
   WHERE is_present AND coalesce(active, true)
     AND pgvigil.job_exclusion(instance_id, coalesce(job_name, job_id::text), command,
                               (SELECT g.command_exclusions FROM pgvigil.jobs g
                                 WHERE g.instance_id = v.instance_id AND g.scheduler = v.scheduler AND g.job_id = v.job_id)) IS NULL
)
SELECT instance_id, 'critical' AS severity, 'job failing repeatedly' AS check_name, object, last_start AS at,
       'failed ' || fail_streak::text || ' times in a row; '
       || coalesce('last success ' || to_char(last_ok AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI') || ' UTC', 'no success in 30 days')
       || coalesce(': ' || left(last_message, 200), '') AS detail
  FROM r WHERE fail_streak >= 3
UNION ALL
SELECT instance_id, 'warning', 'job run over twice its average', object, last_start,
       CASE WHEN last_running THEN 'running for ' ELSE 'the run took ' END || last_duration_secs::text || ' s (started '
       || to_char(last_start AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI') || ' UTC) against an average of ' || base_avg_secs::text
       || ' s over ' || base_runs::text || ' successful runs in 30 days'
  FROM r WHERE over_average
UNION ALL
SELECT instance_id, 'critical', 'job schedule missed', object, coalesce(prior_due, next_run),
       CASE WHEN scheduler = 'pg_cron'
            THEN 'no run since ' || to_char(prior_due AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI') || ' UTC: two scheduled runs of '''
                 || schedule || ''' went by without one; last run ' || coalesce(to_char(last_start AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI') || ' UTC', 'none in 30 days')
                 || CASE WHEN last_running THEN ', its row still says running over a day later (left behind by a crashed or restarted launcher?)' ELSE '' END
                 || ' (is pg_cron running, cron.database_name right, the job''s node reachable?)'
            ELSE 'pgAgent''s next run ' || to_char(next_run AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI') || ' UTC is past and the job has not started: is the pgAgent service running?' END
  FROM r WHERE missed;

-- 8. 0102's pg_jobs_running (L370-L404, its only maker), a run judged by its job's stored result (the join holds a
-- job row for every run it returns)
-- pg_jobs_running: every pg_cron / pgAgent run of an instance that the newest read of its job still saw running (the
-- collector reads a run without an end on every read, so its snapshot_at follows the job's); running_secs from its
-- start to now; the average, count and longest of the job's successful runs in 30 days; the estimated end = the start
-- plus that average (none without a successful run); over_average as the job report's rule (3 runs or more, over
-- twice the average and 10 s more); pgAgent's step running now (0102's step log).
CREATE OR REPLACE FUNCTION pgvigil.pg_jobs_running(p_instance_id int)
RETURNS TABLE (scheduler text, job_id bigint, job_name text, run_id bigint, job_pid int, datname text, run_as text, command text,
               status text, start_time timestamptz, running_secs double precision, avg_secs double precision, ok_runs bigint,
               max_secs double precision, estimated_end timestamptz, over_average boolean, current_step text,
               current_step_start timestamptz, read_at timestamptz, active boolean, excluded_by text)
LANGUAGE sql STABLE AS $$
  SELECT r.scheduler, r.job_id, coalesce(j.job_name, r.job_id::text), r.run_id, r.job_pid, coalesce(r.datname, j.datname),
         coalesce(r.run_as, j.run_as), coalesce(r.command, j.command), r.status, r.start_time,
         round(extract(epoch FROM now() - r.start_time)::numeric, 1)::float8,
         round(a.avg_secs::numeric, 1)::float8, coalesce(a.n, 0), round(a.max_secs::numeric, 1)::float8,
         CASE WHEN a.n > 0 THEN r.start_time + make_interval(secs => a.avg_secs) END,
         coalesce(a.n >= 3 AND extract(epoch FROM now() - r.start_time) > greatest(2 * a.avg_secs, a.avg_secs + 10), false),
         st.step_name, st.start_time, r.snapshot_at, j.active,
         pgvigil.job_exclusion(r.instance_id, coalesce(j.job_name, r.job_id::text), coalesce(j.command, r.command), j.command_exclusions)
    FROM pgvigil.job_runs r
    JOIN pgvigil.jobs j ON j.instance_id = r.instance_id AND j.scheduler = r.scheduler AND j.job_id = r.job_id
    LEFT JOIN LATERAL (SELECT avg(x.duration_secs) AS avg_secs, count(*) AS n, max(x.duration_secs) AS max_secs
                         FROM pgvigil.job_runs x
                        WHERE x.instance_id = r.instance_id AND x.scheduler = r.scheduler AND x.job_id = r.job_id
                          AND x.status = 'succeeded' AND x.duration_secs IS NOT NULL
                          AND x.start_time > now() - interval '30 days' AND x.run_id <> r.run_id) a ON true
    LEFT JOIN LATERAL (SELECT s.step_name, s.start_time FROM pgvigil.job_step_runs s
                        WHERE r.scheduler = 'pgagent' AND s.instance_id = r.instance_id AND s.job_id = r.job_id AND s.run_id = r.run_id
                          AND s.end_time IS NULL
                        ORDER BY s.start_time DESC LIMIT 1) st ON true
   WHERE r.instance_id = p_instance_id AND r.end_time IS NULL
     AND r.status NOT IN ('succeeded', 'failed', 'internal error', 'aborted')
     AND j.is_present AND r.snapshot_at >= j.snapshot_at - interval '1 second'
   ORDER BY r.start_time
$$;

-- 9. 0137's job_status_view (L56-L195, its only maker), a PostgreSQL job judged by its stored result; 0137's
-- job_status reads this function and holds no call of job_exclusion, so it is not re-made
CREATE OR REPLACE FUNCTION pgvigil.job_status_view(p_ids int[])
RETURNS TABLE (instance_id int, scheduler text, job_id text, job_name text, level text, threshold_id bigint, fail_24h bigint, fail_7d bigint,
               step_fail_24h bigint, step_fail_7d bigint, last_failed_at timestamptz, last_succeeded_at timestamptz,
               last_outcome text, status text, reason text, horizon_min int)
LANGUAGE sql STABLE AS $$
  WITH h AS MATERIALIZED (
    -- H in minutes: 7 days (10080) at least, 400 days (576000) at most
    SELECT least(576000, greatest(10080, coalesce(max(greatest(coalesce(t.since_fail_warn_min, 0), coalesce(t.since_fail_crit_min, 0),
                                                                 coalesce(t.since_ok_warn_min, 0), coalesce(t.since_ok_crit_min, 0))), 0)))::int AS mins
      FROM pgvigil.job_thresholds t
     WHERE t.ended_at IS NULL AND (t.level = 'root' OR t.instance_id = ANY(p_ids))
  ), j AS (
    SELECT m.instance_id, 'sqlagent'::text AS scheduler, m.job_id, m.name AS job_name,
           CASE m.last_outcome WHEN 0 THEN 'failed' WHEN 1 THEN 'succeeded' WHEN 2 THEN 'retry' WHEN 3 THEN 'cancelled' END AS last_outcome,
           c.fail_24h, c.fail_7d, c.step_fail_24h, c.step_fail_7d, lf.at AS last_failed_at, lf.cancelled AS last_fail_cancelled,
           ls.at AS last_succeeded_at, fr.at AS first_run_at, NULL::text AS excluded_by, NOT coalesce(m.enabled, true) AS disabled
      FROM pgvigil.mssql_jobs m
      -- the failed and cancelled rows of 7 days: mssql_job_runs_failed_idx
      LEFT JOIN LATERAL (SELECT count(*) FILTER (WHERE r.step_id = 0 AND r.snapshot_at > now() - interval '24 hours') AS fail_24h,
                                count(*) FILTER (WHERE r.step_id = 0) AS fail_7d,
                                count(*) FILTER (WHERE r.step_id > 0 AND r.snapshot_at > now() - interval '24 hours') AS step_fail_24h,
                                count(*) FILTER (WHERE r.step_id > 0) AS step_fail_7d
                           FROM pgvigil.mssql_job_runs r
                          WHERE r.instance_id = m.instance_id AND r.job_id = m.job_id AND r.run_status IN (0, 3)
                            AND r.snapshot_at > now() - interval '7 days' AND r.snapshot_at <= now()) c ON true
      -- the newest failed or cancelled job row inside H, or with no cut when the last run failed or was cancelled:
      -- mssql_job_runs_failed_idx
      LEFT JOIN LATERAL (SELECT r.snapshot_at AS at, r.run_status = 3 AS cancelled FROM pgvigil.mssql_job_runs r
                          WHERE r.instance_id = m.instance_id AND r.job_id = m.job_id AND r.step_id = 0 AND r.run_status IN (0, 3)
                            AND (m.last_outcome IN (0, 3) OR r.snapshot_at > now() - make_interval(mins => (SELECT h.mins FROM h)))
                          ORDER BY r.snapshot_at DESC LIMIT 1) lf ON true
      -- the newest succeeded job row inside H: the job's newest rows in mssql_job_runs_job_idx
      LEFT JOIN LATERAL (SELECT r.snapshot_at AS at FROM pgvigil.mssql_job_runs r
                          WHERE r.instance_id = m.instance_id AND r.job_id = m.job_id AND r.step_id = 0 AND r.run_status = 1
                            AND r.snapshot_at > now() - make_interval(mins => (SELECT h.mins FROM h))
                          ORDER BY r.snapshot_at DESC LIMIT 1) ls ON true
      -- the job's first stored run: the first row of mssql_job_runs_job_idx (a job row is its run's oldest row)
      LEFT JOIN LATERAL (SELECT r.snapshot_at AS at FROM pgvigil.mssql_job_runs r
                          WHERE r.instance_id = m.instance_id AND r.job_id = m.job_id AND r.step_id = 0
                          ORDER BY r.snapshot_at LIMIT 1) fr ON true
     WHERE m.instance_id = ANY(p_ids)
    UNION ALL
    SELECT g.instance_id, g.scheduler, g.job_id::text, coalesce(g.job_name, g.job_id::text),
           lr.outcome, c.fail_24h, c.fail_7d, coalesce(sf.step_fail_24h, 0), coalesce(sf.step_fail_7d, 0), lf.at, lf.cancelled, ls.at, fr.at,
           pgvigil.job_exclusion(g.instance_id, coalesce(g.job_name, g.job_id::text), g.command, g.command_exclusions), NOT coalesce(g.active, true)
      FROM pgvigil.jobs g
      -- the failed and aborted runs of 7 days: job_runs_failed_idx
      LEFT JOIN LATERAL (SELECT count(*) FILTER (WHERE r.start_time > now() - interval '24 hours') AS fail_24h, count(*) AS fail_7d
                           FROM pgvigil.job_runs r
                          WHERE r.instance_id = g.instance_id AND r.scheduler = g.scheduler AND r.job_id = g.job_id
                            AND r.status IN ('failed', 'internal error', 'aborted')
                            AND r.start_time > now() - interval '7 days' AND r.start_time <= now()) c ON true
      -- pgAgent's failed and aborted steps (0102's step log); pg_cron has no steps
      LEFT JOIN LATERAL (SELECT count(*) FILTER (WHERE s.start_time > now() - interval '24 hours') AS step_fail_24h, count(*) AS step_fail_7d
                           FROM pgvigil.job_step_runs s
                          WHERE g.scheduler = 'pgagent' AND s.instance_id = g.instance_id AND s.job_id = g.job_id AND s.status IN ('failed', 'aborted')
                            AND s.start_time > now() - interval '7 days' AND s.start_time <= now()) sf ON true
      -- the newest run that has a start: the last row of job_runs_job_start_idx (0102 sorted a job's every run for it)
      LEFT JOIN LATERAL (SELECT CASE WHEN r.status = 'succeeded' THEN 'succeeded' WHEN r.status IN ('failed', 'internal error') THEN 'failed'
                                     WHEN r.status = 'aborted' THEN 'cancelled' WHEN r.end_time IS NULL THEN 'running' ELSE r.status END AS outcome
                           FROM pgvigil.job_runs r
                          WHERE r.instance_id = g.instance_id AND r.scheduler = g.scheduler AND r.job_id = g.job_id AND r.start_time IS NOT NULL
                          ORDER BY r.start_time DESC LIMIT 1) lr ON true
      -- the newest failed or aborted run inside H, or with no cut when the newest run failed or was aborted:
      -- job_runs_failed_idx
      LEFT JOIN LATERAL (SELECT r.start_time AS at, r.status = 'aborted' AS cancelled FROM pgvigil.job_runs r
                          WHERE r.instance_id = g.instance_id AND r.scheduler = g.scheduler AND r.job_id = g.job_id
                            AND r.status IN ('failed', 'internal error', 'aborted')
                            AND (lr.outcome IN ('failed', 'cancelled') OR r.start_time > now() - make_interval(mins => (SELECT h.mins FROM h)))
                          ORDER BY r.start_time DESC LIMIT 1) lf ON true
      -- the newest succeeded run inside H: the job's newest rows in job_runs_job_start_idx
      LEFT JOIN LATERAL (SELECT r.start_time AS at FROM pgvigil.job_runs r
                          WHERE r.instance_id = g.instance_id AND r.scheduler = g.scheduler AND r.job_id = g.job_id
                            AND r.status = 'succeeded'
                            AND r.start_time > now() - make_interval(mins => (SELECT h.mins FROM h))
                          ORDER BY r.start_time DESC LIMIT 1) ls ON true
      -- the job's first stored run: the first row of job_runs_job_start_idx
      LEFT JOIN LATERAL (SELECT r.start_time AS at FROM pgvigil.job_runs r
                          WHERE r.instance_id = g.instance_id AND r.scheduler = g.scheduler AND r.job_id = g.job_id AND r.start_time IS NOT NULL
                          ORDER BY r.start_time LIMIT 1) fr ON true
     WHERE g.instance_id = ANY(p_ids) AND g.is_present
  ), e AS (
    SELECT j.*, t.threshold_id, coalesce(t.level, 'default') AS level,
           t.fail_24h_warn, t.fail_24h_crit, t.fail_7d_warn, t.fail_7d_crit, t.step_fail_24h_warn, t.step_fail_24h_crit,
           t.step_fail_7d_warn, t.step_fail_7d_crit, t.since_ok_warn_min, t.since_ok_crit_min,
           -- no threshold row at any level: DBA Dash's default row
           CASE WHEN t.threshold_id IS NULL THEN 10080 ELSE t.since_fail_warn_min END AS since_fail_warn_min,
           CASE WHEN t.threshold_id IS NULL THEN 60 ELSE t.since_fail_crit_min END AS since_fail_crit_min,
           CASE WHEN t.threshold_id IS NULL THEN 'crit' ELSE t.last_fail_is END AS last_fail_is,
           extract(epoch FROM now() - j.last_failed_at) / 60 AS fail_min,
           extract(epoch FROM now() - coalesce(j.last_succeeded_at, j.first_run_at)) / 60 AS ok_min,
           -- no success inside H for a job that ran before it: the minutes since its first run are not 'since a success'
           j.last_succeeded_at IS NULL AND j.first_run_at <= now() - make_interval(mins => (SELECT h.mins FROM h)) AS ok_past
      FROM j
      LEFT JOIN LATERAL (SELECT t.* FROM pgvigil.job_thresholds t
                          WHERE t.ended_at IS NULL
                            AND (t.level = 'root' OR (t.instance_id = j.instance_id AND (t.level = 'instance' OR t.job_name = j.job_name)))
                          ORDER BY CASE t.level WHEN 'job' THEN 1 WHEN 'instance' THEN 2 ELSE 3 END LIMIT 1) t ON true
  )
  SELECT e.instance_id, e.scheduler, e.job_id, e.job_name, e.level, e.threshold_id, e.fail_24h, e.fail_7d, e.step_fail_24h, e.step_fail_7d,
         e.last_failed_at, e.last_succeeded_at, e.last_outcome,
         CASE WHEN e.excluded_by IS NOT NULL THEN 'excluded' WHEN e.disabled THEN 'none'
              ELSE coalesce(b.sev, CASE WHEN num_nonnulls(e.fail_24h_warn, e.fail_24h_crit, e.fail_7d_warn, e.fail_7d_crit, e.step_fail_24h_warn,
                                                e.step_fail_24h_crit, e.step_fail_7d_warn, e.step_fail_7d_crit, e.since_fail_warn_min,
                                                e.since_fail_crit_min, e.since_ok_warn_min, e.since_ok_crit_min, e.last_fail_is) > 0
                              THEN 'ok' ELSE 'none' END) END,
         CASE WHEN e.excluded_by IS NOT NULL THEN 'left out of the job checks (' || e.excluded_by || ')'
              WHEN e.disabled THEN 'the job is disabled' ELSE b.why END,
         (SELECT h.mins FROM h)
    FROM e
    LEFT JOIN LATERAL (
      SELECT v.sev, v.why
        FROM (VALUES
          (1, 'crit', e.last_outcome IN ('failed', 'cancelled') AND e.last_fail_is = 'crit',
              CASE e.last_outcome WHEN 'cancelled' THEN 'the last run was cancelled' ELSE 'the last run failed' END),
          (2, 'crit', e.fail_24h >= e.fail_24h_crit, format('%s failed run(s) in 24 hours (critical at %s)', e.fail_24h, e.fail_24h_crit)),
          (3, 'crit', e.fail_7d >= e.fail_7d_crit, format('%s failed run(s) in 7 days (critical at %s)', e.fail_7d, e.fail_7d_crit)),
          (4, 'crit', e.step_fail_24h >= e.step_fail_24h_crit, format('%s failed step(s) in 24 hours (critical at %s)', e.step_fail_24h, e.step_fail_24h_crit)),
          (5, 'crit', e.step_fail_7d >= e.step_fail_7d_crit, format('%s failed step(s) in 7 days (critical at %s)', e.step_fail_7d, e.step_fail_7d_crit)),
          (6, 'crit', e.fail_min <= e.since_fail_crit_min, format('%s %s minute(s) ago (critical within %s)',
              CASE WHEN e.last_fail_cancelled THEN 'cancelled' ELSE 'failed' END, round(e.fail_min), e.since_fail_crit_min)),
          (7, 'crit', e.ok_min > e.since_ok_crit_min,
              CASE WHEN e.ok_past THEN format('no success in the last %s day(s) (critical over %s minute(s))', (SELECT h.mins FROM h) / 1440, e.since_ok_crit_min)
                   ELSE format('no success for %s minute(s) (critical over %s)', round(e.ok_min), e.since_ok_crit_min) END),
          (11, 'warn', e.last_outcome IN ('failed', 'cancelled') AND e.last_fail_is = 'warn',
              CASE e.last_outcome WHEN 'cancelled' THEN 'the last run was cancelled' ELSE 'the last run failed' END),
          (12, 'warn', e.fail_24h >= e.fail_24h_warn, format('%s failed run(s) in 24 hours (warning at %s)', e.fail_24h, e.fail_24h_warn)),
          (13, 'warn', e.fail_7d >= e.fail_7d_warn, format('%s failed run(s) in 7 days (warning at %s)', e.fail_7d, e.fail_7d_warn)),
          (14, 'warn', e.step_fail_24h >= e.step_fail_24h_warn, format('%s failed step(s) in 24 hours (warning at %s)', e.step_fail_24h, e.step_fail_24h_warn)),
          (15, 'warn', e.step_fail_7d >= e.step_fail_7d_warn, format('%s failed step(s) in 7 days (warning at %s)', e.step_fail_7d, e.step_fail_7d_warn)),
          (16, 'warn', e.fail_min <= e.since_fail_warn_min, format('%s %s minute(s) ago (warning within %s)',
              CASE WHEN e.last_fail_cancelled THEN 'cancelled' ELSE 'failed' END, round(e.fail_min), e.since_fail_warn_min)),
          (17, 'warn', e.ok_min > e.since_ok_warn_min,
              CASE WHEN e.ok_past THEN format('no success in the last %s day(s) (warning over %s minute(s))', (SELECT h.mins FROM h) / 1440, e.since_ok_warn_min)
                   ELSE format('no success for %s minute(s) (warning over %s)', round(e.ok_min), e.since_ok_warn_min) END)
        ) v(ord, sev, broken, why)
       WHERE v.broken AND e.excluded_by IS NULL AND NOT e.disabled
       ORDER BY v.ord LIMIT 1) b ON true
   ORDER BY e.instance_id, e.scheduler, e.job_name
$$;
