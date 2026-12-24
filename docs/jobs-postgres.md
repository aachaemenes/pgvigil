# PostgreSQL: job actions, Running now, job exclusions and deadlocks

The PostgreSQL side of four things DBA Dash has for SQL Server Agent and SQL Server deadlocks: stopping, starting, enabling and disabling a job,
the jobs running now, leaving jobs out of the job checks, and a Deadlocks page. The Jobs page itself (the grid, the history,
the versions with their scripts and diffs, the thresholds) is [jobs](jobs.md).

## Stop, Run now, Enable and Disable

| Action | Scheduler | What is sent | Through |
| --- | --- | --- | --- |
| `job_stop` | pg_cron | `SELECT pg_cancel_backend(<the run's job_pid>)` | the actions login |
| `job_stop` | pgAgent | `SELECT pg_cancel_backend(<the pid of the session running the current step>)` | the actions login |
| `job_start` | pgAgent | `UPDATE pgagent.pga_job SET jobnextrun = now() WHERE jobid = <id>` (what pgAdmin's Run now does) | the actions login |
| `job_enable` / `job_disable` | pgAgent | `UPDATE pgagent.pga_job SET jobenabled = true / false WHERE jobid = <id>` | the actions login |
| `job_enable` / `job_disable` | pg_cron 1.4.0 and later | `SELECT cron.alter_job(job_id := <id>, active := true / false)` | the actions login, on a job it owns |

pg_cron has no run-now call: a pg_cron job runs at its schedule only, and its row says so.

**Off by default.** Both ride the actions door of [running queries](running-queries.md): an instance needs its `actions_dsn`
(the login `pgvigil_actions`, `pg_signal_backend` and nothing else) and, for the job actions, an `actions:` list that names
them. Cancel and terminate need no list; the job actions do:

```yaml
instances:
  - name: app1
    dsn: env:APP1_DSN
    actions_dsn: env:APP1_ACTIONS_DSN
    actions: [job_stop, job_start, job_enable, job_disable]   # any of them; nothing else is taken on a PostgreSQL instance
```

Run now also needs the actions login to set that one column, and no more:

```sql
GRANT USAGE ON SCHEMA pgagent TO pgvigil_actions;
GRANT SELECT (jobid, jobenabled, jobagentid), UPDATE (jobnextrun) ON pgagent.pga_job TO pgvigil_actions;
```

Enable and Disable on a pgAgent job need one column of their own, `jobenabled`, and an enable reads the job's schedules and calls pgAgent's schedule functions: pgAgent's own
trigger on `pga_job` (`pga_job_trigger`, BEFORE UPDATE, not SECURITY DEFINER) computes the next run from `pga_schedule`
through `pga_next_schedule`, which reads `pga_exception`, as the login that sends the update:

```sql
GRANT USAGE ON SCHEMA pgagent TO pgvigil_actions;
GRANT SELECT (jobid, jobenabled), UPDATE (jobenabled) ON pgagent.pga_job TO pgvigil_actions;
GRANT SELECT ON pgagent.pga_schedule, pgagent.pga_exception TO pgvigil_actions;   -- for job_enable
-- only where the database's default privileges revoke EXECUTE on functions from PUBLIC (pgAgent's own script grants
-- none): the schedule functions the trigger calls
-- GRANT EXECUTE ON FUNCTION pgagent.pga_next_schedule(...), pgagent.pga_is_leap_year(...) TO pgvigil_actions;
```

On pg_cron, `cron.alter_job` (pg_cron 1.4.0 and later) changes a job only for the job's owner or a superuser (its own
check adds `username = <the caller>` for anyone else: "Job N does not exist or you don't own it"), and pg_cron 1.4.0
revokes it from public. pgvigil's actions login is never a superuser, so Enable and Disable reach only the pg_cron jobs
that the actions login owns (`cron.job.username`); on any other the button is off with that reason. Such a job is one
scheduled as the actions login, for example by `cron.schedule` run as it. The grants:

```sql
GRANT USAGE ON SCHEMA cron TO pgvigil_actions;
GRANT EXECUTE ON FUNCTION cron.alter_job(bigint, text, text, text, text, boolean) TO pgvigil_actions;
```

**What is checked before anything is sent**, through the instance's monitoring login, as the cancel button's checks are:

- **Stop on pg_cron:** the run is still running in `cron.job_run_details`, its `job_pid` is the one the row showed, that
  pid's backend started before the run did (a later backend that reused the pid is refused), it is a client backend with
  `application_name` `pg_cron`, the run's user and database, and no superuser (`pg_signal_backend` cannot reach one). A job
  run by a superuser cannot be stopped from here: run it as a login of its own. `cron.use_background_workers = on` is not
  supported by this action (the run's backend is then a background worker).
- **Stop on pgAgent:** pgAgent keeps no pid for a run. The run is still running in `pga_joblog`, its running step is a SQL
  step on this server (a batch step runs in the pgAgent host's shell; a step with its own connection string may run on
  another server: both refused), and exactly one active session of the step's database runs the step's code and started
  it no earlier than the step (none or several = refused: stop it from Running queries). Stopping a step fails that step;
  the job then goes on or fails by the step's "on error".
- **Run now:** the job exists under the name shown, is enabled, is not running (`jobagentid` empty), and a pgAgent that may
  take it is connected (`pga_jobagent`, and its host where the job names one).
- **Enable and Disable on pgAgent:** both logins in the same database, the grants above (an enable's two tables too), the
  job under the name shown and not already in the state asked; the update changes the row only while it still holds the
  other state.
- **Enable and Disable on pg_cron:** pg_cron 1.4.0 or later, the actions login in pg_cron's database with the grants above,
  the job read through the actions login (pg_cron shows a login its own jobs) and owned by it, under the name shown and
  not already in the state asked; `cron.job.active` is read back after the call.
- Disabling a job stops its scheduler from starting it; a run going on at that moment goes on (Stop ends it).
- Both logins reach the same server (`pg_postmaster_start_time()`), the actions login is no superuser.

**The dialog** shows the run or the job, asks for a reason (5 to 500 characters) and the job's name typed to confirm. An
attempt that reaches the instance's checks - past the UI login, the `X-Pgvigil` header, a well-formed body without a NUL
character, a PostgreSQL instance and a reachable audit login that may write it - writes one row in `pgvigil.actions_log`
(done, refused or failed), with the UI user, the client address, the reason, the job (`target`, and `target_id` =
`<scheduler>:<job id>`, with ` run <run id>` for a stop), the pid and the statement sent or that would have been; the
others are answered with their reason and write nothing. The instance's Jobs page lists the newest 200 under "Job
actions". Run now, Enable and Disable also refuse a standby (its job tables are the primary's copy) and an `actions_dsn`
that connects to another database than the instance's (they write in that database).

## Running now

Under the jobs grid: every pg_cron and pgAgent run that the newest read of its job still saw running (a run that ended
since is gone at the next read, within a minute):

| Column | What it shows |
| --- | --- |
| started, running for | the run's start, and the time since |
| average | the job's average over its successful runs of the last 30 days, and how many |
| estimated end | the start plus that average; amber with "passed" when the run is over twice the average and 10 s more, with 3 runs or more behind it (the job report's rule) |
| current step | pgAgent: the step running now and since when |
| pid, db, run as | the run's backend (pg_cron's `job_pid`), database and user |
| checks | `left out` when an exclusion takes the job |
| action | Stop |

The Jobs grid gains two columns on PostgreSQL: the pg_cron schedule in words ("every 5 minutes", "at 04:10 every day",
"at minute 0 of hours 8 to 18 on Monday to Friday"; an expression it does not read is shown as it is) and the job's
actions: Run now on a pgAgent job, and Disable on an enabled job or Enable on a disabled one (a pg_cron job's only where
the actions login owns it - the actions login being the user its `actions_dsn` names; a role it sets through options
is not followed). The grants above and pg_cron's version (1.4.0 or later) are checked when the button is clicked, as
Run now's grant is: a button on an instance that lacks them is refused at the click with the GRANT to run, and nothing
is sent. A disabled job, or one dropped since, says so in its own row. The grid shows a change after the next jobs read.

## pgAgent's step log

The collection `job_steps` (every minute, where pgAgent is installed) reads `pgagent.pga_jobsteplog` - one row per step per
run, its outcome (`succeeded`, `failed`, `ignored` = a failure the step's "on error = ignore" passed over, `aborted`,
`running`), its result, its duration and its output (the first 4,000 characters, passwords masked as a job's text is) - into
`pgvigil.job_step_runs`. On the Jobs page, "pgAgent steps" opens each pgAgent job's steps over the page's range: runs,
succeeded, failed, ignored, aborted, the average and longest duration, the last outcome; and the step runs themselves.
A pgAgent job's failed steps now count in its status: the step thresholds of [jobs](jobs.md) (failed steps in 24 hours and
in 7 days) apply to pgAgent as they do to SQL Server Agent. pgAgent runs a job's steps in the order of their names.

## Leaving jobs out of the checks

DBA Dash's job exclusions: a pattern on a job's name (a pg_cron job without a name: its id) or its command, `*` for any
text and `?` for one character, any case (`tmp_*`, `*VACUUM*`), for every instance or for this one. A command pattern takes
pg_cron jobs only: a pgAgent job has no command of its own (its steps' code is not matched). A job it takes is left out of:

- its status against the thresholds (`job_status`: status `excluded`, the reason names the pattern);
- the job report's checks (`job_report_checks`: the Summary's Agent Jobs column and the job findings);
- the overview's job check (the job's status from `job_status_view`: an excluded job is never critical or warning there).

The fleet Jobs page's 7-day columns (succeeded in 24 hours and 7 days, the longest and the average run) read the jobs' hourly statistics (`job_stats_hourly`, migration 0139; the SQL Server page's section on the fleet Jobs page says how they are counted): a pg_cron or pgAgent run counts in the UTC hour it started, once it has ended, as its job's step 0. pgAgent's step rows (`job_step_runs`) are not rolled up into the hours.

The grids still list the job and its runs, marked. The exclusions are written from the Jobs page (Leave out of the checks;
End) through `pgvigil.import_job_exclusion`, by the UI login and the actions door's audit login, as acknowledgements are; a
pattern of wildcards alone and a second copy of a live one are refused. A row is never changed in place: End closes it
with who and when, and Change (its field, pattern and note) is one replace - in one transaction the row is ended and
names its successor, a new row on its level and instance; a row already ended and a pattern already in force are
refused, and Change is offered only where End is (`pgvigil.job_exclusions` is its own history). PostgreSQL jobs only:
SQL Server Agent's findings do not read them.

A pattern is text an administrator types, and it is stored, listed and exported as typed (its surrounding white space
trimmed): it names a job's words, never a person's data or a password. Adding, changing or ending one takes the admin
role (docs/roles.md). A command pattern is matched by the collector at each jobs read, against the command as read
after the password mask (so a pattern never
takes a password the mask cuts, and its result says only what the masked command shows) and before the instance's
`query_text` setting cuts the command (docs/jobs.md). The ids of the exclusions that took each job's and each run's
command are stored with them (`jobs.command_exclusions`, `job_runs.command_exclusions`, migration 0741), and the checks
read that stored result; a result that names a changed row is read by the live end of its chain. So a command exclusion
added or changed takes a job, or gives it back, at the instance's next jobs read (every minute by default); an ended
one gives its jobs back at once (the checks read live exclusions only); a name pattern is read when the checks are, at
once. Where no result is stored - a job stored before 0741 until its next
read, a collector not yet upgraded, a command over 16,384 characters (the most the match reads) - the checks match the
stored command as before 0741: under `normalized` that is the command's shape (white space folded, literals, numbers
and comments gone), which can answer otherwise than the command as read, and under `none` no command, so no command
pattern takes the job. A read whose list of exclusions could not be read keeps each job's last result, said in the
collector's log; a job that read returns for the first time has no last result, so the checks match its stored
command as above (under `none`, no command pattern takes it). A jobs read imported after a newer one changes no stored
result. A named limit: under `none` an admin can still test a pattern against a command pgvigil does not
store, by adding an exclusion, waiting one read and reading which jobs it took.

Each exclusion's row on an instance's Jobs page says where it stands there (`on this instance`): a command pattern
`applied by the read of <time> UTC` when the instance's last jobs read that matched commands matched against it,
`waiting for the next read` when it did not - an exclusion added or changed since, and also one added after that read
fetched its list, until its end (the read fetches the list after its jobs query and is stamped with its start, so one
added during the jobs query is applied by that read and reads `applied by the read of` a time before it was added); a
changed exclusion is read by its own row, so it waits
for a read of its own even where the row it replaced was applied - and `no result on this instance` while no read of
this release has matched there (an older collector, or no read since the upgrade), when the checks match the stored
command. A read whose list of exclusions could not be read changes nothing there. A name pattern reads `matched as the
page reads`: it is matched when the checks are read. The state is kept per instance in `pgvigil.job_exclusions_read`
(migration 0741), the list of exclusions and the time of the last read that matched.

## Deadlocks

The instance's Deadlocks tab, from the deadlocks the log reader stores (`log_events`, kind `deadlock`: the server log's
`ERROR: deadlock detected` with its DETAIL lines, read by the `serverlog` or CloudWatch reader, [logs](logs.md)).
PostgreSQL writes, for each process of the cycle, `Process P waits for <mode> on <lock>; blocked by process Q.` and then
`Process P: <statement>`, in the cycle's order, the first being the process that found the deadlock and was cancelled.

| Part | What it shows |
| --- | --- |
| tiles | the deadlocks in the log in the range, pg_stat_database's deadlock counter over the same range (its rise between the range's own samples; more there than in the log: the reader is not reading this server's log, or entries were cut), the groups, the last |
| chart | every deadlock of the range per 5 minutes (per hour over a day or more) |
| by database, user, application, relation | a ring and a grid each; a deadlock counts once in each value its processes had |
| groups | one row per set of statement shapes (literals and numbers as `?`), relations and lock modes: its count, first, last, the latest's graph |
| deadlocks | the newest 500: the victim's pid, user, application and statement, the relations, the locks (with more than 500 in the range, the groups and the breakdowns read these 500, and the page says so) |
| the graph | the SQL Server page's drawing: each process a box with its statement's first line, the victim boxed VICTIM, each lock between them with who holds it and who waits for it; then the participants and the locks as grids |

What the log does not carry, and what pgvigil does instead:

- **The holder's mode.** A transaction lock's holder holds ExclusiveLock on its own transaction; any other lock's holder
  is shown as "a conflicting mode".
- **The relation.** Named from a lock on a relation, a page or a tuple (its OID, resolved through the tables collection),
  else from the victim's CONTEXT line (`while updating tuple (0,2) in relation "t"`), else from the statement's target
  (`UPDATE`, `DELETE FROM`, `INSERT INTO`, `SELECT ... FROM`, `LOCK`), marked "from the statement".
- **The application, and the other processes' user.** Not in the log prefixes the readers take. They come from the
  activity samples: the pid seen from 90 seconds before the deadlock to 5 seconds after; "not sampled" otherwise (a deadlock between short
  transactions is often not sampled: the activity collection reads once a minute). The victim's user and database are
  the log line's own.
- **The query-text policy.** The graph is drawn under every setting. Under `normalized` and `none` pgvigil keeps the
  `waits for` lines where each is the server's sentence whole and together they close a cycle, with the numbers the server computes (process ids, transaction
  ids, OIDs, pages and tuples) and the lock mode; an advisory or user lock's fields are the application's own numbers
  and are stored as `<field>`, so two such locks are told apart by their holders, not by their keys. The CONTEXT line's
  relation is stored as `<relation>` and named by the page from the lock or the statement instead. No statement
  is stored under either: a deadlock's statements come from the server's log ([logs](logs.md)). A deadlock stored by an
  earlier version under `normalized` shows its graph alone: its numbers are `?` and its processes are named by their place
  in the cycle (`process #1`, the victim the first); under `none` it has no detail and is not drawn.
- **A function's inner statement.** A deadlock inside a PL/pgSQL function shows the function call in DETAIL; the inner
  statement that took the lock is in the event's statement (the CONTEXT line's `SQL statement "..."`).

## Storage and retention

| Table | Rows | Kept |
| --- | --- | --- |
| `pgvigil.job_step_runs` | one per pgAgent step run | as `job_runs`: `pgvigil.purge()` deletes by start time |
| `pgvigil.job_exclusions` | one per exclusion, ended rows kept | with its instance |
| `pgvigil.actions_log` | one per job action attempt | as the actions door's audit |

Migration `0102_pg_jobs_deadlocks.sql`. It replaces `job_status` (0094's, the same signature: the exclusions, and
pgAgent's step failures in its step counts), and `job_report_checks` and `job_failures` (the exclusions).

## API

| Route | What |
| --- | --- |
| `GET /api/jobs/running?instance=N` | Running now, which job actions are on (and why not), the job actions' audit; `actions_login` where Enable or Disable is on |
| `POST /api/jobs/actions/stop` | `{instance_id, scheduler, job_id, job_name, run_id, job_pid, reason, confirm}` |
| `POST /api/jobs/actions/start` | `{instance_id, scheduler: "pgagent", job_id, job_name, reason, confirm}` |
| `POST /api/jobs/actions/enable`, `/disable` | `{instance_id, scheduler, job_id, job_name, reason, confirm}` (pgAgent, or pg_cron 1.4.0+ on the actions login's own job) |
| `GET /api/jobs/steps?instance=N&job=J[&run=R]` | pgAgent's step stats over the range and the step runs |
| `GET /api/jobs/exclusions?instance=N`, `POST` | the live exclusions; `{op: add, level, instance_id, match_on, pattern, note}` or `{op: end, exclusion_id}` |
| `GET /api/pg/deadlocks?instance=N` | the deadlocks, groups, breakdowns, trend and counter of the range |

The POST routes need the UI login and the `X-Pgvigil` header; a refused attempt is 409 with its reason, a failed one 502,
a body with a NUL or a SQL Server instance 400, an audit login that cannot write 503.

## Proof

`scripts/proof-pg-jobs-deadlocks.sh` runs on PostgreSQL 13, 16 and 18 (PGDG's pg_cron and pgAgent in the official images):
a pg_cron job stopped from its Running now row and audited, the refusals (no header, a wrong confirmation, another pid, an
instance whose `actions:` list does not name it); Running now's estimate from crafted runs; a pgAgent job run now and
stopped in its step with the step log stored; exclusions; a deadlock found once with both participants, its locks and its
relation, and drawn; a job changed twice and its script diff; both pages in a headless Chromium.

## Not proven

- `cron.use_background_workers = on` (the action refuses it), pg_cron on a node other than the monitored one
  (`cron.job.nodename`), RDS and Aurora (pg_cron there; pgAgent is not offered).
- A pgAgent step's session is found by its code (proven with a code longer than `track_activity_query_size`, matched by the
  text's start, beside another active session); a step whose code another session of its database runs at that moment
  too is refused, never guessed.
- The CloudWatch reader's deadlock events on the page (the same events as the `serverlog` reader's; read through the
  same parser).
