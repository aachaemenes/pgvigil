package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/collect"
	"github.com/aachaemenes/pgvigil/internal/config"
)

// pwHead opens every planted password value of these rows; the values are made of parts, so no literal here holds one.
const pwHead = "pv9" + "sec"

// pwPlant plants n statement texts and n log events of the instance as v0.3.0 and v0.3.1 stored them: every tenth one an
// ALTER ROLE with a password value (pwHead and its number), every seventh a SET of a covered setting (for the settings
// pass), the rest a plain statement padded to about 300 bytes, so the tables span many blocks. Each log event's key is
// md5 over its number, as an unmasked line's key stands for here. It returns the planted password values.
func pwPlant(ctx context.Context, t *testing.T, conn *pgx.Conn, id, n int) int {
	t.Helper()
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.statement_text WHERE instance_id = $1`, id)
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.log_events WHERE instance_id = $1`, id)
		_, _ = conn.Exec(ctx, `DELETE FROM pgvigil.instance_text_settings WHERE instance_id = $1`, id)
	})
	now := time.Now().UTC()
	for _, at := range []time.Time{now, now.Add(-time.Duration(n) * time.Second)} { // each event is g seconds back
		if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('log_events', $1)`, at); err != nil {
			t.Fatal(err)
		}
	}
	text := `CASE WHEN g % 10 = 0 THEN format('ALTER ROLE app PASSWORD %L', '` + pwHead + `' || g)
	              WHEN g % 7 = 0 THEN format('SET app.api_token = %L', 'tok' || g)
	              ELSE format('SELECT a FROM t%s WHERE b = $1 -- %s', g, repeat('x', 280)) END`
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.statement_text (instance_id, queryid, first_seen, last_seen, query)
	  SELECT $1, g, now(), now(), `+text+` FROM generate_series(1, $2::int) g`, id, n); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.log_events (instance_id, snapshot_at, kind, pid, source, event_key, statement)
	  SELECT $1, now() - make_interval(secs => g), 'slow', g, 'serverlog:f', md5(g::text), `+text+` FROM generate_series(1, $2::int) g`, id, n); err != nil {
		t.Fatal(err)
	}
	return 2 * (n / 10)
}

// pwReadable is how many of the instance's stored statement texts and log events still hold a planted password value.
func pwReadable(ctx context.Context, t *testing.T, conn *pgx.Conn, id int) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.statement_text WHERE instance_id = $1 AND strpos(query, $2) > 0)
	     + (SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND strpos(statement, $2) > 0)`, id, pwHead).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// pwRecord is the instance's record: how many rows (0 or 1) and, when one stands, its passwords_masked.
func pwRecord(ctx context.Context, t *testing.T, conn *pgx.Conn, id int) (int, bool) {
	t.Helper()
	var n int
	var masked bool
	if err := conn.QueryRow(ctx, `SELECT count(*), coalesce(bool_and(passwords_masked), false) FROM pgvigil.instance_text_settings WHERE instance_id = $1`,
		id).Scan(&n, &masked); err != nil {
		t.Fatal(err)
	}
	return n, masked
}

// pwPassRows is the rows the password pass changed for the instance, from migrate's line for it ('password pass <name>:
// <n> rows'); -1 when no such line stands.
func pwPassRows(out, name string) int {
	m := regexp.MustCompile(`(?m)^password pass ` + regexp.QuoteMeta(name) + `: (\d+) rows`).FindStringSubmatch(out)
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// pwNotCovered is every text, character, json or jsonb column (or array of one) of schema pgvigil the password pass does
// not read, with why: the upgrade note names each group and each column a password can stand in as kept until its
// purge, with the setting that purges it. Read from the census's first run on a migrated store, each column by its
// table's own file.
var pwNotCovered = func() map[string]string {
	groups := map[string]string{
		"a name, a key, a kind, a state, a version or a figure's label: no statement text": `
acl_databases.datname acl_databases.grantable acl_databases.grantee acl_databases.grantor acl_databases.owner acl_databases.privileges
acl_default_privileges.datname acl_default_privileges.grantable acl_default_privileges.grantee acl_default_privileges.grantor
acl_default_privileges.objtype acl_default_privileges.owner acl_default_privileges.privileges acl_default_privileges.schema_name
acl_schemas.datname acl_schemas.grantable acl_schemas.grantee acl_schemas.grantor acl_schemas.owner acl_schemas.privileges acl_schemas.schema_name
actions_log.action actions_log.client actions_log.datname actions_log.instance_name actions_log.outcome actions_log.target_app
actions_log.target_user actions_log.ui_user
activity_sample.application_name activity_sample.backend_type activity_sample.client activity_sample.datname activity_sample.state
activity_sample.usename activity_sample.wait_event activity_sample.wait_event_type
alert_log.channel alert_log.keys alert_log.kind alert_log.outcome
alert_state.channel alert_state.finding_key alert_state.instance_name alert_state.severity alert_state.source
amcheck_runs.check_name amcheck_runs.datname amcheck_runs.status
backup_state.archive_mode backup_state.archive_timeout backup_state.backup_window backup_state.current_lsn backup_state.kind
backup_state.last_archived_wal backup_state.last_failed_wal backup_state.name backup_state.resource_kind backup_state.snapshot_type backup_state.status
buffercache_sample.datname buffercache_sample.kind buffercache_sample.relkind buffercache_sample.relname buffercache_sample.schemaname buffercache_sample.status
cloud_io_sample.dim cloud_io_sample.metric cloud_io_sample.source cloud_io_sample.stat cloud_io_sample.unit
collection_dates.collection collection_dates.status collection_log.collection collection_log.status
database_collations.actual_version database_collations.datname database_collations.locale database_collations.provider database_collations.recorded_version
database_extensions.datname database_extensions.name database_extensions.schema_name database_extensions.version database_sizes.datname
databases.datname databases.encoding databases.lc_collate databases.lc_ctype databases.owner databases.tablespace
dbadash_instances.connection_id dbadash_instances.display_name dbadash_instances.edition dbadash_instances.instance dbadash_instances.product_version
dbadash_instances.repository dbadash_repositories.repository dbadash_repositories.status dbadash_repositories.version
dbadash_summary.repository dbadash_summary_history.repository dbstats.datname
dms_instances.az dms_instances.class dms_instances.engine_version dms_instances.ri_arn dms_instances.ri_id dms_instances.status
dms_ri_sample.ri_arn dms_ri_sample.ri_id dms_table_stats.schema_name dms_table_stats.table_name dms_table_stats.table_state
dms_table_stats.task_arn dms_table_stats.validation_state dms_task_sample.status dms_task_sample.task_arn
dms_tasks.cdc_start_position dms_tasks.migration_type dms_tasks.recovery_checkpoint dms_tasks.ri_arn dms_tasks.source_endpoint_arn
dms_tasks.status dms_tasks.target_endpoint_arn dms_tasks.task_arn dms_tasks.task_id
extension_history.change extension_history.datname extension_history.name extension_history.new_value extension_history.old_value
hba_rules.address hba_rules.auth_method hba_rules.databases hba_rules.file_name hba_rules.netmask hba_rules.type hba_rules.users
host_disk_history.mount_point host_disks.device host_disks.fs_type host_disks.mount_point host_disks.mounts host_disks.source host_io.device host_sample.source
host_state.architecture host_state.aws_resource host_state.cpu_model host_state.extension_version host_state.host_name host_state.os_name
host_state.os_version host_state.source
index_databases.datname index_inventory.access_method index_inventory.datname index_inventory.index_name
index_inventory.schema_name index_inventory.table_name index_state.access_method index_state.covered_by index_state.datname
index_state.index_name index_state.problem index_state.schema_name index_state.table_name
instance_extension_settings.name instance_extension_settings.unit instance_extensions.default_version instance_extensions.name instance_extensions.preloaded_via
instance_setting_history.name
instance_state.connected_database instance_state.connected_user instance_state.data_checksums instance_state.extensions
instance_state.log_min_duration_statement instance_state.platform instance_state.server_addr instance_state.server_version
instance_state.shared_buffers instance_state.time_zone instance_state.track_io_timing instance_state.wal_level instance_state.work_mem
instance_text_settings.mask_settings instance_text_settings.query_text instance_text_settings.set_by
instance_versions.aurora_version instance_versions.aws_members instance_versions.aws_resource instance_versions.engine
instance_versions.engine_status instance_versions.engine_version instance_versions.maintenance_window instance_versions.server_version
instance_versions.version_string instances.engine instances.name instances.platform instances.server_version
iostats.backend_type iostats.context iostats.object
job_runs.datname job_runs.run_as job_runs.scheduler job_runs.status
jobs.datname jobs.job_name jobs.nodename jobs.run_as jobs.schedule jobs.schedule_note jobs.scheduler
log_cursor.source log_events.client log_events.datname log_events.event_key log_events.kind log_events.shape_key log_events.source log_events.usename
pi_load.dim_group pi_load.dim_key pi_load.wait_type pi_sql.db_id pi_sql.sql_id pi_sql.text_status pi_sql.tokenized_id
pi_state.db_instance pi_state.resource_id
plans.datname plans.format plans.plan_key plans.shape_key plans.source plans.usename
pooler_sample.database pooler_sample.kind pooler_sample.pool_mode pooler_sample.pool_size_from pooler_sample.usr
pooler_state.databases pooler_state.status pooler_state.version
replication_sample.key replication_sample.kind replication_sample.state
role_attributes.rolname role_databases.datname role_history.change role_history.datname role_history.object role_history.object_kind
role_member_closure.member_name role_member_closure.role_name role_members.grantor_name role_members.member_name role_members.role_name
role_state.hba_checksum role_state.hba_status role_state.login_name role_state.unreadable_dbs
schema_changes.attribute schema_changes.change schema_changes.datname schema_changes.identity schema_changes.kind
schema_changes.object_name schema_changes.parent schema_changes.schema_name
schema_databases.datname schema_databases.ddl_log schema_databases.ddl_log_table
schema_ddl_log.command_tag schema_ddl_log.datname schema_ddl_log.event schema_ddl_log.object_identity schema_ddl_log.object_type
schema_ddl_log.role_name schema_ddl_log.schema_name
schema_objects.acl schema_objects.datname schema_objects.def_hash schema_objects.hash schema_objects.identity schema_objects.kind
schema_objects.object_name schema_objects.owner schema_objects.parent schema_objects.schema_name schema_version.version
serverless_sample.dim serverless_sample.metric serverless_sample.stat serverless_sample.unit
serverless_scaling.class serverless_scaling.cluster serverless_scaling.db_instance
session_sets.command session_sets.datname session_sets.rolname session_sets.setting session_sets_state.status session_sets_state.track_utility
statement_text.shape_key statements_delta.datname statements_delta.usename statements_monitor_total.datname statements_monitor_total.usename
storage_sample.kind storage_sample.name storage_state.class storage_state.kind storage_state.location storage_state.name storage_state.storage_type
table_databases.datname tables.datname tables.relkind tables.schema_name tables.table_name
temp_sample.datname temp_sample.source temp_sample.usename
vacuum_databases.datname vacuum_holders.datname vacuum_holders.holder vacuum_holders.name
vacuum_runs.datname vacuum_runs.kind vacuum_runs.last_phase vacuum_runs.table_name
vacuum_sample.backend_type vacuum_sample.datname vacuum_sample.kind vacuum_sample.phase vacuum_sample.table_name
vacuum_sample.wait_event vacuum_sample.wait_event_type vacuum_state.autovacuum vacuum_state.track_counts
vacuum_tables.datname vacuum_tables.relkind vacuum_tables.schema_name vacuum_tables.table_name
version_history.change version_history.new_value version_history.old_value
version_pending.action version_pending.opt_in_status version_pending.resource version_upgrade_targets.engine_version
wait_profile_current.event wait_profile_current.event_type wait_sample.event wait_sample.event_type wait_sample.source`,
		"a setting's value or a session's SET: the settings mask's place (mask_settings on masks it at the read and in migrate's settings rewrite; under off it is kept as the server shows it)": `
instance_setting_history.new_value instance_setting_history.old_value instance_state.non_default_settings
instance_extension_settings.setting role_attributes.config role_history.new_value role_history.old_value
session_sets.query session_sets.value pooler_state.config alert_state.setting alert_state.value`,
		"a message, a note or a detail a server, a probe or a cloud API reports, never a statement's text: kept until its purge": `
actions_log.reason alert_log.error amcheck_runs.note amcheck_runs.problems buffercache_sample.reason
collection_dates.note collection_log.note databases.comment instance_extensions.comment
dbadash_repositories.reason dbadash_summary.details dbadash_summary.statuses dbadash_summary_history.details dbadash_summary_history.statuses
dms_instances.pending dms_table_stats.validation_detail dms_tasks.last_failure dms_tasks.stop_reason hba_rules.error
pi_state.note plans.plan_note pooler_state.reason replication_sample.detail role_state.hba_note schema_databases.ddl_log_note
serverless_scaling.note session_sets_state.reason vacuum_holders.detail version_pending.description version_upgrade_targets.description
custom_results.error custom_results.note`,
		"a cancel's or a terminate's detail: the server's message for a pid, no statement's text (an EXPLAIN ANALYZE attempt's detail is read by the pass: '<masked>' whole beside a statement or a detail the pick reads, pwActionsLogRange)": `
actions_log.detail`,
		"pg_hba's options as pg_hba_file_rules shows them: ldapbindpasswd and radiussecrets masked at the read since v0.3.0 (roles.go)": `
hba_rules.options`,
		"the DROP pgvigil writes from an index's name": `
index_state.drop_sql`,
		"pgvigil's own configuration, record or result, written by its operator or by pgvigil itself (a UI login's password as its argon2id hash)": `
alert_channels.destination alert_channels.instances alert_channels.kind alert_channels.min_severity alert_channels.name
alert_channels.quiet_hours alert_channels.tags alert_channels.timezone alert_log.destination
custom_checks.check_name custom_checks.compare custom_checks.description custom_checks.rule custom_checks.sql custom_checks.targets
custom_checks.value_column custom_results.check_name custom_results.columns custom_results.status
compare_findings_cache.detail compare_findings_cache.value instance_tag_overrides.key instance_tag_overrides.set_by
instance_tag_overrides.vals instances.tags ui_users.password_hash ui_users.username`,
	}
	out := map[string]string{}
	for why, cols := range groups {
		for _, c := range strings.Fields(cols) {
			out[c] = why
		}
	}
	return out
}()

// TestStoredTextCensus: the two lists of v0.3.2's census hold on this schema: each text-shaped column the password pass
// reads (collect.PasswordPassColumns) and each one pwNotCovered names is still there. The two together were every text
// column of the stores v0.3.0 and v0.3.1 wrote, the only ones that hold text stored before the mask. A column in neither
// came with a later file, and a release that writes it masks its text at the read; their number is logged.
//
// The two lists' length is v0.3.2's, where the census failed on a column of neither.
const censusV032 = 460

func TestStoredTextCensus(t *testing.T) {
	ctx, _, conn, _, _ := gateStore(t)
	rows, err := conn.Query(ctx, `SELECT c.relname || '.' || a.attname, format_type(a.atttypid, a.atttypmod)
	  FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
	 WHERE n.nspname = 'pgvigil' AND c.relkind IN ('r', 'p') AND NOT c.relispartition AND a.attnum > 0 AND NOT a.attisdropped
	   AND a.atttypid IN ('text'::regtype, 'varchar'::regtype, 'bpchar'::regtype, 'json'::regtype, 'jsonb'::regtype,
	                      'text[]'::regtype, 'varchar[]'::regtype, 'jsonb[]'::regtype)
	 ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]string{}
	var order []string
	for rows.Next() {
		var col, typ string
		if err := rows.Scan(&col, &typ); err != nil {
			t.Fatal(err)
		}
		have[col] = typ
		order = append(order, col)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	covered := map[string]bool{}
	for _, c := range collect.PasswordPassColumns() {
		covered[c] = true
		if _, ok := have[c]; !ok {
			t.Errorf("CENSUS %s: red - the password pass reads a column the schema does not hold", c)
		}
	}
	for c := range pwNotCovered {
		if _, ok := have[c]; !ok {
			t.Errorf("CENSUS %s: red - the not-covered list names a column the schema does not hold", c)
		}
	}
	n := 0
	for _, c := range order {
		if !covered[c] && pwNotCovered[c] == "" {
			n++
		}
	}
	got := len(pwNotCovered)
	for c := range covered {
		if pwNotCovered[c] == "" { // a column may stand in both: the pass reads some of its rows
			got++
		}
	}
	if got != censusV032 {
		t.Errorf("CENSUS: red - the two lists name %d columns, want the %d of v0.3.2's stores: a column left one list and entered neither", got, censusV032)
	}
	t.Logf("CENSUS: %d text columns, %d read by the pass, %d named not covered, %d of files later than v0.3.2's", len(order), len(covered), len(pwNotCovered), n)
}

// TestPasswordPassRecord: the record of the password pass beside the instance's settings (instance_text_settings'
// passwords_masked). A record that says the pass has not finished refuses run and collect for the instance in words, and
// serve names it; migrate runs the pass, masks every planted value and writes the record once, saying it finished. An
// instance first seen after the upgrade gets its record from the collector's door saying so (nothing older is stored).
func TestPasswordPassRecord(t *testing.T) {
	a := gateName("pwrec")
	ctx, r, conn, dsn, ids := gateStore(t, a)
	planted := pwPlant(ctx, t, conn, ids[a], 200)
	if n := pwReadable(ctx, t, conn, ids[a]); n != planted {
		t.Fatalf("PWREC: %d planted values readable before migrate, want %d (the plants)", n, planted)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by, passwords_masked)
	  VALUES ($1, 'full', 'on', 'migrate', false)`, ids[a]); err != nil {
		t.Fatalf("PWREC: red - a record saying the password pass has not finished cannot be written: %v", err)
	}
	file := named("full", "on", a)
	if err := storeReady(ctx, r, file); err == nil || !strings.Contains(err.Error(), a) || !strings.Contains(err.Error(), "password pass") {
		t.Errorf("PWREC: red - run and collect admitted beside a record without the password pass (err %v), want %s named with 'password pass'", err, a)
	}
	if err := serveReady(ctx, dsn); err == nil || !strings.Contains(err.Error(), a) {
		t.Errorf("PWREC: red - serve admitted beside a record without the password pass (err %v), want %s named", err, a)
	}
	var out bytes.Buffer
	if err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "full", MaskSettings: "on", Instances: file}); err != nil {
		t.Fatalf("PWREC: migrate failed: %v", err)
	}
	if n := pwReadable(ctx, t, conn, ids[a]); n != 0 {
		t.Errorf("PWREC: red - %d planted values readable after migrate, want 0", n)
	}
	if n, masked := pwRecord(ctx, t, conn, ids[a]); n != 1 || !masked {
		t.Errorf("PWREC: red - the record after migrate: %d rows, passwords_masked %v; want 1 saying the pass finished", n, masked)
	}
	if err := storeReady(ctx, r, file); err != nil {
		t.Errorf("PWREC: red - run refused after the pass: %v", err)
	}
	if got := pwPassRows(out.String(), a); got != planted {
		t.Errorf("PWREC: red - migrate's password pass line says %d rows, want %d; out %q", got, planted, out.String())
	}
	// an instance first seen after the upgrade: its record comes from the collector's door, saying the pass is not owed
	b := gateName("pwnew")
	id, err := r.EnsureInstance(ctx, b, "onprem", "fixture", 160000, false, []string{"fixture"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, id) })
	if err := storeReady(ctx, r, named("full", "on", b)); err != nil {
		t.Errorf("PWREC: red - run refused for an instance first seen after the upgrade: %v", err)
	}
	if n, masked := pwRecord(ctx, t, conn, id); n != 1 || !masked {
		t.Errorf("PWREC: red - the door's record of a new instance: %d rows, passwords_masked %v; want 1 saying the pass is not owed", n, masked)
	}
	t.Logf("PWREC: out %q", out.String())
}

// TestPasswordPassStops: migrate stopped between two ranges, once in the password pass and once in the settings pass,
// on stores whose tables span many ranges (two blocks a range here). At the stop: no record, so run and collect stay
// refused in words and serve names the instance; every log event the pass masked holds a key made again, none the key
// of its unmasked line. A second migrate ends with nothing left, writes the record once, and
// changes no row a committed range already changed: its password pass changes exactly what the stop left.
func TestPasswordPassStops(t *testing.T) {
	savedBlocks := collect.StoredRangeBlocks
	t.Cleanup(func() { collect.StoredRangeBlocks, collect.PassStop = savedBlocks, nil })
	collect.StoredRangeBlocks = 2
	errStop := errors.New("planted stop")
	// the password pass also behind 200 rows of another instance stored first: the plant then lands past the blocks the
	// first ranges read, as a shared store's earlier rows can put it
	for _, c := range []struct {
		pass   string
		filler bool
	}{{"password", false}, {"password", true}, {"settings", false}} {
		pass, label := c.pass, c.pass
		if c.filler {
			label += " behind 200 rows"
		}
		t.Run(label, func(t *testing.T) {
			a, other := gateName("pwstop"+pass[:2]), gateName("pwfill")
			ctx, r, conn, dsn, ids := gateStore(t, a, other)
			if c.filler {
				if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.statement_text (instance_id, queryid, first_seen, last_seen, query)
				  SELECT $1, g, now(), now(), format('SELECT a FROM f%s -- %s', g, repeat('y', 280)) FROM generate_series(1, 200) g`, ids[other]); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.statement_text WHERE instance_id = $1`, ids[other]) })
			}
			planted := pwPlant(ctx, t, conn, ids[a], 1500)
			// the password pass stops at the first range after which the store shows some planted values masked (the
			// row's own connection reads them after each committed range), so the stop falls inside the plant wherever
			// its rows landed - on a fresh store a plant's first rows can fill pages others left part-free while its
			// password rows begin blocks later; the settings pass stops at its third range
			const k = 3
			stopped := false
			collect.PassStop = func(p string, n int) error {
				if p != pass {
					return nil
				}
				if (pass == "password" && pwReadable(ctx, t, conn, ids[a]) < planted) || (pass == "settings" && n == k) {
					stopped = true
					return errStop
				}
				return nil
			}
			file := named("full", "on", a)
			var out bytes.Buffer
			err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "full", MaskSettings: "on", Instances: file})
			collect.PassStop = nil
			if !stopped || err == nil {
				t.Fatalf("PWSTOP %s: red - migrate was not stopped in the %s pass (stopped %v, err %v); out %q", label, pass, stopped, err, out.String())
			}
			left := pwReadable(ctx, t, conn, ids[a])
			switch {
			case pass == "password" && (left == 0 || left == planted):
				t.Errorf("PWSTOP %s: %d of %d planted values readable at the stop, want some masked and some left (the stop fell between ranges)", label, left, planted)
			case pass == "settings" && left != 0:
				t.Errorf("PWSTOP %s: red - %d planted values readable at a stop in the settings pass, want 0 (the password pass finished first)", pass, left)
			}
			if n, _ := pwRecord(ctx, t, conn, ids[a]); n != 0 {
				t.Errorf("PWSTOP %s: red - a record stands at the stop (%d rows), want none: the record is written last", pass, n)
			}
			if err := storeReady(ctx, r, file); err == nil || !strings.Contains(err.Error(), a) || !strings.Contains(err.Error(), "pgvigil migrate") {
				t.Errorf("PWSTOP %s: red - run and collect admitted at the stop (err %v), want %s named with 'pgvigil migrate'", pass, err, a)
			} else {
				t.Logf("PWSTOP %s: run and collect refused: %v", pass, err)
			}
			if err := serveReady(ctx, dsn); err == nil || !strings.Contains(err.Error(), a) {
				t.Errorf("PWSTOP %s: red - serve admitted at the stop (err %v), want %s named", pass, err, a)
			}
			var oldKeys int
			if err := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.log_events WHERE instance_id = $1 AND strpos(statement, '<masked>') > 0
			   AND event_key = md5(pid::text)`, ids[a]).Scan(&oldKeys); err != nil {
				t.Fatal(err)
			}
			if oldKeys != 0 {
				t.Errorf("PWSTOP %s: red - %d masked log events still hold the key of their unmasked line at the stop, want 0", pass, oldKeys)
			}
			out.Reset()
			if err := rewriteStored(ctx, &out, dsn, &config.Config{QueryText: "full", MaskSettings: "on", Instances: file}); err != nil {
				t.Fatalf("PWSTOP %s: the second migrate failed: %v", pass, err)
			}
			if n := pwReadable(ctx, t, conn, ids[a]); n != 0 {
				t.Errorf("PWSTOP %s: red - %d planted values readable after the second migrate, want 0", pass, n)
			}
			if n, masked := pwRecord(ctx, t, conn, ids[a]); n != 1 || !masked {
				t.Errorf("PWSTOP %s: red - the record after the second migrate: %d rows, passwords_masked %v; want 1 saying the pass finished", pass, n, masked)
			}
			if got := pwPassRows(out.String(), a); got != left {
				t.Errorf("PWSTOP %s: red - the second migrate's password pass changed %d rows, want %d (what the stop left: a committed range is not changed again)", pass, got, left)
			}
			t.Logf("PWSTOP %s: %d planted, %d left at the stop, second migrate %q", pass, planted, left, out.String())
		})
	}
}

// TestMigrateMasksDefinitionsAfterV032 (PGVIGIL_REPO_DSN): a store v0.3.2 left - its record says the password pass is done,
// and its schema read stored a definition's password after it, in the object and in the change it recorded. migrate masks
// both for an instance its file names and for one no file names, and records it; a second migrate does nothing more.
func TestMigrateMasksDefinitionsAfterV032(t *testing.T) {
	a, b := gateName("dfa"), gateName("dfb")
	ctx, _, conn, dsn, ids := gateStore(t, a, b)
	const v = "pgvdef032"
	def := " SELECT dblink('host=h password=" + v + " dbname=d'::text);"
	now := time.Now().UTC()
	if _, err := conn.Exec(ctx, `SELECT pgvigil.ensure_month_partition('schema_changes', $1)`, now); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{a, b} {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO pgvigil.instance_text_settings (instance_id, query_text, mask_settings, set_by, passwords_masked) VALUES ($1, 'full', 'on', 'migrate', true)`, []any{ids[n]}},
			{`INSERT INTO pgvigil.schema_objects (instance_id, dbid, kind, identity, hash, def_hash, first_seen, snapshot_at, definition)
			   VALUES ($1, 1, 'view', 'public.v', 'h', 'd', $2, $2, $3)`, []any{ids[n], now, def}},
			{`INSERT INTO pgvigil.schema_changes (instance_id, snapshot_at, dbid, kind, identity, change, attribute, before, after)
			   VALUES ($1, $2, 1, 'view', 'public.v', 'changed', 'definition', $3, $3)`, []any{ids[n], now, def}},
		} {
			if _, err := conn.Exec(ctx, q.sql, q.args...); err != nil {
				t.Fatalf("DEF032: the plant (%.60s): %v", q.sql, err)
			}
		}
	}
	// one no file names and no record speaks of: first seen after v0.3.2's upgrade
	c := gateName("dfc")
	var bare int
	if err := conn.QueryRow(ctx, `INSERT INTO pgvigil.instances (name, platform, first_seen, last_seen) VALUES ($1, 'onprem', now() + interval '1 second', now()) RETURNING instance_id`, c).Scan(&bare); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(ctx, `DELETE FROM pgvigil.instances WHERE instance_id = $1`, bare) })
	if _, err := conn.Exec(ctx, `INSERT INTO pgvigil.schema_objects (instance_id, dbid, kind, identity, hash, def_hash, first_seen, snapshot_at, definition)
	  VALUES ($1, 1, 'view', 'public.v', 'h', 'd', $2, $2, $3)`, bare, now, def); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{QueryText: "full", MaskSettings: "on", Instances: named("full", "on", a)}
	for run, want := range []string{"definitions %s: 2 rows masked", ""} {
		var out bytes.Buffer
		if err := rewriteStored(ctx, &out, dsn, cfg); err != nil {
			t.Fatalf("DEF032: migrate failed: %v", err)
		}
		for _, n := range []string{a, b} {
			if said := strings.Contains(out.String(), "definitions "+n+":"); said != (want != "") || want != "" && !strings.Contains(out.String(), fmt.Sprintf(want, n)) {
				t.Errorf("DEF032 run %d, %s: red - out %q", run+1, n, out.String())
			}
			var held, done int
			if err := conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pgvigil.schema_objects WHERE instance_id = $1 AND strpos(definition, $2) > 0)
			   + (SELECT count(*) FROM pgvigil.schema_changes WHERE instance_id = $1 AND strpos(before || after, $2) > 0),
			  (SELECT count(*) FROM pgvigil.instance_text_settings WHERE instance_id = $1 AND definitions_masked)`, ids[n], v).Scan(&held, &done); err != nil {
				t.Fatal(err)
			}
			if held != 0 || done != 1 {
				t.Errorf("DEF032 run %d, %s: red - %d stored texts hold the password, recorded %d; want 0 and 1", run+1, n, held, done)
			}
		}
	}
	var left int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pgvigil.schema_objects WHERE instance_id = $1 AND strpos(definition, $2) > 0`, bare, v).Scan(&left); err != nil || left != 0 {
		t.Errorf("DEF032: red - %d definitions of an instance with no record hold the password, %v", left, err)
	}
}
