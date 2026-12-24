-- 0762: alert_channel_failing's critical-keys CTE read through a non-inlined SQL function (ALERT PASS BASE COST (iii),
-- the lead's GO of 03:13 2026-12-17).
--
-- Before this file, pgvigil.alert_channel_failing (0154_alert_scope.sql L1324-1383) read pgvigil.findings and
-- pgvigil.alert_rule_findings straight inside its ck CTE. Even when no channel is failing (ck never executes),
-- PostgreSQL expanded and planned pgvigil.findings' entire union inside ck on every statement that planned
-- pgvigil.alert_findings (rmf16: alert_channel_failing 488.4 ms planning, pgvigil.findings 430.2 ms / 242 relations;
-- rmf14: pgvigil.findings planned twice per pass inside alert_findings).
--
--   pgvigil.alert_failing_keys()
--     The critical findings' keys (pgvigil.findings + pgvigil.alert_rule_findings, WHERE severity = 'critical').
--     Defined as LANGUAGE sql STABLE SET jit = off (the form pgvigil.alert_due uses in 0300_join_release3.sql L654-658):
--     a non-null proconfig (SET clause) keeps PostgreSQL from inlining the SQL function, so pgvigil.findings' union is
--     planned only when a failing channel actually causes ck to run, never during planning of alert_findings.
--   pgvigil.alert_channel_failing
--     Re-made via CREATE OR REPLACE VIEW with its columns, order and types unchanged (instance_id int, severity text,
--     setting text, value text, suggested text, detail text, source text, at timestamptz). Its ck CTE reads
--     pgvigil.alert_failing_keys() instead of pgvigil.findings and pgvigil.alert_rule_findings directly.
--
-- Grants: apply_roles() runs after this file and revokes PUBLIC and grants EXECUTE on pgvigil.alert_failing_keys() to
-- pgvigil_reader (which pgvigil_alerter inherits) and SELECT on pgvigil.alert_channel_failing to pgvigil_reader; the
-- function is not SECURITY DEFINER. No literal in the function body holds a backslash.
--
-- JOIN LINE (pgvigil.alert_channel_failing - join makers: 0583, 0655 and 0696; plus 0355 as 0583's base):
-- On this tree (rel-pdmask-s1) the only maker of pgvigil.alert_channel_failing is 0154_alert_scope.sql. Three later
-- makers exist on other release lines and are NOT on this tree; carrying all three here is not possible because their
-- changes rely on objects and schema states absent from this tree, so 0762 is built on 0154's body. Because 0762 is
-- numbered after all three, when any of them lands on one tree with 0762, 0762 runs last and MUST carry their changes
-- as follows (always keeping pgvigil.alert_failing_keys() as LANGUAGE sql STABLE with a SET clause so it is never
-- inlined):
--
--   1. 0583_alert_channel_failing_words.sql (rel-viewaddr; built over 0355_alert_groups.sql):
--      - What it changes over 0154:
--        (a) From 0355: ck's alert_rule_findings arm selects r.finding_key directly (WHERE r.severity = 'critical')
--            instead of pgvigil.alert_key(r.instance_id, r.source, r.setting, r.value).
--        (b) In detail: masks an smtp channel's destination to split_part(f.destination, ' to ', 1) except when it
--            matches an application contact route ('^smtp://[^ ]+ to contact [0-9]+ \(.* of .*\) through [a-z0-9][a-z0-9_.-]*$'
--            with position('@' IN f.destination) = 0), and passes f.held_err and f.err through
--            pgvigil.smtp_reply_shown(f.kind, ...) instead of left(..., 300).
--      - Carried by 0762 on this tree? NO. This tree lacks pgvigil.smtp_reply_shown(text, text) (added by 0583) and
--        pgvigil.alert_rule_findings.finding_key (added by 0355); 0583's destination-stripping CASE is left with 0583
--        rather than shipping half of 0583's detail change without smtp_reply_shown.
--      - What the join MUST do:
--        (a) In pgvigil.alert_failing_keys(), move pgvigil.alert_key(...) inside the pgvigil.findings arm (as 0583
--            has it, dropping the outer cf subquery so both UNION ALL arms return one column each):
--              SELECT pgvigil.alert_key(f2.instance_id, f2.source, f2.setting, f2.value) AS key
--                FROM pgvigil.findings f2 WHERE f2.severity = 'critical'
--              UNION ALL
--              SELECT r.finding_key FROM pgvigil.alert_rule_findings r WHERE r.severity = 'critical'
--            (combining with 0655's 5-arg alert_key(..., f2.finding_ident) on the findings arm and/or 0696's sev
--            column and IN ('error', 'critical') filter on both arms if those makers are also present).
--        (b) In pgvigil.alert_channel_failing's detail expression, carry 0583's smtp destination CASE expression and
--            replace left(f.held_err, 300) / left(f.err, 300) with pgvigil.smtp_reply_shown(f.kind, f.held_err) and
--            pgvigil.smtp_reply_shown(f.kind, f.err).
--
--   2. 0655_finding_client_name.sql (rel-findtext, rel-alertdue and other heads):
--      - What it changes over 0154:
--        In ck, reads f2.finding_ident from pgvigil.findings f2 (NULL::text for alert_rule_findings) and computes keys
--        via 5-argument pgvigil.alert_key(cf.instance_id, cf.source, cf.setting, cf.value, cf.finding_ident). The rest
--        of alert_channel_failing is unchanged from 0154.
--      - Carried by 0762 on this tree? NO. This tree lacks pgvigil.findings.finding_ident and the 5-argument
--        pgvigil.alert_key(int, text, text, text, text) overload (both added by 0655).
--      - What the join MUST do:
--        In pgvigil.alert_failing_keys(), read f2.finding_ident on the pgvigil.findings arm and call 5-argument
--        pgvigil.alert_key(f2.instance_id, f2.source, f2.setting, f2.value, f2.finding_ident) (passing NULL::text on
--        the alert_rule_findings arm, or using r.finding_key when 0355/0583 is also present). alert_channel_failing's
--        view body needs no additional edit for 0655.
--
--   3. 0696_alert_error_level.sql (rel-alerterror):
--      - What it changes over 0154:
--        Adds the 4th severity level 'error' between 'warning' and 'critical'. In ck, reads both key and severity
--        (cf.severity AS sev) for WHERE severity IN ('error', 'critical') from pgvigil.findings and
--        pgvigil.alert_rule_findings. In the outer SELECT, escalates severity as:
--          CASE WHEN EXISTS (SELECT 1 FROM ck WHERE ck.sev = 'critical' AND ck.key = ANY (kk.keys)) THEN 'critical'
--               WHEN EXISTS (SELECT 1 FROM ck WHERE ck.sev = 'error' AND ck.key = ANY (kk.keys)) THEN 'error'
--               ELSE 'warning' END::text AS severity
--      - Carried by 0762 on this tree? NO. This tree has the 3-level severity model (info/warning/critical:
--        severity_rank('error') = 0 and the CHECK constraints on alert_channels, alert_state and alert_rule_state do
--        not permit 'error').
--      - What the join MUST do:
--        0762 is not released, so the join carries 0696's two-column form INSIDE 0762 itself before any release
--        (0696's scripts/errorlevel-gen.py only rewrites objects below 0696):
--        (a) Define pgvigil.alert_failing_keys() in 0762 as RETURNS TABLE (key text, sev text) (keeping
--            LANGUAGE sql STABLE SET jit = off), filtering severity IN ('error', 'critical') on both arms and returning
--            severity AS sev (combining with 0355/0583's r.finding_key and/or 0655's 5-arg alert_key as applicable).
--        (b) In pgvigil.alert_channel_failing, read SELECT key, sev FROM pgvigil.alert_failing_keys() in ck and carry
--            0696's 3-branch severity CASE ('critical', then 'error', else 'warning').
--        A store that already applied the one-column 0762 is a test store and is rebuilt (DROP FUNCTION on
--        alert_failing_keys() fails with 2BP01 because pgvigil.alert_channel_failing depends on it, and 0762 will not
--        re-run once recorded in schema_version). Should an in-place step ever be needed on an existing store, do it
--        in a LATER migration file in this exact order (never DROP ... CASCADE):
--          1. CREATE OR REPLACE FUNCTION with a new function name returning TABLE (key text, sev text)
--             (LANGUAGE sql STABLE SET jit = off);
--          2. CREATE OR REPLACE VIEW pgvigil.alert_channel_failing re-pointed to the new function and 0696's CASE;
--          3. DROP FUNCTION pgvigil.alert_failing_keys(); (without CASCADE).

CREATE OR REPLACE FUNCTION pgvigil.alert_failing_keys()
RETURNS TABLE (key text)
LANGUAGE sql STABLE SET jit = off AS $$
  SELECT pgvigil.alert_key(cf.instance_id, cf.source, cf.setting, cf.value) AS key
    FROM (SELECT f2.instance_id, f2.source, f2.setting, f2.value FROM pgvigil.findings f2 WHERE f2.severity = 'critical'
          UNION ALL
          SELECT r.instance_id, r.source, r.setting, r.value FROM pgvigil.alert_rule_findings r WHERE r.severity = 'critical') cf
$$;

-- alert_channel_failing: 0154_alert_scope.sql L1324-1383 with ck reading pgvigil.alert_failing_keys()
CREATE OR REPLACE VIEW pgvigil.alert_channel_failing AS
WITH f AS MATERIALIZED (   -- the failing channels: three failed attempts in a row, or held by its destination's answer
  SELECT c.name, c.kind, c.destination, l.n, l.first_at, l.last_at, l.err, h.held_at, h.held_err
    FROM pgvigil.alert_channels c
   CROSS JOIN LATERAL (
          SELECT count(*)::int AS n, min(x.snapshot_at) AS first_at, max(x.snapshot_at) AS last_at,
                 (array_agg(x.error ORDER BY x.snapshot_at DESC))[1] AS err,
                 coalesce(bool_and(x.outcome IN ('failed', 'refused')), false) AS all_failed
            FROM (SELECT a.snapshot_at, a.outcome, a.error FROM pgvigil.alert_log a
                   WHERE a.channel = c.name AND a.outcome IN ('sent', 'failed', 'refused', 'test')
                   ORDER BY a.snapshot_at DESC LIMIT 3) x) l
    -- B24k's hold (a Pushover 429 or 4xx: alerts.go reads it the same way): the newest of the channel's sends, Send
    -- tests that went and held attempts is a held attempt, its date (when it has one) still ahead, and no post that
    -- carried alerts failed after it (one does only once the hold is gone: a changed configuration). A held channel
    -- makes no more attempts, so the three in a row would never come.
    LEFT JOIN LATERAL (
          SELECT m.snapshot_at AS held_at, m.error AS held_err
            FROM (SELECT a.snapshot_at, a.outcome, a.error FROM pgvigil.alert_log a
                   WHERE a.channel = c.name
                     AND (a.outcome IN ('sent', 'test') OR (a.outcome = 'failed' AND a.error LIKE 'held until %'))
                   ORDER BY a.snapshot_at DESC LIMIT 1) m
           WHERE m.outcome = 'failed'
             AND coalesce(substring(m.error FROM '^held until (\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ): ')::timestamptz > now(), true)
             AND NOT EXISTS (SELECT 1 FROM pgvigil.alert_log b
                              WHERE b.channel = c.name AND b.snapshot_at > m.snapshot_at
                                AND b.outcome IN ('failed', 'refused') AND b.keys <> '{}')) h ON true
   WHERE c.is_configured AND ((l.n = 3 AND l.all_failed) OR h.held_at IS NOT NULL)
), ck AS MATERIALIZED (   -- the critical findings' keys, read once (and only when a channel is failing) through
                          -- alert_failing_keys(), whose SET clause keeps the planner from inlining pgvigil.findings
  SELECT key FROM pgvigil.alert_failing_keys()
)
SELECT NULL::int AS instance_id,
       CASE WHEN EXISTS (SELECT 1 FROM ck WHERE ck.key = ANY (kk.keys))
            THEN 'critical' ELSE 'warning' END::text AS severity,
       'alert channel failing'::text AS setting, f.name AS value,
       'fix the destination or its credentials (the Alerts page lists the channel''s errors), then press its Send test: a test that goes through ends this alert; alerts owed to it are sent once it answers'::text AS suggested,
       'alert channel failing: ' || f.kind || ' to ' || f.destination
         || CASE WHEN f.held_at IS NOT NULL
                 THEN ', held by its answer of ' || to_char(f.held_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI') || ' UTC'
                      || '; ' || left(f.held_err, 300)
                 ELSE ', the last ' || f.n || ' sends failed, the newest at '
                      || to_char(f.last_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI') || ' UTC'
                      || coalesce('; last error: ' || left(f.err, 300), '') END AS detail,
       'pgvigil repository'::text AS source, fs.since AS at
  FROM f
 CROSS JOIN LATERAL (   -- the keys the newest three attempts carried
        SELECT coalesce(array_agg(DISTINCT k), '{}') AS keys
          FROM (SELECT a.keys FROM pgvigil.alert_log a
                 WHERE a.channel = f.name AND a.outcome IN ('sent', 'failed', 'refused', 'test')
                 ORDER BY a.snapshot_at DESC LIMIT 3) y, unnest(y.keys) k) kk
 CROSS JOIN LATERAL (   -- failing since: the first failed or refused attempt after the channel's newest one that went
        SELECT coalesce(min(a.snapshot_at), f.first_at) AS since
          FROM pgvigil.alert_log a
         WHERE a.channel = f.name AND a.outcome IN ('failed', 'refused')
           AND a.snapshot_at > coalesce((SELECT b.snapshot_at FROM pgvigil.alert_log b
                                          WHERE b.channel = f.name AND b.outcome IN ('sent', 'test')
                                          ORDER BY b.snapshot_at DESC LIMIT 1), '-infinity')) fs;
