# ADR 0056: Discarding probably noise, with a quarantine

## Status

Status: Proposed (the implementer's calls, 2026-11-30), for the owner's review on the pull request. The owner decided to discard, with five safeguards, on 2026-11-25 ("If only one receiver hears it and it gets flagged as probably noise, we could just disgard it"; "absolutely agree" to the safeguards). SPEC.md R35i, and P2's one exception; A165-A169. It builds on R35h's "probably noise" mark (#110, migration 00039). It adds migration 00042 and three admin routes, and changes no existing API path, so a release with it is a minor version. The PowerShell module doesn't change.

## Context

R35h marks a page "probably noise" when one receiver alone heard it while another was listening, it matched no format, and nothing else to its capcode was really heard. Everything else about the page stays the same. The owner now wants such pages gone, but discarding can't be undone, so it comes with five safeguards: decide only after the dedup window has closed; quarantine, not deletion; a per-receiver count with an alert; only when two or more other receivers were listening; and off by default, so the badge runs for about a week first.

P2 says every page is stored and shown in full. Discarding is an exception to it, and only the owner can make one. The owner made it on 2026-11-25, so SPEC.md's P2 now names it. The exception only applies while an admin has discarding on, and a discarded page is still kept in full for 7 days.

## Decisions

### 1. Off by default; "earlier" is opt-in

The setting is one row in `settings` (`noise_discard`, JSON). A missing row means off, so a new install and an upgrade both start off. Turning it on records when, and only pages sent after that are candidates. Pages badged before then keep their badge unless the admin ticks "Also discard pages badged before now" when turning it on (the brief: "propose; default no"). Turning it off stops discarding and restores nothing. Turning it on again starts from that moment, so pages sent while it was off aren't discarded after the fact.

### 2. Each page is decided once, 10 minutes after its sent time

R19's dedup window is 10 seconds by receive time. A copy from another receiver that was really listening arrives within seconds. But a page's mark can still change for up to 10 minutes, because leg (b) looks 10 minutes either side. So a page is decided 10 minutes after its sent time, once the window has long closed and the mark has settled. The worker runs every minute, so a page is decided between 10 and 11 minutes after it was sent.

The worker walks the marked pages in order of sent time and ID. It uses a new partial index on `messages (sent_at, id) WHERE probably_noise`, so it never reads the archive's other pages. Its place is kept in `settings` (`noise_discard_place`). Each marked page is decided once, at the place the walk reaches it: a page kept for any reason isn't looked at again. A page that is marked only later (a client's buffered copy of another page arriving after the decision) keeps its badge. That's rare, and it fails safe.

### 3. The rule: two other receivers listening, and nothing has used the page

`noise.Decide` is the rule, a pure function, unit-tested safeguard by safeguard (A165). A page is discarded when all of these hold:

- (1) It's still marked, and heard by one client.
- (2) At least two other receivers were listening. Each has a copy of some page received within 10 minutes either side of the page's sent time, the same test leg (b) uses. Receiving a copy then means the receiver was up and receiving, which is a better sign of health than R39's 30-minute flag. One other receiver isn't enough, because it may be the one with the bad antenna.
- (3) Nothing has used it: no delivery of any status, no large-event membership, and no album.
- (4) An admin hasn't restored it before.
- (5) It was sent after discarding was turned on, or earlier pages were asked for.

The discard itself runs under the page's capcode lock, the one ingest takes. It checks (1) and (3) again in the statement that moves the page, so a copy or a delivery arriving between the decision and the move keeps the page.

### 4. Integrations: keep a page an integration matched (the brief's question)

The brief asked which: decide before integrations fire, or don't discard pages already delivered. I chose **don't discard a page that has any delivery**. Integrations are queued in the same transaction that stores the page, and sent within 5 seconds (R51a). That's before any dedup window could close. Deciding first would mean holding back the alerts of every badged page for 10 minutes, and R51a says a late alert is worse than none. A large event's opening page also has a delivery, and every page in a large event is in `large_event_messages`, so both are kept. Noise goes to random capcodes that integrations seldom select, so few noise pages are affected. A "too old" delivery (a page that arrived late) counts too. It's simpler, and an integration did match the page.

### 5. Quarantine: the page moves out of `messages`

A discarded page is moved into `discarded_pages` and deleted from `messages`. It doesn't get a flag on `messages`. More than 40 queries read `messages` (lists, search, counts, reports, jobs, map, albums, events, integrations, live), and a flag would need a filter in every one, plus in every future one. Moving the page out means nothing user-facing can see it, by construction. The delete cascades, as retention's does: copies, locality and areas go, and the report triggers count its job again (it has none: no format, no job number).

`discarded_pages` keeps the page's rows as `to_jsonb`: the message, its receptions, its derived locality and its areas. Beside them are the columns the admin's list shows and sorts by: receiver, capcode, text, sent time, the receivers listening, when it was discarded, and when it will be removed. Restoring calls `restore_discarded_page(id)`, which puts each row back with `jsonb_populate_recordset`. It uses the same ID (`OVERRIDING SYSTEM VALUE`), and every stored column comes from the catalogue, so a column added after the page was discarded takes its default, and generated columns (`lon`, `lat`) are generated again. A167 compares the whole row, its copies, locality and areas before discarding and after restoring.

A restored page gets a row in `noise_kept`, so it's never discarded again. Restoring tells the live views, which show the page again as an `update`. Discarding tells them too, and an open list drops the page (`remove`), as when a better copy makes a page stop matching a filter (R19a).

The other marks aren't worked out again after a discard. Another page's leg (b) may have counted the discarded page's copy as its receiver listening. That receiver was listening, so the mark still holds.

### 6. P1 covers the quarantine

The quarantine holds page text, so retroactive redaction covers it. In the transaction that finishes a run and saves the rules as applied, `noise.RedactQuarantine` applies the rules to each quarantined page: its list text, the text and dedup hash in the row restore puts back, and its copies' own texts. The quarantine holds at most 7 days of pages, so this is small. A page restored while a run is under way could miss the run, so the restore applies the rules in use first. A redacted page that matched no format isn't parsed again. It had no fields, and the next re-parse covers it.

### 7. Removal after 7 days isn't a long job

Every minute, the same worker deletes quarantined pages whose 7 days are up, 500 at a time. The brief said to make removal a long job if it could be large. It can't take anywhere near 30 minutes. Nothing references `discarded_pages`, so each batch is a plain delete by index. Even a broken receiver discarding a page a second for a week (about 600,000 rows) clears in well under a minute. What's left to do is the table itself, so a restart carries on with nothing lost. It's logged with a count, never a page's details. Retention (R45) leaves the quarantine alone, since 7 days is shorter than any retention period.

### 8. The count and the alert

`pagerarchive_noise_discarded_total{client}` counts discards since the API started, in memory, for every active client, so the endpoint never reads a table of pages (R52). A restart resets it, and `increase()` handles that. `pagerarchive_noise_discard_enabled` comes from the setting. The Clients dashboard has "Pages discarded as probably noise, per hour, by receiver". **Noise burst from one receiver** fires per client when more than 20 pages are discarded in an hour (normal is 1 to 13 a day, the numbers R35h was built on), and the threshold is a setting in the rule. Both mean Grafana's `pagerarchive.config` label changes.

### 9. Administration → Discarded noise

There's one screen, on phones too. It shows the setting, with its explanation and the "earlier" tick box, and the quarantine, newest first, up to 500 pages with the total. Each page shows its sent time, receiver, capcode, full text (P2), why it was discarded (naming the receiver that heard it and those listening), when it will be removed, and Restore. Administration's start page tags it "off", or with how many pages are in quarantine. The routes are `GET /api/v1/admin/noise`, `PUT /api/v1/admin/noise` and `POST /api/v1/admin/noise/{id}/restore`, all admin-only. Restoring a page that isn't in quarantine returns 404. Each change and restore is logged with the admin's ID. Each discard is logged with the page's ID, its receiver and how many others were listening.

## Consequences

- With discarding on, a garbled one-off can't be found by users once it's 10 minutes old, and is gone for good after 7 days unless an admin restores it.
- With fewer than three receivers, nothing is ever discarded. The badge stays, as R35h has it.
- A real page heard by one receiver alone, matching no format, to a capcode nothing else was heard on, while two others were listening, would be discarded. The quarantine and the per-receiver alert are there for that.
- A buffered client's late copy of a page already discarded is stored as a new page.
- The PowerShell module has no cmdlets for this yet. It can be added when wanted.
