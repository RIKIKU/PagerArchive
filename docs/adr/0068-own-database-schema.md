# ADR 0068: PagerArchive's own database schema

## Status

Proposed (the implementer's calls, 2026-12-15). The owner approved starting it the same day; nothing here merges until the owner says so. SPEC.md R84r; A196 to A199. No migration: 00044 stays free.

## Context

ADR 0063 stopped everything the deployment runs as the PostgreSQL superuser from finding anything in `public`, where the API's role can create objects, and named the fuller fix as the follow-up: a schema of PagerArchive's own, `pagerarchive`, owned by the role, with its tables and functions in it, and no `CREATE` on `public` for the role. Then a superuser's default search path never reaches anything the role can make, for a PostGIS update run by hand and for anything ADR 0063's options don't cover.

It touches every install's data, so this ADR is about who moves the tables, when, and the way back. Everything below marked "tried" was run on PostgreSQL 18 with PostGIS 3.7, with the released v1.40.0 image and files where they're named, and a million made-up pages.

## What was found first

**The move itself is small.** `ALTER TABLE … SET SCHEMA` changes the catalogue only. A table's indexes, constraints, triggers, row type, TOAST table and identity sequences go with it; functions are moved one by one; there are no types, views or sequences of their own today, and the SQL handles them. Functions refer to each other in two ways, and both survive: the SQL-standard bodies (`RETURN …`) are bound to the objects themselves, and the PL/pgSQL ones look names up in the caller's search path. Expression indexes are bound to their functions.

**An upgrade can't do it.** Three things, each enough on its own:

1. *The previous release's script checks the new one.* An automatic upgrade to this release is run by v1.40.0's `auto-upgrade.sh`, whose health check counts new pages in `public.messages` by that name (R84f). With the table gone from `public` the count comes back empty, which it reads as no pages: after `AUTO_UPGRADE_PAGE_WINDOW` (30 minutes) it rolls back, on every install busy enough for the check to count, and the restore loses the pages stored meanwhile. A view in the table's place doesn't help, as ADR 0063's options refuse to expand one.
2. *The API can't.* Its role may not create a schema (it has no `CREATE` on the database), nor take its own right on `public` away. The move needs the superuser, and an upgrade runs nothing as the superuser in a database that exists.
3. *The schema can't be made ahead of the move.* The migrations look for `goose_db_version` in the first schema of the search path that exists. With an empty `pagerarchive` there and the tables in `public`, they find no migrations and make a new, empty archive in it, which the API then serves.

## Decisions

### 1. One release reads either place; the move is a step of its own

This release works with the tables in `public` or in `pagerarchive`: the API, the backups and restores, and the automatic upgrades. No upgrade moves them. An operator does, afterwards, with `deploy/postgres/api-role.sh own-schema`, as ADR 0033's switch to the role is made (the owner's decision then: one existing install, switched by hand with a script, not by an upgrade; a release must run unchanged on one that hasn't switched).

So the upgrade to this release, its health check and its rollback are exactly as before, and the move is made when nothing is being upgraded, with its own check and its own undo. That is what makes it safe in one release. The options refused:

- **The API moves them at start, or a migration does.** Not possible, as above.
- **Two releases: one that reads either place, then one that moves the tables during its upgrade.** An install that skips the first (automatic upgrades go straight to the newest release) is back to reason 1, and something would still have to run as the superuser during an upgrade.
- **A one-shot service, or the backup service, moves them.** The owner refused a privileged step that runs by itself for PostGIS's updates (ADR 0033); and a one-shot container that has exited fails the health check's "every service is running".
- **`auto-upgrade.sh` moves them an hour after a good upgrade.** It would work, and could come later if leaving the step to the operator proves a mistake. It isn't worth it for the installs there are.

**Cost:** an install that never runs it keeps the role's `CREATE` on `public`, with ADR 0063's protection and a warning on every start.

### 2. A new install starts in its own schema

`api-role.sql`, which the database's first start runs before the API's, makes `pagerarchive` when the database has no table in `public` but an extension's. The migrations then make everything in it. The same file gives the rights that go with where the tables are, whenever it runs (first start, `api-role.sh`, a restore): with the tables in `pagerarchive`, `USAGE` on `public` and no `CREATE`; with them in `public`, `CREATE` there as before. It never makes the schema beside tables in `public`, for reason 3.

An install whose API connects as the superuser from the start (no role in `.env`) has its tables in `public`, as before.

### 3. Names resolve by the connection's search path

The API sets `search_path` to `pagerarchive, public` on every connection, unless its URL sets one. Queries and migrations stay unqualified and work in either place, and the extensions' functions, types and operators are found in `public`, which the role can use. It's set by the API rather than left to PostgreSQL's default (`"$user", public`), which would find the schema only for the role of that name, not for a superuser.

Qualifying every name was refused: every query and 43 migrations would change, and an unmoved install would need the other name. A default set on the role or the database was refused too: one on the database would put a schema the role can write to in the superuser's path, which is what this is meant to end.

The default does have one use: v1.40.0, connecting as the role, finds the moved tables through `"$user"`.

`goose_db_version` moves with the tables. The migrations look for it in the first schema of the path, so it has to.

### 4. The move: one transaction, online, checked, undone if wrong

`deploy/postgres/own-schema.sql` runs as the superuser, followed by `api-role.sql`, in one transaction. It makes the schema, locks every table, moves everything, and fails, changing nothing, if anything of the role's would stay behind. Once committed, the API's connections find the tables by name again; nothing restarts.

- **Locks.** It needs `ACCESS EXCLUSIVE` on every table at once, so it waits for running queries, and new ones wait behind it. It waits at most 2 s for a lock and 100 ms before it looks for a deadlock. PostgreSQL's default is a second, so in a deadlock the move notices first and is the one to give way, not a page being stored. It then lets go, waits 2 s and tries again, 30 times at most.
- **Refused** while a backup runs (its dump reads an older snapshot and would find its tables gone), while an automatic upgrade holds the host's lock (R84m), while the API connects as the superuser, and while the database has objects the migrations didn't make (ADR 0063, decision 4).
- **Checked** afterwards: every table there with its rows, the API's own program opening the database as a start does, and the role able to create beside its tables and not in `public`. If a check fails, the tables are moved back.

Measured (tried): on an install upgraded from v1.40.0 with a million made-up pages, on a busy shared test host. The transaction, with nothing in its way, took 26 to 32 ms (4 runs); it doesn't depend on how many pages there are. The whole command, with its checks, took 2 to 6 s. While it moved the tables, back, and again, 217 pages were posted one after another and every one was stored: median 0.6 s, the slowest 5.6 s, against a median of 2.6 s and a slowest of 4.7 s in the 13 posted just before. With a query of more than 9 s reading the messages, the move gave way twice and went through on its third try, and 67 posts were all stored, the slowest in 3.2 s. So for a moment everything that uses the database waits, and nothing is refused. A background job can meet the move in the middle of its transaction and log one serialization or missing-table error; it runs again at its next turn.

### 5. A start on half an install is refused

With `goose_db_version` in `public` and a schema `pagerarchive` as well, the API stops before its migrations and says why. Nothing PagerArchive runs leaves a database so; this is for a schema made by hand, as the alternative is an empty archive that looks like lost data.

### 6. Backups and restores keep the place

Each night's `counts.tsv` names tables with their schema, and is only ever compared with a restore of the same night's dump, so it needs no translation. A restore puts the tables where they were that night, and then `api-role.sql` gives the matching rights.

A dump of a moved install holds the schema as the role's own, and restoring it as the role (ADR 0063, decision 3) would fail, as the role can't create schemas. So `restore_dump` makes it for the role first. The restore's "this install isn't empty" looks in both schemas.

### 7. Finding what the migrations didn't make

`unexpected-objects.sql` lists the migrations' functions without their schema and expects them where the tables are; one of the same name anywhere else is unexpected. A function's definition is compared with `pagerarchive.` read as `public.`, so one list serves both places.

## The way back

| From | To | What happens |
|---|---|---|
| This release, not moved | v1.40.0, by a failed automatic upgrade | As today. There's no new migration, so nothing in the database differs and it isn't restored; if something else changed it (a newer PostGIS or Authentik), it's restored from the backup made just before |
| This release, moved | `public` | `api-role.sh own-schema undo`: the same one transaction |
| A later release | This one, moved, by a failed automatic upgrade | This release's script runs it and reads the tables in `pagerarchive`; if the later release changed the database, the restore puts them back there (A199) |
| This release, moved | v1.40.0 or earlier, by hand | `own-schema undo` first. Without it, v1.40.0 as the role works (tried: it starts, finds the pages and stores new ones), but its backups' list of unexpected objects and its automatic upgrades' page check are wrong. As the superuser it starts a second, empty archive in `public` (tried). The moved tables aren't touched, but it looks like lost data |

Which night restores into which release (tried, with the documented command):

| Night | Into this release | Into v1.40.0 |
|---|---|---|
| Taken by v1.40.0 | Restores, tables in `public`, and can be moved afterwards | Restores, as before |
| Taken by this release, not moved | Restores, tables in `public` (A198) | Not tried: the dump has the same schema and tables as v1.40.0's |
| Taken after the move | Restores, tables in `pagerarchive`, no `CREATE` on `public` for the role | **Fails**: v1.40.0's restore can't make the schema as the role. It says the dump didn't restore, and the install is left empty. Restore it with this release, run `own-schema undo`, then go back |

## Everything that named tables in `public`

- `backup.sh`: the restore's empty-install check and `restore_dump` (changed); the counts and backup-check's comparison (schema-neutral already).
- `auto-upgrade.sh`: the fingerprint and the page check, before and after (changed: they ask where the tables are each time; the fingerprint includes it).
- `api-role.sql`, `api-role.sh`, `unexpected-objects.sql` (changed).
- `metrics-role.sql` and `locked-accounts.sql`: Authentik's database only, so nothing changes. The monitoring stack reads `/metrics`, never the database.
- The Pagermon import, the other imports and the command-line tools open the database as the API does. The import's staging table is a temporary one.
- The API's own catalogue reads (`messages`' row estimate, the search index's statistics) use the search path's first schema.
- The docs' superuser commands that name a table, and the test scripts that read PagerArchive's tables as the superuser.

## Consequences

- An existing install needs one command after its upgrade, when it suits; until then nothing changes but a warning on each start.
- Once moved, a flaw in the API can make nothing that a superuser's default search path finds. ADR 0063's options stay: they cost nothing, and Authentik's and a companion app's databases still need them.
- A new migration needs no thought about schemas, as long as it names PagerArchive's tables without one.
- Both places have to keep working until installs with tables in `public` are no longer supported. Dropping that is a decision for a later major version.
- A `DATABASE_URL` that sets its own `search_path` is left alone, and then has to name `pagerarchive` itself.
