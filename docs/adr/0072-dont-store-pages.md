# ADR 0072: Don't store pages

## Status

Accepted (owner, 2026-12-22) for the decisions in the first section. The rest was left to the builder (Claude) and is marked so; it's open to change. SPEC.md R96-R96e (section 7.34) added; P2, R27 and R29 amended; A234-A239.

## Context

Some templates cover pages the operator must not keep at all. Marking their aliases ignored (R27) only hides the pages: they are still stored, searchable by admins, kept in backups and sent to integrations. The network profile's ignored capcodes (R16) do drop pages, but changing them takes a profile change and a restart, and they are a list of capcodes, not the aliases and ranges an admin already keeps up to date in the app.

R27 said "dropping pages stays the network profile's job" (owner, 2026-10-10), and R29 that templates never gate storage. **This ADR reverses both, for this one setting.** Everything else about R27 and R29 stands.

## The owner's decisions (2026-12-22)

1. **Drop, don't hide.** A covered page is dropped at ingest, as an ignored capcode's is (R16): not stored, shown, sent to integrations or notified.
2. **Template-level, admins only**, on the Templates page. Alias requests never carry it. It covers every alias on the template, range aliases included.
3. **Asked first, then a background deletion.** Turning it on shows how many stored pages it deletes and asks to confirm; a long job (R91) deletes them, pauseable and resumable, surviving a restart, with its progress where it was turned on. Turning it off restores nothing, and the UI says so before it's turned on, and that backups keep old pages until they age out.
4. **Notifications and integrations stop.** Waiting reminders for deleted pages don't fire. No orphans.
5. **Capcodes with no alias aren't covered.** Adding an alias to, or moving one onto, a template with it on, and changing such an alias's capcode or pattern, use the same count, confirm and delete. Ingest reads the current state.
6. **Audited**: who, when, what; the job records how many pages it removed.

## The builder's decisions

1. **Its own outcome, `not_stored`.** Ingest counts a dropped page under a new outcome beside `ignored`, not as `ignored`, because `ignored` already means R16's profile list and the two are changed in different places; an operator looking at the metric should be able to tell which dropped it. The client's last-seen time is updated first, as for R16. The page goes through redaction and the alias lookup before it's dropped (nothing is written), so the check sees the same normalised capcode the aliases do.
2. **Coverage is "any alias on such a template matches"**, not "the alias precedence picks belongs to such a template". A capcode in a covered range is dropped even if a more specific alias on another template names it. **Why:** the setting is about what must not be kept; letting a second alias quietly exempt a capcode would leak pages the operator meant to drop, and adding that alias isn't asked about. Owner to confirm.
3. **No cache.** Ingest asks the database (`CapcodeNotStored`) inside the save transaction for every page, as it already asks for the page's aliases. The importer caches aliases per batch for parsing, but its drop decision is made in the same transaction, so it too sees the current state.
4. **No page slips through a change.** Ingest takes a shared advisory lock (`dont store`) in its save transaction before the check; a change that covers more capcodes takes it exclusively before counting, then commits the setting. So a page either commits before the count (and is counted and deleted) or checks after the change (and is dropped). Ingest waits for the count's length, a fraction of a second per template on a production-sized archive with the capcode index.
5. **One deletion run at a time**, a single row in `dont_store_runs` (`running`, `paused`, `stopped`, `finished`) with its total, how many it has deleted and the last page id it reached. A later change that covers more pages while it runs restarts it from the start, keeping its count of deleted pages, so one row says what it has done. It deletes 500 pages a batch, oldest id first, each batch one transaction with everything kept about them (receptions, deliveries, notifications, album and large-event entries, areas and localities, by the foreign keys' cascades and explicit deletes). It deletes only pages still covered when it reaches them: **turning the setting off part way leaves the rest** (the live condition is checked, not the count taken at the start).
6. **Notifications and deliveries are cancelled when it's confirmed**, in the same transaction as the change, not by the job: a reminder due in a minute shouldn't wait for the job to reach its page. Pending integration deliveries become `cancelled`; waiting notifications are deleted.
7. **Tidying afterwards, as retention does**: large events left with no pages are deleted and the others' spans refreshed. Albums emptied by it are left as they are (they say they're empty). No explicit `VACUUM`: autovacuum and the nightly run handle it, as for retention.
8. **Audit is in the log and the run's row**, not a history table: template changes have no history (R64). The change logs `template dont store changed` with the template, the admin, whether it's on, and how many pages it covered; the job logs its start, progress every 30 seconds and finish; its row keeps who started it, when, and how many it deleted.
9. **Metrics**: `pagerarchive_dont_store_running`, `_state`, `_run_messages`, `_run_messages_done`, `_run_started_timestamp_seconds`, and the ingest outcome `not_stored`. Requests and load has a row for it at the bottom, as for the re-parse and retroactive redaction: state, progress, deleted per minute, time left and a graph of each run (2026-12-31, A241).
10. **API**: `PUT /api/v1/admin/templates/{id}/dont-store` `{dont_store, confirm}`; without `confirm`, turning it on answers 409 `confirm_delete_pages` with `pages` (even when it's 0, so the browser always asks). Alias add and edit take `confirm_delete`, approving a request takes an optional `{confirm_delete}` body, and the import `confirm_delete`; each answers the same 409 when it covers stored pages. `GET /api/v1/admin/dont-store` and `POST …/pause|resume|stop|start` drive the job. Alias add and edit also take `dry_run`, which answers `{pages_to_delete}` and changes nothing (2026-12-31, A240). The PowerShell module asks before such a change as `ConfirmImpact` High does, with the count, and resends it with `confirm_delete`; `-Force` or `-Confirm:$false` goes ahead without asking, and `-WhatIf` uses the dry run to say the count (2026-12-31, A240).
11. **Migration 00047** adds a `boolean NOT NULL DEFAULT false` column (instant on PostgreSQL 11 and later) and the empty `dont_store_runs` table; nothing is rewritten.
12. **Measured** on the development VM (`TestA236DeletionMeasured`, run with `PAGERARCHIVE_DONTSTORE_MEASURE=1`): 1,000,000 made-up pages with a reception each, 50,000 of them covered. Counting them took 93 ms, confirming 70 ms, and the deletion 13.3 s (about 3,700 pages a second, 100 batches), while a page arrived through the API every 100 ms: 35 stored, 35 not stored, the slowest answered in 316 ms. No covered page or orphaned reception was left. At that rate a 10-year archive (R33b) with a tenth of its pages covered, about 450,000, takes about 2 minutes, well under R91's 30, but it is built to R91 anyway, since a slower disk or a larger share can take longer.

## Consequences

- An admin can stop keeping a template's pages from the browser, with no profile change or restart, and the archive is cleaned in the background.
- P2 has a second exception, R27's "dropping stays the profile's job" and R29's "never gate storage" have one each.
- Deleted pages are gone from the app; backups keep them until they age out (R85), as the UI says.
