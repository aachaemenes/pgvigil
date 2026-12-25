package web

// policyPart is one row of a page's reply ('policy'): the query_text and mask_settings the instance's stored text is
// in, as the store records them (pgvigil.instance_text_settings: migrate writes it after the instance's rewrite, the
// collector at its first sight of an instance new since the upgrade; run is refused while the file says otherwise). A
// page says in words what the policy did not keep (a pg_cron command, a run's message) and which way the settings mask
// runs. With no row - an instance not rewritten yet, or one no collector has started on since it was first seen -
// both read 'not known', and the page says the setting is not known on this host, never a default.
func (s *Server) policyPart(id int) part {
	return part{"policy", `
SELECT coalesce(t.query_text, 'not known') AS query_text, coalesce(t.mask_settings, 'not known') AS mask_settings
  FROM (SELECT $1::int AS id) a LEFT JOIN pgvigil.instance_text_settings t ON t.instance_id = a.id`, []any{id}}
}
