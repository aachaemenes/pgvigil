package export

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/aachaemenes/pgvigil/internal/collect"
)

// The roles of a carried text column under its instance's query_text policy (the export road, form (a): an export that
// carries text applies each row's instance's policy as it stands at the export, as the pages read the same columns).
//   - roleStmt: a statement - normalized by its instance's engine under normalized, withheld under none (the pages'
//     stmt role);
//   - roleText: any other text of the instance - a message, a document (a plan, a deadlock graph), a full-only result,
//     a definition - withheld under normalized and none (the pages' message, document and full-only roles; a column
//     this map does not class takes it: fail closed);
//   - roleKeep: pgvigil's own words - a collection's note, an error it wrote, SQL it generated - and the keys and names
//     beside a text table's text, left as stored under every policy, as every page shows them.
const (
	roleStmt = "stmt"
	roleText = "text"
	roleKeep = "keep"
	// roleLive: a statement from a PostgreSQL server's log or a live session: under full alone (collect.LiveTextKept)
	roleLive = "live"
	// roleFailRole, roleFailDB: a failed login's user and database (a log_events row of kind auth_fail): under full as
	// stored; under normalized and none the name when the instance holds it (a present role, a present database, as
	// written), else '<role>' / '<database>' - 0759's failed_login_shown, the pages' read rule. Another kind's row is
	// kept as stored.
	roleFailRole = "failrole"
	roleFailDB   = "faildb"
)

// textRoles classes the columns that are not 'text': a listed Text column (catalog.go's .text(...)) not named here is
// 'text'; the six text tables (.carry(CarryText), whole) name their text columns here, and their other columns (keys,
// names, the source) are 'keep'.
var textRoles = map[string]map[string]string{
	// the six text tables
	"mssql_pc_text":        {"query": roleStmt},
	"mssql_statement_text": {"statement": roleStmt},
	"pi_sql":               {"full_text": roleLive, "digest": roleLive},
	"plans":                {"query": roleLive, "plan_text": roleText, "plan": roleText},
	"query_text":           {"query": roleLive},
	"statement_text":       {"query": roleStmt},
	// statements among the listed text columns
	"actions_log":               {"statement": roleStmt},
	"job_runs":                  {"command": roleStmt}, // a job's and a run's command, as the Jobs pages read it ('@stmt')
	"jobs":                      {"command": roleStmt},
	"mssql_ag_events":           {"statement": roleStmt},
	"mssql_attentions":          {"statement": roleStmt},
	"mssql_audit_events":        {"statement": roleStmt},
	"mssql_blocked_reports":     {"blocked_statement": roleStmt, "blocking_statement": roleStmt},
	"mssql_deadlocks":           {"victim_statement": roleStmt, "resources": roleKeep},
	"mssql_memory_grant_query":  {"statement": roleStmt},
	"mssql_pc_list":             {"query": roleStmt},
	"mssql_qs_query":            {"query_text": roleStmt},
	"mssql_slow_events":         {"statement": roleStmt},
	"mssql_trace_events":        {"statement": roleStmt},
	"mssql_versionstore_sample": {"holder_statement": roleStmt},
	"mssql_waiting_tasks":       {"statement": roleStmt},
	"mssql_xe_waits":            {"statement": roleStmt},
	"mssql_xe_warning_samples":  {"statement": roleStmt},
	"pgaudit_events":            {"statement": roleLive},
	// a failed login's user and database (D-NAME): the read rule of 0759's failed_login_shown, on auth_fail rows alone
	"log_events":    {"statement": roleLive, "usename": roleFailRole, "datname": roleFailDB},
	"session_sets":  {"query": roleStmt},
	"vacuum_sample": {"query": roleLive},
	// pgvigil's own words among the listed text columns
	"cloud_replica_reads":      {"door_error": roleKeep},
	"cloud_replicas":           {"repl_note": roleKeep},
	"collection_dates":         {"note": roleKeep},
	"collection_log":           {"note": roleKeep},
	"collector_streaks":        {"last_error": roleKeep},
	"db_checks":                {"fix_sql": roleKeep},
	"index_bloat":              {"reindex_sql": roleKeep},
	"index_state":              {"drop_sql": roleKeep, "undo_sql": roleKeep, "index_def": roleKeep, "covered_by_def": roleKeep},
	"mssql_confcheck_part":     {"note": roleKeep},
	"mssql_constraint_db":      {"note": roleKeep},
	"mssql_db_confcheck":       {"scoped_note": roleKeep},
	"mssql_fragmentation_read": {"note": roleKeep},
	"mssql_index_parts":        {"note": roleKeep},
	"mssql_linked_server_test": {"note": roleKeep, "error_message": roleKeep},
	"mssql_maint_database":     {"note": roleKeep, "purity_note": roleKeep},
	"mssql_maint_part":         {"note": roleKeep},
	"mssql_running_plan":       {"plan_note": roleKeep},
	"mssql_schema_dbs":         {"note": roleKeep},
	"mssql_schema_trace_gaps":  {"note": roleKeep},
	"mssql_security_read":      {"note": roleKeep},
	"mssql_storage_paths":      {"drives_note": roleKeep, "orphans_note": roleKeep},
	"mssql_tables_db_read":     {"note": roleKeep},
	"mssql_xe_capture_state":   {"note": roleKeep},
	// shown as stored under every setting by their pages (the column read of 12-14 08:3x, each page's query read
	// untagged and its handler ungated): the definitions (q_indexes.go L50, q_mssql_indexes.go L38 and L94,
	// q_schema.go L97 and its changes), the deadlock's lock resources (q_mssql_xe.go L164), the Query Store's tuning
	// scripts, the replication monitor's words, a linked server test's error and the maintenance log's error; the
	// tuning's rec_details and the maintenance log's command are read by no page, so they take 'text' (fail closed)
	"index_inventory":         {"columns": roleKeep, "index_def": roleKeep},
	"mssql_index":             {"filter_definition": roleKeep},
	"mssql_stat":              {"filter_definition": roleKeep},
	"schema_objects":          {"definition": roleKeep},
	"schema_changes":          {"before": roleKeep, "after": roleKeep},
	"mssql_qs_tuning":         {"script": roleKeep},
	"mssql_replication_state": {"status_text": roleKeep, "error_text": roleKeep},
	"mssql_ola_commandlog":    {"error_message": roleKeep},
}

// textTables are the six tables that leave whole with the text carry: their columns textRoles does not name are kept.
var textTables = map[string]bool{"mssql_pc_text": true, "mssql_statement_text": true, "pi_sql": true, "plans": true,
	"query_text": true, "statement_text": true}

// textRole is a column's role: as textRoles names it; else 'text' for a listed text column; else 'keep'.
func textRole(table, col string, text []string) string {
	if r, ok := textRoles[table][col]; ok {
		return r
	}
	if !textTables[table] && slices.Contains(text, col) {
		return roleText
	}
	return roleKeep
}

// textPlan is the text rule for one table: each column's role and the instance_id column's place - nil when no policy
// is set (Config.TextPolicy) or when the table carries no column the rule changes. A table with such a column and no
// instance_id (query_text: a statement stored once by its hash, of no one instance) gets idAt -1: its rows take the
// strictest policy over every instance of the store, read inside that table's own transaction (readStorePolicy) - fail
// closed. A row whose instance_id is NULL reads as instance 0, which no instance holds: none.
func (s *session) textPlan(r *Resolved, cols []pcol) (roles []string, idAt int) {
	if s.c.TextPolicy == nil {
		return nil, -1
	}
	idAt, some := -1, false
	roles = make([]string, len(cols))
	for i, c := range cols {
		if c.Name == "instance_id" {
			idAt = i
		}
		roles[i] = textRole(r.Name, c.Name, r.Text)
		some = some || roles[i] != roleKeep
	}
	if !some {
		return nil, -1
	}
	return roles, idAt
}

// strictestPolicy is the strictest query_text policy over names: none unless every instance reads full, normalized when
// the strictest is normalized (its statements then normalized as PostgreSQL's); no instance, or a policy this rule does
// not know, takes none.
func strictestPolicy(names []string, policy func(string) string) string {
	if len(names) == 0 {
		return "none"
	}
	p := "full"
	for _, name := range names {
		switch policy(name) {
		case "", "full":
		case "normalized":
			if p == "full" {
				p = "normalized"
			}
		default:
			p = "none"
		}
	}
	return p
}

// readStorePolicy computes the strictest policy over every instance visible in tx's snapshot of pgvigil.instances.
// Called inside each no-instance_id table's own REPEATABLE READ transaction, never cached across tables or windows.
func (s *session) readStorePolicy(ctx context.Context, tx pgx.Tx) (string, error) {
	rows, err := tx.Query(ctx, "/* pgvigil-export:store_policy */ SELECT name FROM pgvigil.instances")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return "", err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return strictestPolicy(names, s.c.TextPolicy), nil
}

// storePolicy computes the strictest policy over s.instances without caching.
func (s *session) storePolicy() string {
	names := make([]string, 0, len(s.instances))
	for _, in := range s.instances {
		names = append(names, in[0])
	}
	return strictestPolicy(names, s.c.TextPolicy)
}

// readInstances reads each instance's name and engine once a session, inside the first instance-bearing text table's
// transaction.
func (s *session) readInstances(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, "/* pgvigil-export:instances */ SELECT instance_id::bigint, name, coalesce(engine, 'postgres') FROM pgvigil.instances")
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[int64][2]string{}
	for rows.Next() {
		var id int64
		var name, engine string
		if err := rows.Scan(&id, &name, &engine); err != nil {
			return err
		}
		m[id] = [2]string{name, engine}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.instances = m
	s.readHeld(ctx, tx)
	return nil
}

// readHeld reads each instance's present role and database names (the names a failed login's user and database are
// shown by, 0759's held test) inside a savepoint: a login that may not read them leaves held nil, and every such name
// of an auth_fail row is its mark in the files.
func (s *session) readHeld(ctx context.Context, tx pgx.Tx) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return
	}
	rows, err := sp.Query(ctx, `/* pgvigil-export:held */ SELECT instance_id::bigint, 'role|' || rolname FROM pgvigil.role_attributes WHERE is_present
		UNION ALL SELECT instance_id::bigint, 'database|' || datname FROM pgvigil.databases WHERE is_present`)
	if err != nil {
		_ = sp.Rollback(ctx)
		return
	}
	m := map[int64]map[string]bool{}
	for rows.Next() {
		var id int64
		var k string
		if rows.Scan(&id, &k) != nil {
			continue
		}
		if m[id] == nil {
			m[id] = map[string]bool{}
		}
		m[id][k] = true
	}
	rows.Close()
	if rows.Err() != nil {
		_ = sp.Rollback(ctx)
		return
	}
	_ = sp.Commit(ctx)
	s.held = m
}

// failedName is a failed login's user (typ "role") or database ("database") in a file, by 0759's failed_login_shown
// rule: as stored under full or when the instance holds the name, else its mark.
func (s *session) failedName(id int64, policy, typ string, v any) any {
	name, ok := v.(string)
	if !ok || name == "" || policy == "" || policy == "full" || s.held[id][typ+"|"+name] {
		return v
	}
	if typ == "database" {
		return "<database>"
	}
	return "<role>"
}

// applyText changes a row's carried text cells in place by its instance's policy: an instance the session does not
// know (a row whose instance was added after the read) takes "none", as an instance TextPolicy cannot place does. A
// table with no instance_id (idAt -1) takes storePolicy, every non-kept cell by exportCell.
func (s *session) applyText(roles []string, idAt int, cols []pcol, vals []any) {
	p := ""
	if idAt < 0 {
		p = s.storePolicy()
	}
	s.applyTableText(roles, idAt, p, cols, vals)
}

// applyTableText is applyText for exportTable: for a table with no instance_id (idAt -1), noInstPolicy is the store
// policy read inside that table's own transaction; an empty one fails closed to none.
func (s *session) applyTableText(roles []string, idAt int, noInstPolicy string, cols []pcol, vals []any) {
	if idAt < 0 {
		policy := noInstPolicy
		if policy == "" {
			policy = "none"
		}
		for i, role := range roles {
			vals[i] = exportCell(role, cols[i].kind, "postgres", policy, vals[i])
		}
		return
	}
	var id int64
	switch v := vals[idAt].(type) {
	case int16:
		id = int64(v)
	case int32:
		id = int64(v)
	case int64:
		id = v
	}
	policy, engine := "none", "postgres"
	if in, ok := s.instances[id]; ok {
		policy, engine = s.c.TextPolicy(in[0]), in[1]
	}
	authFail := false
	for i, c := range cols {
		if c.Name == "kind" {
			k, _ := vals[i].(string)
			authFail = k == "auth_fail"
		}
	}
	for i, role := range roles {
		switch role {
		case roleKeep:
		case roleFailRole, roleFailDB:
			if authFail {
				typ := "role"
				if role == roleFailDB {
					typ = "database"
				}
				vals[i] = s.failedName(id, policy, typ, vals[i])
			}
		default:
			vals[i] = exportCell(role, cols[i].kind, engine, policy, vals[i])
		}
	}
}

// withheldWords is what a withheld cell says.
func withheldWords(policy string) string {
	return "withheld: this instance's query_text policy is " + policy
}

// exportCell is a carried cell by its instance's policy: as stored under full (or no policy), and for a roleKeep
// column or a NULL; a statement normalized by its engine under normalized; else the words, in the column's form for a
// text or a JSON column - text, or a JSON text (a json or jsonb column). Every column the rule can withhold is one of
// those (TestExportWithheldColumnKinds, on a migrated store); the JSON list of one is a text array's form alone (a
// list of another element, or an array kept as JSON text, would not carry the words in its own form).
func exportCell(role string, k kind, engine, policy string, v any) any {
	if policy == "" || policy == "full" || role == roleKeep || v == nil {
		return v
	}
	if s, ok := v.(string); ok && role == roleStmt && policy == "normalized" && k == kString {
		return collect.NormalizeSQL(engine, s)
	}
	w := withheldWords(policy)
	switch k {
	case kJSON:
		b, _ := json.Marshal(w)
		return string(b)
	case kList:
		b, _ := json.Marshal([]string{w})
		return string(b)
	}
	return w
}
