package collect

import "github.com/aachaemenes/pgvigil/internal/plans"

// The web's two plan doors (web/q_plans.go): the on-demand EXPLAIN and EXPLAIN ANALYZE store the plan they made
// (PlanToStore), and EXPLAIN ANALYZE writes every attempt's statement to the audit table, pgvigil.actions_log
// (AuditStatement). Both texts are what the operator typed, so they take the stored texts' masks here, in the
// collector's package.

// AuditStatement is an EXPLAIN ANALYZE attempt's statement as its audit row keeps it (actions_log.statement): the
// instance's query-text policy on the text the operator typed (PolicyText: first, since the normalizer takes a literal whole
// and a mark in place of a closing quote would leave the next one readable), then the credential mask, then the settings mask
// under mask_settings on (MaskSettingsText).
func AuditStatement(s, mode string, settingsMask bool) string {
	s = maskLogText(PolicyText(s, mode))
	if settingsMask {
		s = MaskSettingsText(s)
	}
	return s
}

// AuditDetail is that attempt's outcome in words as its audit row (actions_log.detail) and serve's log line keep it: the
// server's message can quote any literal of the statement, so a word it quotes stays only where the statement as its audit
// row keeps it (AuditStatement: the policy, the credential mask, the settings mask) still shows it. The operator's own reply
// keeps the message as it came.
func AuditDetail(stmt, detail, mode string, settingsMask bool) string {
	if m := AuditStatement(stmt, mode, settingsMask); m != stmt {
		detail = maskQuotedWords(detail, stmt, m)
	}
	if detail = maskLogText(detail); settingsMask {
		detail = MaskSettingsText(detail)
	}
	return detail
}

// PlanToStore is an on-demand plan (EXPLAIN or EXPLAIN ANALYZE) as the web's door stores it, and a pg_store_plans plan as
// the read keeps it: under the instance's query-text policy, then under the credential mask a logged plan takes, then
// the settings mask where settingsMask says so (MaskPlanSettings; the read's rows take theirs in applySettingsMask).
// False = the policy keeps no plan.
func PlanToStore(r *plans.Row, mode string, settingsMask bool) bool {
	if !MaskPlan(r, mode) {
		return false
	}
	maskPlanPasswords(r)
	if settingsMask {
		MaskPlanSettings(r)
	}
	return true
}
