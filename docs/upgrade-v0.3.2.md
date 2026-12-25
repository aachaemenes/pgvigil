# Upgrading to v0.3.2

v0.3.2 is a security release. Earlier versions could store or log a password, or a part of one, in the cases listed
below. This page says what to do before the upgrade, what could have been kept, how to look for it, and what this
version still does not cover.

## The upgrade, step by step

Before anything stops:

1. **Check your connection strings** against the next section. Some that connect today are refused from this version on,
   the repository's own among them.
2. **Behind PgBouncer**, the pooler must pass `search_path` (1.26.1 does). The index advisor also needs
   `track_extra_parameters` to name `statement_timeout` and `lock_timeout`. Run `migrate` against the server itself, not
   through the pooler.
3. **Back up the repository.** An earlier version cannot write to it again after the upgrade. The backup still holds the
   old text.

Then, with everything stopped:

4. **Stop every collector and every `serve`, on every host**, and put the new binary in place on all of them. Keep them
   stopped until step 6 is done for all hosts. `migrate` refuses to start while it sees an older one connected to the
   repository, and names it. It cannot see one behind a connection pooler, or a `serve` that has been idle for over 30
   minutes, so stop them yourself.
5. **Run `pgvigil migrate -config <file>` as the repository owner, once for each collector host's file.** It rewrites the
   stored text of the instances that file names. For an instance no file names any more, it prints the one command to
   run. On a test repository whose collection log held 5,000,000 rows, 1,000,000 of them to be rewritten, the part for
   connection errors took 3 minutes 20 seconds. If `migrate` stops, on `deadlock detected (SQLSTATE 40P01)` for example,
   run it again: it goes on from where it stopped.
6. **If an instance's `query_text` is `normalized` or `none`**, write its name into the list in
   `scripts/clear-stored-definitions.sql` and run the file once as the repository owner ([schema.md](schema.md)). It clears
   the definitions, statement texts and captured plans stored before.
7. **Start the collectors and `serve`.** One that refuses to start names the instances whose text is not rewritten yet:
   run step 5 for their file.

After it:

8. **Check your custom checks.** Every name in a check now resolves under `pg_catalog, pg_temp` alone. Write
   `public.orders`, not `orders`. A check that names a table or a function of yours without its schema fails with the
   server's error until you edit it ([custom.md](custom.md)).
9. **Under `normalized`, plans in text format are no longer kept**, and `migrate` removes the stored ones. Set
   `auto_explain.log_format` or `pg_store_plans.plan_format` to `json` to keep capturing plans.
10. **If you installed the DDL capture**, run its `CREATE OR REPLACE FUNCTION public.pgvigil_ddl_capture()` statement
    again in each database, as `pgvigil roles` prints it. The statements it kept before stay in that database's
    `public.pgvigil_ddl_log`; the same output has, commented out, the one `UPDATE` that withholds them.

When you run `migrate` again later, after a change of `query_text` for example, stop the collectors of every host first.
An instance written to while `migrate` runs has its rewrite marked as owed again, and is refused at its next start until
`migrate` has run for its file.

## Connection strings this version refuses

The refusal names the string and the cure, and never shows the text.

- **A URL whose user name or password holds an `@`, a `/` or a `?` written as it is**, or whose database name or a query
  value holds an `@` written as it is. Write `%40`, `%2F` or `%3F`.
- **A key given twice**: `dbname=app ... dbname=other` in the keyword form (`database` and `dbname` are one key); in a
  URL, the same query key twice, `ssl` together with `sslmode`, or a query `dbname`, `user`, `host`, `port` or
  `password` that the URL already gave. Keep the one you mean. Write an `&` inside a URL's value as `%26`.
- **A string that reads as a URL but does not start with `postgres://` or `postgresql://`** in lower case: another
  scheme such as `postgresql+psycopg2://`, an upper-case scheme, or a blank before it.

In the keyword form, a value with a space goes in single quotes: `password='pa ss'`.

## What could be stored or logged

**A connection string's password.** When a connection string did not parse, or was cut at the wrong place because of an
unescaped character, or held an unquoted space in its password, the driver's or the server's error could repeat a part
of the password. That error was stored in the collection log, the pooler's state, the actions log or the DBA Dash
repository list, shown on their pages, and written to the service log. An instance's own string that did not parse was
written to the service log only.

**A password inside a statement.** pgvigil masks passwords in the statements, log lines, `pg_cron` commands and plans
it stores. These forms were not masked, or not fully:

- pg_cron commands under `query_text: full`;
- a password split across a join or a function call (`'... password=' || 'x'`, `concat(...)`, `format(...)`);
- the option name written `U&"password"`, and literals with a backslash when `standard_conforming_strings` is off;
- keys and passwords given to pgcrypto calls (`pgp_sym_encrypt`, `crypt`, `hmac` and the others) and private key blocks;
- T-SQL forms that reach a PostgreSQL text: `SECRET =`, `sp_addlogin`, `ENCRYPTBYPASSPHRASE`, `OPENROWSET` and the like;
- the `-P` of `sqlcmd`, `bcp` and `osql` in a command line;
- the statement and the error detail of an EXPLAIN ANALYZE, in the actions log and the service log.

**A value in `pgvigil.yaml` that starts with `*`** and is not quoted: the start-up error printed it whole.

**Values under `query_text: normalized`.** A few forms kept a literal: some string literals with a backslash, plans in
text format, and the stored definitions of tables, views and indexes. Under `none` the definitions were kept too.

This version masks or withholds all of these, and `migrate` rewrites what is already stored, with one exception: under
`normalized`, a value that followed a `\'` in a statement from a session with `standard_conforming_strings` off cannot be
found again, and stays until the purge removes it. The definitions are cleared by step 6. The README's Design section
lists every form the mask reads and what it costs.

**If a password of yours was in one of these places, change it.** The upgrade rewrites the repository only. The service
log's older files, backups, dumps, exports, WAL archives and anything already sent to an alert channel still hold what
they held.

## How to look for it

Run this on the repository before `migrate`, or on a restored copy of an older backup. A count above 0 means that place
holds a connection error of the kinds above. A `hostname resolving error` alone can be a real host name that did not
resolve.

```sql
WITH m(re) AS (VALUES ('(cannot parse `|unexpected (character .{1,4} at index [0-9]+|end of braced value at index [0-9]+)'
                       || '|failed to connect to `([^`]|`+[^`:])*database=([^`]|`+[^`:])*@([^`]|`+[^`:])*`*`:'
                       || '|lookup [^[:space:]:]*@|hostname resolving error|failed to connect to `user=[^ ]*[?]'
                       || '|server error: [^\n]*://|server error: ((?!\(SQLSTATE )[^\n])*\(SQLSTATE (?!(28P01|28000|3D000|53300|57P03)\)))'))
SELECT 'collection_log.note' AS place, count(*) AS texts FROM pgvigil.collection_log, m WHERE note ~ m.re
UNION ALL
SELECT 'collection_dates.note', count(*) FROM pgvigil.collection_dates, m WHERE note ~ m.re
UNION ALL
SELECT 'pooler_state.reason', count(*) FROM pgvigil.pooler_state, m WHERE reason ~ m.re
UNION ALL
SELECT 'actions_log.detail', count(*) FROM pgvigil.actions_log, m WHERE detail ~ m.re
UNION ALL
SELECT 'dbadash_repositories.reason', count(*) FROM pgvigil.dbadash_repositories WHERE reason ~ '^(dsn|connect): ';
```

A password with a `/` in it could be stored as a database name. The upgrade cannot tell it from a real one, so read this
list; a name that is none of your databases is such a part:

```sql
SELECT DISTINCT substring(t FROM 'failed to connect to `user=[^ ]* database=(([^`]|`+[^`:])*`*)`:') AS database_named
  FROM (SELECT note AS t FROM pgvigil.collection_log UNION ALL SELECT note FROM pgvigil.collection_dates
        UNION ALL SELECT reason FROM pgvigil.pooler_state UNION ALL SELECT detail FROM pgvigil.actions_log) s
 WHERE t ~ 'failed to connect to `';
```

In the service log, look for `cannot parse` followed by a backquote; `lookup` followed by a name with an `@`;
`hostname resolving error`; a `database=` value with an `@` or a `user=` value with a `?` after `failed to connect to`;
`server error:` on the same line as a setting's name you did not write; for a DBA Dash repository, `unable to open tcp
connection with host` and `unexpected character`; `plans: explain` with a statement's value in its message; and `unknown
anchor`.

## Other changes

- **Objects planted by another database user.** pgvigil's own reads now run with a fixed search path, so a function, view
  or operator another role made in a database is never used in place of the server's own. The index advisor refuses to
  run where a function that is not pg_qualstats' own stands under one of its names, and where pg_qualstats is older than
  2.1 or was updated from 2.0. On v0.3.1 such a function could run with the monitoring login's rights.
- **After a refused connection** pgvigil keeps the server's words for five kinds of answer only: a wrong password, a
  refused sign-in, a database that does not exist, too many connections, and a server starting or stopping. For any
  other it shows the SQLSTATE; the server's own log has the line.
- **Very short log lines**: the import of a PostgreSQL server's log could stop for good on a server that logs every
  statement. It is now sent in parts, and an import that stood still goes on from where it stopped.
- **Redundant indexes**: an index that may serve a foreign key is marked so. The first read after the upgrade can change
  the wording of standing findings.
- **PostgreSQL 13**: where several databases have a logical replication subscription of one name, its state reads
  `not known`. Earlier versions said `disabled`, which could be wrong.
- **SQL Server certificates with a negative serial number**: a DBA Dash repository on such a server can be read.
- **Building from source** needs Go 1.27.5.
- **The release's signature** names a new address, since the repository moved to `achaemenes-dba/pgvigil`. A script that
  checks it with `cosign` needs the new `--certificate-identity` ([airgap.md](airgap.md)).

## What this version does not cover

- **`query_text: normalized` is not proof that no literal is kept.** Statements read from the server's log or from live
  sessions are normalized as the application sent them, and an unusual quote can leave a value readable. This is fixed on
  the main branch for v0.4.0, which keeps no such statement under `normalized`. Where no text may be kept, set `none`.
- **A password that pgvigil cannot recognise**: one passed apart from its keyword, in a variable or as a call's argument;
  one on the command line of a tool other than `sqlcmd`, `bcp` and `osql`; a key outside a PEM or OpenPGP block. The
  README lists the known ones.
- **A few rare lines the mask cuts at the wrong place**: a password or a key after an `@`, on a line that also holds a URL
  with a port before it (`https://wiki:8443/x ... sqlcmd -U me@srv -P <password>`); and a `-P` right after a value that
  ends in a backslash (`-v pwd=D:\ -P <password>`). Earlier versions kept these too.
- **The hash of an old log line.** Under `normalized` with `mask_settings: off`, a log event stored before the upgrade can
  keep the MD5 of its first line, which can confirm a guessed password. It goes with the event's retention.
- **A password whose own text reads as another setting** (`password=Ab3 dbname=x`): the string parses, so the tail is sent
  to the server as that setting. Quote the value or change the password.
- **A secret typed on the wrong key of `pgvigil.yaml`** can be printed by the start-up check of that key.
- **Windows, RDS, Aurora, Azure and Cloud SQL**: the changes were tested on PostgreSQL 13, 16 and 18 on Linux. The
  definitions' rule and its clearing script were tested on 13 and 18 only.
