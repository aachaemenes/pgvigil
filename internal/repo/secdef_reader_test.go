package repo

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestReaderRunsNoOtherSecurityDefiner (REPORT ROLE, the design pass's S7): apply_roles grants every pgvigil function
// outside its lists to pgvigil_reader, and a custom report on the store runs as a login IN ROLE pgvigil_reader alone -
// so a SECURITY DEFINER function the reader may run reads as the owner on any report's behalf. Only these may be one:
// admin_inventory and admin_inventory_generation (the page instances' rows, dsn_ref paths and no secret: 0122, 0131)
// and alert_log_partition (it checks session_user and writes, so a read-only report gets nothing from it: 0059), and
// mssql_hadr_cursor (the collector's door in apply_roles, 0110; the reader holds EXECUTE too - apply_roles' collector
// branch takes no reader grant back - and it answers one bigint position, STABLE, no write, from mssql_jobs_cursor,
// mssql_qs_store and mssql_qs_plan, tables the reader SELECTs anyway: 0083; found by reportrole-g1). A new one fails
// here until it is read and listed with its reason; the list holds signatures, so a new overload of a listed name
// (admin_inventory(text)) fails too. Migrates its repository first: PGVIGIL_REPO_TEST_DSN.
func TestReaderRunsNoOtherSecurityDefiner(t *testing.T) {
	dsn := os.Getenv("PGVIGIL_REPO_TEST_DSN")
	if dsn == "" {
		t.Skip("PGVIGIL_REPO_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// the store is migrated here, not by the tests before this one: run alone on a fresh database, it reads what a
	// migrate leaves
	r, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Migrate(ctx); err != nil {
		t.Fatalf("premise - migrate: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	// apply_roles() runs once more first: every migrate ends with it, and a function a file makes after an earlier
	// run of it is granted to the reader only at the next one - so the store is read as the next migrate leaves it,
	// never as the order of the tests before this one left it
	if _, err := conn.Exec(ctx, `SELECT pgvigil.apply_roles()`); err != nil {
		t.Fatalf("premise - apply_roles(): %v", err)
	}
	// read and listed with REPORT ROLE, 206 and 310 together: alert_contact_routes (0136) checks
	// session_user - a member of pgvigil_alerter or the schema's owner, else 'is not the alert sender' - and the report
	// login is refused when it is a member of any role but pgvigil_reader (reportrole.go storeCheckSQL), so a report
	// gets an error, never a contact's address; dbadash_import_stored and dbadash_import_target (0134) are STABLE
	// reads of counts and of instances, dbadash_moves, dbadash_move_ids and dbadash_import_wait, tables the reader
	// SELECTs anyway (apply_roles grants SELECT on every table but ui_*), made SECURITY DEFINER for the collector's
	// login, which has no SELECT
	allowed := map[string]bool{"admin_inventory()": true, "admin_inventory_generation()": true,
		"alert_log_partition(timestamp with time zone)": true, "mssql_hadr_cursor(integer, text)": true,
		"alert_contact_routes()": true,
		"dbadash_import_stored(integer, text, timestamp with time zone, timestamp with time zone)": true,
		"dbadash_import_target(jsonb)": true,
		// ST5a, 0263: a page instance's name and its own schedules and query_text, STABLE, no secret, from admin_instances,
		// which the reader SELECTs anyway; SECURITY DEFINER for the collector's login, which has no SELECT
		"admin_instance_settings()": true,
		// 0300: apply_roles takes the reader's EXECUTE back from the Parquet export's door
		// (export_run_record, export_off: 0256, granted in 0300) and the agent door (the seven
		// agent_investigation_*: 0268, granted in 0300) - owner-only there, then granted to pgvigil_exporter
		// and pgvigil_investigator - so the nine left this list; and findings_history_partition (0154: the history's month
		// partition, DDL as the owner, its guard the alerter or the owner) is on apply_roles' owner-only list there, never
		// on this one
	}
	// the signature without the schema (oidvectortypes: argument types as format_type writes them), whatever the
	// connection's search_path
	rows, err := conn.Query(ctx, `SELECT p.proname || '(' || oidvectortypes(p.proargtypes) || ')' FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE n.nspname = 'pgvigil' AND p.prosecdef AND has_function_privilege('pgvigil_reader', p.oid, 'EXECUTE') ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var bad, seen []string
	for rows.Next() {
		var sig string
		if err := rows.Scan(&sig); err != nil {
			t.Fatal(err)
		}
		seen = append(seen, sig)
		if !allowed[sig] {
			bad = append(bad, sig)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 {
		t.Errorf("pgvigil_reader may run SECURITY DEFINER functions outside the list: %s (every one it may run: %s)", strings.Join(bad, ", "), strings.Join(seen, ", "))
	}
}
