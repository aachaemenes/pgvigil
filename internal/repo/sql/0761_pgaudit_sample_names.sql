-- 0761: a failed sign-ins finding's detail carries no user or database name. The failed sign-ins rule's sample
-- (pgaudit_rule_hits, AUTH_FAIL) writes each line as '<time> UTC <role>@<database> from <client>' under every
-- setting, and its names stand apart in two columns, sample_users and sample_dbs, in the sample's order. A reader
-- shows the names through pgvigil.pgaudit_detail_shown, which applies failed_login_shown (0759) with the reader's own
-- policy: the name as typed where the instance is under full, a name the instance holds, else its mark. A reader that
-- does not call it shows the marks - the detail fails closed, so a name typed at a refused sign-in (an e-mail, a
-- password) reaches no channel, page or door through a reader that does not apply the rule.
--
-- pgaudit_rule_hits is re-made from its newest text (0759_names_held.sql L69, over 0100_pg_audit.sql L334-361) with
-- four changes: the AUTH_FAIL line holds the marks; the five newest lines come from one numbering (row_number over
-- the time, newest first), so a line and its names cannot part on a tie of times; the two arrays appended (NULL for
-- a rule that is not AUTH_FAIL); and an object_like pattern takes a failed login only when its user is a role the
-- instance holds (role_attributes, is_present: import_names_held's and failed_login_shown's held test), so a name
-- stored as typed under full - an e-mail, a password - is never matched, and the mark '<role>' never either. A rule
-- with no object_like still counts every failed login.
--
-- NAMES CARRIED WITH THE FINDING (ALERT_MARK COST (a)): pgaudit_findings (0100_pg_audit.sql L364-445, its only maker),
-- pgvigil.findings (0300_join_release3.sql L357-568) and pgvigil.alert_findings (0300_join_release3.sql L626-643) are
-- re-made below with two trailing text[] columns, sample_users and sample_dbs (NULL on every arm except a firing
-- AUTH_FAIL rule in pgaudit_findings). alert_mark reads those two columns straight from alert_findings' row instead of
-- scanning pgaudit_rule_hits a second time per pass.
--
-- JOIN LINE (pgvigil.findings AND pgvigil.alert_findings - 0655_finding_client_name.sql): a view gains columns only at
-- its END (CREATE OR REPLACE VIEW keeps existing columns in their order and type). On rel-findtext (and rel-alertdue
-- and other branches not on this tree), 0655_finding_client_name.sql re-makes BOTH pgvigil.findings (L1003-1214) and
-- pgvigil.alert_findings (L1216-1237) BEFORE this file:
--   - pgvigil.findings in 0655 appends TWO text columns after at (col 10): client_name (col 11, from
--     mssql_running_findings, mssql_storage_findings, pg_backups_findings, mssql_blocking_findings,
--     darling_alert_findings and mssql_cpu_findings; NULL::text elsewhere, including pgaudit_findings) and
--     finding_ident (col 12, from pg_backups_findings; NULL::text elsewhere).
--   - pgvigil.alert_findings in 0655 changes col 1 (finding_key) from 4-argument
--     pgvigil.alert_key(f.instance_id, f.source, f.setting, f.value) to 5-argument
--     pgvigil.alert_key(f.instance_id, f.source, f.setting, f.value, f.finding_ident), and appends the same TWO text
--     columns after at (col 11): client_name (col 12, x.client_name from pgvigil.findings x; NULL::text on
--     alert_rule_findings and alert_channel_findings) and finding_ident (col 13, x.finding_ident from pgvigil.findings
--     x; NULL::text on alert_rule_findings and alert_channel_findings).
-- When 0655 and 0761 are on one tree, 0761 runs after 0655, so 0761 MUST carry 0655's pgvigil.findings body (keeping
-- client_name at col 11 and finding_ident at col 12) with 0761's sample_users (col 13) and sample_dbs (col 14) AFTER
-- finding_ident, and MUST carry 0655's pgvigil.alert_findings body (keeping 5-arg alert_key(..., f.finding_ident),
-- client_name at col 12 and finding_ident at col 13) with 0761's sample_users (col 14) and sample_dbs (col 15) AFTER
-- finding_ident. On this tree (0655 absent), sample_users and sample_dbs sit immediately after at (cols 11-12 on
-- findings; cols 12-13 on alert_findings). The join gate checks pg_attribute on the live views with both applied.
--
-- JOIN LINES (other post-0300 makers of pgvigil.findings and pgvigil.alert_findings; pgvigil.pgaudit_findings has one
-- maker, 0100):
--   1. 0538_log_language.sql (rel-lcmsg; re-makes pgvigil.findings, does not touch pgvigil.alert_findings):
--      - Changes over 0300 in pgvigil.findings: keeps the same 10 columns, DISTINCT ON and ORDER BY, and all 65 prior
--        arms; appends one trailing UNION ALL arm after pgvigil.restart_findings reading pgvigil.log_language_findings
--        (instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at) with filter
--        WHERE severity <> 'ok' (the 'ok' 'server: English' row is not a finding).
--      - Join MUST carry: keep that pgvigil.log_language_findings arm with WHERE severity <> 'ok' in pgvigil.findings
--        (or in pgvigil.findings_read() if 0722 is also present), appending NULL::text[] for sample_users and
--        NULL::text[] for sample_dbs LAST (and NULL::text, NULL::text for client_name, finding_ident if 0655 is also
--        present).
--   2. 0722_findings_read.sql (rel-alertdue; re-makes pgvigil.findings over 0655, does not touch pgvigil.alert_findings):
--      - Changes over 0655 in pgvigil.findings: keeps 0655's 12 columns (instance_id .. at, client_name, finding_ident)
--        and all 65 arms and arm filters (setting_rules WHERE hit, databases xid_age >= 300000000, replication_latest
--        inactive non-synced slots, vacuum_findings WHERE setting <> 'autovacuum off', corruption_findings WHERE
--        setting <> 'zero_damaged_pages', darling_alert_findings NOT collector_covers), but moves the 65 arms into
--        pgvigil.findings_read() RETURNS SETOF pgvigil.findings (LANGUAGE plpgsql STABLE SET jit = off
--        SET plan_cache_mode = force_generic_plan) in 17 UNION ALL groups of at most 4 arms each, appending
--        ROW(x.*)::pgvigil.findings into v pgvigil.findings[] and returning DISTINCT ON (instance_id, setting, value,
--        detail) over unnest(v) WITH ORDINALITY ORDER BY instance_id, setting, value, detail, n; replaces the view with
--        CREATE OR REPLACE VIEW pgvigil.findings AS SELECT * FROM pgvigil.findings_read(); (TestFindingsViewIsTheOneCallFromTheFunctionOn
--        forbids re-making pgvigil.findings directly over its arms after 0722).
--      - Join MUST carry: do NOT replace pgvigil.findings with the 65-arm UNION ALL body. First extend pgvigil.findings'
--        row type by adding trailing sample_users text[], sample_dbs text[] via CREATE OR REPLACE VIEW pgvigil.findings
--        selecting the 12 columns from pgvigil.findings_read() plus NULL::text[] AS sample_users, NULL::text[] AS
--        sample_dbs (so findings_read()'s RETURNS SETOF pgvigil.findings picks up cols 13-14 without dropping the
--        function); then CREATE OR REPLACE FUNCTION pgvigil.findings_read() RETURNS SETOF pgvigil.findings adding
--        sample_users, sample_dbs to every group's x(...) column list and unnest(v) / RETURN QUERY (selecting
--        sample_users, sample_dbs on the pgvigil.pgaudit_findings arm and NULL::text[], NULL::text[] on every other
--        arm, including 0538's log_language_findings WHERE severity <> 'ok' arm if 0538 is also present); then restore
--        CREATE OR REPLACE VIEW pgvigil.findings AS SELECT * FROM pgvigil.findings_read();.
--   3. 0355_alert_groups.sql (four release forms: rel-alertgrid-ar, rel-alertgrid-pre, rel-chanpage-runs,
--      rel-groups-pa2; re-makes pgvigil.alert_findings, does not touch pgvigil.findings):
--      - Form differences: pgvigil.alert_findings has identical SQL across all four forms (rel-chanpage-runs differs
--        inside alert_findings only by stripping task-label tags from comments). Outside alert_findings, the four forms
--        differ only in group-removal statements: rel-alertgrid-ar includes the twin settings re-check, ended_at IS NULL
--        update guards, route-row group_id IS NULL state closes, and hold_kind IN ('digest', 'attached') held deletion;
--        rel-groups-pa2 omits only the hold_kind filter on alert_held; rel-alertgrid-pre omits all four;
--        rel-chanpage-runs matches rel-alertgrid-ar's SQL with task labels stripped from comments. Every detail below
--        is read from rel-alertgrid-ar (SQL identical in all four forms for alert_findings).
--      - Changes over 0300 in pgvigil.alert_findings: appends one trailing column group_id int (col 12: 0 on
--        pgvigil.findings and pgvigil.alert_channel_findings; y.group_id on pgvigil.alert_rule_findings); changes col 1
--        (finding_key) to coalesce(f.k, pgvigil.alert_key(f.instance_id, f.source, f.setting, f.value)) with NULL::text
--        AS k on findings and alert_channel_findings and y.finding_key on alert_rule_findings; keeps the same 3 arms,
--        LEFT JOINs (instances, instance_tags_merged) and WHERE filter ((i.is_active OR f.source = 'pgvigil repository')
--        AND NOT (f.source = 'pgvigil repository' AND f.setting = 'alert sender idle')).
--      - Join MUST carry: keep coalesce(f.k, pgvigil.alert_key(...)) (with 5-arg alert_key(..., f.finding_ident) if 0655
--        is also present), keep k (y.finding_key on alert_rule_findings, NULL::text on all other arms) and group_id
--        (y.group_id on alert_rule_findings, 0 on all other arms) in col 12 before any later columns (such as 0655's
--        client_name, finding_ident), and append sample_users, sample_dbs LAST (x.sample_users, x.sample_dbs from
--        pgvigil.findings x; NULL::text[], NULL::text[] on all other arms).
--   4. 0404_mute_rule_outlived.sql (two release forms: rel-l35, rel-l35-foldr; a third form stands on one non-release
--      head; re-makes pgvigil.alert_findings, does not touch pgvigil.findings):
--      - Form differences: pgvigil.alert_findings is byte-identical across rel-l35 and rel-l35-foldr. Outside
--        alert_findings, rel-l35 appends a.note ('; its reason: ...') to mute_rule_findings.detail, defines
--        pgvigil.mute_rule_resolution(text), and calls it in alert_due's resolved arm; rel-l35-foldr omits all three.
--        Every detail below is read from rel-l35 (identical in rel-l35-foldr for alert_findings).
--      - Changes over 0300 in pgvigil.alert_findings: keeps the same 11 columns and the same LEFT JOINs and WHERE
--        filter; appends a 4th UNION ALL arm after pgvigil.alert_channel_findings reading pgvigil.mute_rule_findings w
--        (w.instance_id, w.severity, w.setting, w.value, w.suggested, w.detail, w.source, w.at; source is
--        'pgvigil repository' with instance_id NULL, so the existing WHERE filter passes it).
--      - Join MUST carry: keep the pgvigil.mute_rule_findings w arm in pgvigil.alert_findings with NULL::text[] for
--        sample_users and NULL::text[] for sample_dbs LAST (plus NULL::text for k and 0 for group_id if 0355 is also
--        present, and NULL::text, NULL::text for client_name, finding_ident if 0655 is also present).

CREATE OR REPLACE VIEW pgvigil.pgaudit_rule_hits AS
SELECT i.instance_id, r.rule_id, r.name, r.what, r.severity, r.min_count, r.window_minutes, h.hits, h.last_at, h.sample,
       CASE WHEN r.what = 'AUTH_FAIL' THEN h.sample_users END AS sample_users,
       CASE WHEN r.what = 'AUTH_FAIL' THEN h.sample_dbs END AS sample_dbs
  FROM pgvigil.instances i
  CROSS JOIN pgvigil.pgaudit_rules r
  CROSS JOIN LATERAL (
    SELECT count(*)::bigint AS hits, max(x.at) AS last_at,
           array_agg(x.line ORDER BY x.rn) FILTER (WHERE x.rn <= 5) AS sample,
           array_agg(x.usr ORDER BY x.rn) FILTER (WHERE x.rn <= 5) AS sample_users,
           array_agg(x.db ORDER BY x.rn) FILTER (WHERE x.rn <= 5) AS sample_dbs
      FROM (
        SELECT e.at, e.line, e.usr, e.db, row_number() OVER (ORDER BY e.at DESC, e.line, e.usr, e.db) AS rn
          FROM (
            SELECT a.snapshot_at AS at,
                   to_char(a.snapshot_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || ' UTC ' || coalesce(nullif(a.usename, ''), '?') || '@' || coalesce(nullif(a.datname, ''), '?')
                     || ' ' || a.command || coalesce(' ' || a.object_name, '') || coalesce(' -> ' || a.target_role, '') AS line,
                   NULL::text AS usr, NULL::text AS db
              FROM pgvigil.pgaudit_events a
             WHERE r.what <> 'AUTH_FAIL' AND a.instance_id = i.instance_id AND a.class = r.what
               AND a.snapshot_at > now() - make_interval(mins => r.window_minutes)
               AND (r.command_like IS NULL OR a.command ILIKE r.command_like)
               AND (r.object_like IS NULL OR a.object_name ILIKE r.object_like OR a.target_role ILIKE r.object_like
                    OR EXISTS (SELECT 1 FROM unnest(string_to_array(a.target_role, ', ')) g(n) WHERE g.n ILIKE r.object_like))
            UNION ALL
            SELECT l.snapshot_at,
                   to_char(l.snapshot_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || ' UTC <role>@<database>'
                     || coalesce(' from ' || nullif(l.client, ''), ''),
                   coalesce(nullif(l.usename, ''), '?'), coalesce(nullif(l.datname, ''), '?')
              FROM pgvigil.log_events l
             WHERE r.what = 'AUTH_FAIL' AND l.instance_id = i.instance_id AND l.kind = 'auth_fail'
               AND l.snapshot_at > now() - make_interval(mins => r.window_minutes)
               AND (r.object_like IS NULL OR (l.usename ILIKE r.object_like
                    AND EXISTS (SELECT 1 FROM pgvigil.role_attributes ra
                                 WHERE ra.instance_id = l.instance_id AND ra.rolname = l.usename AND ra.is_present)))
          ) e
      ) x
  ) h
 WHERE i.is_active AND i.engine = 'postgres' AND r.is_enabled;

-- pgvigil.pgaudit_findings: re-made from 0100_pg_audit.sql L364-445 (its only maker) with sample_users and sample_dbs
-- appended at the end (NULL in the health and imitated-line arms; r.sample_users, r.sample_dbs in the firing-rules arm,
-- which are non-NULL for AUTH_FAIL only).
CREATE OR REPLACE VIEW pgvigil.pgaudit_findings AS
-- loaded, logging nothing
SELECT h.instance_id, 'warning'::text AS severity, 'pgaudit.log'::text AS setting, coalesce(nullif(btrim(h.server_log), ''), 'none') AS value,
       true AS is_set, 'the classes to audit (ddl, role), or pgaudit out of shared_preload_libraries'::text AS suggested, 'all'::text AS platforms,
       'pgaudit preloaded, logging nothing: pgaudit.log names no class at the server, on any database or on any role, and pgaudit.role names no role. Every backend loads the library and no statement is audited.'::text AS detail,
       'pgvigil pgaudit'::text AS source, h.snapshot_at AS at,
       NULL::text[] AS sample_users, NULL::text[] AS sample_dbs
  FROM pgvigil.pgaudit_health h JOIN pgvigil.instances i ON i.instance_id = h.instance_id AND i.is_active
 WHERE h.loaded AND h.status = 'warning'
UNION ALL
-- set somewhere, the library not loaded
SELECT h.instance_id, 'warning', 'shared_preload_libraries', coalesce(h.preload_libraries, '(not readable)'), true,
       'pgaudit in shared_preload_libraries (a restart)', 'all',
       format('pgaudit settings without pgaudit: %s pgaudit.* value(s) are set (%s) and the library is not loaded, so nothing is audited.', x.n, x.list),
       'pgvigil pgaudit', h.snapshot_at, NULL::text[], NULL::text[]
  FROM pgvigil.pgaudit_health h JOIN pgvigil.instances i ON i.instance_id = h.instance_id AND i.is_active
  CROSS JOIN LATERAL (
    SELECT count(*) AS n,
           string_agg(s.name || CASE s.scope WHEN 'server' THEN '' WHEN 'database' THEN ' on database ' || s.datname
                                            WHEN 'role' THEN ' on role ' || s.rolname ELSE ' on role ' || s.rolname || ' in ' || s.datname END,
                      ', ' ORDER BY s.scope, s.datname, s.rolname, s.name) AS list
      FROM pgvigil.pgaudit_settings s WHERE s.instance_id = h.instance_id) x
 WHERE NOT h.loaded AND h.status = 'warning'
UNION ALL
-- log_parameter on, at any level
SELECT h.instance_id, 'warning', 'pgaudit.log_parameter', 'on' || CASE WHEN x.list = '' THEN '' ELSE ' (' || x.list || ')' END, true, 'off', 'all',
       'log_parameter on: statement parameters reach the log. Every bound value of an audited statement (a name, a card number, a password passed as a parameter) is written in clear to the server log and to every place the log is shipped.',
       'pgvigil pgaudit', h.snapshot_at, NULL::text[], NULL::text[]
  FROM pgvigil.pgaudit_health h JOIN pgvigil.instances i ON i.instance_id = h.instance_id AND i.is_active
  CROSS JOIN LATERAL (
    SELECT coalesce(string_agg(CASE s.scope WHEN 'server' THEN 'server' WHEN 'database' THEN 'database ' || s.datname
                                            WHEN 'role' THEN 'role ' || s.rolname ELSE 'role ' || s.rolname || ' in ' || s.datname END,
                               ', ' ORDER BY s.scope, s.datname, s.rolname), '') AS list
      FROM pgvigil.pgaudit_settings s
     WHERE s.instance_id = h.instance_id AND s.name = 'pgaudit.log_parameter' AND lower(s.value) IN ('on', 'true', 'yes', '1')) x
 WHERE h.loaded AND h.parameter_on
UNION ALL
-- DDL audited, the extension not created in a database the extensions collection has read
SELECT h.instance_id, 'info', 'pgaudit extension', 'not created in ' || x.list, true, 'CREATE EXTENSION pgaudit in each database', 'all',
       'pgaudit logs DDL here, and in these databases its extension is not created: their DDL entries carry no object type and no object name (the event triggers that supply them come with CREATE EXTENSION pgaudit).',
       'pgvigil pgaudit', h.snapshot_at, NULL::text[], NULL::text[]
  FROM pgvigil.pgaudit_health h JOIN pgvigil.instances i ON i.instance_id = h.instance_id AND i.is_active
  CROSS JOIN LATERAL (
    SELECT string_agg(d.datname, ', ' ORDER BY d.datname) AS list
      FROM (SELECT e.datname FROM pgvigil.database_extensions e
             WHERE e.instance_id = h.instance_id AND e.is_present
             GROUP BY e.datname HAVING NOT bool_or(e.name = 'pgaudit')) d) x
 WHERE h.loaded AND h.status = 'ok' AND x.list IS NOT NULL
   AND EXISTS (SELECT 1 FROM pgvigil.pgaudit_settings s CROSS JOIN LATERAL regexp_split_to_table(lower(coalesce(s.value, '')), ',') c(v)
                WHERE s.instance_id = h.instance_id AND s.name = 'pgaudit.log' AND btrim(c.v) IN ('ddl', 'all')
                  AND NOT EXISTS (SELECT 1 FROM regexp_split_to_table(lower(coalesce(s.value, '')), ',') x(v) WHERE btrim(x.v) = '-ddl'))
UNION ALL
-- no statement text: the names the rules match are not read
SELECT h.instance_id, 'info', 'pgaudit.log_statement', 'off', true, 'on', 'all',
       'pgaudit.log_statement off: the entries carry no statement, so no role, grantee or setting is named and the rules that need a name (the SET rules, any rule with an object pattern) cannot fire.',
       'pgvigil pgaudit', h.snapshot_at, NULL::text[], NULL::text[]
  FROM pgvigil.pgaudit_health h JOIN pgvigil.instances i ON i.instance_id = h.instance_id AND i.is_active
 WHERE h.loaded AND h.status = 'ok'
   AND EXISTS (SELECT 1 FROM pgvigil.pgaudit_settings s WHERE s.instance_id = h.instance_id AND s.scope = 'server'
                  AND s.name = 'pgaudit.log_statement' AND lower(s.value) IN ('off', 'false', 'no', '0'))
UNION ALL
-- a line that has pgaudit's form and is not pgaudit's (a session's own RAISE)
SELECT st.instance_id, 'warning', 'imitated audit line', coalesce(st.forged_by, '?'), true, 'find who raised it', 'all',
       format('A server-log line has the form of a pgaudit entry and is not one (it carries the CONTEXT of a session''s own RAISE): newest %s by %s. It is neither stored nor counted as an audit entry.',
              to_char(st.forged_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || ' UTC', coalesce(st.forged_by, '?')),
       'pgvigil pgaudit', st.forged_at, NULL::text[], NULL::text[]
  FROM pgvigil.pgaudit_state st JOIN pgvigil.instances i ON i.instance_id = st.instance_id AND i.is_active
 WHERE st.forged_at > now() - interval '1 day'
UNION ALL
-- the rules that fire
SELECT r.instance_id, r.severity, 'audit rule: ' || r.name,
       -- one wording whatever the count: an alert's key replaces the numbers, so the words must not change with them
       CASE r.what WHEN 'AUTH_FAIL' THEN 'failed sign-ins' ELSE r.what || ' entries' END || ': ' || r.hits
         || ' in the last ' || CASE WHEN r.window_minutes = 60 THEN 'hour'
                                    WHEN r.window_minutes % 1440 = 0 AND r.window_minutes > 1440 THEN (r.window_minutes / 1440) || ' days'
                                    WHEN r.window_minutes % 60 = 0 THEN (r.window_minutes / 60) || ' hours'
                                    WHEN r.window_minutes = 1 THEN 'minute'
                                    ELSE r.window_minutes || ' minutes' END,
       true, 'review them on the Audit page', 'all',
       'Newest first: ' || array_to_string(r.sample, '; ') || CASE WHEN r.hits > 5 THEN format(' ... and %s more', r.hits - 5) ELSE '' END,
       'pgvigil pgaudit', r.last_at, r.sample_users, r.sample_dbs
  FROM pgvigil.pgaudit_rule_hits r
 WHERE r.hits >= r.min_count;

-- pgvigil.findings: re-made from 0300_join_release3.sql L357-568 with sample_users and sample_dbs appended at the end
-- (carried from pgvigil.pgaudit_findings; NULL::text[] on every other arm). See the 0655 JOIN LINE in the file header:
-- on a tree with 0655_finding_client_name.sql, carry 0655's client_name and finding_ident first and put sample_users,
-- sample_dbs after finding_ident.
CREATE OR REPLACE VIEW pgvigil.findings AS
SELECT DISTINCT ON (x.instance_id, x.setting, x.value, x.detail) x.*
  FROM (
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at,
           NULL::text[] AS sample_users, NULL::text[] AS sample_dbs
      FROM pgvigil.setting_rules WHERE hit
    UNION ALL
    -- task 201 (0121): the collector's own findings; instance_id NULL for the repository-wide ones
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.collector_findings
    -- [#8 KITWATCH 32460ec2]
    UNION ALL
    -- KITWATCH (0253): the collector's sp_WhoIsActive call seen - unusable (warning) or failing (info)
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.kit_findings
    -- [#9 B24e f6f83845]
    UNION ALL
    -- [#12 0300]
    -- B24e (0192): a password secret the collector could not read or the server refused - its own view, so the
    -- Collector page reads it by name
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.collector_secret_findings
    -- [#10 B24H-STREAKS c937e891]
    UNION ALL
    -- B24h (0254): the probe's findings (probe-joined-objects.sql line 1)
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.collector_probe_findings
    -- [#5 B6G-N 17e6d3f7]
    UNION ALL
    -- B6.4 (0166, WIRING): pgvigil's own health - a collection that runs long, the alert sender idle (shown, never sent:
    -- alert_findings below leaves it out), the repository's autovacuum behind
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.collection_runs_long_findings
    UNION ALL
    -- B6.4 #4 (0166, WIRING): a collector host whose runs run long, one alert for its instances (its members held)
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.collection_runs_long_fold
    UNION ALL
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.alert_sender_idle_findings
    UNION ALL
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.repository_autovacuum_findings
    UNION ALL
    -- pg-collector: a database's frozen-xid age past 300 million (the databases collection's xid_age)
    SELECT d.instance_id, CASE WHEN d.xid_age >= 1000000000 THEN 'critical' ELSE 'warning' END, 'database xid age',
           d.datname || ': ' || d.xid_age::text, true, 'under 300000000', 'all',
           'the oldest unfrozen transaction in the database is over 300 million old: find what holds vacuum back (a long transaction, a slot, a prepared transaction)',
           'pg-collector', d.snapshot_at, NULL::text[], NULL::text[]
      FROM pgvigil.databases d
     WHERE d.is_present AND NOT coalesce(d.is_template, false) AND d.xid_age >= 300000000
       AND coalesce(d.conn_limit, 0) <> -2   -- an invalid database (an interrupted DROP): autovacuum skips it, its age is no risk
    UNION ALL
    -- pg-collector: an inactive replication slot (the replication collection's latest read)
    SELECT s.instance_id, 'warning', 'inactive replication slot', s.key, true, 'drop it or reconnect its consumer', 'all',
           'an inactive slot keeps WAL and, for a logical slot, the catalog xmin: disk fills and vacuum is held back',
           'pg-collector', s.snapshot_at, NULL::text[], NULL::text[]
      FROM pgvigil.replication_latest s
     WHERE s.kind = 'slot' AND NOT coalesce(s.active, false) AND NOT coalesce((s.detail->>'synced')::boolean, false)
    UNION ALL
    -- the host collection (0021): CPU over 90 % for 10 minutes, swap used, a disk under 10 % free
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.host_findings
    UNION ALL
    -- the storage forecast (0033): a volume full within 30 days (the free-% rule is host_findings', above)
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.storage_findings
    UNION ALL
    -- the vacuum collections (0024): over the threshold for hours, wraparound, a long or lock-waiting vacuum
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.vacuum_findings
     WHERE setting <> 'autovacuum off'
    UNION ALL
    -- the extensions collection (0019): outdated, preload and setting rules per extension
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.extension_findings
    UNION ALL
    -- the versions collection (0035): a deprecated engine version, pending maintenance, a changed collation version
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.version_findings
    UNION ALL
    -- the IO collection (0031): burst balance, queue depth, latency, the DMS instance's IO
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.io_findings
    UNION ALL
    -- the job report (0027): failing repeatedly, a run over twice its average, a missed schedule
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.job_report_findings
    UNION ALL
    -- the roles collection (0020): a superuser beyond the platform's own, CREATEROLE / BYPASSRLS on an application role, the monitoring login without pg_monitor, a role granted on every database, a login without a way in
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.role_findings
    UNION ALL
    -- the backups collection (0022): the archiver failing, the last archive older than the threshold while WAL waits, retention under 7 days, no snapshot in 24 h
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.backup_findings
    UNION ALL
    -- the corruption column (0023): checksums off, ignore_checksum_failure on, a corruption event in 24 h, amcheck damage
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.corruption_findings WHERE setting <> 'zero_damaged_pages'
    UNION ALL
    -- the plan findings (0029): estimates off by 10x, spills, a nested loop over a large outer, a filter removing most rows, a lossy bitmap scan, index-only heap fetches, JIT, trigger time, workers not launched, a CTE scanned twice
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.plan_findings
    UNION ALL
    -- the indexes collection (0030): invalid and duplicate indexes (warning), redundant and unused ones (info)
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.index_findings
    UNION ALL
    -- Performance Insights and the Serverless cache rule (0053): cache starved by the ACU floor
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.pi_findings
    UNION ALL
    -- baseline compare (0054): a tenfold rise against the same window one or seven days earlier, from the hourly cache
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.compare_findings
    UNION ALL
    -- session SETs (0055): a planner setting changed by the application's sessions
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.sessionsets_findings
    UNION ALL
    -- memory and poolers (0061): the pooler's waiting clients and full pools, temp-file spills, one relation over half of shared_buffers
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.memory_findings
    UNION ALL
    -- custom checks (0060): a threshold crossed, a failed run, not run in two cadences while the collection visits
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.custom_findings
    UNION ALL
    -- schema snapshots (0058): an object dropped in the last 24 hours, a definition changed
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.schema_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_running', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_running_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_xe', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_xe_findings
    UNION ALL
    -- [#2 S2 09661906]
    -- task 411 (0162): an optional capture's session stopped
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_xe_captures', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_xe_captures_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_waiting', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_waiting_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_hadr', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_hadr_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_jobs', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_jobs_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_storage', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_storage_findings
    UNION ALL
    -- [#4 409-410 03f74d79]
    -- task 407 (0158): storage depth - days until a volume is full, tempdb filling, dbachecks' file and path rules
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_storage_depth', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_storage_depth_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_perf', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_perf_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_querystore', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_querystore_findings
    UNION ALL
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, sample_users, sample_dbs FROM pgvigil.pgaudit_findings
    UNION ALL
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.pg_override_findings
    UNION ALL
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.pg_dboption_findings
    UNION ALL
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.pg_depth_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_audit', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_audit_findings
    UNION ALL
    -- [#1 S2 09661906]
    -- task 408 (0159): the SQL Server security rules in force that hit
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_security', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_security_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_plancache', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_plancache_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_indexes', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_indexes_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_stats', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_stats_findings
    UNION ALL
    -- [#11 409-410 03f74d79]
    -- (task 409: mssql_checks_findings leaves out a server option an expected value judges; 0190's mssql_checks_findings)
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_checks', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_checks_findings
    -- [#4 409-410 03f74d79]
    UNION ALL
    -- task 409 (0160): the configuration checks against the expected values
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_config_checks', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_config_check_findings
    UNION ALL
    -- task 410 (0161): Ola Hallengren's maintenance solution, its jobs, its history, data purity
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_maintenance', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_maintenance_findings
    UNION ALL
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_readers', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_readers_findings
    UNION ALL
    -- task 162 (0103): base backups, log shipping, crash restarts, the statement store, amcheck age
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.pg_backups_findings
    UNION ALL
    -- [#7 INV(302) 4c155a56]
    -- task 302 (0148): a credential in the archiver's command, WAL discarded (warnings); the tool read off and 162's
    -- base backups not read (info: the Summary's Backup FULL cell maps 'base backups not read' to grey, never green)
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'backup_dest', at, NULL::text[], NULL::text[] FROM pgvigil.pg_backup_dest_findings
    UNION ALL
    -- task 376 (0144): Patroni - no leader, a member down, paused, a pending restart, the DCS not reached, the API
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.pg_patroni_findings
    UNION ALL
    -- task 177 D02 (0114): an implicit transaction blocking, sessions in implicit transactions, a lead blocker's share
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_blocking', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_blocking_findings
    UNION ALL
    -- task 177 D03 (0115): the wait findings of sp_PerfCheck, sp_BlitzFirst and sp_Blitz over the stored wait differences
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_waits', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_waits_findings
    UNION ALL
    -- task 177 D15 (0120): other processes at 50 % CPU or more, memory utilization 50 or less, a cut ring buffer
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_sysevents', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_sysevents_findings
    UNION ALL
    -- task 177 D13 (0119): grant timeouts, sp_Blitz 145 / 146, sp_BlitzFirst 45 / 46, the plan cache's bloat
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_memory', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_memory_findings
    UNION ALL
    -- task 177 D30 (0118): Darling's alert thresholds (PerformanceMonitor's alert set) over the stored reads
    SELECT d.instance_id, d.severity, d.setting, d.value, d.is_set, d.suggested, d.platforms, d.detail, d.source, d.at, NULL::text[], NULL::text[] FROM pgvigil.darling_alert_findings d
     -- task 201: an instance has ONE 'server unreachable'. Where a collector that beats covers the failed
     -- read (0121's collector_covers) the connect failure is 0121's to report - 'authentication failing' for a refused
     -- login, 'server unreachable' after 3 failed connects in a row - with its streak and its place under 'collector or
     -- network'; 0118's own stays for an instance no heartbeat covers (a `pgvigil collect` on a schedule)
     WHERE NOT (d.source = 'collector' AND d.setting = 'server unreachable' AND pgvigil.collector_covers(d.instance_id, d.at))
    UNION ALL
    -- task 177 D14 (0124): other processes holding the CPU, a transaction open for a long time, slow data file writes
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_cpu', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_cpu_findings
    UNION ALL
    -- task 301 (0140): a backup on the database's own volume, log backups to two destinations, a destination not seen before
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_backup_loc', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_backup_loc_findings
    UNION ALL
    -- [#6 INV(301b) 4c155a56]
    -- task 301b (0191): a backup file not where msdb says, pseudo-simple, the default backup path not reachable
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_backup_check', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_backup_check_findings
    UNION ALL
    -- task 304 (0147): the log chain is broken (never for a gap a replica's late read may fill)
    SELECT instance_id, severity, check_name, object, NULL::boolean, NULL::text, NULL::text, detail, 'mssql_restore_chain', at, NULL::text[], NULL::text[] FROM pgvigil.mssql_restore_findings
    -- [#3 404 1cb5f703]
    UNION ALL
    -- task 404 (0155): a restart, a failover, a crash restart or a build change in the last 24 hours (info)
    SELECT instance_id, severity, setting, value, is_set, suggested, platforms, detail, source, at, NULL::text[], NULL::text[] FROM pgvigil.restart_findings
  ) x
 ORDER BY x.instance_id, x.setting, x.value, x.detail;

-- pgvigil.alert_findings: re-made from 0300_join_release3.sql L626-643 with sample_users and sample_dbs appended at
-- the end (carried from pgvigil.findings; NULL::text[] on alert_rule_findings and alert_channel_findings). See the
-- 0655 JOIN LINE in the file header: on a tree with 0655_finding_client_name.sql, carry 0655's 5-arg alert_key,
-- client_name (col 12) and finding_ident (col 13) first and put sample_users (col 14), sample_dbs (col 15) after
-- finding_ident.
CREATE OR REPLACE VIEW pgvigil.alert_findings AS
SELECT pgvigil.alert_key(f.instance_id, f.source, f.setting, f.value) AS finding_key,
       f.instance_id, coalesce(i.name, 'pgvigil') AS instance, coalesce(t.tags, '{}'::text[]) AS tags,
       f.severity, f.setting, f.value, f.suggested, f.detail, f.source, f.at,
       f.sample_users, f.sample_dbs
  FROM (SELECT x.instance_id, x.severity, x.setting, x.value, x.suggested, x.detail, x.source, x.at,
               x.sample_users, x.sample_dbs FROM pgvigil.findings x
        UNION ALL
        -- [#1 S2 09661906]
        SELECT y.instance_id, y.severity, y.setting, y.value, y.suggested, y.detail, y.source, y.at,
               NULL::text[], NULL::text[] FROM pgvigil.alert_rule_findings y
        -- [#3 0300]
        UNION ALL   -- tasks 403b / B24k (0154): the alert channels' own findings (failing, quota low; the repository's own source, no instance)
        -- [#1 S2 09661906]
        SELECT z.instance_id, z.severity, z.setting, z.value, z.suggested, z.detail, z.source, z.at,
               NULL::text[], NULL::text[] FROM pgvigil.alert_channel_findings z) f
  LEFT JOIN pgvigil.instances i USING (instance_id)
  LEFT JOIN pgvigil.instance_tags_merged t USING (instance_id)
 -- [#2 B6G-N 17e6d3f7]
 WHERE (i.is_active OR f.source = 'pgvigil repository')
   -- B6.4 (WIRING): 'alert sender idle' is shown, never sent (an idle sender cannot send its own news)
   AND NOT (f.source = 'pgvigil repository' AND f.setting = 'alert sender idle');

-- pgvigil.pgaudit_detail_shown(instance_id, source, setting, detail, all_full, full_ids): the detail of a finding as a
-- reader shows it. A failed sign-ins rule's finding (source 'pgvigil pgaudit', 'audit rule: <name>' of an AUTH_FAIL
-- rule: the caller passes the finding's own source, so a finding of another source that carries the same setting text
-- is returned as stored) is rebuilt from the rule's
-- hits in the caller's snapshot - its newest five lines, each line's first '<role>@<database>' replaced by the
-- line's names through failed_login_shown with the reader's policy ('?' for a name the log did not carry), and the
-- count after them - in the words pgaudit_findings writes. Any other detail is returned as it is. STABLE: it reads
-- the snapshot and now() of the statement that calls it, so the lines it rebuilds are the finding's own.
DROP FUNCTION IF EXISTS pgvigil.pgaudit_detail_shown(int, text, text, boolean, int[]);
CREATE OR REPLACE FUNCTION pgvigil.pgaudit_detail_shown(p_instance_id int, p_source text, p_setting text, p_detail text,
                                                        p_all_full boolean, p_full int[])
RETURNS text LANGUAGE sql STABLE AS $fn$
  SELECT coalesce((
    SELECT 'Newest first: ' || array_to_string(ARRAY(
             SELECT CASE WHEN position('<role>@<database>' IN s.line) = 0 THEN s.line
                         ELSE overlay(s.line PLACING
                                CASE WHEN h.sample_users[s.k] = '?' THEN '?'
                                     ELSE pgvigil.failed_login_shown(p_instance_id, 'role', h.sample_users[s.k], p_all_full, p_full) END
                                || '@' ||
                                CASE WHEN h.sample_dbs[s.k] = '?' THEN '?'
                                     ELSE pgvigil.failed_login_shown(p_instance_id, 'database', h.sample_dbs[s.k], p_all_full, p_full) END
                              FROM position('<role>@<database>' IN s.line) FOR length('<role>@<database>')) END
               FROM unnest(h.sample) WITH ORDINALITY s(line, k) ORDER BY s.k), '; ')
           || CASE WHEN h.hits > 5 THEN format(' ... and %s more', h.hits - 5) ELSE '' END
      FROM pgvigil.pgaudit_rule_hits h
     WHERE p_source = 'pgvigil pgaudit' AND p_setting LIKE 'audit rule: %' AND h.instance_id = p_instance_id AND h.what = 'AUTH_FAIL'
       AND 'audit rule: ' || h.name = p_setting AND h.hits >= h.min_count
     LIMIT 1), p_detail)
$fn$;

-- pgvigil.held_failed_logins_to_marks(instance_id): a failed sign-ins finding held before this file (alert_held, kept
-- for a digest, a blackout, a mute or an attached alert) holds its detail with the names as the log stored them:
-- typed under full, and under every setting before 0759. The digest sends a held detail as it is once the rule has no
-- hit left to rebuild its lines from, so each such row's detail is replaced here. The stored text cannot be split back
-- into its names with certainty - a typed user or database name may hold '; ', '@' or ' from ' and so make up a line,
-- a client or a count - so none of its lines is kept: fail closed, the marks alone, under every setting, full
-- included. A row is rewritten when its own value is a failed sign-ins finding's ('failed sign-ins: <n>', the value
-- pgaudit_findings writes for every AUTH_FAIL finding, so a rule whose kind or name was changed by SQL since the hold
-- does not hide it), when its rule is a failed sign-ins rule, or when no rule of its name is left (its kind cannot be
-- told); every other held row is left as it is. NULL: every instance (this file's one run).
CREATE OR REPLACE FUNCTION pgvigil.held_failed_logins_to_marks(p_instance_id int DEFAULT NULL)
RETURNS bigint LANGUAGE sql AS $fn$
  WITH u AS (
    UPDATE pgvigil.alert_held h
       SET detail = 'Newest first: <role>@<database> (held before pgvigil kept a failed sign-in''s names apart: its lines are not kept)'
     WHERE h.source = 'pgvigil pgaudit' AND h.setting LIKE 'audit rule: %' AND h.detail IS NOT NULL
       AND (p_instance_id IS NULL OR h.instance_id = p_instance_id)
       AND (h.value LIKE 'failed sign-ins: %'
            OR EXISTS (SELECT 1 FROM pgvigil.pgaudit_rules r WHERE 'audit rule: ' || r.name = h.setting AND r.what = 'AUTH_FAIL')
            OR NOT EXISTS (SELECT 1 FROM pgvigil.pgaudit_rules r WHERE 'audit rule: ' || r.name = h.setting))
    RETURNING 1)
  SELECT count(*) FROM u
$fn$;

SELECT pgvigil.held_failed_logins_to_marks(NULL);

-- A HELD FAILED SIGN-INS FINDING KEEPS ITS NAMES APART. alert_held gains held_users and held_dbs: the names of the
-- held detail's lines, in the lines' order (the rule's sample_users and sample_dbs, as the log stored them). They
-- travel with the finding (pgaudit_rule_hits -> pgaudit_findings -> findings -> alert_findings) and are written by
-- alert_mark straight from alert_findings' row in the same statement as the detail - one snapshot, one now(), one read
-- of pgaudit_rule_hits per pass, so a line and its names come from the same row. A send (the digest, the Slack reply's
-- attached alerts) shows them through held_detail_shown with its own policy; a row with no names (held before this
-- file, or by a finding of another kind) shows its detail as stored - for a failed sign-ins row, the marks.
ALTER TABLE pgvigil.alert_held ADD COLUMN IF NOT EXISTS held_users text[];
ALTER TABLE pgvigil.alert_held ADD COLUMN IF NOT EXISTS held_dbs text[];

-- pgvigil.alert_mark: re-made from its newest text (0300_join_release3.sql L847-939, over 0073 L138, 0154 L225 and
-- 0190 L479) with one change: the held rows carry held_users and held_dbs, taken straight from alert_findings'
-- sample_users and sample_dbs columns (no separate read of pgaudit_rule_hits) and carried through v_attach (the second
-- statement).
--
-- JOIN LINE. alert_mark is re-made on release lines this file's base does not hold: 0355_alert_groups,
-- 0359_alert_grid, 0364_mute_rule_fields and 0387_alert_channels_ui. Migrations run in file-name order, so on a store
-- that holds them this file runs last and its body, cut from 0300's, would undo theirs - among them 0355/0359/0387's
-- resolved_count + 1 and update_count + 1 on alert_state, the pr priority CTE, the per-channel group_id scope and the
-- c.sched schedule filter on holds, and 0364's f.detail / c.detail argument to alert_hold (an 11-argument call here
-- would meet a stale or missing overload after that merge). Whichever lands on main second re-makes alert_mark from the
-- first's text and carries these edits of this file, each one:
--   1. h's select list: f.sample_users AS held_users, f.sample_dbs AS held_dbs in the inner select (straight from
--      pgvigil.alert_findings f, no second read of pgaudit_rule_hits), x.held_users, x.held_dbs in the outer;
--   2. w's INSERT into alert_held: held_users, held_dbs in the column list and h.held_users, h.held_dbs in the values;
--   3. w's ON CONFLICT: held_users = EXCLUDED.held_users, held_dbs = EXCLUDED.held_dbs;
--   4. v_attach's jsonb_build_object: 'held_users', h.held_users, 'held_dbs', h.held_dbs;
--   5. the second statement's jsonb_to_recordset: held_users text[], held_dbs text[];
--   6. its INSERT into alert_held: held_users, held_dbs in the column list and x.held_users, x.held_dbs in the values;
--   7. its ON CONFLICT: held_users = EXCLUDED.held_users, held_dbs = EXCLUDED.held_dbs;
--   8. the function's settings beside SET jit = off: SET work_mem = '64MB' (pgaudit_rule_hits' sort of each AUTH_FAIL
--      rule's failed-login lines in its window stays in memory up to 64 MB, in place of on disk; a larger burst still
--      spills) and SET plan_cache_mode = force_generic_plan (a session that runs the pass again keeps the plans it
--      made; plpgsql would otherwise plan each statement that reads alert_findings again at its first six runs, and at
--      every run when auto mode keeps custom plans - about 4.9 s of a 5.6 s pass on the cost seed). The memory it can
--      take: each memory-using node (a sort; a hash table at work_mem x hash_mem_multiplier, 128 MB at the default of
--      15 on, 64 MB on 13 and 14; a materialized CTE, a window, a function scan) of the statement running and of the
--      statements of the functions it calls (alert_hold), which run under the same settings, in each session that runs
--      a pass; its own statements write, so none of them runs parallel.
-- The rows that go red if a later re-make drops them: internal/alerts TestFailedLoginDigestPastTheWindow (edits 1 to 2:
-- the digest row's names; edits 4 to 6: the attached row through an anchor, 'not the digest row's'; edits 3 and 7: a
-- second pass on each channel after a newer failed login, 'held again ... are not the rule's sample'),
-- TestAlertMarkSettings (edit 8), and TestAlertMarkReadsNamesFromFinding (no pgaudit_rule_hits inside alert_mark;
-- sample_users and sample_dbs at the end of alert_findings, findings and pgaudit_findings). The join reads the live
-- function and views on a store upgraded both ways.
CREATE OR REPLACE FUNCTION pgvigil.alert_mark(p_at timestamptz, p_channels jsonb)
RETURNS void LANGUAGE plpgsql SET jit = off SET work_mem = '64MB' SET plan_cache_mode = force_generic_plan AS $$
DECLARE
  v_names text[] := ARRAY(SELECT e->>'name' FROM jsonb_array_elements(coalesce(p_channels, '[]'::jsonb)) e);
  v_attach jsonb;
BEGIN
  UPDATE pgvigil.alert_state s SET missing_since = p_at
   WHERE s.cleared_at IS NULL AND s.missing_since IS NULL AND s.channel = ANY (v_names)
     AND NOT EXISTS (SELECT 1 FROM pgvigil.alert_findings f WHERE f.finding_key = s.finding_key);
  UPDATE pgvigil.alert_state s SET missing_since = NULL
   WHERE s.cleared_at IS NULL AND s.missing_since IS NOT NULL AND s.channel = ANY (v_names)
     AND EXISTS (SELECT 1 FROM pgvigil.alert_findings f WHERE f.finding_key = s.finding_key);
  -- the carry-over's clock: a digest row whose finding is gone is marked at the first pass that no longer sees it
  UPDATE pgvigil.alert_held d SET missing_since = p_at
   WHERE d.hold_kind = 'digest' AND d.missing_since IS NULL AND d.channel = ANY (v_names)
     AND NOT EXISTS (SELECT 1 FROM pgvigil.alert_findings f WHERE f.finding_key = d.finding_key);

  -- every hold but 'attached' first: an anchor counts only while it holds nothing this pass (alert_anchor reads
  -- alert_held_all at p_at), and inside one statement the rows it writes are not seen. The alerts this first read
  -- finds attached are kept in v_attach and judged again by the second statement, which sees this one's rows.
  WITH h AS MATERIALIZED (
    SELECT x.channel, x.finding_key, x.instance_id, x.instance, x.tags, x.severity, x.source, x.setting, x.value, x.detail,
           x.clear_after_secs, x.digest, x.held_users, x.held_dbs,
           (x.hold).kind AS kind, (x.hold).hold_id AS hold_id, (x.hold).via AS via, (x.hold).anchor AS anchor
      FROM (SELECT DISTINCT ON (c.name, f.finding_key) c.name AS channel, f.finding_key, f.instance_id, f.instance,
                   f.tags, f.severity, f.source, f.setting, f.value, f.detail, c.clear_after_secs,
                   coalesce(c.digest, false) AS digest, f.sample_users AS held_users, f.sample_dbs AS held_dbs,
                   pgvigil.alert_hold(p_at, c.name, f.instance, f.tags, f.finding_key, f.source, f.setting, f.value,
                                      f.severity, c.clear_after_secs, coalesce(c.digest, false)) AS hold
              FROM jsonb_to_recordset(coalesce(p_channels, '[]'::jsonb))
                   AS c(name text, min_severity text, instances text[], tags text[], clear_after_secs int, checks text[],
                        digest boolean, repo_wide boolean)
              JOIN pgvigil.alert_findings f
                ON (pgvigil.alert_in_scope(f.instance, f.tags, coalesce(c.instances, '{}'), coalesce(c.tags, '{}'))
                    OR (f.source = 'pgvigil repository' AND coalesce(c.repo_wide, true)))
             WHERE pgvigil.severity_rank(f.severity) >= pgvigil.severity_rank(c.min_severity)
               AND pgvigil.alert_checks_match(c.checks, f.source, f.setting)
               -- a failing channel's own 'alert channel failing' is never sent to it (alerts.go), so it is never held
               -- there either: no 'why held' line of an acknowledgement on it (task 403b; a window, a digest's too,
               -- never holds a repository-wide alert: alert_window_matches)
               AND NOT (f.source = 'pgvigil repository' AND f.setting = 'alert channel failing' AND f.value = c.name)
             ORDER BY c.name, f.finding_key, pgvigil.severity_rank(f.severity) DESC, f.at DESC) x
     WHERE (x.hold).kind IS NOT NULL   -- never 'x.hold IS NOT NULL': a row is NOT NULL only when every field is, and
                                       -- a hold's anchor is NULL but an attached one's
  ), a AS (
    INSERT INTO pgvigil.ack_suppressed AS s (ack_id, channel, finding_key, instance_id, instance_name, severity, source,
                                             setting, value, first_at, last_at, passes)
    SELECT h.hold_id, h.channel, h.finding_key, h.instance_id, h.instance, h.severity, h.source, h.setting, h.value, p_at, p_at, 1
      FROM h WHERE h.via = 'ack'
    ON CONFLICT (ack_id, channel, finding_key) DO UPDATE SET last_at = EXCLUDED.last_at, passes = s.passes + 1,
      severity = EXCLUDED.severity, value = EXCLUDED.value
  ), w AS (
    INSERT INTO pgvigil.alert_held AS y (hold_kind, hold_id, channel, finding_key, instance_id, instance_name, severity,
                                         source, setting, value, detail, first_at, last_at, passes, held_users, held_dbs)
    SELECT h.kind, h.hold_id, h.channel, h.finding_key, h.instance_id, h.instance, h.severity, h.source, h.setting,
           h.value, h.detail, p_at, p_at, 1, h.held_users, h.held_dbs
      FROM h WHERE h.via NOT IN ('ack', 'anchor')
    ON CONFLICT (hold_kind, hold_id, channel, finding_key) DO UPDATE SET last_at = EXCLUDED.last_at,
      passes = y.passes + 1, severity = EXCLUDED.severity, value = EXCLUDED.value, detail = EXCLUDED.detail,
      held_users = EXCLUDED.held_users, held_dbs = EXCLUDED.held_dbs, missing_since = NULL
  )
  SELECT coalesce(jsonb_agg(jsonb_build_object('channel', h.channel, 'finding_key', h.finding_key,
           'instance_id', h.instance_id, 'instance', h.instance, 'tags', h.tags, 'severity', h.severity,
           'source', h.source, 'setting', h.setting, 'value', h.value, 'detail', h.detail,
           'clear_after_secs', h.clear_after_secs, 'digest', h.digest,
           'held_users', h.held_users, 'held_dbs', h.held_dbs)), '[]'::jsonb)
    INTO v_attach
    FROM h WHERE h.via = 'anchor';

  -- then 'attached', judged again now that this pass's other holds are written (an anchor muted or in a window this
  -- pass anchors nothing). A hold is one anchor post's (hold_id: its first send): two anchors sent in one post share
  -- it, and the row names the anchor that holds it now.
  WITH x AS MATERIALIZED (
    SELECT c.*, pgvigil.alert_hold(p_at, c.channel, c.instance, c.tags, c.finding_key, c.source, c.setting, c.value,
                                   c.severity, c.clear_after_secs, c.digest) AS hold
      FROM jsonb_to_recordset(v_attach)
           AS c(channel text, finding_key text, instance_id int, instance text, tags text[], severity text, source text,
                setting text, value text, detail text, clear_after_secs int, digest boolean, held_users text[],
                held_dbs text[])
  )
  INSERT INTO pgvigil.alert_held AS y (hold_kind, hold_id, channel, finding_key, instance_id, instance_name, severity,
                                       source, setting, value, detail, first_at, last_at, passes, anchor_key,
                                       anchor_first_sent_at, held_users, held_dbs)
  SELECT (x.hold).kind, (x.hold).hold_id, x.channel, x.finding_key, x.instance_id, x.instance, x.severity, x.source,
         x.setting, x.value, x.detail, p_at, p_at, 1, (x.hold).anchor,
         timestamptz 'epoch' + (x.hold).hold_id * interval '1 microsecond', x.held_users, x.held_dbs
    FROM x WHERE (x.hold).via = 'anchor'
  ON CONFLICT (hold_kind, hold_id, channel, finding_key) DO UPDATE SET last_at = EXCLUDED.last_at,
    passes = y.passes + 1, severity = EXCLUDED.severity, value = EXCLUDED.value, detail = EXCLUDED.detail,
    missing_since = NULL, anchor_key = EXCLUDED.anchor_key, anchor_first_sent_at = EXCLUDED.anchor_first_sent_at,
    held_users = EXCLUDED.held_users, held_dbs = EXCLUDED.held_dbs;
END $$;

-- pgvigil.held_detail_shown(instance_id, detail, held_users, held_dbs, all_full, full_ids): a held row's detail as a
-- send shows it - the k-th '<role>@<database>' of the detail replaced by the k-th held user and database through
-- failed_login_shown with the sender's policy ('?' for a name the log did not carry). A row with no names, or whose
-- marks do not count its names one for one, is returned as stored: the marks (fail closed).
CREATE OR REPLACE FUNCTION pgvigil.held_detail_shown(p_instance_id int, p_detail text, p_users text[], p_dbs text[],
                                                     p_all_full boolean, p_full int[])
RETURNS text LANGUAGE sql STABLE AS $fn$
  SELECT CASE
           WHEN p_detail IS NULL OR p_users IS NULL OR p_dbs IS NULL
                OR cardinality(p_users) <> cardinality(p_dbs)
                OR cardinality(string_to_array(p_detail, '<role>@<database>')) - 1 <> cardinality(p_users)
             THEN p_detail
           ELSE (SELECT string_agg(s.part || CASE WHEN s.k <= cardinality(p_users) THEN
                                     CASE WHEN p_users[s.k] = '?' THEN '?'
                                          ELSE pgvigil.failed_login_shown(p_instance_id, 'role', p_users[s.k], p_all_full, p_full) END
                                     || '@' ||
                                     CASE WHEN p_dbs[s.k] = '?' THEN '?'
                                          ELSE pgvigil.failed_login_shown(p_instance_id, 'database', p_dbs[s.k], p_all_full, p_full) END
                                   ELSE '' END, '' ORDER BY s.k)
                   FROM unnest(string_to_array(p_detail, '<role>@<database>')) WITH ORDINALITY s(part, k))
         END
$fn$;
