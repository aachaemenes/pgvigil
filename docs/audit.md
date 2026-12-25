# Audit monitoring (pgaudit)

pgvigil does not audit a server. [pgaudit](https://www.pgaudit.org) does: it writes one `AUDIT:` line to the server
log for every statement or object it is told to audit. pgvigil reads two things about it every minute, with the
`pgaudit` collection:

- **Is the audit on, and what does it cover?** The settings, from the catalog.
- **What did it record?** The `AUDIT:` lines, from the server log, through the same doors the log readers use.

The Audit tab of an instance (under Configuration) shows both. SQL Server's audit is its own page:
[SQL Server Audit](sqlserver-audit.md).

## What is read

**Settings** (any login can read these; `pg_monitor` adds the preload list and the log's directory):

- whether the library is loaded. pgaudit loads through `shared_preload_libraries` or not at all, so its own settings
  exist in a backend only when it is;
- every `pgaudit.*` setting of `pg_settings` with its source (`pgaudit.log`, `log_catalog`, `log_client`, `log_level`,
  `log_parameter`, `log_relation`, `log_rows`, `log_statement`, `log_statement_once`, `role`, as the server's
  version of pgaudit has them);
- every `ALTER DATABASE ... SET pgaudit.*`, `ALTER ROLE ... SET pgaudit.*` and `ALTER ROLE ... IN DATABASE ... SET`
  from `pg_db_role_setting`: a role's or a database's value replaces the server's for its sessions, so "the server
  logs nothing" and "nothing is logged" are different statements;
- where the server log goes (`log_destination`, `logging_collector`, `log_directory`, `log_filename`; on RDS and
  Aurora the CloudWatch log group of the instance's `aws:` block).

Whether the `pgaudit` extension is created in each database comes from the `extensions` collection (hourly), not
from a connection per database every minute. It matters for DDL: without `CREATE EXTENSION pgaudit` a database's DDL
entries carry no object type and no object name (the event triggers that supply them come with the extension).

**Entries**, only on a server that has pgaudit loaded:

- on-prem, the stderr log files, listed with `pg_ls_logdir()` and read through the read door the client's DBA opens
  for the monitoring login (`pgvigil_read_log`, or the wide grant on `pg_read_binary_file`): the same door as the
  [server log reader](logs.md), nothing more to grant;
- on RDS and Aurora, the instance's PostgreSQL log group in CloudWatch Logs (`aws:` block), as the `logs`
  collection reads it.

The collection reads the log on a pass of its own, from a cursor of its own. A server without pgaudit costs one
catalog read a minute and no log read. The entries are read at whatever level `pgaudit.log_level` writes them, and
the log readers never keep one as a log event, so its statement is not stored by that road either.

`csvlog` and `jsonlog` files are not read (stderr only, as the log readers). On Azure, Cloud SQL and AlloyDB the
settings are read and the entries are not (not proven: no such server in the proofs).

## What is kept

| entries | kept as | columns |
| --- | --- | --- |
| `ROLE`, `DDL` | a row per entry (`pgvigil.pgaudit_events`) | when, who, database, client, command, object type and name, the role named, SESSION or OBJECT |
| `SET` / `RESET` of a setting that matters to an audit | a row per entry, class `MISC_SET` | the same; the object is the setting's name |
| `READ`, `WRITE`, `FUNCTION`, `MISC` | a count (`pgvigil.pgaudit_counts`) | per hour (UTC), role, database, class, command, object |
| every other `SET` / `RESET` | a count, class `MISC_SET` | per hour, role, database and setting name |
| failed sign-ins | the log readers' `auth_fail` events (`pgvigil.log_events`) | when, who, database, client, the server's message |

Failed sign-ins are the server's own messages, not pgaudit's: they are there with or without pgaudit, wherever the
`serverlog` or `logs` collection reads the log. A failed sign-in is a FATAL line that refuses a session for who is
signing in: a failed authentication of any method (a wrong password, a failed LDAP bind, a failed client certificate
check all end in `... authentication failed for user ...`), no `pg_hba.conf` entry, a `pg_hba.conf` reject of an
ordinary or a replication connection, a role that does not exist and a role that is not permitted to log in. A role
over its own connection limit is refused for the server's capacity: it is a connection limit event on the Logs page,
not a failed sign-in.

Under the instance's `query_text` policy `normalized` or `none`, a failed sign-in's user is stored as written only
when the instance holds a role of that name, and its database only when the instance holds a database of that name
(as the roles and databases collections last read them, the case as written); any other name is stored as `<role>`
or `<database>` - a name typed at a sign-in can be a person's own text, a password typed into the user field among
them. Every failed sign-in is still counted: the Audit tab lists `<role>` in place of an unheld name, the report's
failed logins put every unheld name in one row, the failed sign-ins rule counts them all, and an `object_like` rule
matches held roles only (a pattern such as `%role%` never takes the stored `<role>`). Under `full` the typed name is stored as before; set `full` on an instance to chase a name
nobody holds. The Audit tab, the report's failed logins and the Logs page apply the same rule when they read, by the
instance's policy at that moment, so a name stored while the instance was under `full` shows as `<role>` or
`<database>` there once the instance is under `normalized` or `none`: typed names show only while the instance is
under `full`.

The failed sign-ins rule's finding writes its five newest sign-ins as `<time> UTC <role>@<database> from <client>`
under every setting and keeps the names apart; the Audit tab's findings, the Findings page (and the AI door, which
reads it), the finding's own page under Alerts and every alert channel put the names back by the same rule and the instance's policy at that moment - as
typed under `full`, a held name or its mark otherwise. A reader that does not apply the rule shows the marks; a
custom report on the repository is the one reader that shows the names as they were stored (docs/customreports.md). A
daily digest puts the names back in the same way, from the lines the alert held: a held alert keeps the detail with
the marks, as the finding stores it, and the names of its lines apart beside it, as the log stored them - so a digest
sent after the rule's window has passed shows the held lines' names by the instance's policy when it is sent (typed
under `full`, a held name or its mark otherwise). Only a sent message carries typed names; the send log stores no
detail (a failed send's error text is the destination's answer, which for four destinations is not proven never to
quote the message: see the alerts page). A failed sign-ins alert held before this version kept its lines with the names as the log
stored them; the upgrade replaces each such held detail with the marks alone and keeps none of its lines, since a
typed name can make up a line of its own - so those few held alerts show the marks under every setting, `full`
included. The upgrade knows such a held alert by its own value ('failed sign-ins: n'), so a rule whose kind was
changed in SQL since does not hide it. Their first and last times and their count are kept: the digest and the Alerts page's held list still show
when they were held.

**A name holding `@` or `:`.** A log line prefix of `%u@%d` cannot say by its bytes where the user ends when a role or
a database holds `@` (a directory login named by an e-mail address, for one). pgvigil tries the split at each `@` and
takes the one whose role and database the instance holds, else the one whose role it holds, else whose database,
else the first `@`; this holds for every kind of log event, a slow statement's user too. Under `normalized` and `none`
a name is kept only when the chosen split holds it and no other split holds a different name in its place, so two
splits that both read as held (a role `a@b` on a database `c` and a role `a` on a database `b@c`) store `<role>` and
`<database>`. A name may hold `:`; the prefix ends at the first `:[<pid>]:<LEVEL>:`. The first, not the last: a
message or a statement that quotes a log line is commoner than a name that holds a whole `:[<pid>]:<LEVEL>:`, and the
last one would take the line's process and level from inside the message. A line whose message also holds such a text
cannot be told apart from a name holding one: under `normalized` and `none` its user and database are stored as
`<role>` and `<database>` (an empty one stays empty: a background process names no one); under `full`, the names as
read at the first one. When the server's own log files are read, pgvigil knows where its `log_line_prefix` puts each
name, so a name is read whole whatever it holds, a whole `:[<pid>]:<LEVEL>:` included. A prefix that separates the user
and the database by something other than `@` (`user=%u,db=%d`) gives the split as the server wrote it, and so does a
padded `%u` before `@%d` (`%-25u@%d`) where its padding shows on its own side, right at the width (the server pads
in bytes, and so does the cut; a name as long as the width or longer holds no padding, so a space in it is its own;
past the width the split is taken only where a byte the server padded as one reached pgvigil as the replacement
character U+FFFD - a limit: a name typed with a real U+FFFD can fake that, giving a wrong split under `full` for a
crafted failed login, and under `normalized` only for a held role whose name holds U+FFFD); a
message that holds the prefix's own text after the database followed by a level (` FATAL:  ` under `%m [%p] %q%u@%d `)
within its first 63 characters - the most a name cut there can leave - is in doubt as above. It is read at that level
when it is a failed login whose quoted user stands at the line's user place, so a user or a database name typed to
hold a level does not hide it; [logs.md](logs.md) says which prefixes are read so, the 63-byte bound and a session's
self-made false failed login, a limit beside this one.
pgaudit's own rows keep the split at the first `@`, and are never read at a level their message holds: a pgaudit row is
written only by a session that signed in, so a statement quoting a failed login stays the audited statement it is.

**SET.** pgaudit writes a `SET` or a `RESET` with the class `MISC` in the log line, whichever of `misc` and `misc_set`
in `pgaudit.log` turned it on. pgvigil files both commands under `MISC_SET`, the `pgaudit.log` class that logs them.
Most of them are routine: an application's `SET search_path`, a pooler's `SET application_name`, and pgvigil's own
four session settings on every connection it makes. So a `SET` is a row only when it changes who the session is,
what is audited or logged, or what the server enforces:

- `pgaudit.*` (the audit itself);
- `session_authorization` to a named role (a superuser acting as another role; `DEFAULT` and `RESET` give the
  session's own role back and are counted);
- every `log_*` setting (what reaches the log);
- `row_security`, `session_replication_role`, `allow_system_table_mods` (what the server enforces).

A setting's name is read case-blind, with or without quotes, as the server reads it.

Every other `SET` is counted by its setting's name. `SET ROLE` is counted too, with the role taken in the count's
object (`role = admin`): an application that takes a role per request does it thousands of times an hour.
A `SET` whose statement pgaudit did not write (`pgaudit.log_statement = off`) has no setting name and is counted.

**The object of a row.** pgaudit names the object of a `SELECT`, of DML and of most DDL. For the entries where it
names none, pgvigil reads the names from the statement before the statement is dropped:

- `CREATE` / `ALTER` / `DROP ROLE` (`USER`, `GROUP`): the role;
- `GRANT` / `REVOKE`: the object after `ON` (or the roles granted, for a membership) and, in "role named", the
  grantees;
- `SET` / `RESET`: the setting's name, never its value; `SET SESSION AUTHORIZATION` also gives the role taken.

These are identifiers. A literal is never read into them.

pgaudit 18 writes each statement's own text. Earlier releases write the whole text of a multi-statement string on
every entry of it (`SET a = 1; SET b = 2` sent as one query gives two entries with that text). There pgvigil reads
the statement that matches the entry's command (the `GRANT` of a `GRANT` entry, never the `CREATE TABLE` before it);
where several match and differ, the entry gets no object from the text. A string that holds a `SET` of one of the
settings listed under SET above keeps each of its `SET` entries as a row under that setting: reported once per `SET`
in the string, never missed.

**The object of a count.** A session entry of a `SELECT` or of DML names its relation only with
`pgaudit.log_relation = on`; object auditing (`pgaudit.role`) always names it. Without either the counts are per
role, database and command.

**Counted once.** Like the log readers, each run reads a few minutes of overlap behind its cursor again. A row is
dropped on the second read by its key. A count has no key, so the collector counts per second and per log file, and
the repository adds only what a second gained since it was last counted (`pgvigil.pgaudit_count_secs`, kept 30
minutes behind the cursor).

## Statement text is opt-in

An audited statement can carry data: a literal in a `WHERE` clause, a value in an `INSERT`, a bound parameter. By
default pgvigil stores none of it: no statement, no parameters, for any class.

```yaml
instances:
  - name: billing-primary
    dsn: env:BILLING_DSN
    audit_text: true      # keep the statement text of the entries stored as rows
```

With `audit_text: true` the rows keep their statement, and their parameters where `pgaudit.log_parameter`
writes them (the parameters: not proven, the proof reads its log with `pgaudit.log_parameter` off). Three limits stay:

- a counted entry never keeps text, with or without the switch;
- the instance's `query_text` policy still applies, as to every other statement of the server's log: under `normalized`
  and `none` neither the statement nor its parameters are kept ([logs](logs.md));
- a password in the text is masked (pgaudit redacts `CREATE` / `ALTER ROLE ... PASSWORD` itself; pgvigil masks what
  is left, as in every statement it stores).

Switching it off again stops new text; the rows already stored keep theirs until they age out.

## The status cell and the findings

| cell | means |
| --- | --- |
| `off` - not loaded | pgaudit is not in `shared_preload_libraries` and nothing sets a `pgaudit.*` value |
| `ok` - the classes | loaded and logging: the server's `pgaudit.log`, the role of object auditing, and how many database- and role-level settings log something |
| `warning` - loaded, logging nothing | loaded, and `pgaudit.log` names no class at the server, on any database or on any role, and `pgaudit.role` names no role |
| `warning` - set, not loaded | something sets a `pgaudit.*` value and the library is not loaded: nothing is audited |

Findings (they reach the Findings tab and the alert channels like any other):

- **pgaudit preloaded, logging nothing** (warning);
- **pgaudit settings without pgaudit** (warning): a value set at the server, on a database or on a role, the
  library not loaded;
- **log_parameter on: statement parameters reach the log** (warning), at the server, on a database or on a role:
  every bound value of an audited statement is written in clear to the log and to every place the log is shipped;
- **pgaudit extension not created in ...** (info): DDL is audited and these databases' entries carry no object;
- **pgaudit.log_statement off** (info): the entries carry no statement, so no role, grantee or setting is named and
  the rules that need a name cannot fire. Neither this finding nor the one above is raised by the proof.

## Alert rules

A rule counts entries of one kind inside a window and fires at a count. A firing rule is a finding of the instance
(`audit rule: <name>`), so the alert channels, repeats, silences and acknowledgements of [Alerts](alerts.md) apply.

| rule | counts | fires at | default |
| --- | --- | --- | --- |
| role or privilege change | `ROLE` entries | 1 in 24 hours | on, warning |
| audit setting changed by a session | `SET` / `RESET` of `pgaudit.%` | 1 in 24 hours | on, warning |
| session authorization changed | `SET SESSION AUTHORIZATION` | 1 in 24 hours | on, warning |
| failed sign-ins | the log readers' `auth_fail` events | 10 in 1 hour | on, warning |
| object dropped | `DDL` entries, command `DROP %` | 1 in 24 hours | off |
| schema change | `DDL` entries | 1 in 24 hours | off |

The second and third rules need `misc_set` (or `misc`) in `pgaudit.log`: pgaudit writes a `SET` only then. A rule
on `MISC_SET` sees the rows, so the settings listed under [What is kept](#what-is-kept).

The rules are rows of `pgvigil.pgaudit_rules` in the repository. The repository's owner changes them in SQL:

```sql
-- more sign-in failures before it fires, and critical
UPDATE pgvigil.pgaudit_rules SET min_count = 50, severity = 'critical' WHERE name = 'failed sign-ins';
-- switch a rule on
UPDATE pgvigil.pgaudit_rules SET is_enabled = true WHERE name = 'object dropped';
-- a rule of your own: any change to one role
INSERT INTO pgvigil.pgaudit_rules (name, what, object_like, min_count, window_minutes, severity)
VALUES ('the payments role changed', 'ROLE', 'payments%', 1, 1440, 'critical');
```

`what` is `ROLE`, `DDL`, `MISC_SET` or `AUTH_FAIL`; `command_like` and `object_like` are `LIKE` patterns, case-blind.
`object_like` matches the object's name or the role named (the grantee of a `GRANT`), so the last example sees a
change of the role and a grant to it; for `AUTH_FAIL` it matches the login name of a role the instance holds - under
every setting, `full` included, so a name typed at a refused sign-in never matches - and `command_like` is not used.
`window_minutes` is at most 31 days. A rule applies to every PostgreSQL instance.

The names come from the statement text. With `pgaudit.log_statement = off` pgaudit writes none: a `ROLE` entry then
names no role and a `SET` no setting, every `SET` is counted without a name, and the rules on `SET` and any rule with
`object_like` cannot fire. That setting is a finding of its own.

## Limits

- The entries are as complete as the log: a log line the reader cannot place (a `log_line_prefix` without a time or
  the process id) is not read, and the collection says why on the Audit tab.
- The first read of an instance goes back one hour; what the log held before that is not read.
- One run reads at most 64 MB of log files (200,000 CloudWatch events); a busier server is read over several runs.
- The Audit tab lists the 1,000 newest rows, the 500 newest failed sign-ins and the 2,000 largest count groups of
  its window; its tile and chart count every entry.
- Two seconds that hold more than 64 MB of log between them are read up to that size, and the collection's run is
  recorded as partial with that reason.
- An entry whose last lines are not written yet when a read ends is taken by the next read.
- The hours of the counts are UTC hours, and a page's window takes whole every hour it overlaps (the hour it starts
  in and the hour it ends in).
- Not proven on RDS or Aurora: the CloudWatch path shares the log reader's fetch and cursor rule and has not run
  against a live log group.
