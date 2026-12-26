# Schema snapshots

The **schema** collection keeps a snapshot of every database's own schema and records what changed between two
reads. This is what DBADash calls DDL change tracking. Each hour, on every database the monitoring login can connect
to, it reads one row per object:

| Object                      | Its definition, as stored                                                              |
|-----------------------------|----------------------------------------------------------------------------------------|
| schema                      | `schema`, with its owner and ACL                                                       |
| table                       | `table`, `unlogged table`, `foreign table` or `partitioned table by ...`; the partition bound, storage options, tablespace and row level security |
| column (each its own row)   | the type, collation, `not null`, the default, identity, or generated expression (stored or virtual); its column ACL |
| index                       | `pg_get_indexdef`, marked `(INVALID)` when invalid                                     |
| constraint                  | `pg_get_constraintdef`, marked `NOT VALID` when not validated                          |
| trigger                     | `pg_get_triggerdef`, marked when disabled, replica or always                           |
| function, procedure         | the kind, its arguments with their names and defaults, result, language, volatility, strictness, `security definer`, leakproof, parallel safety, cost and rows, its `SET` settings, and `body sha256:<16 hex>` of its source; where the instance's `query_text` is `full` (the default) the source's text follows it, masked (since A26: the history shows what changed) - except a body that names a password or a secret (the DDL log's own test: `password`, `secret`, `pwd`, `scram_client_key`, `scram_server_key`, a `user:password@` address, `CREATE` / `ALTER SERVER`, `USER MAPPING`, `SUBSCRIPTION`), kept as its hash with the words "body text not kept", and a database whose bodies fell back to hashes (over 160 MB); a PostgreSQL 14+ SQL-standard body (`BEGIN ATOMIC ... END`, `RETURN expr`) is read with `pg_get_function_sqlbody`, the server's decompiled text (see SQL-standard bodies below) |
| view, materialized view     | `pg_get_viewdef`                                                                       |
| sequence                    | the type, start, increment, min, max, cache, cycle, and the column that owns it (an owned sequence belongs to that table) |

Each object also keeps its owner and its ACL as text (empty means the built-in default). A column, index, constraint
or trigger takes its owner from its table, so its own owner is left empty. An object is known by
`pg_identify_object()`'s identity (`public.orders`, `public.orders.amount`, `orders_pkey on public.orders`,
`public.f(integer)`), which is the same text an event trigger reports. A hash of the kind, definition, owner and ACL
tells whether the object changed; a second hash of the definition alone catches a change past the cut below even
when the owner or ACL changed in the same hour.

A password or a key in a definition - a connection string in a view, in a column's default or in an argument's - is
stored as `<masked>`, and the text around it stays (under `normalized` and `none` the definition follows the policy).
The hashes are taken over the masked text, so a change of such a password alone is not recorded.

These are left out: the catalog schemas (`pg_catalog`, `information_schema`, `pg_toast*`, `pg_temp*`), temporary
relations, every object that belongs to an extension (that DDL is the extension's, and its version is on the
Extensions tab), aggregates, and PostgreSQL 18's NOT NULL constraints (the column's own definition already says
`not null`). A function's body is hashed by pgvigil itself (SHA-256, Go's crypto), so the read works on a server
where FIPS mode disables `md5()`. A definition longer than 20,000 characters is stored cut, but its hash is taken
over the whole text, so a change after the cut still shows.

**SQL-standard bodies (PostgreSQL 14 and later):** a `BEGIN ATOMIC ... END` or `RETURN expr` body has an empty
`prosrc` in the catalog, so pgvigil reads it with `pg_get_function_sqlbody`, the function pg_dump itself reads such a
body with (it is not in PostgreSQL's documented table of catalog functions). Each database's read first asks the
server whether the monitoring login may run the function: PostgreSQL 13 reads every body as before; on a server at 14
or later where it may not (the function absent, or `EXECUTE` on it revoked from `PUBLIC`) the bodies are read as
before too and each such database gets the collector error `schema body:<database>: pg_get_function_sqlbody is absent
or not executable ...`, so the collection is 'partial' (its line shows the run's first collector error), never silent;
the database's snapshot is still taken. The text is the server's decompiled form, not the text that was typed: names come
schema-qualified, constants print under the session's `TimeZone`, `DateStyle`, `IntervalStyle` and
`extra_float_digits`, comments are dropped (an edit of a comment alone records nothing), and `SELECT *` is expanded
when the function is created. So, as for a view: renaming a table the body reads changes the body (a 'changed' row for
the function, with no matched statement - the event trigger logs the ALTER under the table), and a major-version
upgrade that prints the same body differently records one 'changed' row per such function, with both texts.
Deparsing a body takes an `AccessShareLock` on every table it reads until the read's transaction ends, as
`pg_get_viewdef` does for a view: an `ACCESS EXCLUSIVE` lock on such a table (an `ALTER TABLE` rewrite, `VACUUM FULL`,
`TRUNCATE`) held past the collector's `lock_timeout` (2 s) fails that database's read for the hour (its stored snapshot
stays), and a DDL that arrives during the read waits behind it. One body whose deparse raises an error fails the
database's read.

**The upgrade to SQL-standard bodies:** the first read after it records each such body as its baseline, not a change:
beside each body the collector sends the hash the earlier version took of the same row (over the empty source), and
the import takes a stored row with that hash as the body's baseline - its text is stored, its `last_changed` kept (an
arm in `import_schema`, not an equal hash as when `query_text` changes). A real change of such a body between the
earlier version's last read and this version's first read is taken as that baseline (the earlier version could not
see it either). An owner, ACL or settings change in that interval still records its rows, and the definition's row
then shows the body appearing. The same arm takes one contrived change silently at any time: a `LANGUAGE sql AS ''`
function (an empty string body) replaced by an SQL-standard body with the same signature and settings. The way back is not silent: an earlier version's read after this one records one
'changed' row per such function (its body goes back to empty).

**Rights:** pg_monitor, nothing more. The catalogs and the `pg_get_*def` functions are readable by every role, and so
is `pg_get_function_sqlbody` (`EXECUTE` is `PUBLIC`'s by default).

**Size:** the collector hands the repository one database at a time (its event-trigger rows, then its objects), and a
last call that marks a database neither read nor in error as gone; PostgreSQL refuses a jsonb array over 256 MB, so
one payload for a large instance would fail. A database whose objects come to more than about
160 MB of text (for example 8,000 views of 20,000 characters) is reported as a collector error and keeps its snapshot.

**Versions:** on PostgreSQL 13 and 14 the trigger a partition inherits from its partitioned table is internal and is
not read; from 15 on it is its own object. So the same schema gives fewer trigger rows on 13 and 14, and after a
`pg_upgrade` from 14 to 15 or later that keeps the database OIDs, the next read shows every partition's inherited
trigger as added. Only PostgreSQL 18 ran the proof.

## What a change is

A database's first read is its baseline: its objects are stored and no change is recorded. The same holds for the
first read after a database comes back to the list (it was dropped and created again, or the login lost its CONNECT
right and got it back). Every later read is
compared with the stored snapshot:

- **added**: an object not in the snapshot (`after` holds its definition);
- **dropped**: an object in the snapshot and not in this read (`before` holds the definition it had); the row stays
  in `schema_objects` with `is_present = false`;
- **changed**: one row per attribute that differs (`definition`, `owner` or `acl`), with the text `before` and
  `after`.

A table created or dropped between two reads gives one row, the table's own. Its columns, indexes, constraints,
triggers and owned sequences come and go with it and are not listed separately; so do a view's triggers and a
materialized view's indexes. A view dropped and created again under the same name is
**changed**, not dropped and added. A rename is a drop and an add. A database that could not be read (an error, or
over 50,000 objects) keeps its snapshot as it was, and the run is marked `partial` with the reason; its event-trigger
rows are still read. Each read takes the database row and the objects in one repeatable-read, read-only transaction,
so the read time recorded is the moment the snapshot stands for. A database that
is gone has its row marked not present, and its objects are not counted as dropped.

An object created and dropped between two hourly reads is not seen by the diff. The event trigger below logs it.

## The exact statement: the opt-in event trigger

The hourly diff shows *what* changed. The statement that made the change, and the role that ran it, can only be
captured inside the database by an event trigger, and only a superuser can create one. pgvigil does not install it.
`pgvigil roles` prints the block, commented out, with the monitoring login filled in, and the server's DBA runs it in
each database that should be covered:

- the guard: the block runs as one transaction, and the `DO` block after its `BEGIN` stops it in a database with a
  `FOR ALL TABLES` publication (or, on PostgreSQL 15 and later, a publication of the schema `public`). The new table
  would join that publication, and every subscriber without the table would stop applying changes with "logical
  replication target relation "public.pgvigil_ddl_log" does not exist". Create the table on every subscriber first
  and uncomment the block's `set_config('pgvigil.publication_ok', 'on', true)` line, or leave that database out. A FOR ALL TABLES publication
  created after the install takes the table too;
- the table `public.pgvigil_ddl_log` (log id, time, event, command tag, object type, schema, object identity, role,
  and the client's query text: every statement sent together in one query, cut at 10,000 characters, so a batch's
  rows all carry the whole batch). Its owner may read it, plus the monitoring login (`GRANT SELECT`);
  PUBLIC gets nothing;
- the function `public.pgvigil_ddl_capture()`: `SECURITY DEFINER`, with a fixed `search_path`. Any error inside it
  becomes a WARNING, so the capture never fails the DDL it records (a DROP of the log table itself still works), and
  its `lock_timeout` of one second bounds the wait for its own table: a DDL statement behind a lock on the log waits
  at most a second, then runs and is not logged.
  A statement that may carry a password is not kept: the rows of `CREATE` and `ALTER` of a `SERVER`, `USER MAPPING`
  or `SUBSCRIPTION`, and every row whose query text names a word of the password mask (`PASSWORD` in any case or with
  a look-alike letter, `IDENTIFIED`, `passfile`, `sslkey` (a look-alike `k` too), `scram_client_key`, `scram_server_key`, `pwd`, or any URL's `://`), names
  `secret`, holds such a `CREATE` or `ALTER` (the other statements of a batch carry the same text), or sets a setting
  whose name holds `pass`, `pwd`, `secret`, `token`, `key` or `command` (`SET app.api_token = ...`, `ALTER SYSTEM SET
  archive_command`, `set_config`; a `PRIMARY KEY` sets none), are stored as
  `(statement not kept: it may carry a password)`. The rule errs wide: `ADD COLUMN password_hash` and a statement
  that names any URL lose their text too. From v0.3.2 the words are the password pass's own list, and v0.4.0 adds the
  settings' names; a database that has
  the block from an earlier release takes them when the block's `CREATE OR REPLACE FUNCTION
  public.pgvigil_ddl_capture()` statement, printed by `pgvigil roles`, is run there again as a superuser (the rest of
  the block is for a first install). The rows the earlier block kept stay in the table as it kept them, a statement
  with a password among them, until they are deleted: the block prints, commented, the one `UPDATE` that withholds
  them by the same rule (pgvigil never runs it; the table's owner or a superuser may), and the repository holds each
  as the password mask leaves it. The match reads the kept 10,000 characters only, so a batch of thousands of
  statements costs no more per command than a short one. pg_monitor cannot read a user mapping's options or a
  subscription's connection string, and the log must not hand them over;
  Temporary objects and the commands an extension's script runs are not logged: the snapshot leaves both out, and an
  application that creates a temp table per request would otherwise fill the table;
- the event triggers `pgvigil_ddl_end` (`ddl_command_end`) and `pgvigil_ddl_drop` (`sql_drop`);
- the undo (`DROP EVENT TRIGGER`, `DROP FUNCTION`, `DROP TABLE`), and a `DELETE` line to keep the table small. The
  table grows with every DDL statement and pgvigil never deletes from it. Purge it with DELETE only: a TRUNCATE,
  VACUUM FULL or ALTER of the table locks it, and every DDL statement in the database waits up to a second behind
  that lock and then goes unlogged.

The collector reads the log rows newer than its cursor (`schema_ddl:<database>` in `log_cursor`), with one hour of
overlap so that a transaction committed late is not missed. It reads in pages of 5,000 by (logged time, log id), up to
50,000 rows per database per run; a run that reaches that cap moves the cursor to its last row, so the next run goes
on from there. On a database's first read it takes the last day. The repository keeps each row once
(`schema_ddl_log`).

The Schema tab places a statement beside the change it made. A statement belongs to a change when it was logged in
the same database, between the read before the change and the read that found it (both times on the monitored
server's own clock, so there is no skew between machines), and when its object identity is the changed object's or
its table's (an exact match first). A `GRANT` or `REVOKE` is logged without an identity, so it is matched to an ACL
change by the object's name as a whole word in its text; the schema is not checked, so a GRANT on a same-named object
of another schema in the same interval can be shown. A statement logged up to a minute before that interval is used only when nothing
inside it matches. If several statements match, the newest is shown.

Each database's row on the tab gives the trigger's state:

| State                       | Meaning                                                                 |
|-----------------------------|-------------------------------------------------------------------------|
| installed                   | the table and both enabled event triggers are there; statements are shown |
| not installed               | no `pgvigil_ddl_log` table: changes are found, with no statement        |
| table present, event triggers missing or disabled | the table is read, but nothing new will be logged |
| not readable                | the monitoring login lacks `SELECT` on the table                        |

Event triggers do not fire for shared objects (roles, databases, tablespaces) or for the event triggers themselves.
The statement text follows the instance's `query_text` policy, like every other statement pgvigil keeps:
`normalized` replaces the literals, and `none` keeps no text, in which case the tab says no statement was captured.
The object definitions follow the policy too, since a definition can carry data: a view's query, a column default or
generated expression, a check constraint, an index's predicate, a trigger's condition, a partition bound and a
function's settings can each hold a literal. Under `full` a definition is kept whole. Under `none` it is stored as the
fixed words `(not kept under query_text none)` - a partition as `a partition of a table (not kept under query_text
none)`, so a dropped partition is still no drop warning. Under `normalized` every literal and number becomes `?`; a
function's settings read `set (the values are not kept under query_text normalized)` (their values are printed
unquoted), and an index's undo script that held a value reads that it is not kept (a script with `?` in it is no
script). The indexes collection's definitions, covering index, undo script and key columns follow the same rule.

Under `normalized`, a type modifier, a precision, a sequence's limits, a fillfactor or a cost also becomes `?`: a
column changed from `character varying(50)` to `character varying(100)` is recorded as one change whose before and
after read the same. To see that a definition changed at all, pgvigil keeps a SHA-256 fingerprint of the whole
definition under every policy; that fingerprint can confirm a guessed definition (a short literal can be found by
trying candidates). Under `normalized` a function's stored text also keeps its body's own SHA-256, 16 hex characters
('body sha256:...'), which can confirm a guessed body.

Text stored before definitions followed the policy stays until it is cleared:
`scripts/clear-stored-definitions.sql`, run once as the repository's owner with every collector stopped, right after
the upgrade, for the instances it lists - only instances on `none` or `normalized`, the ones you name in it.
Run it as `psql -v ON_ERROR_STOP=1 -f scripts/clear-stored-definitions.sql`, so
any error stops it at once with nothing changed; run without it, an error still changes nothing (the COMMIT ends as a
rollback) but every statement after it prints an error. A name listed twice is one name: cleared once, named once.
Every collector is upgraded before any starts again: a collector of the earlier
version that still reads a listed instance writes the whole text back, into its present rows and into new change rows.
It clears every row of each listed instance not already in a fixed form, and cannot clear the dead row versions, the
WAL, replicas or backups that still hold the old text. An instance on `normalized` loses the whole definitions stored
before the upgrade: they are cleared to '(stored before the upgrade: cleared)', never turned into shapes, and the next
collection writes each present object's normalized form. Once, for an object whose owner or grants change between the
last read before the file and the first read after it, that read records one 'definition changed' row whose before
reads the cleared words, though its definition did not change. It prints the rows it changed by table and instance, a
line for each listed instance nothing of which changed, a line for each listed name that is no instance (whether or
not another matched) and a line when no listed name is an instance; names print quoted, so a blank at the end of a
name shows.
The same file deletes each listed instance's statement text, captured plans and computed regressions: the repository
keeps the first text it reads of a statement, so an instance narrowed from `full` goes on showing it on the
Statements page and in the temp-file spills, worst plan and regression findings, a statement that still runs among
them; for an instance read through pg_stat_monitor it also empties the text the running totals keep
(`statements_monitor_total.query`, which the repository hands to the statement text at every read; the totals stay).
The next statements read stores each running statement's text again in the policy's form (under `none` no text at
all). A second run changes no definition of an instance on `none`; on an instance on `normalized` it clears the
normalized definitions and recorded changes stored since the last run; and the statement text, plans and regressions
of each listed instance are deleted at every run: after a later narrowing, run it listing only the instances narrowed
since the last run (an instance on `normalized` listed again loses, for good, its captured plans and the normalized
definitions and recorded definition changes stored since). What it leaves: the log lines and slow queries, the running-query and vacuum samples, the DDL
log, the SET statements and the Performance Insights texts keep their old text until their retention drops them, the
activity texts shared by hash until the samples naming them drop, and the actions audit (the EXPLAIN ANALYZE
statements run from pgvigil) until it is removed by hand; an alert a channel already received keeps the text it was
sent with. An open alert on a listed instance's worst plan or regression finding resolves once the finding has been
gone for the channel's clear delay (10 minutes by default), with a recovery message where the channel sends
recoveries, and alerts again when the finding comes back (a regression at the next hourly computation, a worst plan
at its next capture, never under `none`).

## The UI

- **Schema** (instance tab): tiles for the databases, objects, changes and drops in the range (a dropped partition
  is not counted as a drop, as in the findings), and in how many
  databases the trigger is installed; the instance's schema findings; the databases (objects, changes and drops in
  the range, the trigger's state, the read the comparison starts from); the changes of the range, with a picker for
  the kind of change and a filter on the object's name; the trigger's own log for the range (which includes what the
  hourly diff cannot see; the database page's section says so too when it holds the newest 1,000); and the objects of one database at a time, with a kind picker and a name filter (the
  first 5,000 by schema, kind and name are read, and 500 are shown). The tiles count every change of the range; the
  list holds the newest 2,000 and the trigger's log the newest 1,000, each saying so when full. A long definition,
  before, after or statement opens in place (a disclosure the keyboard reaches).
- **The database page** has a Schema section with the same content for that one database.
- `GET /api/schema?instance=<id>&from=&to=[&db=<dbid>]` serves both (`state`, `databases`, `changes`, `ddl`,
  `findings`, and with `db` also `objects`, each row carrying the database's `total`); `part=<name>` returns one part. Not proven: no proof grades this tab's content or its API (`scripts/proof-a11y.sh` and `scripts/proof-upgrade.sh` render the tab).

## Findings

`schema_findings` gives one row per database for each of two findings, over the last 24 hours:

- **schema: an object dropped** (warning): how many objects were dropped, and the newest drop;
- **schema: a definition changed** (info): how many objects were added and how many changed, and the newest change.
  A dropped partition (a retention job's routine) is counted here, not in the warning.

## SQL Server (mssql_schema)

The SQL Server collection **mssql_schema** keeps the same history for the databases a SQL Server instance names, in
the same tables, on the same Schema tab (an instance's Configuration row). It is off until the instance names its
databases in `pgvigil.yaml`:

```yaml
instances:
  - name: erp01
    engine: sqlserver
    mssql_schema:
      databases: ['*', '-scratch']   # every user database but scratch; or a list of names
```

`*` is every user database, a name is that database, `-name` leaves one out (case ignored). Nothing is created on the
server. The databases of an availability group's secondary replica, an offline or restoring database are kept as
they were (their primary or their return is read); a database the login cannot enter is kept and said so.

**What is kept.** One row per object: schemas; tables (temporal and history tables, memory-optimized with its
durability, lock escalation, the partition scheme and column), each column (its id, type, nullability, identity,
computed text, collation, sparse), each index (type, unique, key columns in order, included columns, filter, data
space), each constraint (primary key, unique, foreign key with its columns and actions, check, default) and each DML
trigger as its own row with its table as parent; views; procedures, functions and triggers (their parameters,
EXECUTE AS, SCHEMABINDING, ANSI_NULLS and QUOTED_IDENTIFIER, encryption, a CLR method); synonyms, sequences and user
types. Owners are kept, permissions are not.

**A module's body** is kept as **text** where the instance's `query_text` is `full` (the configuration's default),
masked as the job and audit texts are, and as `body sha256:<16 hex>` where it is `normalized` or `none`: the Schema
tab then shows that a body changed, not how. A view's text is kept under every policy. A body (or a view) that names a
password or a secret - the DDL log's own test, so `PASSWORD = '...'`, `CREATE CREDENTIAL ... SECRET`, a
`user:password@` address - is kept as its `body sha256:` line with the words "body text not kept", under every
policy. The object's hash is taken over the body's SHA-256, never its text, so a change of `query_text` is never
recorded as a schema change. A definition is stored up to
20,000 characters; a change past that point is still found.

**When a database is read.** Every 15 minutes a pass reads the databases that are due, by reason in this order, then
the oldest read first; each is started within the pass's 5 minutes and given 120 seconds. The reasons: never read,
another database on a reused id, a restore over it under the same name (msdb's restore history), a `CREATE`, `ALTER`
or `DROP` the default trace's reader (`mssql_defaulttrace`) stored since its last read, a gap the reader reported
(kept until each database is read after it), a read that met a change halfway, and the daily read of every database.
A read-only or standby database (a log-shipping secondary) is read when new and at the daily read only, never on each
log restore. A database too large to store is tried again at the daily read, on a restore or on DDL after the attempt,
never on every pass. A database is the same one while its id and its create date in the server's own clock stay (a
daylight-saving change does not make it new); another database restored onto a dropped one's id is a new baseline. A
database is read whole: the default trace keeps neither the schema nor the id of an object. Where there is no default trace to trust -
Azure SQL Database, a server that switched it off, a login without ALTER TRACE, a reader that is failing or behind -
changes are found at the daily read alone, and the Schema tab says so with the reason and how old the oldest read is.

**Who made a change** is the default trace's login, host and program for the object's name (or its table's) between
the two reads. A name two schemas share, or several statements in the interval, list every candidate with the words
"matched by name"; a change no trace row fits says so.

**Limits.** A read runs under READ COMMITTED with a 5-second lock timeout, never uncommitted; a change that lands
during the read leaves it unstored (read again next pass). A database without VIEW DEFINITION for the login is "not
readable" and records no change. Over 10,000 tables and views, or over 160 MB of definitions even with the bodies as
hashes, a database is not snapshotted and its stored snapshot is kept. An owner change (the default trace's event
153, which the reader leaves out) is found at the daily read. A change inside a masked part of a body or past the
20,000-character cut is recorded with the same stored text on both sides, and the compare says so. SQL
Server 2016 or later, Azure SQL Managed Instance, Azure SQL Database.

**Rights**: VIEW ANY DEFINITION (or VIEW DEFINITION in each database), CONNECT ANY DATABASE (or a user in each), SELECT
on `msdb.dbo.restorehistory` (without it a restore that moves the database's create date reads as another database: a
new baseline, no diff); ALTER TRACE for the default trace's reader.

## The repository (migration 0058)

| Table / function                                  | Holds                                                                           |
|---------------------------------------------------|---------------------------------------------------------------------------------|
| `schema_databases`                                | per database read: object count, the trigger's state and table, `read_at` (the server's clock), `first_read`, `is_present` |
| `schema_objects`                                  | the current snapshot, one row per object; `first_seen`, `last_changed`, `is_present` |
| `schema_changes` (monthly partitions)             | the diff history: change, attribute, before, after, and both reads' times        |
| `schema_ddl_log` (monthly partitions)             | the event trigger's rows, by the time they were logged                           |
| `import_schema(i, at, payload)`                   | the collector's import: the diff, the snapshot, the log rows, the cursor         |
| `schema_changes_window(i, from, to, dbid)`        | the changes of a window (2,000 newest), each with its matched statement          |
| `schema_findings`                                 | the two findings above                                                           |
| `mssql_schema_dbs` (0267)                         | SQL Server: each database the collection has seen - its id, name, create date (UTC for the page; `create_local`, the server's own clock, for its identity), newest restore, the last pass's state and note (a pass that does not read it keeps a 'torn' or 'partial'), `read_at` (the server's UTC clock before its last whole read), `partial_at` (the same, of its last read too large to store) |
| `mssql_schema_trace_gaps` (0267)                  | SQL Server: per instance, the newest default-trace read that said events were not read (kept by a trigger on `mssql_reader_state`) |
| `import_mssql_schema(i, at, payload)` (0267)      | SQL Server's import: another database on a reused id becomes a new baseline (a restore, a rename keep the history), then `import_schema` |
| `import_mssql_schema_due(i, at, payload)` (0267)  | which databases a pass reads whole, and why                                      |
| `mssql_schema_changes_window(i, from, to, dbid)` (0267) | SQL Server's changes of a window, each with the default trace's candidates |

Since 0267 a database gone from a read takes its objects with it (they were left present before, on both engines),
so purge removes them with the database.

A late import (a one-off `collect` that finishes after the daemon's newer read) changes nothing.
