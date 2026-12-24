// The Deadlocks report's signature: one problem is one row with its occurrences, on both engines (reports.ts; the rows of
// deadlock_signature.test.mjs). No DOM, no request.
type Row = Record<string, unknown>;
const text = (v: unknown): string => (v == null ? '' : String(v));

// the shape of a deadlock, stable over its occurrences (DBA Dash's signature: the code involved, the objects and the
// lock modes; spids, times, hosts, logins and literal values left out), as 0x and 16 hex digits
const normSql = (s: string) => s.replace(/'(?:[^']|'')*'/g, '?').replace(/\b\d+(\.\d+)?\b/g, '?').replace(/\s+/g, ' ').trim().toLowerCase();
// a lock's name without what changes on every occurrence: PostgreSQL names a row lock by its transaction ('transaction
// 745') or its tuple ('tuple (0,2) of relation 16384 of database 5'); a relation's or a database's OID stays
const normName = (s: string) => s.replace(/\bvirtual transaction -?\d+\/\d+/g, 'virtual transaction ?').replace(/\btransaction \d+/g, 'transaction ?').replace(/\btuple \(\d+,\d+\)/g, 'tuple (?)').toLowerCase();
function fnv(s: string, seed: number): number {
  let h = seed >>> 0;
  for (let i = 0; i < s.length; i++) { h ^= s.charCodeAt(i); h = Math.imul(h, 0x01000193) >>> 0; }
  return h >>> 0;
}
export function deadlockSignature(processes: Row[], resources: Row[]): string {
  const parts: string[] = [];
  for (const p of processes) parts.push(`process|${p.proc ? text(p.proc).toLowerCase() : normSql(text(p.statement))}|isolation=${text(p.isolation).toLowerCase()}|victim=${p.victim === true}|wants=${text(p.waits_mode)} on ${normName(text(p.waits_on))}|relation=${text(p.relation).toLowerCase()}`);
  for (const r of resources) parts.push(`resource|${text(r.type)}|object=${normName(text(r.object))}|index=${text(r.index).toLowerCase()}|mode=${text(r.mode)}`);
  const s = parts.sort().join('\n');
  return '0x' + [fnv(s, 0x811c9dc5), fnv(s, 0x050c5d1f)].map(h => h.toString(16).toUpperCase().padStart(8, '0')).join('');
}

// deadlockKey is a deadlock's signature; one whose processes were not taken apart, or that names no statement, procedure
// or relation (query_text none, a row lock), is its own row, never one signature for all of them
export function deadlockKey(engine: string, processes: Row[], resources: Row[], eventKey: string): string {
  const key = eventKey.slice(0, 12);
  if (engine === 'sqlserver') return processes.length ? deadlockSignature(processes, resources) : `not parsed (SQL Server ${key})`;
  if (!processes.length) return `not stored under this setting, or cut short (PostgreSQL ${key})`;
  if (!processes.some(p => text(p.statement) || text(p.proc) || text(p.relation))) return `no statement or relation under this setting (PostgreSQL ${key})`;
  return deadlockSignature(processes, resources);
}
