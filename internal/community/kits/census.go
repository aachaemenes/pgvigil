package kits

// CensusClass is what the personal data mask keeps of a community tool's result column under the instance's
// statement-text policy: CensusKeep stays under every setting (a figure, a name, a status, the tool's own words);
// CensusMessage takes the SQL Server error log's form (an error log line: its template, its shape by class, or
// nothing); CensusStatement follows the statement-text policy (normalized, or nothing under none); CensusDocument and
// CensusFullOnly are kept under full only.
type CensusClass string

// The census's classes.
const (
	CensusKeep      CensusClass = "keep"
	CensusMessage   CensusClass = "message"
	CensusStatement CensusClass = "statement"
	CensusDocument  CensusClass = "document"
	CensusFullOnly  CensusClass = "full only"
)

// census names, by tool and by column, the columns of the pinned kits' results (shapes.json) that are kept under
// more than full, each read in the tool's source at its pinned version. A column it does not name - a later version's
// new column among them - is full only: a number column is named too, never kept by its type.
var census = map[string]map[string]CensusClass{
	// sp_LogHunter, DarlingData 205fc5137eb0 L844-847: the result table's name, the line's time and process, the line
	"sp_LogHunter": {"table_name": CensusKeep, "log_date": CensusKeep, "process_info": CensusKeep, "text": CensusMessage},
	// sp_Blitz, First Responder Kit 20260708 L10519-10528 (the result's SELECT): the priority and the check's number,
	// the tool's own group, finding and link, the database's name; the plans are documents. Details is a sentence the
	// tool composes around names and values (L709: a login's name), so it is full only.
	"sp_Blitz": {"Priority": CensusKeep, "CheckID": CensusKeep, "FindingsGroup": CensusKeep, "Finding": CensusKeep,
		"DatabaseName": CensusKeep, "URL": CensusKeep, "QueryPlan": CensusDocument, "QueryPlanFiltered": CensusDocument},
	// sp_BlitzFirst, First Responder Kit 20260708 L5043 (the result's SELECT; its other output forms L5065, L5093): the
	// priority, the tool's group, finding and link, and HowToStopIt - the tool's words and a session's number ('KILL
	// <n>;', L1541, L1724, L1800); the query text a statement, the plan a document; Details full only.
	"sp_BlitzFirst": {"Priority": CensusKeep, "FindingsGroup": CensusKeep, "Finding": CensusKeep, "URL": CensusKeep,
		"HowToStopIt": CensusKeep, "QueryText": CensusStatement, "QueryPlan": CensusDocument},
	// sp_BlitzIndex, First Responder Kit 20260708 L6725-6737 (the result's SELECT): the priority, the tool's finding,
	// the database's name, the secret columns' names, the usage and size figures, the tool's More Info command over
	// names and its link kept; the definition carries a filtered index's predicate (' [FILTER] ' + filter_definition,
	// L507) and the create statement too: statements; the sample plan a document; Details full only.
	"sp_BlitzIndex": {"Priority": CensusKeep, "Finding": CensusKeep, "Database Name": CensusKeep, "Secret Columns": CensusKeep,
		"Usage": CensusKeep, "Size": CensusKeep, "More Info": CensusKeep, "URL": CensusKeep,
		"Definition: [Property] ColumnName {datatype maxbytes}": CensusStatement, "Create TSQL": CensusStatement,
		"Sample Query Plan": CensusDocument},
	// sp_BlitzWho, First Responder Kit 20260708 L681-727 (the select list): the times, the session's numbers, figures,
	// status and waits, the database's, domain's, host's, login's, user's and program's names kept; the query text a
	// statement (L681), the plans documents; Cached_Parameter_Info - the plan's compiled parameter values (L697) - is
	// full only, by not being named.
	"sp_BlitzWho": {"run_date": CensusKeep, "elapsed_time": CensusKeep, "session_id": CensusKeep, "blocking_session_id": CensusKeep,
		"database_name": CensusKeep, "query_cost": CensusKeep, "status": CensusKeep, "wait_info": CensusKeep,
		"wait_resource": CensusKeep, "top_session_waits": CensusKeep, "open_transaction_count": CensusKeep,
		"is_implicit_transaction": CensusKeep, "nt_domain": CensusKeep, "host_name": CensusKeep, "login_name": CensusKeep,
		"nt_user_name": CensusKeep, "program_name": CensusKeep, "query_text": CensusStatement,
		"query_plan": CensusDocument, "live_query_plan": CensusDocument},
	// sp_WhoIsActive, 20260409 L121 (the default output column list) and L1335 (sql_text XML): sql_text a statement; the
	// elapsed time, the session's numbers and figures, waits, status and times, and the login's, host's, database's and
	// program's names kept.
	"sp_WhoIsActive": {"dd hh:mm:ss.mss": CensusKeep, "session_id": CensusKeep, "sql_text": CensusStatement,
		"login_name": CensusKeep, "wait_info": CensusKeep, "CPU": CensusKeep, "tempdb_allocations": CensusKeep,
		"tempdb_current": CensusKeep, "blocking_session_id": CensusKeep, "blocked_session_count": CensusKeep,
		"reads": CensusKeep, "writes": CensusKeep, "physical_reads": CensusKeep, "used_memory": CensusKeep,
		"status": CensusKeep, "open_tran_count": CensusKeep, "percent_complete": CensusKeep, "host_name": CensusKeep,
		"database_name": CensusKeep, "program_name": CensusKeep, "start_time": CensusKeep, "login_time": CensusKeep,
		"request_id": CensusKeep, "collection_time": CensusKeep},
	// sp_IndexCleanup, DarlingData 205fc5137eb0: its scripts' set and its summary set - the tool's words (script_type
	// L5574, additional_info L6744-6751, superseded_info L5577, consolidation_rule L4160, level, database_info L9203,
	// usage_since_reason L1967), the database's, schema's, table's and indexes' names, and the figures (the UDF counts
	// converted to text, L9249) kept; the index's definition and the script statements (a filtered index's predicate).
	"sp_IndexCleanup": {"script_type": CensusKeep, "additional_info": CensusKeep, "database_name": CensusKeep,
		"schema_name": CensusKeep, "table_name": CensusKeep, "index_name": CensusKeep, "consolidation_rule": CensusKeep,
		"target_index_name": CensusKeep, "superseded_info": CensusKeep, "index_size_gb": CensusKeep, "index_rows": CensusKeep,
		"index_reads": CensusKeep, "index_writes": CensusKeep, "original_index_definition": CensusStatement,
		"script": CensusStatement, "level": CensusKeep, "database_info": CensusKeep, "tables_analyzed": CensusKeep,
		"total_indexes": CensusKeep, "removable_indexes": CensusKeep, "mergeable_indexes": CensusKeep,
		"compressable_indexes": CensusKeep, "percent_removable": CensusKeep, "current_size_gb": CensusKeep,
		"size_after_cleanup_gb": CensusKeep, "space_saved_gb": CensusKeep, "space_reduction_percent": CensusKeep,
		"compression_savings_potential": CensusKeep, "compression_savings_potential_total": CensusKeep,
		"computed_columns_with_udfs": CensusKeep, "check_constraints_with_udfs": CensusKeep,
		"filtered_indexes_needing_includes": CensusKeep, "total_rows": CensusKeep, "reads_breakdown": CensusKeep,
		"writes": CensusKeep, "daily_write_ops_saved": CensusKeep, "lock_wait_count": CensusKeep,
		"daily_lock_waits_saved": CensusKeep, "avg_lock_wait_ms": CensusKeep, "latch_wait_count": CensusKeep,
		"daily_latch_waits_saved": CensusKeep, "avg_latch_wait_ms": CensusKeep, "usage_since": CensusKeep,
		"usage_since_reason": CensusKeep},
	// sp_PressureDetector, DarlingData 205fc5137eb0: the waits, files, counters, memory, CPU and thread sets are the
	// server's figures and names and the tool's own words (message, command_to_run and how_to_use_the_dac are fixed
	// strings, L1192-1197; database_file_details a file's name and type, L1721; tempdb_info, memory_health_history,
	// cpu_details_output and the CPU threshold columns XML of the server's figures, L2614, L3317, L4035-4040; THREADPOOL
	// a session's number, its wait and the wait type, L4300-4309): kept; the query text a statement, the plans documents.
	"sp_PressureDetector": {"THREADPOOL": CensusKeep, "available_memory_gb": CensusKeep, "available_threads": CensusKeep,
		"avg_ms_per_wait": CensusKeep, "avg_read_kb": CensusKeep, "avg_read_stall_ms": CensusKeep,
		"avg_runnable_tasks_count": CensusKeep, "avg_write_kb": CensusKeep, "avg_write_stall_ms": CensusKeep,
		"blocking_session_id": CensusKeep, "cache_memory": CensusKeep, "command_to_run": CensusKeep, "counter_name": CensusKeep,
		"cpu_details_output": CensusKeep, "cpu_time_ms": CensusKeep, "cpu_utilization_over_threshold": CensusKeep,
		"current_workers": CensusKeep, "database_file_details": CensusKeep, "database_name": CensusKeep,
		"dd hh:mm:ss.mss": CensusKeep, "description": CensusKeep, "dop": CensusKeep, "drive": CensusKeep,
		"external_cpu_utilization_over_threshold": CensusKeep, "file_size_gb": CensusKeep, "forced_grant_count": CensusKeep,
		"grant_time": CensusKeep, "granted_memory_gb": CensusKeep, "granted_query_memory_gb": CensusKeep,
		"grantee_count": CensusKeep, "high_runnable_percent": CensusKeep, "hours_wait_time": CensusKeep,
		"how_to_use_the_dac": CensusKeep, "ideal_memory_gb": CensusKeep, "instance_name": CensusKeep,
		"is_next_candidate": CensusKeep, "live_query_plan": CensusDocument, "logical_reads": CensusKeep,
		"low_memory": CensusKeep, "max_memory_grant_cap": CensusKeep, "max_server_memory_gb": CensusKeep,
		"max_target_memory_gb": CensusKeep, "max_used_memory_gb": CensusKeep, "max_wait_time_ms": CensusKeep,
		"memory_consumed_gb": CensusKeep, "memory_consumer": CensusKeep, "memory_health_history": CensusKeep,
		"memory_model": CensusKeep, "memory_source": CensusKeep, "message": CensusKeep, "object_name": CensusKeep,
		"parallel_worker_count": CensusKeep, "percent_signal_waits": CensusKeep, "plan_handle": CensusKeep,
		"pool_id": CensusKeep, "query_plan": CensusDocument, "query_text": CensusStatement, "queue_id": CensusKeep,
		"reads": CensusKeep, "request_time": CensusKeep, "requested_memory_gb": CensusKeep,
		"requests_waiting_for_threads": CensusKeep, "required_memory_gb": CensusKeep, "reserved_worker_count": CensusKeep,
		"resource_semaphore_id": CensusKeep, "server_hours_cpu_time": CensusKeep, "server_hours_uptime": CensusKeep,
		"session_id": CensusKeep, "statement_end_offset": CensusKeep, "statement_start_offset": CensusKeep,
		"status": CensusKeep, "target_memory_gb": CensusKeep, "tempdb_info": CensusKeep, "threads_waiting_for_cpu": CensusKeep,
		"timeout_error_count": CensusKeep, "total": CensusKeep, "total_active_parallel_thread_count": CensusKeep,
		"total_active_request_count": CensusKeep, "total_avg_stall_ms": CensusKeep, "total_blocked_task_count": CensusKeep,
		"total_database_size_gb": CensusKeep, "total_elapsed_time_ms": CensusKeep, "total_gb_read": CensusKeep,
		"total_gb_written": CensusKeep, "total_memory_gb": CensusKeep, "total_per_second": CensusKeep,
		"total_physical_memory_gb": CensusKeep, "total_queued_request_count": CensusKeep, "total_read_count": CensusKeep,
		"total_reduced_memory_grant_count": CensusKeep, "total_threads": CensusKeep, "total_write_count": CensusKeep,
		"transaction_isolation_level": CensusKeep, "used_memory_gb": CensusKeep, "used_threads": CensusKeep,
		"used_worker_count": CensusKeep, "wait_duration_seconds": CensusKeep, "wait_order": CensusKeep,
		"wait_resource": CensusKeep, "wait_time_ms": CensusKeep, "wait_time_seconds": CensusKeep, "wait_type": CensusKeep,
		"waiter_count": CensusKeep, "waiting_tasks_count": CensusKeep, "writes": CensusKeep},
	// sp_HumanEventsBlockViewer, DarlingData 205fc5137eb0: the blocked process report itself is its XML
	// (blocked_process_report = bd.query('.'), L1479; and blocked_process_report_xml) and the plan: documents; the query
	// text a statement, and so is a finding's object_name - MAX(pv.lead_object_name), L4569-4578, whose ELSE branch is
	// the input buffer pv.query_text_pre, L4510-4552; the activity, the set labels (L1478, L1771, L4975), the blocking tree of (SPID:ECID) pairs
	// (L2496-2502, the cycle guard L2431-2435), the findings - the tool's words over dates and counts (L3553) -, the
	// objects', databases', logins', hosts', applications' and transactions' names, and the figures kept.
	"sp_HumanEventsBlockViewer": {"activity": CensusKeep, "available_plans": CensusKeep, "avg_elapsed_time_ms": CensusKeep,
		"avg_worker_time_ms": CensusKeep, "blocked_process_report": CensusDocument, "blocked_process_report_xml": CensusDocument,
		"blocking_tree": CensusKeep, "check_id": CensusKeep, "client_app": CensusKeep, "client_option_1": CensusKeep,
		"client_option_2": CensusKeep, "contentious_object": CensusKeep, "creation_time": CensusKeep, "currentdbname": CensusKeep,
		"database_name": CensusKeep, "ecid": CensusKeep, "event_time": CensusKeep, "execution_count": CensusKeep,
		"executions_per_second": CensusKeep, "finding": CensusKeep, "finding_group": CensusKeep, "findings": CensusKeep,
		"host_name": CensusKeep, "isolation_level": CensusKeep, "last_execution_time": CensusKeep,
		"last_transaction_completed": CensusKeep, "last_transaction_started": CensusKeep, "lock_mode": CensusKeep,
		"log_used": CensusKeep, "login_name": CensusKeep, "max_elapsed_time_ms": CensusKeep, "max_grant_mb": CensusKeep,
		"max_reserved_threads": CensusKeep, "max_used_grant_mb": CensusKeep, "max_used_threads": CensusKeep,
		"max_worker_time_ms": CensusKeep, "min_grant_mb": CensusKeep, "min_reserved_threads": CensusKeep,
		"min_used_grant_mb": CensusKeep, "min_used_threads": CensusKeep, "object_name": CensusStatement, "priority": CensusKeep,
		"query_plan": CensusDocument, "query_text": CensusStatement, "resource_owner_type": CensusKeep, "spid": CensusKeep,
		"sql_handle": CensusKeep, "statement_end_offset": CensusKeep, "statement_start_offset": CensusKeep,
		"status": CensusKeep, "total_elapsed_time_ms": CensusKeep, "total_logical_reads_mb": CensusKeep,
		"total_logical_writes_mb": CensusKeep, "total_physical_reads_mb": CensusKeep, "total_rows": CensusKeep,
		"total_worker_time_ms": CensusKeep, "transaction_count": CensusKeep, "transaction_id": CensusKeep,
		"transaction_name": CensusKeep, "wait_resource": CensusKeep, "wait_time_ms": CensusKeep},
	// sp_BlitzLock, First Responder Kit 20260708: the query (dr.query_string, L4203) and the query text statements, and
	// so is the findings' object_name - 'Top Deadlock Query' fills it with MAX(dq.inputbuf), 200 characters, for an
	// ad hoc batch (L3645-3660); the deadlock graph (L1497) and the plan documents; the deadlock group (L3970), the
	// parallel details (owners' and waiters' activities, L4138), the findings' words over counts (L3664), the names
	// and the figures kept.
	"sp_BlitzLock": {"available_plans": CensusKeep, "avg_elapsed_time_ms": CensusKeep, "avg_worker_time_ms": CensusKeep,
		"check_id": CensusKeep, "client_app": CensusKeep, "client_option_1": CensusKeep, "client_option_2": CensusKeep,
		"creation_time": CensusKeep, "database_name": CensusKeep, "deadlock_graph": CensusDocument, "deadlock_group": CensusKeep,
		"deadlock_type": CensusKeep, "event_date": CensusKeep, "execution_count": CensusKeep, "executions_per_second": CensusKeep,
		"finding": CensusKeep, "finding_group": CensusKeep, "host_name": CensusKeep, "isolation_level": CensusKeep,
		"last_batch_completed": CensusKeep, "last_batch_started": CensusKeep, "last_execution_time": CensusKeep,
		"last_tran_started": CensusKeep, "lock_mode": CensusKeep, "log_used": CensusKeep, "login_name": CensusKeep,
		"max_elapsed_time_ms": CensusKeep, "max_grant_mb": CensusKeep, "max_reserved_threads": CensusKeep,
		"max_used_grant_mb": CensusKeep, "max_used_threads": CensusKeep, "max_worker_time_ms": CensusKeep,
		"min_grant_mb": CensusKeep, "min_reserved_threads": CensusKeep, "min_used_grant_mb": CensusKeep,
		"min_used_threads": CensusKeep, "object_name": CensusStatement, "object_names": CensusKeep, "owner_mode": CensusKeep,
		"parallel_deadlock_details": CensusKeep, "priority": CensusKeep, "query": CensusStatement,
		"query_plan": CensusDocument, "query_text": CensusStatement, "server_name": CensusKeep, "spid": CensusKeep,
		"sql_handle": CensusKeep, "statement_end_offset": CensusKeep, "statement_start_offset": CensusKeep,
		"status": CensusKeep, "total_elapsed_time_ms": CensusKeep, "total_logical_reads_mb": CensusKeep,
		"total_logical_writes_mb": CensusKeep, "total_physical_reads_mb": CensusKeep, "total_rows": CensusKeep,
		"total_worker_time_ms": CensusKeep, "transaction_count": CensusKeep, "transaction_name": CensusKeep,
		"wait_resource": CensusKeep, "wait_time": CensusKeep, "waiter_mode": CensusKeep},
	// sp_QuickieStore, DarlingData 205fc5137eb0: the query's text a statement (L7577), its plan a document; Query Store's
	// ids, descriptions and figures, the decoded SET options (context_settings, L15075), the object's quoted name
	// (L6677), the top waits and the closing set's own words kept.
	"sp_QuickieStore": {"all_done": CensusKeep, "all_plan_ids": CensusKeep, "avg_clr_time_ms": CensusKeep,
		"avg_cpu_time_ms": CensusKeep, "avg_duration_ms": CensusKeep, "avg_log_bytes_used_mb": CensusKeep,
		"avg_logical_io_reads_mb": CensusKeep, "avg_logical_io_writes_mb": CensusKeep, "avg_num_physical_io_reads": CensusKeep,
		"avg_physical_io_reads_mb": CensusKeep, "avg_query_max_used_memory_mb": CensusKeep, "avg_rowcount": CensusKeep,
		"avg_tempdb_space_used_mb": CensusKeep, "compatibility_level": CensusKeep, "context_settings": CensusKeep,
		"count_executions": CensusKeep, "database_name": CensusKeep, "databases": CensusKeep, "execution_type_desc": CensusKeep,
		"executions_per_second": CensusKeep, "first_execution_time": CensusKeep, "first_execution_time_utc": CensusKeep,
		"force_failure_count": CensusKeep, "has_compile_replay_script": CensusKeep, "has_plan_variants": CensusKeep,
		"has_query_feedback": CensusKeep, "has_query_store_hints": CensusKeep, "help": CensusKeep,
		"is_optimized_plan_forcing_disabled": CensusKeep, "last_execution_time": CensusKeep,
		"last_execution_time_utc": CensusKeep, "last_force_failure_reason_desc": CensusKeep, "max_clr_time_ms": CensusKeep,
		"max_cpu_time_ms": CensusKeep, "max_dop": CensusKeep, "max_duration_ms": CensusKeep, "max_log_bytes_used_mb": CensusKeep,
		"max_logical_io_reads_mb": CensusKeep, "max_logical_io_writes_mb": CensusKeep, "max_num_physical_io_reads": CensusKeep,
		"max_physical_io_reads_mb": CensusKeep, "max_query_max_used_memory_mb": CensusKeep, "max_rowcount": CensusKeep,
		"max_tempdb_space_used_mb": CensusKeep, "min_cpu_time_ms": CensusKeep, "min_dop": CensusKeep,
		"min_duration_ms": CensusKeep, "n": CensusKeep, "object_name": CensusKeep, "performance": CensusKeep,
		"period": CensusKeep, "plan_forcing_type_desc": CensusKeep, "plan_id": CensusKeep, "plan_type_desc": CensusKeep,
		"problems": CensusKeep, "query_id": CensusKeep, "query_plan": CensusDocument, "query_sql_text": CensusStatement,
		"source": CensusKeep, "support": CensusKeep, "thanks": CensusKeep, "top_waits": CensusKeep,
		"total_clr_time_ms": CensusKeep, "total_cpu_time_ms": CensusKeep, "total_duration_ms": CensusKeep,
		"total_log_bytes_used_mb": CensusKeep, "total_logical_io_reads_mb": CensusKeep, "total_logical_io_writes_mb": CensusKeep,
		"total_num_physical_io_reads": CensusKeep, "total_physical_io_reads_mb": CensusKeep,
		"total_query_max_used_memory_mb": CensusKeep, "total_rowcount": CensusKeep, "total_tempdb_space_used_mb": CensusKeep,
		"version_and_date": CensusKeep},
	// sp_BlitzCache, First Responder Kit 20260708 L5980-5982 (the result's SELECT): the query text a statement, the plan
	// a document; Cached Execution Parameters and Implicit Conversion Info carry the plan's compiled parameter values
	// (' with the value ' + compile_time_value, L4364-4366; ParameterCompiledValue, L4161), and the findings' Details is
	// a composed sentence: full only, by not being named; the figures, handles, SET options, the tool's warnings, query
	// type, missing indexes' column names and its plan-removal command, and its findings' words kept.
	"sp_BlitzCache": {"# Executions": CensusKeep, "Average Max Memory Grant": CensusKeep, "Average Rows": CensusKeep,
		"Avg CPU (ms)": CensusKeep, "Avg Duration (ms)": CensusKeep, "Avg Reads": CensusKeep, "Avg Spills": CensusKeep,
		"Avg Writes": CensusKeep, "CPU Weight": CensusKeep, "CheckID": CensusKeep, "Cost": CensusKeep, "Created At": CensusKeep,
		"Database": CensusKeep, "Duration Weight": CensusKeep, "Execution Weight": CensusKeep, "Executions / Minute": CensusKeep,
		"Finding": CensusKeep, "FindingsGroup": CensusKeep, "Last Completion": CensusKeep, "Last Execution": CensusKeep,
		"Max Spills": CensusKeep, "Maximum Memory Grant KB": CensusKeep, "Maximum Used Grant KB": CensusKeep,
		"Min Spills": CensusKeep, "Minimum Memory Grant KB": CensusKeep, "Minimum Used Grant KB": CensusKeep,
		"Missing Indexes": CensusKeep, "Plan Handle": CensusKeep, "PlanGenerationNum": CensusKeep, "Priority": CensusKeep,
		"Query Hash": CensusKeep, "Query Plan": CensusDocument, "Query Text": CensusStatement, "Query Type": CensusKeep,
		"Read Weight": CensusKeep, "Remove Plan Handle From Cache": CensusKeep, "SET Options": CensusKeep,
		"SQL Handle": CensusKeep, "Total CPU (ms)": CensusKeep, "Total Duration (ms)": CensusKeep, "Total Reads": CensusKeep,
		"Total Spills": CensusKeep, "Total Writes": CensusKeep, "URL": CensusKeep, "Warnings": CensusKeep,
		"Write Weight": CensusKeep},
	// sp_HealthParser, DarlingData 205fc5137eb0: the query text a statement, the plan and the deadlock graph documents;
	// message is the error_reported event's, beside its error_number, severity and state (L5195-5212): the error log's
	// form; the deadlock's resource-list (L6452: objects', indexes' and locks' names), the findings' labels (L2589),
	// the server's waits, memory, CPU, spinlock and state words, the names and the figures kept.
	"sp_HealthParser": {"BadPagesDetected": CensusKeep, "BadPagesFixed": CensusKeep, "available_paging_file_gb": CensusKeep,
		"available_physical_memory_gb": CensusKeep, "available_virtual_memory_gb": CensusKeep, "average_wait_time_ms": CensusKeep,
		"avg_elapsed_time": CensusKeep, "avg_worker_time_ms": CensusKeep, "client_app": CensusKeep, "client_option_1": CensusKeep,
		"client_option_2": CensusKeep, "creation_time": CensusKeep, "current_committed_gb": CensusKeep,
		"current_database_name": CensusKeep, "currentdbname": CensusKeep, "database_id": CensusKeep, "database_name": CensusKeep,
		"deadlock_graph": CensusDocument, "deadlock_resources": CensusKeep, "duration_ms": CensusKeep,
		"emergency_memory_gb": CensusKeep, "emergency_memory_in_use_gb": CensusKeep, "error_number": CensusKeep,
		"event_date": CensusKeep, "event_time": CensusKeep, "event_time_rounded": CensusKeep, "execution_count": CensusKeep,
		"executions_per_second": CensusKeep, "finding": CensusKeep, "host_name": CensusKeep, "intervalDumpRequests": CensusKeep,
		"isAccessViolationOccurred": CensusKeep, "isAnyPoolOutOfMemory": CensusKeep, "is_victim": CensusKeep,
		"isolation_level": CensusKeep, "large_pages_allocated": CensusKeep, "lastNotification": CensusKeep,
		"last_batch_completed": CensusKeep, "last_batch_started": CensusKeep, "last_execution_time": CensusKeep,
		"last_oom_factor": CensusKeep, "last_os_error": CensusKeep, "last_tran_started": CensusKeep, "latchWarnings": CensusKeep,
		"lock_mode": CensusKeep, "locked_pages_allocated": CensusKeep, "log_used": CensusKeep, "login_name": CensusKeep,
		"max_grant_mb": CensusKeep, "max_reserved_threads": CensusKeep, "max_used_grant_mb": CensusKeep,
		"max_used_threads": CensusKeep, "max_wait_time_ms": CensusKeep, "memory_utilization": CensusKeep,
		"message": CensusMessage, "min_grant_mb": CensusKeep, "min_reserved_threads": CensusKeep,
		"min_used_grant_mb": CensusKeep, "min_used_threads": CensusKeep, "nonYieldingTasksReported": CensusKeep,
		"numa_growth_phase": CensusKeep, "other_process_cpu": CensusKeep, "outOfMemoryExceptions": CensusKeep,
		"pageFaults": CensusKeep, "page_alloc_potential": CensusKeep, "page_faults": CensusKeep, "pages_allocated": CensusKeep,
		"pages_free": CensusKeep, "pages_in_use": CensusKeep, "pages_reserved": CensusKeep,
		"percent_of_committed_memory_in_ws": CensusKeep, "priority": CensusKeep, "processOutOfMemoryPeriod": CensusKeep,
		"process_physical_memory_low": CensusKeep, "process_virtual_memory_low": CensusKeep, "query_plan": CensusDocument,
		"query_text": CensusStatement, "session_id": CensusKeep, "severity": CensusKeep, "sickSpinlockType": CensusKeep,
		"sickSpinlockTypeAfterAv": CensusKeep, "signal_duration_ms": CensusKeep, "spinlockBackoffs": CensusKeep,
		"sqlCpuUtilization": CensusKeep, "sql_cpu_utilization": CensusKeep, "sql_handle": CensusKeep, "state": CensusKeep,
		"statement_end_offset": CensusKeep, "statement_start_offset": CensusKeep, "status": CensusKeep,
		"systemCpuUtilization": CensusKeep, "system_idle": CensusKeep, "system_physical_memory_high": CensusKeep,
		"system_physical_memory_low": CensusKeep, "target_committed_gb": CensusKeep, "totalDumpRequests": CensusKeep,
		"total_elapsed_time_ms": CensusKeep, "total_logical_reads_mb": CensusKeep, "total_logical_writes_mb": CensusKeep,
		"total_physical_reads_mb": CensusKeep, "total_rows": CensusKeep, "total_worker_time_ms": CensusKeep,
		"transaction_count": CensusKeep, "transaction_name": CensusKeep, "vm_committed_gb": CensusKeep,
		"vm_reserved_gb": CensusKeep, "wait_resource": CensusKeep, "wait_time": CensusKeep, "wait_type": CensusKeep,
		"waits": CensusKeep, "working_set_delta_mb": CensusKeep, "working_set_gb": CensusKeep,
		"writeAccessViolationCount": CensusKeep},
	// pgvigil's own PostgreSQL reads (internal/web/q_community.go L112-200): each statement column a statement, and
	// pg_get_indexdef's definition (a partial index's predicate); pg_settings_changed's setting is full only by not
	// being named - a custom setting's value can carry an application's data (the session sets' rule); every other
	// column a figure, a state or a name.
	"pg_running": {"pid": CensusKeep, "user": CensusKeep, "database": CensusKeep, "application_name": CensusKeep,
		"client": CensusKeep, "state": CensusKeep, "wait_event_type": CensusKeep, "wait_event": CensusKeep,
		"blocked_by": CensusKeep, "running_secs": CensusKeep, "xact_secs": CensusKeep, "backend_type": CensusKeep,
		"query": CensusStatement},
	"pg_blocking": {"pid": CensusKeep, "role": CensusKeep, "blocked_by": CensusKeep, "blocks": CensusKeep, "user": CensusKeep,
		"database": CensusKeep, "state": CensusKeep, "wait_event_type": CensusKeep, "wait_event": CensusKeep,
		"xact_secs": CensusKeep, "query": CensusStatement},
	"pg_top_statements": {"queryid": CensusKeep, "user": CensusKeep, "database": CensusKeep, "calls": CensusKeep,
		"total_ms": CensusKeep, "mean_ms": CensusKeep, "rows": CensusKeep, "shared_blks_read": CensusKeep,
		"shared_blks_hit": CensusKeep, "temp_blks_written": CensusKeep, "query": CensusStatement},
	"pg_table_sizes": {"schema": CensusKeep, "table": CensusKeep, "total_bytes": CensusKeep, "heap_bytes": CensusKeep,
		"index_bytes": CensusKeep, "toast_bytes": CensusKeep, "live_rows": CensusKeep, "dead_rows": CensusKeep,
		"last_autovacuum": CensusKeep, "last_autoanalyze": CensusKeep},
	"pg_unused_indexes": {"schema": CensusKeep, "table": CensusKeep, "index": CensusKeep, "index_bytes": CensusKeep,
		"idx_scan": CensusKeep, "stats_reset": CensusKeep},
	"pg_duplicate_indexes": {"schema": CensusKeep, "table": CensusKeep, "indexes": CensusKeep, "total_bytes": CensusKeep},
	"pg_invalid_indexes": {"schema": CensusKeep, "table": CensusKeep, "index": CensusKeep, "index_bytes": CensusKeep,
		"definition": CensusStatement},
	"pg_xmin_horizon": {"holder": CensusKeep, "name": CensusKeep, "user": CensusKeep, "database": CensusKeep,
		"xmin_age": CensusKeep, "since": CensusKeep, "state": CensusKeep},
	"pg_settings_changed": {"name": CensusKeep, "unit": CensusKeep, "boot_val": CensusKeep, "source": CensusKeep,
		"sourcefile": CensusKeep, "sourceline": CensusKeep, "pending_restart": CensusKeep, "short_desc": CensusKeep},
	"pg_sequences": {"schema": CensusKeep, "sequence": CensusKeep, "data_type": CensusKeep, "last_value": CensusKeep,
		"max_value": CensusKeep, "increment_by": CensusKeep, "cycle": CensusKeep, "used_pct": CensusKeep},
}

// CensusColumns is the columns the census names for a tool, in no order.
func CensusColumns(tool string) []string {
	var out []string
	for c := range census[tool] {
		out = append(out, c)
	}
	return out
}

// CensusKnows reports whether the census names any column of a tool; a tool it does not know is full only whole.
func CensusKnows(tool string) bool {
	_, ok := census[tool]
	return ok
}

// CensusOf is a community tool's result column's class: the census's entry, else full only.
func CensusOf(tool, column string) CensusClass {
	if c, ok := census[tool][column]; ok {
		return c
	}
	return CensusFullOnly
}
