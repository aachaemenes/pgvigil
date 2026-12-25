import { rowsOf, Table } from './api';
import { el } from './ui';

// A page's 'policy' part: the query_text and mask_settings the instance's stored text is in, as the store records them
// (internal/web/policy_part.go); 'not known' when no row records them yet.
function policyOf(t: Table | null | undefined): { queryText: string; maskSettings: string } {
  const p = rowsOf(t)[0];
  return { queryText: String(p?.query_text ?? 'not known'), maskSettings: String(p?.mask_settings ?? 'not known') };
}

const notKnown = 'not recorded in this repository yet: it is recorded when its rewrite runs at the upgrade (pgvigil migrate) or when its collector next starts';

// jobsPolicyNote says what the instance's query_text did not keep of pg_cron's text, nothing under full, and that the
// setting is not known on this host while no row records it.
export function jobsPolicyNote(t: Table | null | undefined): HTMLElement | null {
  const { queryText } = policyOf(t);
  if (queryText === 'normalized') {
    return el('p', { class: 'meta' }, "Not kept: this instance's query_text is normalized, so a pg_cron command shows ? for each literal and a run's message is not stored.");
  }
  if (queryText === 'none') {
    return el('p', { class: 'meta' }, "Not kept: this instance's query_text is none, so a pg_cron command and a run's message are not stored.");
  }
  if (queryText === 'full') {
    return null;
  }
  return el('p', { class: 'meta' }, `This instance's query_text is not known on this host (${notKnown}), so this page cannot say what was kept of pg_cron's text.`);
}

// settingsMaskNote says which way the instance's settings mask runs, beside the masked values.
export function settingsMaskNote(t: Table | null | undefined): HTMLElement {
  const { maskSettings } = policyOf(t);
  if (maskSettings === 'off') {
    return el('p', { class: 'meta' }, "mask_settings is off for this instance: settings are shown as the server gives them, except the seven named settings and the password=, passfile=, sslkey= and sslpassword= keywords, which stay <masked>.");
  }
  if (maskSettings === 'on') {
    return el('p', { class: 'meta' }, "A setting that can carry a credential shows <masked>: the seven named settings, every setting whose name ends in 'command' or holds pass, pwd, secret, token or key, and the password=, passfile=, sslkey= and sslpassword= keywords (mask_settings: on). The core enum and boolean settings of such a name (password_encryption, ssl_passphrase_command_supports_reload, md5_password_warnings) show their values: they cannot carry a credential.");
  }
  return el('p', { class: 'meta' }, `This instance's mask_settings is not known on this host (${notKnown}), so this page cannot say which settings show <masked>.`);
}
