# The DBADash door

pgvigil monitors PostgreSQL. A site that also runs [DBA Dash](https://github.com/trimble-oss/dba-dash) for its SQL Server estate can show DBA Dash's instances beside its PostgreSQL fleet: pgvigil reads the DBA Dash repository (a SQL Server database) with a read-only login and shows the statuses of DBA Dash's own Summary screen, in DBA Dash's words. pgvigil collects nothing from SQL Server itself. Every status on these pages was computed by DBA Dash, and DBA Dash's thresholds and acknowledgements apply.

The door is off until the configuration names a repository.

## Configuration

```yaml
dbadash:
  - name: corp                 # the tree folder is "DBADash: corp"
    dsn: env:DBADASH_CORP_DSN  # or file:/etc/pgvigil/dbadash-corp.dsn
  - name: lab
    dsn: file:/etc/pgvigil/dbadash-lab.dsn
    interval: 10m              # default 5m, at least 1m
```

- `name` is required, unique (case-insensitive), at most 100 characters, without `/`.
- `dsn` is a [go-mssqldb](https://github.com/microsoft/go-mssqldb) connection string: the URL form `sqlserver://login:password@host:1433?database=DBADashDB&encrypt=true` or the ADO form `server=host;database=DBADashDB;user id=login;password=...`. A string that holds a password (a `user:password@` URL, or a `password` / `pwd` key in any spelling) must come through `env:NAME` or `file:/path`, never written inline in the file. Inline is fine for a string without a password. Windows authentication (`integrated security=sspi`, pgvigil on Windows) is not proven: `scripts/proof-dbadash.sh` runs a SQL login only. Microsoft Entra ID logins are not supported (they need the driver's separate Azure AD module and an outbound call to Microsoft's login service, which pgvigil does not make).
- In the ADO and ODBC forms a password written with a `;` as it is ends at that `;`, and the driver reads the text after it as more keys: write such a password in double quotes (`password="Ab3;x"`, a `"` in it doubled) or, in the ODBC form, braced (`password={Ab3;x}`; the ODBC form reads no other spelling of a key, so `pwd` there is no password). Since such a text can be repeated by the driver's or the server's messages, a read whose open fails stores, shows and logs no message of either - only what failed, the host where it can be named and, for the server's own refusal, its error number: `the connect to <host> failed on the network (<reason>)` (refused; timed out, a sign-in that runs past the read's 60 seconds too, a server that takes the connection and never answers among them; a host name the resolver does not hold; or a connection that ends during the sign-in; the port is never named, since a password's text after a `;` can give `port=`), `the connect to <host> failed at its TLS handshake`, `the server refused the sign-in (error 18456)`, `the server could not open the database the connection string names (error 4063)` (SQL Server 2017 and 2022 answer pgvigil's sign-in for a database they do not hold with 4063 alone; a server that sends 4060 before its 18456 gets the same words with 4060), `the server refused the connect (error <n>)`, or `the connect failed`. The host is named only where it cannot be a password's text: in the URL form, or where the string has no server key after its first password or `change password` key (the new password a sign-in sets ends at a `;` as the password does; in the ADO form `data source`, `address`, `addr` and `network address` are server keys and `pwd` a password key); otherwise the words say `the server`. A host that holds `=`, `;`, a quote or a space is never named, in any form: it is the string's other keys run together (with the `;` left out before the password, `server=sql1 password=...` gives the driver no password and the host `sql1 password=...`), and the words say `the server`. A string that names a failover partner names neither host: the driver tries the partner after any failure of the server's own connect and gives back the partner's error alone, so the words are `the connect to the failover partner the connection string names failed on the network (<reason>), after the server's own connect failed` or `... failed at its TLS handshake, after the server's own connect failed`. The rest is in your connection string and, for a server's refusal, in the server's own error log. An error of a query after the connect opened keeps its text. A password's text after a `;` also goes where pgvigil cannot take it back: to the SQL Server, as the keys it gives (a user or an application name stands in the server's failed sign-in records and an audit's), and to the name resolver, which is asked for a host or a failover partner such a text gives.
- `interval` is how often the repository is read. DBA Dash refreshes its own Summary cache on its own schedule, so a shorter interval than DBA Dash's refresh adds nothing.

Several repositories are allowed; each one is read on its own, so one that does not answer never delays another.

## The login: read-only

On the DBA Dash repository database, a login with SELECT on four tables and nothing else:

```sql
CREATE LOGIN pgvigil_dbadash WITH PASSWORD = '<a strong password>';
USE DBADashDB;
CREATE USER pgvigil_dbadash FOR LOGIN pgvigil_dbadash;
GRANT SELECT ON dbo.Instances        TO pgvigil_dbadash;
GRANT SELECT ON dbo.Summary          TO pgvigil_dbadash;
GRANT SELECT ON dbo.CollectionDates  TO pgvigil_dbadash;
GRANT SELECT ON dbo.DBVersionHistory TO pgvigil_dbadash;
```

These four grants are the whole right: SELECT on `dbo.Instances`, `dbo.Summary`, `dbo.CollectionDates` and `dbo.DBVersionHistory`, no EXECUTE on any procedure (proven against DBA Dash 4.24.1 by `scripts/proof-dbadash.sh`). `db_datareader` works too, and grants more than pgvigil reads. The login needs no EXECUTE: pgvigil runs no DBA Dash procedure (see below), and it writes nothing on the DBA Dash side. `scripts/proof-dbadash.sh` checks that this login is refused an INSERT and the procedure that refreshes the Summary.

## What pgvigil reads

| DBA Dash table | Columns read | What for |
|---|---|---|
| `dbo.Instances` | `InstanceID`, `Instance`, `ConnectionID`, `Alias`, `ShowInSummary`, `ProductVersion`, `Edition`, `CollectionsPausedUntil`, `IsActive`, `EngineEdition` | the instance list: the active instances (`IsActive = 1`), the name DBA Dash shows (`ISNULL(Alias, ConnectionID)`, DBA Dash's `InstanceDisplayName`); Azure SQL databases (`EngineEdition = 5`) are left out |
| `dbo.Summary` | `InstanceID`, `RefreshDate`, `IsAzure`, the 26 status columns below, and the detail columns `DetectedCorruptionDateUtc`, `CollectionErrorCount`, `SnapshotAgeMin`, `SnapshotAgeMax`, `sqlserver_start_time_utc`, `sqlserver_uptime`, `host_uptime`, `MemoryDumpCount`, `LastMemoryDumpUTC`, `LastGoodCheckDBCriticalCount`, `LastGoodCheckDBWarningCount`, `LastGoodCheckDBHealthyCount`, `LastGoodCheckDBNACount`, `OldestLastGoodCheckDBTime`, `DaysSinceLastGoodCheckDB`, `LastAlert`, `LastCritical`, `TotalAlerts`, `IsAgentRunning`, `DBMailStatusDescription`, `MaxIdentityPctUsed`, `MinIdentityEstimatedDays`, `OfflineSince`, `LastFail`, `ServiceBrokerStatusDescription` | the statuses of DBA Dash's Summary screen, the rows with `IsAzure = 0` |
| `dbo.CollectionDates` | `InstanceID`, `SnapshotDate` | the last collection per instance (the newest `SnapshotDate`) |
| `dbo.DBVersionHistory` | `DeployDate`, `Version` | the repository's DBA Dash version |

The 26 statuses, in the column order of DBA Dash's Summary screen, with its column headers: `MemoryDumpStatus` (Memory Dump), `CorruptionStatus` (Corruption), `LastGoodCheckDBStatus` (Last Good Check DB), `AlertStatus` (SQL Agent Alerts), `FullBackupStatus` (Backup FULL), `DiffBackupStatus` (Backup DIFF), `LogBackupStatus` (Backup LOG), `DriveStatus` (Drive Space), `JobStatus` (Agent Jobs), `IsAgentRunningStatus` (Is Agent Running), `LogShippingStatus` (Log Shipping), `MirroringStatus` (Mirroring), `AGStatus` (Availability Groups), `LogFreeSpaceStatus` (Log Space), `FileFreeSpaceStatus` (File Space), `PctMaxSizeStatus` (% Max Size), `ElasticPoolStorageStatus` (Elastic Pool Storage), `QueryStoreStatus` (QS), `CustomCheckStatus` (Custom Checks), `CollectionErrorStatus` (DBA Dash Errors (24hrs)), `SnapshotAgeStatus` (Snapshot Age), `DBMailStatus` (DB Mail), `IdentityStatus` (Identity Columns), `DatabaseStateStatus` (Database State), `ServiceBrokerStatus` (Service Broker), `UptimeStatus` (Instance Uptime).

A status is DBA Dash's code and its word: 1 Critical, 2 Warning, 3 N/A, 4 OK, 5 Acknowledged, 6 Warning (low), 7 Information, 8 Disabled. pgvigil colours Critical red, Warning and Warning (low) amber, OK green, and the rest muted; the instance's dot is its worst status.

A column an older or newer DBA Dash does not have is simply not read (pgvigil lists the columns the login can see first); the reader was built against DBA Dash 4.24.1.

### Why the table, not `dbo.Summary_Get`

DBA Dash's Summary screen calls `dbo.Summary_Get`. When its cache is older than the `SummaryCacheDurationSec` setting, that procedure runs `dbo.Summary_Upd` first, which rewrites `dbo.Summary`: a write on the DBA Dash repository. pgvigil reads the same cache (`dbo.Summary`, the rows `Summary_Get` returns for SQL Server instances) and never refreshes it. The statuses are therefore as fresh as DBA Dash's last refresh; the page shows that time ("DBADash Summary refreshed"). DBA Dash refreshes the cache when someone opens its Summary screen, and on a schedule when the DBA Dash service's `SummaryRefreshCron` is set: set it (for example every 5 minutes) when pgvigil should follow DBA Dash without a GUI open.

## Where it shows

- **The tree**: below the PostgreSQL folders, one folder per repository, `DBADash: <name> (n)`, a node per SQL Server instance with its worst status as the dot. A repository that did not answer, or refused the login, shows `not read` and the reason under its folder; the instances of its last good read stay listed.
- **The DBADash page** (`#/dbadash`, the folder's link): the repositories (last read, the reason when not read, DBA Dash's version and its Summary refresh time, the critical and warning counts) and every instance as a row of Summary cells, a cell per status in DBA Dash's column order.
- **An instance's page** (a node's link): the instance, its DBA Dash connection and the repository it came from, the SQL Server version DBA Dash recorded, the last collection by DBA Dash, when DBA Dash refreshed its Summary and when pgvigil read it, a Summary row of 26 cells (DBA Dash's header and word in each, the detail DBA Dash shows beside it as the cell's title: days since the last good CHECKDB, the error count, the snapshot age, the uptime, ...), the same as a list, and the status changes of the time range.

DBA Dash's GUI is a desktop application with no URL, so these pages name the instance and the repository and offer no link into DBA Dash.

## Storage and retention

Migration 0052: `dbadash_repositories` (one row per configured repository: the last read, ok or `not read` with the reason), `dbadash_instances` and `dbadash_summary` (one current row per instance), and `dbadash_summary_history` (the change points: an instance's first read and every read whose statuses changed). The retention: from the wave's join migration on, `pgvigil purge` deletes history older than the retention while keeping each instance's newest row (its current baseline), and deletes an instance DBA Dash no longer lists once it is older than the retention. A read that fails keeps the last rows as they were. A repository removed from the configuration leaves the tree at the next start of `pgvigil run`, the last one too.

The API: `GET /api/dbadash` (every repository and instance), `?repo=<name>` (one repository), `?repo=<name>&id=<DBA Dash InstanceID>&from=..&to=..` (one instance and the changes of the window). It reads 0052's functions only.

## What it does not do

- No SQL Server collection: an instance DBA Dash does not monitor is not shown.
- No Azure SQL Database rows (DBA Dash groups those per Azure server in its Summary; pgvigil leaves them out).
- No write on the DBA Dash side, no DBA Dash procedure executed, no acknowledgement set from pgvigil.
- Nothing outbound beyond the repositories the configuration names.

The driver is [microsoft/go-mssqldb](https://github.com/microsoft/go-mssqldb) (BSD-3-Clause). DBA Dash is MIT-licensed; pgvigil copies none of its code: the table and column names above are read from its published schema.
