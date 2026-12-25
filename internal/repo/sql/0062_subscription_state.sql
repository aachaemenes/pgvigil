-- 0062_subscription_state: a logical subscription whose enabled flag the replication read could not give is stored
-- with the state 'not known', never 'disabled'. On PostgreSQL 13 a monitoring login (pg_monitor) cannot read
-- pg_subscription.oid, so the read matches each subscription to its database by its name alone
-- (internal/collect/replication.go subscriptions13SQL); where several databases hold one name, the row comes with no
-- database, no flag and no publications, and its note says why. 0006's import read a row with no flag as 'disabled'
-- (CASE WHEN enabled THEN 'enabled' ELSE 'disabled' END), which reads as a finding on a subscription that may run.
-- replication_checks has no subscription arm, so the word raises no check either way; the Replication tab,
-- replication_latest and the Grafana replication board show it as stored.
--
-- The importer: 0006's, renamed import_replication_pre0062 and called with the same arguments, every row and every
-- state as before; then 'not known' is set on that same read's subscription rows whose detail holds no boolean
-- 'enabled', found by the call's own (instance_id, snapshot_at) and kind 'subscription'. A row with its flag keeps
-- 'enabled' or 'disabled'; active stays as 0006 stores it (empty where there is no flag). A second import of the same
-- read sets the same word. The rename is guarded: where import_replication_pre0062 stands already, only the wrapper is
-- made again; CREATE OR REPLACE keeps a function's owner and grants but resets its other properties, so the file ends
-- with apply_roles(), which gives the wrapper made again the collector's door (SECURITY DEFINER, its search_path).
--
-- TWO RULES FOR THE RELEASES AFTER THIS ONE. (1) The name 0062_subscription_state.sql is this file's alone: a store
-- that recorded this file skips any other file of that name, so no other file takes it. The next release, v0.4.0,
-- carries this file under this name with the same bytes before its tag, so a store migrated by it has run this file
-- before every later file that re-makes import_replication; no release after v0.4.0 adds it, since the migrator runs
-- any file a store lacks, in name order, and this file's rename would then wrap a later file's wrapper again.
-- (2) The wrapper keeps 0006's parameter names (p_instance_id, p_snapshot_at,
-- p_payload): a later file that re-makes import_replication with CREATE OR REPLACE cannot rename a parameter, and its
-- migration would stop there. A later release that re-makes import_replication whole leaves import_replication_pre0062
-- with no caller; that release drops it.
--
-- Rows (internal/repo): TestSubscriptionStateNotKnownOnAStore (the word in the sample, replication_latest,
-- replication_checks and the Grafana panel's SQL), TestSubscriptionStateWrapperOnAStore (the wrapper, the parameter
-- names of both functions, no renamed layer left uncalled), TestSubscriptionStateAsCollectorOnAStore (the collector's
-- door after a migrate and after this file's text is run again by hand); (internal/web)
-- TestReplicationTabSubscriptionState.

DO $$
BEGIN
  IF to_regprocedure('pgvigil.import_replication_pre0062(integer, timestamp with time zone, jsonb)') IS NULL THEN
    ALTER FUNCTION pgvigil.import_replication(int, timestamptz, jsonb) RENAME TO import_replication_pre0062;
  END IF;
END $$;

CREATE OR REPLACE FUNCTION pgvigil.import_replication(p_instance_id int, p_snapshot_at timestamptz, p_payload jsonb)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pgvigil.import_replication_pre0062(p_instance_id, p_snapshot_at, p_payload);
  -- a subscription read with no enabled flag: its state is not known, never 'disabled'
  UPDATE pgvigil.replication_sample s
     SET state = 'not known'
   WHERE s.instance_id = p_instance_id AND s.snapshot_at = p_snapshot_at AND s.kind = 'subscription'
     AND jsonb_typeof(s.detail->'enabled') IS DISTINCT FROM 'boolean';
END $$;

SELECT pgvigil.apply_roles();
