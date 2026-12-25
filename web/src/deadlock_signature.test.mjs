// Unit rows of the Deadlocks report's signature (deadlock_signature.ts): one problem is one signature whatever its
// transaction numbers, and a deadlock that names nothing is its own row. Node, no DOM: the module bundled.
//   node web/src/deadlock_signature.test.mjs <tmp>/deadlock_signature.mjs
let bad = 0;
let m;
try { m = await import(new URL(process.argv[2], 'file://' + process.cwd() + '/').href); }
catch (e) { bad++; console.log(`FAIL the module did not load: ${e instanceof Error ? e.message.split('\n')[0] : String(e)}`); }
const row = (what, got, want) => { if (got === want) console.log('ok   ' + what); else { bad++; console.log(`FAIL ${what}: got ${got}, want ${want}`); } };
const p = (statement, waits_on, victim, relation) => ({ statement, waits_on, waits_mode: 'ShareLock', victim, relation });
if (m) {
  const none = n => [p(null, `transaction ${n}`, true), p(null, `transaction ${n + 1}`, false)];
  const k = (procs, key, engine = 'postgres') => m.deadlockKey(engine, procs, [], key);
  row('two deadlocks that name nothing are two rows', k(none(1), 'aaaa') === k(none(1), 'bbbb'), false);
  row('one whose processes are not stored is its own row', k([], 'aaaa') === k([], 'bbbb'), false);
  const said = n => [p('update a set v = 1', `transaction ${n}`, true), p('update b set v = 2', `transaction ${n + 1}`, false)];
  row('one pair of statements is one signature, its transactions apart', k(said(1), 'aaaa') === k(said(70), 'bbbb'), true);
  row('a relation alone tells it', k([p(null, 'relation 5 of database 1', true, 'public.a')], 'aaaa') === k([p(null, 'relation 5 of database 1', true, 'public.a')], 'bbbb'), true);
  row('a virtual transaction\'s numbers do not tell two apart', k([p('lock a', 'virtual transaction 3/42', true)], 'aaaa') === k([p('lock a', 'virtual transaction 7/9', true)], 'bbbb'), true);
  row('SQL Server: no statement is still its signature', k(none(1), 'aaaa', 'sqlserver') === k(none(1), 'bbbb', 'sqlserver'), true);
}
console.log(`deadlock_signature: ${bad} FAIL`);
process.exit(bad ? 1 : 0);
