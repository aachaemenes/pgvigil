# The server log: events grouped, latency of the logged statements, checkpoints

Three views over what pgvigil's two log readers store (the `serverlog` collection on-prem, which reads the log
files through a read door; the `logs` collection on RDS and Aurora, which reads CloudWatch Logs). They follow
pgBadger's Events, General Activity, Histogram of query times, Temp Files and Checkpoints tabs.

## What the readers store

Every entry of the log is classified; an entry no rule takes is not stored. The kinds:

| Kind | From |
|---|---|
| `slow` | `duration: N ms statement: ...` (log_min_duration_statement) |
| `plan` | auto_explain's `duration: N ms plan:` |
| `lock_wait`, `deadlock`, `auth_fail` | log_lock_waits, the deadlock report, a failed login |
| `corruption` | the messages only a damaged page, file, TOAST value or commit log raises |
| the pganalyze classes | connection limits, timeouts, cancellations, autovacuum cancelled, wraparound, crashes, out of memory, archiving, standby conflicts, serialization failures, temporary files, frequent checkpoints |
| `error` | any other WARNING, ERROR, FATAL or PANIC entry: a syntax error, a constraint violation, a permission denied |
| `checkpoint` | log_checkpoints' `checkpoint starting:` and `checkpoint complete:` lines (`restartpoint` on a standby) |

Each event since migration 0079 carries its **level** (LOG, WARNING, ERROR, FATAL, PANIC) and its **message
shape**: the first line of the message with the cursor position the server appends (`at character 15`) dropped, a
double- or single-quoted run (from the first quote of the line to the last) turned into `"..."` / `'...'`, a tuple id
into `(...)`, and every token that holds a digit or an `@` (a number, an LSN, a path of OIDs, an IP address, a UUID,
an e-mail address, a `$` amount, a name such as `acct_7781`) into `...`. So `relation "a" does not exist` and
`relation "b" does not exist` are one message. Two quoted names on one line become one run (`column "x" of relation
"y" does not exist` reads `column "..." does not exist`). A quote left unclosed - the only one of its kind on its line,
as in a value the server cut short - masks the message from it to the end (`invalid input syntax for type integer:
"abc` reads `invalid input syntax for type integer: "...`). An apostrophe in a word counts as one (`don't` reads
`don'...`). From this version an event whose message held an unclosed quote is grouped under the masked shape; the
events of that message read before the upgrade keep their old shape, so such a group splits at the upgrade.

What the shape can still carry: the words of a free-text message (a `RAISE EXCEPTION` whose value has no digit and
no quote) and an unquoted name (`permission denied for function f`). With the instance's `query_text` policy:

| Policy | message shape | an `error` event's detail (its DETAIL, HINT, CONTEXT lines: `Key (email)=(...) already exists`) | statement |
|---|---|---|---|
| full | stored (passwords masked) | stored as the server wrote it | stored |
| normalized | the server's own sentence when it is one of the sentences on pgvigil's list: its numbers and the data directory's own paths as written, the server's own words as written when their closed list holds them, else the mark (`<process>`, `<signal>`, `<flag>`, `<lock mode>`, `<attribute>`) - a background worker's name is `<process>` -, a name, a lock's tag or any other path as its type's mark (`<database>`, `<role>`, `<relation>`, `<lock>`, `<path>`), and an error position (`at character N`) kept; every other message is stored as the mark `<not on the list of server messages>` | that sentence alone, none of its DETAIL, HINT or CONTEXT lines; not stored when the message is the mark | not stored |
| none | as under normalized | as under normalized | not stored |

Under normalized and none a log event keeps its kind, time, session, level and duration whatever its message, so
no event is dropped for its words alone; events alike in every stored column are one row (below). The mark `<not on the list of server messages>` is a stored message, never an empty
one: a row with no message is a slow statement or a plan, a row read before 0079, or a row stored under none by
an earlier version.

A listed sentence is kept only where the server could have written it: at a level its source writes it at, from a
process with no client session where only such a process writes it (the postmaster, the archiver, the checkpointer,
an autovacuum worker: no user, database or client in the line's prefix), and for a lock wait with the event's own pid
as its `process N`. An application's `RAISE` that copies such a sentence from a session is stored as the mark. The one
edge left: a sentence a session writes cannot be told from a `RAISE` at the same level by its words - `RAISE EXCEPTION
'deadlock detected'` is stored as that sentence (it holds no number), and a copy of another session sentence keeps the
numbers it typed. The no-session test reads the prefix's names, so under a `log_line_prefix` with none of `%u`, `%d`
and `%r` every event reads as one with no session and only the level is checked. A background worker that runs an
application's SQL (a pg_cron job, a logical replication apply worker running a trigger, an extension's worker) prints no
user and no database whatever the prefix - the server prints `%u` and `%d` only for a process with a client connection -
so its `RAISE` of a sentence only a process with no session writes is kept as that sentence at its level; what can
stand of it is the sentence's numbers alone, since the forms keep no other words.

The pages read a stored detail by the policy as it stands when they read it: a detail stored under full and read
while the instance stands under normalized or none shows at most what the capture would store there - the listed
sentence of its first line, or nothing, never its DETAIL, HINT or CONTEXT lines - for every server message kind (a
skipped vacuum, a connection limit, a wraparound warning, an autovacuum cancel, an archive failure, a damaged page, a
crash, a checkpoint line) and for a failed login under normalized; an `error` event's detail, and a failed login's
under none, show nothing. The export withholds the detail and the message under normalized and none.

A deadlock's detail is the one that keeps more than its first line: under normalized and none the `Process P waits for
... blocked by process Q.` lines, when each is the server's sentence whole and together they close a cycle, their numbers
as written and an advisory or user lock's fields as `<field>`, and the CONTEXT sentence's words, its tuple as `(?,?)` and
its relation as `<relation>`. No statement is stored beside them. A line of any other shape is not stored. One case the
shape cannot tell from the server's report: an application that raises `deadlock detected` with a DETAIL worded as a whole
report; the numbers it wrote in the wait lines are stored, and no word. The Deadlocks tab draws the graph from the
lines ([jobs](jobs-postgres.md)).

**No statement of the log under normalized.** A statement read from the server's log or from a live session is kept under
full alone. Under normalized a slow statement, an error, a deadlock, a pgaudit entry, an activity sample, a vacuum's session
and Performance Insights' digests store no SQL, and no plan is made from auto_explain's lines; the event, its time, its
session, its duration and its numbers stay. Such a text is as the application sent it, one the server refused too: in
`values ('O'Brien', 'Jane Roe')` nothing tells the literals from the statement around them. What was stored under full before
is not shown on a page, in an alert or by the MCP door while the instance stands under normalized, and the export withholds
it; it stays in the store until its retention ends, where a store report and the Grafana dashboards, which read the store
themselves, still find it. The statements of pg_stat_statements
(and pg_stat_monitor's that did not fail, pg_store_plans') are ones the server parsed: they keep their normalized form, on the pages that rank
statements.

Under full a statement a CONTEXT line quotes (`SQL statement "..."`) is read to its own end, over its lines; one whose end is
not found is not stored, nor are the CONTEXT lines after it. After a COPY line that quotes a row's data no CONTEXT line is
stored, and after a line of no known sentence none is read as a statement. dblink's sentence is stored without its
connection's name. A slow statement is its own lines alone: the bind parameters in its DETAIL are not stored.

The collector marks each event it stored by the listed sentences (`road_stored` on the stored event), so a page tells a
detail the capture kept from one stored under full. A marked detail shows as the capture kept it. An unmarked detail
(stored under full, or by a collector that wrote no mark) read under normalized or none is read with the writer its
row stored - its level, its process id and whether its prefix named a user, a database or a client - exactly as the
capture reads a line: a listed sentence shows only where that writer could have written it, so a session's own
`VACUUM (SKIP_LOCKED)` warning shows its sentence and a session's `RAISE LOG` of the archiver's sentence shows nothing.
A row with no level (stored before the level was stored) has no writer at hand: a sentence that only a process with no
client session writes (an autovacuum cancel, an archive failure, a checkpoint or restartpoint report, the postmaster's
crash lines) or whose number must be the writer's own process id shows nothing there, since an application's `RAISE`
in the same words cannot be told from it.

A line whose names or message hold a second `:[<pid>]:<LEVEL>:` is read at each of them that starts within 127 characters
of the names' start (the server cuts a typed user and database name to 63 bytes each, at most 63 characters even where
a byte that is no UTF-8 reaches pgvigil as the replacement character, so an anchor inside a name lies there; the server echoes a typed user name in its message, so one in a name can stand there too); it joins the entry
before it only as a continuation line (a DETAIL, a STATEMENT) of that entry's pid none of whose readings is a failed
login, its names are the first reading's, and a reading that is a failed login wins, so a name typed
to look like one cannot hide a failed login - the cost is that a statement quoting a failed login's log line in that
shape within those 127 characters is stored as a failed login (a false row on the alert side, never a lost one); one
quoted further on is not read as one. Otherwise the first reading stands where it is an event
pgvigil keeps (a slow statement whose text quotes a log line stays a slow statement), else the last.

On the server's own log files a line whose message holds the prefix's tail and then a failed login (a foreign
server's refused connection quoted in an error's DETAIL) stays that error's continuation only where the server's own
continuation always stands: right after an ERROR or a WARNING line, with the same pid, user and database, and the same
time text under `%m` or `%n` (the server formats one saved time a message; with `%t` and `%n` both in the prefix, the
`%n` text alone), or under `%t` the same second or the next (the server reads the clock again for each line). Otherwise the line is read as a failed login. What is left: a failed
login typed to read as a continuation, sent right after an error of a session with that pid, user, database and time
text, joins that error. One such entry a client can bring about before it signs in: a backend can write a WARNING under
its own pid before its startup packet names anyone (`pg_getnameinfo_all() failed`, BackendInitialize in postmaster.c
at 13 and tcop/backend_startup.c at 18; or an extension's ClientAuthentication_hook right before a failed login's
FATAL), its names the server's `[unknown]@[unknown]`. A user name typed to read first as `[unknown]@[unknown]` and a
continuation level, failing in the same time text, joins that WARNING, and that failed login is not stored. A
`log_connections` line (`connection received`) is a LOG and starts no entry.

On the server's own log files a line is read at a level its message holds only for a failed login, and only by the
user that failed login quotes (`for user "U"`, `role "U"`, a pg_hba message's `user "U"`): the server quotes the user as
typed and writes the same name at the user's place of the prefix. Where the prefix writes `%u` before `%d` and no field
a client types stands before the `%u`, the line is a failed login when that quoted user stands at the user's place and
reaches past the level the line first reads (a user name typed to hold a level; the names stored are that user and the
database written after it), or when it is the user the line first reads and the failed login's level starts within 63
bytes of the database's place (a database name typed to hold one; the names stay as first read, since the message does
not say where the database ends). The 63 is NAMEDATALEN - 1 with PostgreSQL's default NAMEDATALEN of 64, counted in
the server's bytes (a byte that reached pgvigil as the replacement character counts as one); a server built with
another NAMEDATALEN is not read: there a database name longer than 63 bytes typed to hold a level hides the failed
login after it. A line whose failed login quotes another user (a subscription's or a foreign server's refused
connection quoted in its error) stays the error it is. A prefix with `%a`, `%b`, `%i` or `%d` before its `%u` (a client
types those, so the place the line first gives the user can be moved), or one without `%u` or `%d`, keeps the older read:
a failed login whose level starts within 63 characters of the message's start, with its cost: a subscription's or a
foreign server's refused connection quoted that early in an error is stored as a failed login.

A limit, beside the replacement-character one in [audit.md](audit.md): a session that signed in can make one of its own
lines read as a failed login. The server writes a name raw inside its quotes, so `SET ROLE` to a role name crafted to
hold the session's own user, `@`, a level and a role message gives an error line whose message quotes a user that
stands at the line's user place; under `log_statement` a statement whose line comment holds a failed login's text and
ends in `"` does the same. It shows a failed login that did not happen and never hides one, and the one user it can
name begins with the session's own.

A `BACKTRACE` line (written when `backtrace_functions` names the failing function) and its frames belong to the error
before it: under every setting they are not stored, the error's DETAIL, HINT and CONTEXT stay as without them, and the
`STATEMENT` after them is the error's statement.

Under full an event is keyed by its first line's time text, level, pid and message, so a re-read drops it; two
identical lines of one process in the same time text (one millisecond with `%m`, one second with `%t`) are stored
as one event, a stated limit of the counts. Under normalized and none the key is made from what the row stores
alone - its kind, source, time, pid, level, duration and stored message, never the statement or the detail - so a
re-read drops it the same way; two events of one process with the same kind, time text, level, duration and stored
message are stored as one event (two messages the mark replaces are the same stored message), a wider limit than
full's.

Events read before 0079 have no level and no shape. The grouped view takes the level from the kind where the kind
is logged at one level only, and the shape from the stored detail where the detail is the server's own message
(`pgvigil.log_message_shape`, the same rule in SQL); a lock wait read before 0079 is shown as one group named by its
kind.

## Logs: grouped by message

The Logs tab of an instance has a **grouped by message** sub-tab: one row per kind, level and message shape, the
most frequent first (at most 500), with the times it was reported, first and last seen, and the databases and
users it came from. A count opens the raw events of its group below (the newest 200), each with its time, level,
pid, database, user, client, the message with its detail, and the statement. Above the grid: the events, the
groups, the most times one message was reported (pgBadger's key values) and the events per level; a **Level**
filter keeps one level.

Slow statements, plans, checkpoint lines and temporary files are left out of the groups: the Slow queries page,
the IO page and the list below carry them.

**Largest temporary files**: one row per temporary file the log recorded (`log_temp_files`: a file at or over the
setting is logged when it is deleted; -1 logs none), the largest first (at most 50), with its time, size,
database, user, client, pid, path and, under `query_text` full, the statement where the server wrote a STATEMENT line; above it the files,
the bytes and the largest over the window.

API: `GET /api/logs/groups?instance=<id>&from=&to=&[level=]` (groups, totals, levels, temp_files, temp_total) and
`GET /api/logs/groups/rows?<the same>&key=<group_key>` (events, meta).

## Slow queries: latency of the logged statements

The Slow queries tab of an instance carries **Latency of the logged statements**, at the page's threshold:

- per hour (in the display time zone: the browser's unless another is chosen in the range panel): the statements, min, max and mean, and **p90 / p95 / p99**, as a chart and
  a table. The percentiles are nearest-rank: the smallest logged duration with at least that share of the hour's
  statements at or under it.
- a **duration histogram** in pgBadger's buckets (0-1 ms, 1-5 ms, 5-10 ms, 10-25 ms, 25-50 ms, 50-100 ms,
  100-500 ms, 500 ms-1 s, 1-10 s, over 10 s): statements, their share and their total time.

Every figure is **of the statements the server logged**: a statement under `log_min_duration_statement` never
reaches the log, so a p99 here is the p99 of the logged statements, not of every statement the server ran. The
panel names the server's `log_min_duration_statement` as pgvigil last read it; a database or role setting
(`ALTER DATABASE ... SET`, `ALTER ROLE ... SET`) can differ from it.

API: `GET /api/slow/percentiles?instance=<id>&from=&to=&[min=<ms>]&[tz=<IANA>]` (hours, histogram, meta).

## IO: checkpoints

The Checkpoints section of an instance's IO tab:

- **the counters**, summed over the window: timed and requested checkpoints, the write and sync time and the
  buffers written; before PostgreSQL 17 from `pg_stat_bgwriter`, from 17 from `pg_stat_checkpointer` (the `dbstats`
  collection reads the view the version has). Charts per interval: timed and requested, write and sync time,
  buffers per second. The counters count a checkpoint that WAL volume forced as requested.
- **from the server log** (`log_checkpoints`, on by default from PostgreSQL 15): the **causes**, counted from the
  start lines: `time`, `wal` (max_wal_size reached; `xlog` in old releases), `requested` (a CHECKPOINT command,
  immediate or fast, force: a base backup, CREATE DATABASE), `shutdown`, `end of recovery`; and **one row per
  completed checkpoint** (the newest 200): when it started and completed, its flags and cause, the buffers written
  and their share of shared_buffers, the WAL files added, removed and recycled, the write, sync and total seconds,
  and the distance and estimate. A start line the readers did not read shows as `start not read`.
  The parser pairs a complete line with its start in log order when it reads both in one pass (it stores the start
  as a `STARTED:` line under the complete line), which is exact even with a whole-seconds prefix (`%t`, the RDS
  default) where one checkpoint's completion and the next one's start share a second. Only a pair split across two
  reads is paired by time, and with a whole-seconds prefix two back-to-back checkpoints split that way can pair wrong.

Many `wal` checkpoints mean max_wal_size is small for the write rate; a long sync time points at the storage.
With `log_checkpoints` off the section says so and the counters still count.

## Proof

`scripts/proof-log-groups.sh`: a PostgreSQL 18 throwaway cluster with a known workload (three missing tables, two
duplicate keys, a division by zero, two ROLLBACKs outside a transaction, a statement timeout, a login as a missing
role, a spilling sort, pg_sleep of known lengths), grouped to the expected counts; the Go and SQL shape rules
compared on every stored message; the largest temp file against the raw log; the hourly percentiles and the
histogram against a hand computation; a forced checkpoint counted as requested on PostgreSQL 18 and 13; and 0079
migrated on PostgreSQL 13.
