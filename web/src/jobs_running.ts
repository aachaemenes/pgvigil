// The PostgreSQL Jobs page's twins of DBA Dash's Running Jobs, Agent Job Actions, job exclusions and per-step job stats
// (task 161), for jobs_pg.ts to append under the jobs grid:
//   - Running now: every pg_cron / pgAgent run the newest read still saw running - started, running for, the job's
//     average over its successful runs of 30 days, the estimated end from it, over twice the average marked, pgAgent's
//     current step - with Stop (the run's backend cancelled through the actions door);
//   - pgJobActionCol: the jobs grid's column with Run now on a pgAgent job (jobnextrun = now()) and (B9c) Enable or
//     Disable (pgAgent's jobenabled; pg_cron's active through cron.alter_job, offered for the actions login's own jobs);
//   - the pgAgent step log: per step of each pgAgent job its runs, outcomes and durations in the range, and its runs;
//   - Exclusions: the patterns that leave pg_cron / pgAgent jobs out of the job checks, fleet-wide or this instance's;
//   - the job actions' audit rows.
// Stop, Run now, Enable and Disable are off by default (the instance's actions: list in the config) and every attempt
// is audited.
// Data: /api/jobs/running, /api/jobs/actions/stop|start|enable|disable, /api/jobs/steps, /api/jobs/exclusions,
// /api/jobs/history.
import { get, post, Row, rowsOf, Table } from './api';
import { Ctx, rangeLabel, window_ } from './router';
import { badge, Col, el, errorBox, fmtNum, fmtSecs, fmtTime, grid, props } from './ui';
import { loadAckSafe, offBeside, onDoor, seatWhy } from './ack';
import { dialogRole, needControl } from './needs';
import { fleet } from './fleet';

type Kind = 'job_stop' | 'job_start' | 'job_enable' | 'job_disable';
interface OnOff { on: boolean; reason?: string }
// notes: per action, the page's one visible sentence where it is off for the WHOLE instance (every row's button shares
// that reason and points at it); a row's own reason stands beside its button
// actions_login: the role the instance's actions login connects as (a pg_cron job's Enable / Disable is offered where the
// job's owner is that role)
interface RunningState { actions: Record<Kind, OnOff>; running: Table | null; log: Table | null; actions_login?: string; notes?: Partial<Record<Kind, HTMLElement>> }
// an actions column and, where its action is off for the whole instance and a row shows it, the sentence that says why:
// the page places it by the grid. stopNote: that same sentence where it also speaks for Stop (both off for one reason:
// the page says it once, and the Running now panel is given it instead of saying it again). rows: the page's rows,
// handed over by the panel before it draws - whether a row shows the button is decided from them, never from the
// part of a long grid drawn so far.
type ActionCol = Col & { readonly offNote?: HTMLElement; readonly stopNote?: HTMLElement; rows?(all: Row[]): void };
const offWhy = (st: RunningState, kind: Kind): string => st.actions?.[kind]?.on ? '' : st.actions?.[kind]?.reason || 'job actions are off for this instance';

const labels: Record<Kind, string> = { job_stop: 'Stop', job_start: 'Run now', job_enable: 'Enable', job_disable: 'Disable' };
const andList = (xs: string[]) => xs.length < 2 ? xs.join('') : `${xs.slice(0, -1).join(', ')} and ${xs[xs.length - 1]}`;
const buttonTitles: Record<Kind, string> = {
  job_stop: 'cancel the backend that runs this run (pg_cancel_backend)', job_start: 'run the job now (jobnextrun = now())',
  job_enable: 'enable the job: its scheduler runs it again at its schedule', job_disable: 'disable the job: its scheduler starts no new run of it',
};
const text = (v: unknown) => v == null ? '' : String(v);
const outcomeBadge = (v: unknown) => badge(text(v), v === 'done' ? 'ok' : v === 'refused' ? 'warn' : 'crit');

// cronInWords: a pg_cron schedule in words beside its expression (minute hour day-of-month month day-of-week, the
// @ names, pg_cron's 'N seconds', '$' = the last day of the month); an expression it does not know is given back as it
// is, never guessed. A step reads 'every N' only when it divides its field (*/45 runs at :00 and :45: not every 45
// minutes); a day of the month and a day of the week both set read as either (cron runs the job on both).
export function cronInWords(expr: unknown): string {
  const e = text(expr).trim();
  const named: Record<string, string> = {
    '@yearly': 'at 00:00 on 1 January', '@annually': 'at 00:00 on 1 January', '@monthly': 'at 00:00 on day 1 of every month',
    '@weekly': 'at 00:00 every Sunday', '@daily': 'at 00:00 every day', '@midnight': 'at 00:00 every day', '@hourly': 'at minute 0 of every hour',
    '@reboot': 'when pg_cron starts',
  };
  if (named[e]) return named[e];
  const sec = /^(\d+) seconds?$/.exec(e);
  if (sec) return `every ${sec[1]} second${sec[1] === '1' ? '' : 's'}`;
  const f = e.split(/\s+/);
  if (f.length !== 5) return e;
  const [mi, ho, dom, mon, dow] = f;
  const days = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday'];
  const months = ['', 'January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
  const num = (s: string) => /^\d+$/.test(s);
  const pad = (s: string) => s.padStart(2, '0');
  const list = (s: string, names?: string[]) => s.split(',').map(p => {
    const r = /^(\d+)-(\d+)$/.exec(p);
    if (r) return names ? `${names[+r[1]] ?? r[1]} to ${names[+r[2]] ?? r[2]}` : `${r[1]} to ${r[2]}`;
    return names && num(p) ? (names[+p] ?? p) : p;
  }).join(', ');
  let when: string;
  const even = (s: string, range: number) => { const m = /^\*\/(\d+)$/.exec(s); return m && +m[1] > 0 && range % +m[1] === 0 ? m[1] : null; };
  const listed = /^[\d,-]+$/;
  const mstep = even(mi, 60), hstep = even(ho, 24);
  if (/^\*\/\d+$/.test(mi) && !mstep) return e;
  if (/^\*\/\d+$/.test(ho) && !hstep) return e;
  if (mi === '*' && ho === '*') when = 'every minute';
  else if (mstep && ho === '*') when = `every ${mstep} minutes`;
  else if (num(mi) && num(ho)) when = `at ${pad(ho)}:${pad(mi)}`;
  else if (num(mi) && ho === '*') when = `at minute ${mi} of every hour`;
  else if (num(mi) && hstep) when = `at minute ${mi} of every ${hstep} hours`;
  else if (num(mi) && listed.test(ho)) when = `at minute ${mi} of hours ${list(ho)}`;
  else if (mstep && listed.test(ho)) when = `every ${mstep} minutes during hours ${list(ho)}`;
  else return e;
  if (![dom, mon, dow].every(f => f === '*' || f === '$' || listed.test(f) || /^\*\/\d+$/.test(f))) return e;
  const domWords = dom === '$' ? 'on the last day of the month' : /^\*\/\d+$/.test(dom) ? `every ${dom.slice(2)} days of the month` : `on day ${list(dom)} of the month`;
  const dowWords = /^\*\/\d+$/.test(dow) ? null : `on ${list(dow, days)}`;
  if (dow !== '*' && !dowWords) return e;
  const parts = [when];
  if (dom !== '*' && dow !== '*' && !dom.startsWith('*') && !dow.startsWith('*')) parts.push(`${domWords}, or ${dowWords}`);   // cron's OR
  else {
    if (dom !== '*') parts.push(domWords);
    if (dow !== '*') parts.push(dowWords!);
  }
  if (mon !== '*') parts.splice(1, 0, `in ${list(mon, months)}`);
  if (dom === '*' && mon === '*' && dow === '*' && !when.startsWith('every')) parts.push('every day');
  return parts.join(' ');
}

export async function runningState(instance: number | undefined): Promise<RunningState> {
  return get<RunningState>('jobs/running', { instance });
}

function actButton(ctx: Ctx, st: RunningState, kind: Kind, why: string, r: Row, after: () => void, own?: HTMLElement): HTMLButtonElement {
  const b = el('button', { type: 'button', class: 'act-' + kind, style: 'font-size:12px;padding:0 .4rem;margin-right:.2rem' }, labels[kind]);
  const reason = why || offWhy(st, kind);
  if (reason) {
    // off: reachable by keyboard, its reason words on the page - the page's one sentence where the action is off for
    // the whole instance, beside the button where the reason is this row's own
    offBeside(b, reason, why ? own : st.notes?.[kind]);
    b.style.opacity = '.55';
    b.style.cursor = 'not-allowed';
  } else {
    b.title = buttonTitles[kind];
    b.addEventListener('click', () => { void confirmJobAction(ctx, kind, r, after); });
  }
  // the role (B24f): a job's stop, start, enable or disable needs operator - after the instance's own reason above
  return needControl(b, kind === 'job_stop' ? 'jobs/actions/stop' : kind === 'job_start' ? 'jobs/actions/start' : kind === 'job_enable' ? 'jobs/actions/enable' : 'jobs/actions/disable');
}

// pgJobActionCol is the PostgreSQL jobs grid's column: Run now on a pgAgent job (pg_cron has no run-now call) and (B9c)
// Disable on an enabled job, Enable on a disabled one (by the row's enabled as last read; the server reads the job
// again), a pg_cron job's only where its owner is the actions login (pg_cron lets only a job's owner or a superuser
// change it, and the actions login is never a superuser).
export async function pgJobActionCol(ctx: Ctx, after: () => void): Promise<ActionCol> {
  let st: RunningState;
  try { st = await runningState(ctx.instance); } catch (e) {
    const why = e instanceof Error ? e.message : String(e);
    st = { actions: { job_stop: { on: false, reason: why }, job_start: { on: false, reason: why }, job_enable: { on: false, reason: why }, job_disable: { on: false, reason: why } }, running: null, log: null };
  }
  // the kinds this column shows that are off for the WHOLE instance, one sentence per reason ('Run now, Enable and
  // Disable are off for this instance: R'), each handed to the page only where a row shows a button pointing at it.
  // Where Stop is off for the reason of one of them, that sentence names Stop too and is the page's stopNote, so the
  // Running now panel does not say that reason again (data-lead: the sentence's words without Stop, for the panel to
  // cut it back to when its own read of Stop differs)
  const mine: Kind[] = ['job_start', 'job_enable', 'job_disable'];
  const stopWhy = offWhy(st, 'job_stop');
  const groups = new Map<string, Kind[]>();
  for (const k of mine) { const w = offWhy(st, k); if (w) groups.set(w, [...(groups.get(w) ?? []), k]); }
  const sentence = new Map<string, HTMLElement>();
  let stopNoteEl: HTMLElement | undefined;
  for (const [why, ks] of groups) {
    const lead = `${andList(ks.map(k => labels[k]))} ${ks.length > 1 ? 'are' : 'is'}`;
    const withStop = why === stopWhy;
    const p = el('p', { class: 'meta' }, `${withStop ? `${andList([...ks.map(k => labels[k]), 'Stop'])} are` : lead} off for this instance: ${why}`);
    p.dataset.why = why; p.dataset.stop = withStop ? '1' : '0'; p.dataset.lead = lead;
    if (withStop) stopNoteEl = p;
    sentence.set(why, p);
    for (const k of ks) st.notes = { ...st.notes, [k]: p };
  }
  const me = st.actions_login;
  // a row's own reason for an off button of kind k, '' when the row has none (the instance's reason is the sentence's)
  const rowWhy = (r: Row, k: Kind): string => {
    if (r.dropped_at != null) return 'the job is no longer on the server';
    if (k === 'job_start') return r.enabled === false ? 'the job is disabled: pgAgent runs no disabled job' : '';
    if (r.scheduler === 'pg_cron' && offWhy(st, k) === '' && me && text(r.run_as) !== me) {
      return `pg_cron lets only a job's owner or a superuser change it: this job belongs to ${text(r.run_as) || 'another role'}, the actions login is ${me}`;
    }
    return '';
  };
  // the toggle a row shows: Disable on an enabled job, Enable on a disabled one, none where the row carries no flag
  const flip = (r: Row): Kind | undefined => r.enabled === true ? 'job_disable' : r.enabled === false ? 'job_enable' : undefined;
  const used = new Set<HTMLElement>();
  const point = (r: Row, k: Kind) => { const n = st.notes?.[k]; if (n && rowWhy(r, k) === '') used.add(n); };
  const mark = (r: Row) => { if (r.scheduler === 'pgagent') point(r, 'job_start'); const f = flip(r); if (f) point(r, f); };
  let handed = false;
  const said = () => [...sentence.values()].filter(p => used.has(p));
  return {
    key: '_actions', label: 'action',
    rows(all: Row[]) { handed = true; used.clear(); all.forEach(mark); },
    get offNote() { const ps = said(); return ps.length === 0 ? undefined : ps.length === 1 ? ps[0] : el('div', {}, ...ps); },
    get stopNote() { return stopNoteEl && used.has(stopNoteEl) ? stopNoteEl : undefined; },
    fmt: (_v, r) => {
      if (!handed) mark(r);   // a caller that hands over no rows: the rows drawn so far
      const row = { ...r, job_name: r.name };
      const run = el('span', { class: 'meta', title: 'pg_cron runs a job at its schedule only: it has no run-now call', style: 'margin-right:.2rem' }, '-');
      const f = flip(r);
      // one reason the row's two buttons share (a dropped job) is said once in the cell, both buttons pointing at it
      const wr = r.scheduler === 'pgagent' ? rowWhy(r, 'job_start') : '', wf = f ? rowWhy(r, f) : '';
      const own = wr !== '' && wr === wf ? el('span', { class: 'off-reason' }, wr) : undefined;
      const runB = r.scheduler !== 'pgagent' ? run : actButton(ctx, st, 'job_start', wr, row, after, own);
      return el('span', { style: 'white-space:nowrap' }, runB, ...(f ? [actButton(ctx, st, f, wf, row, after, own)] : []), ...(own ? [' ', own] : []));
    },
  };
}

// confirmJobAction: the row as shown, the typed reason and the job's name typed to confirm; the server checks the
// target again before it sends anything.
export async function confirmJobAction(ctx: Ctx, kind: Kind, r: Row, after: () => void) {
  const job = text(r.job_name ?? r.name).trim();
  const sched = r.scheduler === 'pg_cron' ? 'pg_cron' : 'pgAgent';
  const what = kind === 'job_stop' ? `Stop the running job ${job}` : kind === 'job_start' ? `Run the pgAgent job ${job} now`
    : `${labels[kind]} the ${sched} job ${job}`;
  const no = el('button', { type: 'button' }, 'Back');
  const msg = el('p', { class: 'meta', role: 'status' });
  const reason = el('textarea', { rows: '3', maxlength: '500', 'aria-label': 'reason', placeholder: 'Why (kept in the actions log)', style: 'width:100%' });
  const typed = el('input', { type: 'text', 'aria-label': "type the job's name to confirm", placeholder: job, autocomplete: 'off' });
  const go = el('button', { type: 'submit', disabled: '' }, `${labels[kind]} ${job}`);
  // the role (B24f): below the need the dialog reads, and go stays off with the role's words
  // whatever is typed - the tree's job menu opens it too
  const role = dialogRole(go, kind === 'job_stop' ? 'jobs/actions/stop' : kind === 'job_start' ? 'jobs/actions/start' : kind === 'job_enable' ? 'jobs/actions/enable' : 'jobs/actions/disable');
  let busy = false;   // one action per dialog: a keystroke after the send never arms the button again
  const check = () => { if (!role.why) go.disabled = busy || typed.value.trim() !== job || reason.value.trim().length < 5; };
  reason.addEventListener('input', check);
  typed.addEventListener('input', check);
  const shown = kind === 'job_stop'
    ? props([['job', job], ['scheduler', text(r.scheduler)], ['run', text(r.run_id)], ['started', fmtTime(r.start_time)],
      ['running for', fmtSecs(r.running_secs)], ['backend', r.scheduler === 'pg_cron' ? `pid ${text(r.job_pid)} (the run's job_pid)` : 'found by the server: the session running the current step\'s code'],
      ['current step', text(r.current_step) || '-'], ['database', text(r.datname)], ['run as', text(r.run_as)]])
    : kind === 'job_start' ? props([['job', job], ['job id', text(r.job_id)], ['scheduler', 'pgAgent']])
      : props([['job', job], ['job id', text(r.job_id)], ['scheduler', sched],
        ['enabled as last read', r.enabled === true ? 'yes' : r.enabled === false ? 'no' : 'not read'],
        ...(r.scheduler === 'pg_cron' ? [['owner', text(r.run_as) || '-'] as [string, string]] : [])]);
  const toggleWords: Record<'job_enable' | 'job_disable', Record<'pgagent' | 'pg_cron', string>> = {
    job_enable: {
      pgagent: 'Enable sets the job\'s jobenabled to true (UPDATE pgagent.pga_job SET jobenabled = true): pgAgent runs it again at its schedules, its next run computed from them.',
      pg_cron: 'Enable calls cron.alter_job(job_id, active := true): pg_cron runs the job again at its schedule.',
    },
    job_disable: {
      pgagent: 'Disable sets the job\'s jobenabled to false (UPDATE pgagent.pga_job SET jobenabled = false): pgAgent starts no new run of it; a run going now goes on (Stop ends it).',
      pg_cron: 'Disable calls cron.alter_job(job_id, active := false): pg_cron starts no new run of the job; a run going now goes on (Stop ends it).',
    },
  };
  const body = el('div', {},
    el('p', {}, kind === 'job_stop'
      ? (r.scheduler === 'pg_cron'
        ? 'Stop cancels the run\'s statement (pg_cancel_backend on the run\'s backend): the run ends failed with "canceling statement due to user request". The job runs again at its next schedule.'
        : 'Stop cancels the running step\'s statement (pg_cancel_backend): the step fails, and the job goes on or fails by the step\'s "on error".')
      : kind === 'job_start' ? 'Run now sets the job\'s next run to now (UPDATE pgagent.pga_job SET jobnextrun = now()): pgAgent starts it at its next poll, from its first step.'
        : toggleWords[kind][r.scheduler === 'pg_cron' ? 'pg_cron' : 'pgagent']),
    shown,
    el('label', {}, 'Reason', el('br'), reason), el('br'),
    el('label', {}, 'Type the job\'s name to confirm ', typed), el('br'), role.note, msg);
  const form = el('form', { method: 'dialog' }, el('h3', {}, what), body, el('div', { style: 'margin-top:.6rem' }, go, ' ', no));
  const dlg = el('dialog', { class: 'act-dialog', style: 'max-width:40rem', 'aria-label': what }, form);
  let sent = false;
  dlg.addEventListener('close', () => { dlg.remove(); if (sent) after(); });
  no.addEventListener('click', () => dlg.close());
  document.body.append(dlg);
  dlg.showModal();
  reason.focus();
  form.addEventListener('submit', async ev => {
    ev.preventDefault();
    if (busy || role.why) return;
    busy = true; sent = true;          // sent from here: a dialog closed while the request runs still redraws the grid
    go.disabled = true; reason.readOnly = true; typed.readOnly = true;
    msg.textContent = 'Sending...';
    try {
      const path = ({ job_stop: 'stop', job_start: 'start', job_enable: 'enable', job_disable: 'disable' } as const)[kind];
      const out = await post<{ outcome: string; detail: string; statement?: string }>(`jobs/actions/${path}`, {
        instance_id: ctx.instance, scheduler: r.scheduler, job_id: Number(r.job_id), job_name: text(r.job_name ?? r.name), run_id: Number(r.run_id ?? 0),
        job_pid: Number(r.job_pid ?? 0), reason: reason.value, confirm: typed.value.trim(),
      });
      msg.replaceChildren(badge(out.outcome, 'ok'), ' ', out.detail, out.statement ? el('span', {}, ' (', el('code', {}, out.statement), ')') : '');
    } catch (e) {
      const m = e instanceof Error ? e.message : String(e);
      // a 500 that starts 'done:' was sent and only its audit row failed
      msg.replaceChildren(m.startsWith('done:') ? badge('done, not audited', 'warn') : badge('not done', 'crit'), ' ', m);
    }
    no.textContent = 'Close';
  });
}

const stepCols: Col[] = [
  { key: 'step_id', label: 'step', num: true }, { key: 'step_name', label: 'name' },
  { key: 'runs', num: true, fmt: fmtNum }, { key: 'succeeded', num: true, fmt: fmtNum },
  { key: 'failed', num: true, fmt: v => Number(v) > 0 ? badge(fmtNum(v), 'crit') : fmtNum(v), cls: v => v == null || Number(v) > 0 ? '' : 'status ok' },
  { key: 'ignored', label: 'failed, ignored', num: true, fmt: fmtNum }, { key: 'aborted', num: true, fmt: fmtNum },
  { key: 'avg_secs', label: 'average', num: true, fmt: fmtSecs }, { key: 'max_secs', label: 'longest', num: true, fmt: fmtSecs },
  { key: 'last_status', label: 'last', fmt: v => v === 'failed' ? badge('failed', 'crit') : v === 'aborted' || v === 'ignored' ? badge(text(v), 'warn') : text(v), cls: v => v == null || v === '' || v === 'failed' || v === 'aborted' || v === 'ignored' ? '' : v === 'succeeded' ? 'status ok' : 'status none' },
  { key: 'last_start', label: 'last run', fmt: fmtTime },
];
const stepRunCols: Col[] = [
  { key: 'start_time', label: 'start', fmt: fmtTime }, { key: 'run_id', label: 'run', num: true },
  { key: 'step_id', label: 'step', num: true }, { key: 'step_name', label: 'name' },
  { key: 'status', fmt: v => v === 'failed' ? badge('failed', 'crit') : v === 'aborted' || v === 'ignored' ? badge(text(v), 'warn') : text(v), cls: v => v == null || v === '' || v === 'failed' || v === 'aborted' || v === 'ignored' ? '' : v === 'succeeded' ? 'status ok' : 'status none' },
  { key: 'result', num: true }, { key: 'duration_secs', label: 'took', num: true, fmt: fmtSecs },
  { key: 'output', wide: true, fmt: v => text(v).replace(/\s+/g, ' ').slice(0, 300) },
];

// the pgAgent step log of one job, opened from its disclosure
async function stepLog(ctx: Ctx, jobId: string, box: HTMLElement) {
  box.replaceChildren(el('p', { class: 'meta' }, 'Reading the step log...'));
  try {
    const d = await get<Record<'steps' | 'step_runs', Table | null>>('jobs/steps', { instance: ctx.instance, ...window_(ctx), job: jobId });
    box.dataset.read = 'ok';
    box.replaceChildren(
      el('h4', {}, `Steps (${rangeLabel(ctx)})`), grid(rowsOf(d.steps), stepCols, 'No step ran in this range (the step log is read by the collection job_steps).'),
      el('h4', {}, 'Step runs (the newest 1,000)'), grid(rowsOf(d.step_runs), stepRunCols, 'No step run in this range.'));
  } catch (e) {
    box.replaceChildren(errorBox(e));
  }
}

// endWhy: why a row's End is off ('' = on): its level's reason (an instance's row by the instance's, a row on every
// instance by the root's); noteOf: the page's sentence that says that reason (an off End points at it)
const exclCols = (endWhy: (r: Row) => string, after: () => void, noteOf: (r: Row) => HTMLElement | undefined): Col[] => [
  { key: 'level', fmt: v => v === 'root' ? 'every instance' : 'this instance' },
  { key: 'match_on', label: 'on' }, { key: 'pattern', fmt: v => el('code', {}, text(v)) },
  { key: 'jobs_taken', label: 'jobs it takes here', num: true, fmt: fmtNum }, { key: 'jobs', label: 'which', wide: true },
  // its state on this instance (0741 4c): applied by a read, waiting for the next, or no result here
  { key: 'applied', label: 'on this instance', wide: true },
  { key: 'note', wide: true }, { key: 'created_by', label: 'by' }, { key: 'created_at', label: 'since', fmt: fmtTime },
  {
    key: 'exclusion_id', label: 'end or change', fmt: (v, r) => {
      const b = el('button', { type: 'button', style: 'font-size:12px;padding:0 .4rem' }, 'End');
      const why = endWhy(r);
      // off: End stands off with its reason, as before; Change is drawn only where End is on (the same write)
      if (why) { offBeside(b, why, noteOf(r)); return needControl(b, 'jobs/exclusions'); }
      b.setAttribute('aria-label', `End exclusion ${text(v)}`);
      b.addEventListener('click', async () => {
        b.textContent = '...';
        try { await post('jobs/exclusions', { op: 'end', exclusion_id: Number(v) }); after(); } catch (e) { b.replaceWith(errorBox(e)); }
      });
      const cell = el('span', {}, needControl(b, 'jobs/exclusions'), ' ', changeControl(Number(v), r, after));   // the role (B24f): a job exclusion needs admin
      return cell;
    },
  },
];

// changeControl: an edit of one exclusion - its field, pattern and note - sent as ONE replace: the server ends this row
// and names the new one its successor, so the jobs it took stay left out until each instance's next jobs read applies
// the new one; the level and the instance stay the row's (the server does not read them from an edit)
function changeControl(id: number, r: Row, after: () => void): HTMLElement {
  const b = needControl(el('button', { type: 'button', style: 'font-size:12px;padding:0 .4rem', 'aria-label': `Change exclusion ${id}` }, 'Change'), 'jobs/exclusions');
  b.addEventListener('click', () => {
    const on = el('select', { 'aria-label': 'match on' }, el('option', { value: 'name' }, 'the job\'s name'), el('option', { value: 'command' }, 'the job\'s command'));
    on.value = String(r.match_on ?? 'name');
    const pat = el('input', { type: 'text', maxlength: '300', 'aria-label': 'pattern', autocomplete: 'off' });
    pat.value = String(r.pattern ?? '');
    const note = el('input', { type: 'text', maxlength: '500', 'aria-label': 'note', placeholder: 'why (optional)' });
    note.value = r.note == null ? '' : String(r.note);
    const save = el('button', { type: 'submit' }, 'Save');
    const cancel = el('button', { type: 'button' }, 'Cancel');
    const msg = el('span', { class: 'meta', role: 'status' });
    const f = el('form', { class: 'excl-change' }, on, ' like ', pat, ' ', note, ' ', save, ' ', cancel, ' ', msg);
    cancel.addEventListener('click', () => { f.replaceWith(b); b.focus(); });
    f.addEventListener('submit', async ev => {
      ev.preventDefault();
      msg.textContent = 'Writing...';
      try {
        await post('jobs/exclusions', { op: 'replace', exclusion_id: id, match_on: on.value, pattern: pat.value, note: note.value });
        after();
      } catch (e) {
        msg.replaceChildren(badge('not changed', 'warn'), ' ', e instanceof Error ? e.message : String(e));
      }
    });
    b.replaceWith(f);
    pat.focus();
  });
  return b;
}

// the form that adds an exclusion
// rootWhy: why an exclusion on every instance is not added here ('' = it is). Then 'every instance' is natively
// disabled and that reason stands beside the form in words, the level field described by it - a control works or is
// off with its reason before any click (a demo serve carries one instance's own exclusions, B7 DONE-3)
let exclRootSeq = 0;
function exclusionForm(ctx: Ctx, after: () => void, rootWhy = ''): HTMLElement {
  const level = el('select', { 'aria-label': 'level' }, el('option', { value: 'instance' }, 'this instance'),
    el('option', { value: 'root', ...(rootWhy ? { disabled: '' } : {}) }, 'every instance'));
  const rootNote = rootWhy ? el('p', { class: 'meta', id: `excl-root-off-${++exclRootSeq}` }, `Every instance: ${rootWhy}`) : null;
  if (rootNote) level.setAttribute('aria-describedby', rootNote.id);
  const on = el('select', { 'aria-label': 'match on' }, el('option', { value: 'name' }, 'the job\'s name'), el('option', { value: 'command' }, 'the job\'s command'));
  const pat = el('input', { type: 'text', maxlength: '300', 'aria-label': 'pattern', placeholder: 'tmp_* or *VACUUM*', autocomplete: 'off' });
  const note = el('input', { type: 'text', maxlength: '500', 'aria-label': 'note', placeholder: 'why (optional)' });
  const add = needControl(el('button', { type: 'submit' }, 'Leave out of the checks'), 'jobs/exclusions');
  const msg = el('span', { class: 'meta', role: 'status' });
  const f = el('form', { class: 'excl-form' }, 'Leave jobs whose ', on, ' is like ', pat, ' on ', level, ' ', note, ' ', add, ' ', msg, rootNote ?? '');
  f.addEventListener('submit', async ev => {
    ev.preventDefault();
    if (level.value === 'root' && rootWhy) { msg.replaceChildren(badge('not added', 'warn'), ' ', rootWhy); return; }   // off is off, however picked
    msg.textContent = 'Writing...';
    try {
      await post('jobs/exclusions', { op: 'add', level: level.value, instance_id: ctx.instance, match_on: on.value, pattern: pat.value, note: note.value });
      after();
    } catch (e) {
      msg.replaceChildren(badge('not added', 'warn'), ' ', e instanceof Error ? e.message : String(e));
    }
  });
  return f;
}

const logCols: Col[] = [
  { key: 'at', label: 'when', fmt: fmtTime }, { key: 'action', fmt: v => labels[v as Kind] ?? text(v) },
  { key: 'outcome', fmt: outcomeBadge }, { key: 'job' }, { key: 'target_id', label: 'job id' }, { key: 'pid', num: true },
  { key: 'statement', wide: true }, { key: 'ui_user', label: 'by' }, { key: 'client', label: 'from' },
  { key: 'reason', wide: true }, { key: 'detail', wide: true },
];

// jobsRunningPanel: Running now, the pgAgent step log, the exclusions and the job actions' log. stopNote: the page's
// sentence above that already says why Stop is off (with Run now, for one shared reason): an off Stop points at it and
// the panel does not say the reason a second time.
export async function jobsRunningPanel(ctx: Ctx, stopNote?: HTMLElement): Promise<HTMLElement> {
  const box = el('div', { class: 'jobs-running' });
  const redraw = () => { void jobsRunningPanel(ctx, stopNote).then(n => box.replaceWith(n)); };
  try {
    // each part on its own: a failed exclusions or jobs read never hides Running now and its Stop buttons
    const [st, exR, jobsR, ad] = await Promise.all([
      runningState(ctx.instance),
      get<{ writable: boolean; reason?: string; demo?: boolean; exclusions: Table | null }>('jobs/exclusions', { instance: ctx.instance }).then(v => ({ v }), (e: unknown) => ({ e })),
      get<Record<'jobs', Table | null>>('jobs/history', { instance: ctx.instance, ...window_(ctx), engine: 'pg', part: 'jobs' }).then(v => ({ v }), (e: unknown) => ({ e })),
      loadAckSafe(['acks']),
    ]);
    const running = rowsOf(st.running);
    const cols: Col[] = [
      { key: 'job_name', label: 'job' }, { key: 'scheduler' }, { key: 'run_id', label: 'run', num: true },
      { key: 'start_time', label: 'started', fmt: fmtTime },
      { key: 'running_secs', label: 'running for', num: true, fmt: (v, r) => r.over_average === true ? badge(fmtSecs(v), 'warn') : fmtSecs(v), cls: (v, r) => v == null || r.over_average === true ? '' : r.over_average === false ? 'status ok' : 'status none' },
      { key: 'avg_secs', label: 'average', num: true, fmt: (v, r) => v == null ? 'no successful run in 30 days' : `${fmtSecs(v)} (${fmtNum(r.ok_runs)} runs)` },
      {
        key: 'estimated_end', label: 'estimated end', fmt: (v, r) => {
          if (v == null) return '-';
          const shown = Date.parse(String(v)) < Date.now() ? `${fmtTime(v)} (passed)` : fmtTime(v);
          return r.over_average === true ? badge(shown, 'warn') : shown;
        },
        // as 'running for': past its average a warning, within it OK, no average (or no estimate) N/A
        cls: (v, r) => r.over_average === true ? '' : v != null && r.over_average === false ? 'status ok' : 'status none',
      },
      { key: 'current_step', label: 'current step', fmt: (v, r) => v == null ? (r.scheduler === 'pgagent' ? '-' : 'no steps') : `${text(v)} (since ${fmtTime(r.current_step_start)})` },
      { key: 'job_pid', label: 'pid', num: true }, { key: 'datname', label: 'db' }, { key: 'run_as', label: 'run as' },
      { key: 'excluded_by', label: 'checks', fmt: v => v == null ? '' : badge('left out', '') },
      {
        key: '_stop', label: 'action', fmt: (_v, r) => {
          const why = r.scheduler === 'pg_cron' && (r.job_pid == null || Number(r.job_pid) <= 0) ? 'pg_cron has not recorded this run\'s backend (job_pid) yet' : '';
          return el('span', { style: 'white-space:nowrap' }, actButton(ctx, st, 'job_stop', why, r, redraw));
        },
      },
    ];
    const read = running.length ? ` (read ${fmtTime(running[0].read_at)})` : '';
    // Stop on or off for the whole instance, said once: under the grid - or, where the page above says it in one
    // sentence with Run now (stopNote: the page that gives it has placed it), by that sentence alone. An off Stop of a
    // row points at the words
    const stopWhy = offWhy(st, 'job_stop');
    // the sentence above speaks for Stop only while this panel's own read gives the same reason; where it does not (a
    // read failed on one side), the sentence above is cut back to Run now and this panel says Stop's state itself
    const same = !!stopNote && stopWhy !== '' && stopNote.dataset.stop === '1' && stopNote.dataset.why === stopWhy;
    if (stopNote && !same && stopNote.dataset.stop === '1') { stopNote.textContent = `${stopNote.dataset.lead ?? 'Run now is'} off for this instance: ${stopNote.dataset.why ?? ''}`; stopNote.dataset.stop = '0'; }
    const above = same ? stopNote : undefined;
    const stopSaid = above ? null : el('span', {}, stopWhy ? `Stop is off: ${stopWhy}` : 'Stop is on for this instance.');
    if (stopWhy) st.notes = { ...st.notes, job_stop: above ?? stopSaid! };
    box.append(el('h3', {}, `Running now${read}`),
      grid(running, cols, 'No pg_cron or pgAgent run is running at the newest read.'),
      el('p', { class: 'meta' }, 'Estimated end = the start plus the job\'s average over its successful runs of 30 days; amber = running over twice that average (and 10 s more) with 3 runs or more behind it. ', ...(stopSaid ? [stopSaid] : [])));
    // the pgAgent step log, one disclosure per pgAgent job
    if ('e' in jobsR) box.append(el('h3', {}, 'pgAgent steps'), errorBox(jobsR.e));
    const agentJobs = 'v' in jobsR ? rowsOf(jobsR.v.jobs).filter(j => j.scheduler === 'pgagent') : [];
    if (agentJobs.length) {
      box.append(el('h3', {}, `pgAgent steps (${rangeLabel(ctx)})`));
      for (const j of agentJobs) {
        const inner = el('div', {});
        const d = el('details', { 'data-sheet': text(j.name) }, el('summary', {}, `${text(j.name)} (job ${text(j.job_id)})`), inner);
        d.addEventListener('toggle', () => { if (d.open && inner.dataset.read !== 'ok') void stepLog(ctx, text(j.job_id), inner); });
        box.append(d);
      }
    }
    // the exclusions
    box.append(el('h3', {}, 'Left out of the job checks'));
    if ('e' in exR) {
      box.append(errorBox(exR.e));
    } else {
    const ex = exR.v;
    const ex_ = rowsOf(ex.exclusions);
    // who may write here: a signed-in serve every level; a demo serve the door's - this instance's own exclusions for
    // one of its instances, never one on every instance (B7 DONE-3); a server that writes nothing none
    const door = onDoor(ad);
    const instName = door ? await fleet().then(f => String(f.instances.find(r => Number(r.instance_id) === Number(ctx.instance))?.name ?? 'this instance'), () => undefined) : undefined;
    // a demo serve whose door was not read (GET /api/ack failed) says that, never the door's own words
    const instWhy = ex.writable ? '' : door ? seatWhy(ad, 'job exclusions', ctx.instance, instName) ?? ''
      : ex.demo ? `the demo door's instances were not read: ${ad.reason || 'the acknowledgement read did not answer'}`
      : ex.reason || 'exclusions are off on this server';
    const rootWhy = ex.writable ? '' : door ? seatWhy(ad, 'job exclusions') ?? '' : instWhy;
    // the page's sentences, each placed only where a control points at it: this instance's (the form is not offered),
    // and on a demo serve the one of the exclusions on every instance (their End)
    const exclOff = instWhy ? el('p', { class: 'meta' }, `Exclusions cannot be written here: ${instWhy}`) : undefined;
    const rootOff = door && rootWhy && rootWhy !== instWhy && ex_.some(r => r.level === 'root') ? el('p', { class: 'meta' }, `An exclusion on every instance is not ended here: ${rootWhy}`) : undefined;
    const endWhy = (r: Row) => r.level === 'root' ? rootWhy : instWhy;
    const noteOf = (r: Row) => r.level === 'root' && rootOff ? rootOff : exclOff;
    box.append(
      el('p', { class: 'meta' }, 'A job whose name or command is like a pattern (* any text, ? one character, any case) is left out of the job checks: its status, the Summary\'s Jobs cell, the overview\'s failed-job check and the job findings. The grids still list it and its runs.'),
      el('p', { class: 'meta' }, 'A pattern is stored, listed and exported as typed: write a job\'s words, never a person\'s data or a password. Adding, changing or ending one takes the admin role. A command pattern takes a job at the instance\'s next jobs read; under query_text none an admin can still test one against a command pgvigil does not store, by adding it and reading which jobs it took.'),
      grid(ex_, exclCols(endWhy, redraw, noteOf), 'No exclusion: every pg_cron and pgAgent job is checked.'),
      ...(rootOff ? [rootOff] : []),
      instWhy ? exclOff! : exclusionForm(ctx, redraw, rootWhy));
    }
    const log = rowsOf(st.log);
    if (log.length) box.append(el('h3', {}, 'Job actions (the audit, newest 200)'), grid(log, logCols));
  } catch (e) {
    box.append(errorBox(e));
  }
  return box;
}
