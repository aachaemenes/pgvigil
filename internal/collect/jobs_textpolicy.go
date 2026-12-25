package collect

// applyJobTextPolicy applies an instance's query-text policy to pg_cron's text: a job's command, a run's command and a
// run's return_message. RunOnce runs it after applyTextPolicy, on every collection's rows; it touches only rows that
// name pg_cron as their scheduler, so a row elsewhere whose 'command' is a SET verb (sessionsets) keeps it.
//
// A command is statement text: normalized through the collector's normalizer, not stored under none. A run's
// return_message is pg_cron's copy of the server's whole error - its DETAIL, HINT and CONTEXT included - or of a NOTICE
// the job raised (pg_cron's src/pg_cron.c: bgw_generate_returned_message with background workers, PQresultErrorMessage
// over libpq), so it can quote a row's value and has no error number to keep in its place: it is not stored under
// normalized or none. Status, times, pid, database and role stay under every mode.
func applyJobTextPolicy(rows []Row, mode string) {
	if mode != "normalized" && mode != "none" {
		return
	}
	for _, r := range rows {
		if r["scheduler"] != "pg_cron" {
			continue
		}
		if k, _ := r["kind"].(string); k != "job" && k != "run" {
			continue
		}
		if c, ok := r["command"].(string); ok {
			if mode == "normalized" {
				r["command"] = normalizeSQL(c)
			} else {
				r["command"] = nil
			}
		}
		if _, ok := r["return_message"]; ok {
			r["return_message"] = nil
		}
	}
}
