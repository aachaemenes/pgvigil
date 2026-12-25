-- Clears the text a repository kept from before an instance's query_text was narrowed, for the instances you list
-- below - each one whose query_text is none or normalized: the definition text it kept, and the statement text and
-- the captured plans it kept.
--
-- From this version a schema object's definition and an index's definitions follow an instance's query_text: under
-- none they are stored as fixed words, under normalized with every literal and number as ?. Text stored before the
-- upgrade stays until it is cleared. This file clears EVERY row of each listed instance that is not already in a fixed
-- form - an object or an index that is gone, a recorded change's before and after, the rows of a database that was
-- dropped or can no longer be read, an instance no longer collected - and the next collection writes the present
-- ones again in the policy's form. An instance on normalized loses the whole definitions stored before the upgrade:
-- they are cleared to the words '(stored before the upgrade: cleared)', never turned into shapes, and the next
-- collection writes each present object's normalized form. Once, for an object whose owner or grants change between
-- the last read before this file and the first read after it, that read records one 'definition changed' row whose
-- before reads the cleared words, though its definition did not change.
--
-- The repository keeps the first text it reads of a statement, and a plan as it was captured, whatever the policy
-- says later: an instance narrowed from full goes on showing that text on the Statements page and in three findings
-- (temp-file spills, the worst plan of the last 7 days, a statement's regression). This file deletes each listed
-- instance's statement text, captured plans and computed regressions - a statement that still runs among them - and,
-- for an instance read through pg_stat_monitor, empties the text its running totals keep (the totals stay). The next
-- statements read stores each running statement's text again in the policy's form (under none no text at all), and
-- the next capture and the next computation write the plans and the regressions from what is stored then.
--
-- HOW TO RUN IT: stop every collector, upgrade every collector, run this file once as the repository's owner -
-- psql -v ON_ERROR_STOP=1 -f scripts/clear-stored-definitions.sql, so any error stops it at once with nothing
-- changed (run without it, an error still changes nothing - the COMMIT ends as a rollback - but every statement after
-- it prints an error) - then start the collectors again. Every collector is upgraded before any starts: a collector of the earlier version that
-- still reads a listed instance writes the whole text back, into its present rows and into new change rows, and the
-- file would have to run again. After any later narrowing of an instance's query_text, run it again listing only the
-- instances narrowed since the last run. List the instances in the VALUES below by their names in pgvigil.instances,
-- and list only instances whose query_text is none or normalized: the repository does not record an instance's
-- query_text, so this file cannot check the list, and an instance on full that is listed loses its stored definition
-- history, its statement texts of statements no longer running and its captured plans for good; an instance on
-- normalized listed again loses, for good, its captured plans and the normalized definitions and recorded definition
-- changes stored since the last run (a normalized definition is no fixed form, so it is cleared). The output is the
-- rows changed, by table and instance; a line for each listed instance nothing of which changed; a line for each
-- listed name that is no instance, whether or not another name matched; and a line when no listed name is an
-- instance. Names print quoted, so a blank at the end of a name shows: 'prod ' is no instance named 'prod'.
--
-- WHAT IT CANNOT DO: the text it replaces or deletes stays in dead row versions until vacuum removes them, and in the
-- WAL, in replicas and in backups taken before. An alert or a digest an alert channel already received keeps the text
-- it was sent with: nothing here can take it back. An open alert on a listed instance's worst plan or regression
-- finding resolves once the finding has been gone for the channel's clear delay (10 minutes by default), with a
-- recovery message where the channel sends recoveries, and alerts again when the finding comes back - a regression at
-- the next hourly computation, a worst plan at its next capture (none under none). WHAT IT LEAVES: the log lines and slow queries, the running-query
-- and vacuum samples, the DDL log, the SET statements and the Performance Insights texts keep their old text until
-- their retention drops them, the activity texts shared by hash until the samples naming them drop, and the actions
-- audit (the EXPLAIN ANALYZE statements run from pgvigil) until it is removed by hand. A second run changes no
-- definition of an instance on none - a row already in a fixed form is left as it is, the words none stores among
-- them; on an instance on normalized it clears the normalized definitions and recorded changes stored since the last
-- run; and the statement text, plans and regressions of each listed instance are deleted at every run. A dropped
-- partition keeps the words 'partition of' (the drop warning leaves a partition out by them).

BEGIN;

CREATE TEMP TABLE clear_names (name text PRIMARY KEY) ON COMMIT DROP;
-- the instances to clear, one name a row (a name listed twice is one name: cleared once, named once)
INSERT INTO clear_names (name) VALUES
  ('replace-with-an-instance-name')
ON CONFLICT (name) DO NOTHING;

CREATE TEMP TABLE clear_target ON COMMIT DROP AS
  SELECT i.instance_id FROM pgvigil.instances i JOIN clear_names n ON n.name = i.name;
CREATE TEMP TABLE clear_fixed (t text PRIMARY KEY) ON COMMIT DROP;
INSERT INTO clear_fixed (t) VALUES
  ('(not kept under query_text none)'), ('a partition of a table (not kept under query_text none)'),
  ('(not kept under query_text normalized: the script holds a value)'),
  ('(stored before the upgrade: cleared)'), ('a partition of a table (stored before the upgrade: cleared)');
CREATE TEMP TABLE clear_counts (what text, instance_id int, n bigint) ON COMMIT DROP;

WITH u AS (
  UPDATE pgvigil.schema_objects o
     SET definition = CASE WHEN o.kind = 'table' AND o.definition LIKE '% partition of %'
                           THEN 'a partition of a table (stored before the upgrade: cleared)'
                           ELSE '(stored before the upgrade: cleared)' END
   WHERE o.instance_id IN (SELECT instance_id FROM clear_target)
     AND o.definition IS NOT NULL AND o.definition NOT IN (SELECT t FROM clear_fixed)
  RETURNING o.instance_id)
INSERT INTO clear_counts SELECT 'schema_objects', instance_id, count(*) FROM u GROUP BY instance_id;

WITH u AS (
  UPDATE pgvigil.schema_changes c
     SET before = CASE WHEN c.before IS NULL OR c.before IN (SELECT t FROM clear_fixed) THEN c.before
                       WHEN c.kind = 'table' AND c.before LIKE '% partition of %'
                       THEN 'a partition of a table (stored before the upgrade: cleared)'
                       ELSE '(stored before the upgrade: cleared)' END,
         after = CASE WHEN c.after IS NULL OR c.after IN (SELECT t FROM clear_fixed) THEN c.after
                      WHEN c.kind = 'table' AND c.after LIKE '% partition of %'
                      THEN 'a partition of a table (stored before the upgrade: cleared)'
                      ELSE '(stored before the upgrade: cleared)' END
   WHERE c.instance_id IN (SELECT instance_id FROM clear_target)
     AND (c.attribute IS NULL OR c.attribute = 'definition')
     AND ((c.before IS NOT NULL AND c.before NOT IN (SELECT t FROM clear_fixed))
          OR (c.after IS NOT NULL AND c.after NOT IN (SELECT t FROM clear_fixed)))
  RETURNING c.instance_id)
INSERT INTO clear_counts SELECT 'schema_changes', instance_id, count(*) FROM u GROUP BY instance_id;

WITH u AS (
  UPDATE pgvigil.index_inventory v
     SET columns = CASE WHEN v.columns IS NULL OR v.columns IN (SELECT t FROM clear_fixed) THEN v.columns
                        ELSE '(stored before the upgrade: cleared)' END,
         index_def = CASE WHEN v.index_def IS NULL OR v.index_def IN (SELECT t FROM clear_fixed) THEN v.index_def
                          ELSE '(stored before the upgrade: cleared)' END
   WHERE v.instance_id IN (SELECT instance_id FROM clear_target)
     AND ((v.columns IS NOT NULL AND v.columns NOT IN (SELECT t FROM clear_fixed))
          OR (v.index_def IS NOT NULL AND v.index_def NOT IN (SELECT t FROM clear_fixed)))
  RETURNING v.instance_id)
INSERT INTO clear_counts SELECT 'index_inventory', instance_id, count(*) FROM u GROUP BY instance_id;

WITH u AS (
  UPDATE pgvigil.index_state s
     SET index_def = CASE WHEN s.index_def IS NULL OR s.index_def IN (SELECT t FROM clear_fixed) THEN s.index_def
                          ELSE '(stored before the upgrade: cleared)' END,
         covered_by_def = CASE WHEN s.covered_by_def IS NULL OR s.covered_by_def IN (SELECT t FROM clear_fixed) THEN s.covered_by_def
                               ELSE '(stored before the upgrade: cleared)' END,
         undo_sql = CASE WHEN s.undo_sql IS NULL OR s.undo_sql IN (SELECT t FROM clear_fixed) THEN s.undo_sql
                         ELSE '(stored before the upgrade: cleared)' END
   WHERE s.instance_id IN (SELECT instance_id FROM clear_target)
     AND ((s.index_def IS NOT NULL AND s.index_def NOT IN (SELECT t FROM clear_fixed))
          OR (s.covered_by_def IS NOT NULL AND s.covered_by_def NOT IN (SELECT t FROM clear_fixed))
          OR (s.undo_sql IS NOT NULL AND s.undo_sql NOT IN (SELECT t FROM clear_fixed)))
  RETURNING s.instance_id)
INSERT INTO clear_counts SELECT 'index_state', instance_id, count(*) FROM u GROUP BY instance_id;

-- the statement text (the Statements page and the temp-file spills finding read it), the captured plans (the worst
-- plan finding reads them) and the computed regressions (each quotes its statement) of each listed instance
WITH d AS (
  DELETE FROM pgvigil.statement_text s WHERE s.instance_id IN (SELECT instance_id FROM clear_target)
  RETURNING s.instance_id)
INSERT INTO clear_counts SELECT 'statement_text', instance_id, count(*) FROM d GROUP BY instance_id;

WITH d AS (
  DELETE FROM pgvigil.plans p WHERE p.instance_id IN (SELECT instance_id FROM clear_target)
  RETURNING p.instance_id)
INSERT INTO clear_counts SELECT 'plans', instance_id, count(*) FROM d GROUP BY instance_id;

WITH d AS (
  DELETE FROM pgvigil.compare_findings_cache c WHERE c.instance_id IN (SELECT instance_id FROM clear_target)
  RETURNING c.instance_id)
INSERT INTO clear_counts SELECT 'compare_findings_cache', instance_id, count(*) FROM d GROUP BY instance_id;

-- an instance read through pg_stat_monitor: the repository keeps each statement's first text in its running totals
-- and hands it to the statement text at every read, so the text is emptied there too (the totals stay; the next read
-- stores the policy's form)
WITH u AS (
  UPDATE pgvigil.statements_monitor_total m SET query = NULL
   WHERE m.instance_id IN (SELECT instance_id FROM clear_target) AND m.query IS NOT NULL
  RETURNING m.instance_id)
INSERT INTO clear_counts SELECT 'statements_monitor_total', instance_id, count(*) FROM u GROUP BY instance_id;

-- the rows changed, by table and instance; a line for each listed instance it changed nothing of; a line for each
-- listed name that is no instance, whether or not another name matched; and a line when no listed name is an
-- instance. Names print quoted, so a blank at the end of a name shows.
SELECT x.what, x.instance, x.n FROM (
  SELECT c.what, format('%L', i.name) AS instance, c.n::text AS n, 1 AS ord
    FROM clear_counts c JOIN pgvigil.instances i ON i.instance_id = c.instance_id
  UNION ALL
  SELECT 'listed, nothing of it changed', format('%L', i.name), '0', 2
    FROM clear_target t JOIN pgvigil.instances i ON i.instance_id = t.instance_id
   WHERE NOT EXISTS (SELECT 1 FROM clear_counts c WHERE c.instance_id = t.instance_id)
  UNION ALL
  SELECT 'listed, no instance of that name, nothing changed', format('%L', n.name), '0', 3 FROM clear_names n
   WHERE NOT EXISTS (SELECT 1 FROM pgvigil.instances i WHERE i.name = n.name)
  UNION ALL
  SELECT 'nothing changed: no listed name is an instance', '-', '0', 4 WHERE NOT EXISTS (SELECT 1 FROM clear_target)
) x ORDER BY x.ord, x.what, x.instance;

COMMIT;
