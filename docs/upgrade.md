# Upgrading pgvigil

An upgrade is two things: a new binary, and the repository schema that binary expects. The configuration, the logins
and the stored history stay as they are. This page gives the order that ends clean, what each step does, the way back,
what happens in the other order, and what the project's own proof showed (`scripts/proof-upgrade.sh`).

## What an upgrade changes

- **The binary.** One file; `pgvigil version` prints its tag.
- **The repository schema.** `pgvigil migrate` applies the numbered files the new binary carries and the repository
  does not hold yet: in order, each in one transaction, each recorded in `pgvigil.schema_version`. A file already
  recorded is never run again, and a released file is never edited (the rule of `internal/repo/sql/README.md`), so a
  store that was upgraded and a store that was installed fresh have run the same files. A second `migrate` applies
  nothing. The run takes an advisory lock, so two at once do not collide (not proven: no proof runs two at once).
- **jit off on the repository database.** From this version `pgvigil migrate` sets `jit = off` on the repository
  database when its login owns it and the database has no jit setting of its own
  ([configuration.md](configuration.md#the-repositorys-own-sessions-run-without-jit)): every new session on that
  database plans without jit from then on, other applications' logins too (a connection already open keeps its jit:
  restart Grafana or reconnect its data source after the upgrade). A database's own jit setting is left alone and named
  in an INFO line. An application that shares the repository database and wants jit keeps it with
  `ALTER ROLE <its login> SET jit = on`. A login that does not own the database gets one WARN with the statement for
  the owner instead.
- **The grants.** Every file re-applies the access contract (`pgvigil.apply_roles()`) inside its own transaction: the
  collector's login and the UI's login get their rights on the new tables and functions with it. `pgvigil roles` is
  not run again for an upgrade, unless the release notes name a new login.
- **A new login for custom reports on the store.** From this version a custom report on the repository runs only as
  `reports_dsn` (a login IN ROLE `pgvigil_reader` alone, `pgvigil_reports` in `pgvigil roles`), never as the UI's
  login, which reads the UI's password hashes. After the upgrade such a report is refused, and its page (and a mailed
  report) says why, until the login is made and `reports_dsn` names it; reports on instances are unchanged, except
  that a monitoring login holding `pgvigil_auth`, `pgvigil_collector` or `pgvigil_alerter` (the alerts login, which
  reads every alert contact's address), or allowed to `CREATE` in a `pgvigil` schema,
  is refused too, and in a database that holds a `pgvigil` schema (the repository monitored as an instance) a member of
  that schema's owner or of `pg_read_all_data` ([customreports.md](customreports.md)); on every database a member of a
  superuser role (a `NOINHERIT` member too), which before this version passed: a statement can `SET ROLE` to that
  role. `install -upgrade` prints the line as a next step. Where the line goes: the configuration your `serve` reads
  (a serve started from a shell: its own `-config`; the Windows app: `%LOCALAPPDATA%\pgvigil\pgvigil.yaml` or
  `%ProgramData%\pgvigil\app\pgvigil.yaml`, [app.md](app.md)), its connection string in that serve's environment or
  file, never only in the collector's unit (`pgvigil serve` is not part of it). `serve` reads `reports_dsn` when it
  starts: restart it after the line is in.
- **The web UI's users get roles.** From this version every user of the web UI is a viewer (reads), an operator (acts
  on a monitored server and acknowledges) or an admin (changes configuration others live with). The upgrade makes
  every user that exists an admin, so nobody loses what they could do; a user added after it starts as a viewer
  unless `pgvigil user add -role operator|admin` says otherwise, and `pgvigil user role <name> <role>` changes one.
  A change above a user's role is refused with its words, and the pages show its control off with them. Until the
  per-login instance scope lands, every role sees every instance. A `pgvigil serve` of an older version on the
  upgraded repository signs in admins only: upgrade it with the repository ([roles.md](roles.md)).
- **SQL Server indexes (task 414).** A new collection, `mssql_constraints`, reads each user database's untrusted
  foreign keys and check constraints every six hours on every SQL Server instance (catalog views only; not on Azure
  SQL Database); `mssql_indexes` keeps what each read added to the usage counters and the missing-index requests (the
  first read after the upgrade is each index's baseline). Two findings are new: disabled indexes (info, a warning
  when a disabled clustered index or a disabled referenced key blocks its table) and untrusted keys and constraints
  (info). The histogram and the fragmentation read on demand are off on every instance until `histogram: true` and
  `index_fragmentation: true` name it in `pgvigil.yaml` ([sqlserver-indexes.md](sqlserver-indexes.md)).
- **EXPLAIN asks the same check.** Plain EXPLAIN (Plans > a statement's EXPLAIN) and the index advisor's hypothetical
  index now refuse, in words, a monitoring login that is a superuser or a member of `pg_execute_server_program`,
  `pg_write_server_files` or `pg_read_server_files`, besides the logins above: they plan the DBA's statement on that
  login, and the planner can evaluate a function while it plans. Before this version they had no login check; EXPLAIN
  ANALYZE already refused a superuser and the program and file-writing roles; its own login (`explain_dsn`) is now
  refused for the logins above as well: a member of a superuser role, of `pgvigil_auth`, `pgvigil_collector` or
  `pgvigil_alerter`, one that may `CREATE` in a `pgvigil` schema, and, in the repository's own database, a member of its owner or of
  `pg_read_all_data` - the grant `pgvigil roles` prints for `pgvigil_explain`, so EXPLAIN ANALYZE of a statement in the
  repository database itself is refused with that login; every other database is unchanged.
- **A channel named `contact-...`.** From this version a channel of the `alerts:` list may not be named `contact-...`
  (an application contact's route takes those names: docs/applications.md): pgvigil refuses to start with one. Rename
  it in the config before the upgrade.
- **An `application:` tag from the file, an import or an override stops counting.** The key `application` is
  pgvigil's own from this version (docs/applications.md): an `application:<name>` tag from pgvigil.yaml, from a DBA
  Dash import (its "Application" tag) or from an older override is no longer an instance's tag after `migrate`, so an
  alert channel, a threshold, an acknowledgement or an alert rule scoped `tags: [application:X]` stops matching those
  instances until Admin > Applications assigns them to X: assign the applications right after the upgrade.
- **A SQL Server plan read by its handle is audited.** Plan cache > Cached plans > Download .sqlplan and Open now write a
  row in the custom reports' log (op `plan_read`: who, the instance, the handle and offsets, never the plan) before the
  plan is answered, through the actions door's audit login (the config's repository dsn), as a Community tools run is. A
  serve without it (`pgvigil serve -no-login`, a repository login that may not write the actions log, or one that may not
  call `import_custom_report_run`) no longer reads plans: the buttons are off and say why.
- **Plans of running queries are off on every instance.** `mssql_running_plans` and `mssql_live_plans` are new and off
  by default; an instance added on Admin > Instances has a running plans box, unticked, and an instance of the file
  takes `schedules:` ([plans of running queries](sqlserver-indexes.md#plans-of-running-queries)).
- **The provider replica doors are off.** `cloud_replicas` (PostgreSQL) and `mssql_cloud_replicas` (RDS for SQL
  Server) are new: they read an RDS instance's read replicas through RDS and CloudWatch only where the instance's `aws:`
  block says `replicas: true` (a new switch, off: the io, logs and DMS reads of the same block are unchanged), and a
  Cloud SQL for PostgreSQL instance's through Google's APIs only where a new `gcp:` block names it
  ([cloud-replicas.md](cloud-replicas.md)). Nothing calls a cloud for them after the upgrade until a block is written.
- **A purge fault of v0.3.0, fixed.** v0.3.0's `pgvigil purge` and `pgvigil purge -dry-run` can fail with 'date/time
  field value out of range' (SQLSTATE 22008) once the repository's database holds a table whose name ends in six digits
  that are no month - a TOAST table named after an object identifier between 100,000 and 999,999, `pg_toast_100017`
  (the name stays while the table does): their test of a partition's month could read that name. The upgrade replaces
  `pgvigil.purge()`; the new hours tables' function is made with the same guard; the new binary's dry run reads a month
  only from a name ending in one. Nothing to do by hand.
- **A new month's partitions are made ahead.** v0.3.0's imports made a new month's partition inside their own
  transaction, so at a month's first minute two imports could deadlock: PostgreSQL ended one (SQLSTATE 40P01) and that
  run's rows were not stored. The upgrade makes the current and the next month's partitions of every partitioned table
  (the next two days of `mssql_requests`; `pgvigil migrate` and the script `pgvigil migrate -print` writes alike), `pgvigil run` and `pgvigil collect` make them at their start and `pgvigil
  run` every hour, each partition in a short transaction of its own, and `pgvigil demo` makes its whole range first.
  An import still makes a month itself for old or late rows - the SQL Server error log, Extended Events and audit
  readers' first read of an old file: one ended by a deadlock is tried up to three times in all, and the Collector page
  counts the imports taken again per collection over 24 hours ('retried after a deadlock'). `pgvigil dbadash import`
  makes each batch's months before the batch and takes a batch ended by a deadlock again (its line and the Migrate
  page's import result say `retried N time(s) after a deadlock`). Nothing to do by hand.
- **The SQL Server Connections page counts every session.** Its totals counted the sessions over 50 (PerformanceMonitor's
  rule); from this version they count every session, background being the system sessions (the server's
  `is_user_process` flag, one rule on the whole page), so on the same server the total and background read higher
  after the upgrade. Reads stored before it keep their numbers.
- **The text already stored is masked by `migrate`.** After its files, `pgvigil migrate` reads the text a release before
  v0.3.2 stored for each instance the configuration names, masks the passwords in it, and rewrites it to the instance's
  `query_text` and `mask_settings`; it prints one line per pass and instance. It works in ranges, each committed alone, so
  a stopped run goes on where it was. Run it with the configuration file of every collector host: `pgvigil run`,
  `collect` and `serve` refuse to start for an instance whose text still waits, and name it. An instance no file names is
  done with `pgvigil migrate -config <file> -rewrite <name> -query-text <full|normalized|none> -mask-settings <on|off>`.
  `migrate` refuses to start while an older pgvigil is connected to the repository. What the passes read, and
  what they cannot recover, is in [upgrade-v0.3.2.md](upgrade-v0.3.2.md).
  What v0.3.3 changed about definitions is in [upgrade-v0.3.3.md](upgrade-v0.3.3.md); a store it upgraded goes on to this
  version as one of v0.3.2 does.
- **Text v0.3.2 kept under `normalized` or `none`.** `migrate` removes `auto_explain` plans under `normalized` and
  pgAgent's step output under both. A statement an earlier version read from the server's log or from a live session under
  `normalized`, which this one does not keep, stays until the retention removes it, or until
  `scripts/clear-stored-definitions.sql` clears it ([schema.md](schema.md)).
- **The mask reads more forms.** `migrate` runs this version's mask over the statement text, the log events and the plans
  already stored, so a value in a form an earlier version missed goes from them too (an `UPDATE` that sets a second list of
  columns, a password inside a plan's literal). The DDL capture's new words need its function made again on each monitored
  database that has it ([schema.md](schema.md)).
- **SCRAM keys in a connection string or a user mapping.** libpq takes `scram_client_key` and `scram_server_key` from PostgreSQL 18, and every
  release before this one stored them as written. `migrate` reads the stored text once more for them, for every instance,
  and prints a `secret keys` line for each whose passwords an earlier version had masked; `run`, `collect` and `serve`
  are refused for an instance until it has. If such a key was in a statement, a log line or a job, change that role's
  password: a mask takes nothing back from a copy or a backup.
- **`standard_conforming_strings`.** The collector's session on a monitored server now sets it on, a custom check's SQL
  too ([custom.md](custom.md)). Only a server, a database or a login that turns it off sees a change: a check that wrote
  a backslash escape in a plain literal writes `E'...'`.
- **An instance added in Admin > Instances** has its `query_text` recorded as a file's instance has. Where its setting was
  changed while it was collected, it is not collected until `migrate` has rewritten its stored text; the collector's log
  names it and the command.
- **Files and stored rows.** The config file and the env file are kept byte for byte. On the demo's rows no migration
  from v0.3.0 to this version changes a stored row: the proof compares, table by table, the row count and a hash of the
  rows before and after. Two migrations rewrite text that can hold a password, where they find it: a connection error
  stored by v0.3.0 or v0.3.1, and a job's text ([jobs.md](jobs.md)).

- **A migration that builds an index holds the collector's writes to that table while it builds.** A file runs in one
  transaction, so its index builds cannot be `CONCURRENTLY`: reads go on, the writes wait. `0137_fleet_job_status.sql`
  builds two partial indexes of the failed and cancelled job runs (SQL Agent's `mssql_job_runs`, then `job_runs`):
  measured at 6.3 s over 30.4 M SQL Agent and 1.9 M PostgreSQL job-run rows (200 SQL Server and 50 PostgreSQL instances,
  30 jobs each, 32 days of runs), on a 16-CPU server under load. That was measured before the indexes took the
  cancelled runs too; a build reads every row either way, and a cancelled run is rare. The jobs collections' writes wait for it and are stored by their next
  run; nothing is lost. With the collector stopped for the upgrade (below), nothing waits.

- **`0139_job_stats_hourly.sql` adds the jobs' hourly statistics and builds them after the upgrade, not during it.**
  The file creates the tables and the triggers on `mssql_job_runs` and `job_runs` (their writes wait the seconds the
  file takes) and reads no job run: measured at 4.9 s over 30.6 M SQL Agent job-run rows (200 SQL Server and 50
  PostgreSQL instances, 30 jobs each, 32 days of runs), most of it the grants' walk every file pays. It writes no row.
  Each instance's hours are built the first time it is met afterwards: its next jobs import that stores a run builds
  at most about 2 seconds of them, the newest week first (the rest by the imports after it), the end of a DBA Dash
  history import builds them whole, and `pgvigil purge` builds every instance still waiting, each in its own
  transaction. A whole build measured 0.21 to 0.67 s an instance (median 0.33 s) over 32 days of 30 jobs' runs (25
  instances, the slowest 38,343 job outcomes into 12,330 hour rows), so an instance of that size is built by its first
  import. Until then the fleet Jobs page's 7-day columns of that instance read `being built`; its status grid does not
  depend on them.
- **`0150_hadr_trends.sql` adds the replication samples' hourly rollup and builds it after the upgrade, not during it.**
  The file creates `replication_hourly` and the triggers on `replication_sample` and builds no hour (beside them it
  changes `pg_repl_standby_state` and stores one retention row and one threshold key). Each
  instance's hours are built by `pgvigil purge` (its month partitions in a transaction of their own, then the instance
  in one transaction, the newest hours first); the imports go on meanwhile. Until an instance is built its Replication
  charts read the samples. Measured on the lab box: a first build of 30 days over 300 databases (13 million samples)
  took about 9 to 11 minutes beside the running imports. The hours are kept 730 days.

Two rules follow from how the binary checks the schema:

- A binary does not run on a schema older than its own: `pgvigil run` ends with
  `repository schema is behind this binary (needs <file>): run 'pgvigil migrate' as the repository owner`. The
  schema goes first.
- An older pgvigil stores no collection and no statement text in an upgraded repository. After `migrate` the repository
  refuses every collection of an older collector, on every host, and every plan and `EXPLAIN ANALYZE` audit row of an
  older `pgvigil serve`: an older version could store text this one masks. The refusal names both versions' newest
  migration files, in the older pgvigil's own log at every run. Stop every collector and every `serve`, on every host,
  before `migrate`, and put the new binary on all of them. An older `serve` that was left running: one of v0.3.2 or
  later sends no cancel and no terminate once it is refused; one of v0.3.0 or v0.3.1 still sends them, and those rows
  are still written.

There is no downgrade migration. The way back is the dump taken before the upgrade and the previous binary (below).

### Schema history after A26 (migration 0267)

- **Function bodies as text.** Where an instance's `query_text` is `full` (the default) the schema history keeps a
  PostgreSQL function's or procedure's body as text (a password in it masked), as SQL Server's modules are: the first
  read after the upgrade rewrites each stored definition and records **no** change (an object's hash is taken over its
  body's SHA-256, as before). Under `normalized` or `none` nothing changes.
- **A database may stop being snapshotted whole.** With bodies as text, a database's definitions can pass the 160 MB
  one import takes: that database then keeps its bodies as hashes (a collector error 'schema text:<database>' says
  "bodies kept as hashes"; the collection's line shows it when it is the run's first error), and only over 160 MB even
  so is it not snapshotted.
- **A body that names a password or a secret** (the DDL log's own test) is kept as its hash with the words "body text
  not kept", under every policy.
- **A password in a definition** (a connection string in a view, in a column's or an argument's default) is masked by the
  schema read itself. v0.3.2 masked it at `migrate` alone: its next read stored it again and recorded a change.
  `migrate` masks the stored definitions, their history and the indexes' once more, for every instance, and the first read
  after it records no change - except for a definition cut at 20,000 characters
  whose kept part held one, which records one 'definition changed' row.
- **One false row.** A `query_text` change made between two reads in which an object's owner or ACL also changed
  records one 'definition changed' row for it (the hash line becomes the text, or back); so does a database crossing
  the 160 MB fall-back between two such reads. On the Diff page, an object changed and changed back across the upgrade
  or a `query_text` change shows as 'different' (its two stored forms differ in format only).
- **Gone databases.** A database gone from a read now takes its objects with it, so purge removes them; on the first
  read after the upgrade the objects of databases gone earlier are marked gone.

## The upgrade from the offline bundle (no network needed)

On a host without Internet access, or wherever the release came as a bundle ([airgap.md](airgap.md), "The offline
bundle"), the installer does steps 2 to 5 below in one run, with every refusal before any change:

```sh
# the owner's connection string in a file of root's alone (a variable does not survive sudo's env_reset)
sudo install -m 0600 /dev/null /root/pgvigil-owner.dsn && sudo sh -c 'cat > /root/pgvigil-owner.dsn'   # paste, then Ctrl-D
sudo sh <bundle>/install.sh --from <bundle> --owner-dsn-file /root/pgvigil-owner.dsn
```

```powershell
& <bundle>\install.ps1 -From <bundle> -OwnerDsnFile C:\secure\pgvigil-owner.dsn
```

It finds the installed collector (the unit's `ExecStart=` and `User=`, the service's command line) and keeps its
binary path, config and account; a `-bin`, `-config` or `-user` that names another is refused. Then, before anything
changes, it refuses when: it does not run as root (elevated); the repository already holds a migration newer than this
build (a downgrade: the way back below, not this command); the owner's connection string is missing or does not own the repository; `pg_dump` is older
(major version) than the repository's server, or missing (`--pg-dump <path>` names one, `--no-dump` takes none); the
dump's folder has less room than the repository's size; another process runs the installed binary (a `pgvigil serve`,
the Windows app: the swap would leave it on the old binary over the new schema); the config's folder, when it is not
named `pgvigil`, holds files the installer does not own (its own are the config, the env file or `repo.dsn` and `reports.dsn`, the logs
and the page's `instances/` and `sources/`). Then:

1. keeps the binary it replaces as `pgvigil.previous` (`pgvigil.previous.exe`) beside it, while the service still runs (a
   copy that cannot be made ends the run before anything else changes); a run after a half-finished upgrade, where the
   installed binary is already this one, leaves `pgvigil.previous` as it is;
2. stops the service;
3. dumps the repository as its owner (`pg_dump --format=custom`), by default to
   `/var/backups/pgvigil/pgvigil-before-<version>-<UTC time>.dump` (Windows: `%ProgramData%\pgvigil-backups\`), a
   folder of root's (SYSTEM's and Administrators') alone and a file of mode 0600 (the dump holds the UI users'
   password hashes and statement text); `--dump <file>` names another, and a folder the operator names keeps its own
   permissions (only the file is made root's alone); the password reaches `pg_dump` through a temporary password file,
   never a command line or its environment. A failed dump starts the service again only if it was running before the upgrade (else it says so and
   leaves it stopped), and changes nothing else;
4. migrates the repository as its owner (the role that owns the `pgvigil` schema);
5. swaps the binary, writes the unit or the service again with the same paths and account, starts it;
6. prints the way back: the previous binary, the dump and the restore line below.

The Windows app's update check: an upgrade leaves a policy value as it finds it, so a machine whose app an earlier pgvigil installed (v0.3.0 wrote `UpdateCheck` = 1 by default) keeps the check ON: the app asks the release feed once a day, and `pgvigil-app install -no-update-check` (which writes `UpdateCheck` = 0) turns it off; a machine install with neither switch reads the value first and says which it found ([app.md](app.md), [airgap.md](airgap.md)).

A failed migrate swaps nothing and starts nothing: the service stays stopped on the previous binary, the way back is
printed (a migration file is its own transaction, so the files before the failed one are applied: the dump is the way
back to before them).

## Before

1. Read the release notes of every version between yours and the new one.
2. Fetch the release and verify it: `SHA256SUMS`, its signature, the SBOM
   ([the README](https://github.com/aachaemenes/pgvigil#releases-and-how-to-verify-one); on a network without
   Internet access, [docs/airgap.md](airgap.md)).
3. Have the repository owner's connection string at hand (the login that ran the first `pgvigil migrate`). The
   service's own env file holds the collector's login, which cannot migrate.

Migration 0200 (the request queue) makes the group role `pgvigil_requester`; the repository owner's `pgvigil migrate`
makes it as it made the others. Nothing changes until a site turns the queue on ([queue.md](queue.md)): a serve with
`actions: via: queue` needs a login IN ROLE `pgvigil_reader, pgvigil_auth, pgvigil_requester`, never the collector's.

An upgrade starts from a tagged release. A repository first migrated by an untagged build (the main branch between two
tags) is made fresh, not upgraded: a migration file added since the last tag may still change in place until the next
tag, and a file the repository has already recorded is never run again.

## The steps (Linux, the systemd service)

As root on the host that runs the collector. `OWNER_DSN` is the owner's connection string.

```sh
# 1. fetch and verify only: ./pgvigil of the new version lands in the current folder, nothing is installed
curl -fsSL https://pgvigil.com/install.sh | PGVIGIL_VERSION=vX.Y.Z PGVIGIL_NO_SERVICE=1 sh
./pgvigil version

# 2. stop the collector (and any 'pgvigil serve' of the old version)
systemctl stop pgvigil

# 3. the way back: a dump of the repository as it is now, as its owner
pg_dump -Fc -d "$OWNER_DSN" -f pgvigil-before-vX.Y.Z.dump

# 4. the schema, as the owner (the config names the repository as env:PGVIGIL_REPO_DSN)
PGVIGIL_REPO_DSN="$OWNER_DSN" ./pgvigil migrate -config /etc/pgvigil/pgvigil.yaml

# 5. the binary and the unit: the config and the env file are kept, the service starts
./pgvigil install

# 6. look
pgvigil version
systemctl status pgvigil
journalctl -u pgvigil -n 20
```

Then start `pgvigil serve` again with the new binary (it is not part of the unit). Step 4 prints
`repository schema is current applied=<n>`: the number of files it ran. Step 5 ends with
`pgvigil is installed and running`.

On a network without Internet access the offline bundle above does steps 2 to 5; by hand, step 1 reads a mirror folder instead
(`PGVIGIL_BASE_URL=https://mirror.example.internal/pgvigil`, [docs/airgap.md](airgap.md)), or the verified binary is
carried across by hand and renamed `pgvigil`; the other steps are the same.

The collector is down from step 2 to step 5. On the proof's store (three days of the demo's twelve instances, 429,444
to 429,545 rows in the three runs below) the 39 files from v0.3.0 to the build measured below ran in 2,237 to 3,079 ms
(PostgreSQL 18, 16, 13: 2,237, 2,997 and 3,079 ms); a release with more files is measured again before its figure is
given here, and a migration that rewrites a large table would say so in its release notes.

## A change-controlled site: the schema printed, not applied

Where a schema change goes through a review before anyone runs it, step 4 can be a script the site's DBA reads and
runs instead of `pgvigil migrate`:

```sh
./pgvigil migrate -config /etc/pgvigil/pgvigil.yaml -print > pgvigil-migrate-vX.Y.Z.sql
# reviewed, then run by the repository owner
psql -X -v ON_ERROR_STOP=1 -d <the repository database> -f pgvigil-migrate-vX.Y.Z.sql
```

`-print` only reads the repository (one read-only transaction: its database, its server version and the versions
`pgvigil.schema_version` holds), so any login that can read `pgvigil.schema_version` may print it; it applies nothing,
takes no advisory lock and sets no jit. The script is for psql: its first line is `\set ON_ERROR_STOP on` (another SQL
tool stops on that line before anything runs), then `SET client_encoding = 'UTF8'`, and then what `pgvigil migrate`
would do to that repository, in its order: the advisory lock, the `pgvigil.schema_version` bootstrap, the jit step (it
sets `jit = off` when the database has no jit setting of its own; refused, it is a WARNING naming the statement, as
migrate warns), then each file the repository does not hold yet - a fresh repository gets every file - in its own
transaction with its `schema_version` row and the `apply_roles()` re-apply, as migrate commits them. Two checks run
before any change: on a repository whose schema `pgvigil` exists the script runs only as that schema's owner (`SET ROLE`
to it first: objects a superuser made would belong to the superuser, and the next `migrate` as the owner fails on
them), and a guard stops it unless the repository is exactly the one it was printed for - none of its files recorded
since and none of the recorded ones gone (print it again). Its header names the build, the repository, how many files
are applied and pending, and any version a newer pgvigil recorded. With nothing pending the script is its header alone.
One step of `pgvigil migrate` is not in the script (with a file pending, its header says so): the partitions made
ahead after its files (this month's and the next month's, and the next two days of `mssql_requests`); `pgvigil run`
and `pgvigil collect` make the same partitions at their start and `pgvigil run` every hour, so the collector's first
pass after the script does it.
`-print` exits 0 when the script is written, 1 when the repository cannot be read or a flag is wrong (nothing on
stdout), 3 on a configuration error.

## The way back

Stop the collector, restore the dump into a new, empty database that the owner owns, make that database the
repository, put the previous binary back:

```sh
systemctl stop pgvigil
pg_restore --exit-on-error -d "<the owner's connection to the new, empty database>" pgvigil-before-vX.Y.Z.dump
# the repository is now that database: its name in PGVIGIL_REPO_DSN (/etc/pgvigil/pgvigil.env) and in the UI's
# connection string, or the two databases renamed
curl -fsSL https://pgvigil.com/install.sh | PGVIGIL_VERSION=<the previous tag> sh
```

The installer replaces the binary with the previous one and starts the service. What the collector stored between the
upgrade and the way back is not in the dump.

## The other order: the installer first

`install.sh` and `install.ps1` say "re-run to upgrade", and for a release without a new migration file that is the
whole upgrade. When the release carries one, the installer-first order still arrives, with a detour:

1. The installer replaces the binary and restarts the service.
2. The new binary finds the schema behind and ends (the message above); systemd starts it again every 10 seconds.
3. The installer calls the service running only after it stayed up for four seconds. The first start has failed
   well before that, so it ends with an error in one line: `the service did not come up: the repository schema is
   behind this binary (needs <file>)`, followed by what is already done (the binary and the service are installed)
   and the one command left (`pgvigil migrate` as the repository owner). `journalctl -u pgvigil` names the same file.
4. Once the owner has run `pgvigil migrate`, the next start finds the schema current and the service runs. Nothing
   was written in between, and nothing is lost.

So an automated run of the installer can report a failure on such a release although one command is all that is left.
The order above avoids it.

## Windows

The same order with `install.ps1` (`$env:PGVIGIL_NO_SERVICE = '1'`), `Stop-Service pgvigil`,
`pgvigil.exe migrate` with the owner's DSN and `pgvigil.exe install` from an elevated PowerShell. Not proven by the
upgrade proof, which runs on Linux; `scripts/proof-install-windows.sh` covers the installer on Windows, not an
upgrade over stored history.

## What the proof showed

`scripts/proof-upgrade.sh` starts from the released v0.3.0 itself and ends on the build of this tree, on throwaway
containers: a Debian 12 host under systemd for pgvigil, on a network with no route out, a mirror folder there, and
PostgreSQL as the repository and as the monitored server. Run on 2026-11-11 (PST) against PostgreSQL 13, 16 and 18 on
a build of 99 migration files (the newest 0110_join_release.sql; the proof's own tree differed from it in proof scripts
and docs only), green on each, as lab runs showed on 13 and on 16 (then 18). The numbers are PostgreSQL 16's; 13's and
18's are in brackets where they differ:

- **The release.** v0.3.0's binary and SBOM match `SHA256SUMS`. The SBOM names exactly the 35 modules the binary
  itself reports (`go version -m`: name, version and hash of each) and the same build settings. The signature of
  `SHA256SUMS` verifies for the release workflow at that tag, and another tag's identity is refused: online, and
  from the bundle on the host with no route out.
- **The install without Internet access.** The host reached neither github.com nor a public address. It installed
  v0.3.0 from the mirror folder with the checksum verified; a mirror copy changed by one byte was refused and nothing
  was installed.
- **The old store.** v0.3.0's own `migrate` (60 files) as an owner with CREATEROLE, the logins `pgvigil roles`
  prints, three days of v0.3.0's demo (12 instances; 429,510 rows in 107 tables [13: 429,444; 18: 429,545]), and its
  collector running
  under the collector's login against a live server through a `pg_monitor` login.
- **The upgrade, in the order above.** This build refused to run on the old schema (exit 1, naming the file and
  `pgvigil migrate`). `migrate` applied 39 files in 2,997 ms [13: 3,079; 18: 2,237], and a second run none. Every
  one of the 107 tables held the row count it held before; in the 101 that hold rows, a hash of those rows over the
  columns v0.3.0 had was the same before and after. The 144 tables this build adds held what a migrate of an empty
  repository leaves: no rows but the two seeded lists (pg_threshold_keys 8, pgaudit_rules 6). `./pgvigil install`
  ended `installed and running`, the config and the env file byte for byte as before, the unit running as `pgvigil`
  and still without a restart 209 s after the upgrade [13: 213 s; 18: 210 s].
- **The collector.** Under the collector's login, all 20 collections that ended ok under v0.3.0 (20 ok, 0 partial,
  7 skipped) ended ok under this build (30 ok, 0 partial, 8 skipped), and none ended in an error or newly partial
  [13: 18 of 18; v0.3.0 18 ok, 1 partial, 8 skipped, this build 28 ok, 1 partial, 9 skipped].
- **The pages.** This build's `serve`, under the UI's login, rendered 503 pages over the upgraded store with no error
  box, no API answer of 400 or over, no failed request and no script exception (the same 503 on 13, 16 and 18): the 29
  root pages, every tab of all 13 instances (469: 36 each, 37 where a pooler is read) and the 5 drill pages they link
  to (a database, a table, an index, a job, the statement comparison). With the UI login's read role taken away the same walk fails at its first page,
  so a broken page would not pass unseen. The store of v0.3.0 holds PostgreSQL instances only, so the SQL Server
  pages are not in this walk (`scripts/proof-a11y.sh` walks them on a fresh store).
- **After the restart.** The rows outside the live instance were still the counts from before the upgrade (107 tables,
  426,345 rows [13: 426,347; 18: 426,332]).
- **The way back.** The owner's dump, restored by the owner into a second database, held every table's row count and
  row hash from before the upgrade, and v0.3.0, reinstalled from the mirror, collected on it.
- **The installer first.** On that restored store the installer for this build replaced the binary and ended with
  `the service did not come up` (exit 1), naming the migration file and `pgvigil migrate` in that same line, as the
  journal did; the unit restarted once in 12 s. After the owner's `migrate` the unit came up by itself at its next
  restart, and the rows outside the live instance were the counts from before.

Not proven here: Windows; a start from a version older than v0.3.0 (the one release that carries the installer); a
store larger than the demo's three days; a repository behind a pooler.
