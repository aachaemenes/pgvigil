package collect

import "github.com/aachaemenes/pgvigil/internal/plans"

// The web's two plan doors (web/q_plans.go): the on-demand EXPLAIN and EXPLAIN ANALYZE store the plan they made
// (PlanToStore), and EXPLAIN ANALYZE writes every attempt's statement to the audit table, pgvigil.actions_log
// (AuditStatement). Both texts are what the operator typed, so they take the stored texts' masks here, in the
// collector's package, where the stored passes read the same functions.

// AuditStatement is an EXPLAIN ANALYZE attempt's statement as its audit row (actions_log.statement) keeps it: the
// password mask on the whole text (maskPasswordsWhole: pgvigil's Go alone writes the row, so no server copy's bound
// applies, and the upgrade's pass reads the same function), then the instance's query-text policy (PolicyText), then
// the settings mask under mask_settings on (MaskSettingsText). Under full the policy keeps the typed text, so the
// password mask is the one that keeps a password out of the audit.
func AuditStatement(s, mode string, settingsMask bool) string {
	s = PolicyText(maskPasswordsWhole(s), mode)
	if settingsMask {
		s = MaskSettingsText(s)
	}
	return s
}

// AuditDetail is an EXPLAIN ANALYZE attempt's detail (the outcome's words, a failed statement's server message) as its
// audit row (actions_log.detail) and serve's log line keep it: '<masked>' whole beside a statement or a detail the
// password pass picks (pwPicked), since the server's message can quote any literal of the statement
// ('invalid input syntax for type integer: "host=h password=..."'), as a pg_cron run's message is; else the detail as
// the attempt gave it. The pick reads its words anywhere, so a statement that only names one (a column password_hash)
// loses its detail too: the rule's cost. The upgrade's pass gives stored audit rows the same (pwActionsLogRange).
func AuditDetail(stmt, detail string) string {
	if detail != "" && (pwPicked(stmt) || pwPicked(detail)) {
		return "<masked>"
	}
	return detail
}

// PlanToStore is an on-demand plan (EXPLAIN or EXPLAIN ANALYZE) as the web's door stores it: the password mask the
// upgrade's pass gives a stored plan (maskPlanPasswords: the query through maskPasswordsWhole, and a plan whose text
// or JSON the mask changes keeps no value - its JSON what plans.KeepOnly keeps, a digest key made again), then the
// instance's query-text policy (MaskPlan), then the settings mask under mask_settings on (MaskPlanSettings). False =
// the policy keeps no plan.
func PlanToStore(r *plans.Row, mode string, settingsMask bool) bool {
	maskPlanPasswords(r)
	if !MaskPlan(r, mode) {
		return false
	}
	if settingsMask {
		MaskPlanSettings(r)
	}
	return true
}
