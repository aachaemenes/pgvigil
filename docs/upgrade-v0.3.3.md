# Upgrading to v0.3.3

v0.3.3 is a security release with one fix. If you run a version before v0.3.2, read
[Upgrading to v0.3.2](upgrade-v0.3.2.md) first: its steps and its limits hold for this version too.

## What was wrong

pgvigil's schema read keeps the definitions of your views, columns, functions and indexes, to show what changed. Such a
text can hold a password: a view that opens a `dblink` connection, a column's or an argument's default, a function's
`SET` clause, an index over `pgp_sym_encrypt(...)` with its key.

Every version before this one stored that password. v0.3.2's `pgvigil migrate` masked the ones already stored, but the
next hourly read stored them again and recorded a change of the definition that never happened. The same `migrate` could
also cut the end off a view that only names a password in its own words.

Anyone who may open the Schema or the Indexes page, or read the repository, could see such a password. **If one of
yours stands in a definition, change it.** Backups of the repository still hold the old text.

## What changes

- A password or a key inside a definition is stored as `<masked>`, and the text around it stays. The read masks it, so it
  stays masked.
- `pgvigil migrate` masks the definitions already stored, their history and the indexes', for every instance, also for one
  no configuration file names.
- An index whose definition holds a key shows no undo script, since the script would need the key.
- A change of such a password alone is no longer recorded as a schema change. The first read after the upgrade records no
  change either, except for a definition longer than 20,000 characters that held one: it shows one change.

## The upgrade

1. Stop every collector and every `serve`, on every host, and put the new binary in place on all of them. `migrate`
   refuses to start while it sees an older one connected to the repository, v0.3.2 included.
2. Back up the repository.
3. Run `pgvigil migrate -config <file>` as the repository owner. From v0.3.2 one run is enough, whatever the number of
   collector hosts. From an earlier version, run it once for each collector host's file.
4. Start the collectors and `serve`.

To look for passwords before the upgrade, run this on the repository. It lists definitions to read, not findings:

```sql
SELECT i.name, o.datname, o.kind, o.identity
  FROM pgvigil.schema_objects o JOIN pgvigil.instances i USING (instance_id)
 WHERE o.definition ~* '(password|passwd|pwd|secret|sslkey)\s*[=:]|://[^/\s:]+:[^@\s]+@|(encrypt|decrypt|hmac)\w*\s*\(|password\s+(e?''|\$)';
```

## What it does not cover

A password that pgvigil cannot recognise as one, for example a plain literal in a column's default with no word that
names it. The README lists the known limits. Where no definition may be kept, set `query_text: none`.
