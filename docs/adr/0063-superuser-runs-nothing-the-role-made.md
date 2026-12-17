# ADR 0063: The superuser runs nothing the API's role made

## Status

Proposed (the implementer's calls, 2026-12-14), approved for implementation by the owner the same day after a security review. SPEC.md R84q; A186. No migration.

## Context

Since ADR 0033 the API connects as its own role, `pagerarchive`, which isn't a superuser. It owns PagerArchive's tables and functions and has `CREATE` on the `public` schema of its database, because its migrations make new objects there.

The deployment still opens superuser sessions in that same database: the backup service (each night's dump and counts, Back up now, the restore), backup-check's restore of each night into its throwaway server, the automatic upgrades' reads (the migrations' version, the extensions' versions, recent pages), `api-role.sh`, and the commands the docs and alerts give an operator. Authentik's role, and a companion app's, own the `public` schema of their databases in the same way, and the backup service's sessions go there too.

A superuser session with the default search path (`"$user", public`) resolves names in `public` as well as `pg_catalog`. Where `pg_catalog` has no exact match for an operator or function call, one in `public` wins, so an object another role made there can run with the superuser's rights inside a query that only seems to read the catalogue. This is the well-known pattern behind CVE-2018-1058. The superuser's sessions here also read tables the role owns, and a restore loads rows into them. Code the role attaches to its tables (a CHECK constraint, a generated column, a cast its own column type has, a view in place of a table) then runs as whoever runs the query, the superuser, not as its owner. So a flaw in the API that gave someone the role's rights (SQL injection, or code in its container) could have been turned into the superuser's at the next backup, and with it Authentik's database and the database server. That is the boundary ADR 0033 drew.

## Decisions

### 1. Every superuser session finds what it calls in `pg_catalog` only

Each one gets the same options, through libpq's `PGOPTIONS`:

```text
-c search_path=pg_catalog,pg_temp -c restrict_nonsystem_relation_kind=view,foreign-table
```

`search_path=pg_catalog,pg_temp` means an operator, function, type or cast's function is looked for in PostgreSQL's own catalogue, never in `public`; `pg_temp` last means a temporary table can't stand in for a catalogue one. `restrict_nonsystem_relation_kind` (PostgreSQL 17, and the security releases of 12 to 16 since August 2024; `pg_dump` sets it itself) refuses to expand a view or read a foreign table that isn't the system's, so a view can't stand in for a table. The image is PostGIS on PostgreSQL 18 (`compose.yaml`), so every server the scripts reach has it.

It's one mechanism, one text, given everywhere: `backup.sh` exports it at the top, so every `psql` and `pg_dump` it runs has it; `auto-upgrade.sh` and `api-role.sh` pass it to `docker compose exec` with `-e PGOPTIONS`; the first-start scripts give it to each `psql` on its own (not exported: the image's start-up runs its own scripts after ours, and PostGIS's `CREATE EXTENSION` there needs the default search path). A unit check (A186) finds every `psql`, `pg_dump` and `pg_restore` in those scripts and fails on one without it, and on a superuser `psql` in the docs or the alert rules without it.

`pg_restore` gets the search path only. It sets its own empty search path anyway, and a materialised view's data is restored by refreshing it, which needs the views it reads: a companion app's dump with one would fail backup-check otherwise.

The SQL files the superuser runs (`api-role.sql`, `metrics-role.sql`, `unexpected-objects.sql`) also set `search_path = pg_catalog, pg_temp` at their top, so they're safe however they're run. `api-role.sql` now names the schema its extensions go in (`SCHEMA public`): with `pg_catalog` the only schema in the path, a bare `CREATE EXTENSION` would put a new one there. And the scripts build names with `format()` rather than `||`, which is where the ambiguity was.

### 2. A read of one of PagerArchive's tables runs as its owner

The automatic upgrades read `goose_db_version` (their fingerprint) and `messages` (the page check). Those queries now name the table with its schema, and `dbq` takes the table's name: if its owner isn't a superuser, the query runs after `SET ROLE` to that owner, the API's role. Then a cast or check of the role's runs as the role. `restrict_nonsystem_relation_kind` covers a view put in the table's place (`dbq`'s owner lookup finds only ordinary tables). On an install whose API is still the superuser, the owner is the superuser and nothing changes.

The backup's counts read every table, but only `count(*)`, which reads no column, so they run nothing of a table's owner's.

### 3. A restore runs a dump's objects as the role that owns them

`restore_dump` in `backup.sh` restores a dump in three passes, from `pg_restore -l`'s list:

1. as the superuser, the definitions the superuser owns (extensions, their schemas);
2. as the dump's role (`pg_restore --role`, so `SET ROLE`), everything that role owns: its tables, data, indexes, constraints and triggers;
3. as the superuser, the rest of the superuser's entries (an extension's own rows, such as `spatial_ref_sys`).

The dump's role is the one owner besides the superuser, and only when no table is the superuser's: PagerArchive's dump gives `pagerarchive`, Authentik's `authentik`. A dump with no such role (an install whose API is still the superuser) or a mixture of both is restored in one pass, as before: there the API is already the superuser, so there is nothing to keep from it. Before pass 2 the role gets `CREATE` on `public` if it hasn't (it's made with `NOLOGIN` if it doesn't exist; `api-role.sql` runs afterwards, as before). The documented restore runs each pass in its own transaction, so one that fails leaves the database part restored, and the message says to `down -v` and run it again, as for any failed restore.

backup-check restores each night's dumps the same way, into its throwaway server, so the nightly check exercises the restore that would be used. That includes a companion app's dump, when one role owns it.

### 4. Look for what the migrations didn't make, and say so

`deploy/postgres/unexpected-objects.sql` lists, in PagerArchive's database, every operator, view, materialised view, foreign table, cast and conversion outside the system schemas, every function that isn't one the migrations make, and any of theirs whose definition (the md5 of `pg_get_functiondef`) isn't theirs ("changed function"). An extension's own objects are never listed. One line per object, kind and name; nothing when all is well. A186's database check fails when a database fresh from the migrations lists anything, and prints the list to paste, so a migration that adds or changes a function changes the file in the same pull request.

- The backup service runs it before every backup. When there's anything, it logs one warning with how many and their names (the first 20, cut to the characters a name may hold), never a row. The backup goes on: refusing would leave an install without backups, which is worse.
- An automatic upgrade's pre-upgrade backup prints that warning, and the upgrade's log repeats it (`step` `backup`, `result` `unexpected-objects`, level `warn`), so it reaches Loki on an install with the example monitoring stack.
- `api-role.sh` prints them, before it changes anything.
- `docker compose exec backup pagerarchive-backup objects` prints them on demand and fails (3) when there's any, so the PostGIS update's documented command, `… objects && … ALTER EXTENSION … UPDATE`, stops before running the update.

Only PagerArchive's database is checked. Authentik's makes its own objects, which change with its releases, and a list of them would be wrong after an Authentik upgrade; decision 1 already keeps our sessions there from running them.

### 5. The role keeps `CREATE` on `public`, for now

(Since then: PagerArchive has its own schema, and the role loses `CREATE` on `public` with the move to it. ADR 0068.)

The alternative is to give the API a schema of its own (`pagerarchive`, owned by the role), move its tables there, and revoke `CREATE` on `public`, so a superuser's default search path never reaches anything the role can write. That is the fuller fix, and it is the follow-up. It isn't in this change because it touches every migration and query that names a table without a schema, the API's connection settings, `goose_db_version`'s place, the backup's per-table counts (`public.messages` in each night's `counts.tsv`, which a rollback compares with an older release's), the restore, and every install's upgrade path, A77 from the previous release and production included. A security release goes out 30 minutes after this merges, so it carries only what can be shipped safely now: decisions 1 to 4, which need no migration and change nothing the API does.

What the schema move would still add:

- **A PostGIS update by hand.** `ALTER EXTENSION postgis UPDATE` runs the extension's own update script as the superuser, with the extension's schema, `public`, in its search path, whatever the session's options say. Until the role can't create there, the defence is decision 4: the documented command checks first and stops if anything is there.
- Defence in depth for anything not covered here: a future script that forgets the options, or a superuser session an operator opens by hand without them.

## Consequences

- A flaw in the API stays a flaw in PagerArchive's own data, as ADR 0033 intended: the nightly backup, Back up now, a restore, the automatic upgrades and `api-role.sh` run nothing the role made with more rights than the role's.
- An install that already holds such objects (one compromised before this release) is told: every backup's log names them, and so does the automatic upgrade's log, and `api-role.sh`. docs/deploy.md, "Unexpected objects", says what to do.
- The release with this change is installed by the previous release's automatic upgrade script, which still runs its own fingerprint and pre-upgrade backup the old way, once. After it, `pagerarchive-backup objects` should print nothing; anything it prints was there before.
- A superuser command typed by hand without the options can still pick up the role's objects. The docs show the options on every one, and say why ("Running SQL as the superuser").
- A function a migration adds or changes means a new line in `unexpected-objects.sql`; the database check says which.
- A PostgreSQL major upgrade may print a function's definition differently. Then the migrations' functions show as "changed function" until the list is updated, and A186 fails first in CI, before such an image is released.
- A restore runs in three transactions rather than one.
