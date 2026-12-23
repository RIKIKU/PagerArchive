# ADR 0069: Notifications

## Status

Accepted (owner, 2026-12-17) for what's in the first section below, which the owner decided from mock-ups that day. The decisions after it were left to the builder (Claude) and are marked as such; they're open to change. SPEC.md R93-R93i (section 7.31); A201-A215; migration 00044.

It reverses the decision of 2026-11-17 (SPEC.md section 4, ADR 0037) that the app sends no notifications.

Section 9 ("Admins only, or everyone") and the consequence about choosing Everyone in Notification settings are replaced by ADR 0070: who sees notifications is chosen on the Features page, like every feature being tried out, before either was released. Section 10's reminder is now kept only until 20:00 (ADR 0070, section 9).

## The owner's decisions

Why: "integrations are too hard for most people, so they miss out on notifications; this is the easy way through the web app they can already install". The worry in November was people using the app to turn out. The delay answers it: a notification is always late, says so where it's turned on, and points to the pager or the brigade's alerting app, naming none.

- One Notifications page in the Account menu, just above Integrations, and no button anywhere else. Everything is off until turned on.
- The list is the account's: large events, and aliases, each of which can be paused or removed (with Undo). The switch at the top is for that phone or browser only. Desktop browsers too.
- Adding finds an alias by capcode, name or agency, with about how many a day it would have sent last week. From about 20 a day it takes a second tap; nothing is blocked. A capcode with no alias can't be added (the page offers the alias request there already is). A range is never offered; a capcode in one can be added on its own.
- Emergency pages only, one for each job and person, named after the first alias paged. Large events once, when they open.
- Sent one minute after the page. Admins can set 1 to 60 minutes, never 0.
- It says the alias, the type of job, the suburb and the time; for a large event its area, number of jobs and start. Never a street address, page text or a capcode.
- An iPhone is walked to its home screen first. Blocked notifications are explained. A deleted alias goes from the list and the page says so; a renamed one stays.
- Left out: choosing event types, saved searches, and more notices as an event grows.

Two more, later the same day:

- **Admins first.** To try them in production on real phones before others see them: "we could use a feature flag to hide it in prod till it's ready". A setting in the app, Admins only to begin with, then Everyone, with no restart or release. While it's admins only, nobody else sees a trace.
- **A last message before they stop.** A device's notifications end with its session after 30 days without opening the app, and nobody was told. One reminder goes to that device about 3 days before, in the daytime (9:00 to 20:00), since opening the app then keeps them going with no sign-in.

## The builder's decisions

### 1. Web Push, written with the standard library

Web Push is the only way a web app reaches a phone that isn't open, on Android and iPhone alike. It needs three things: the message encrypted for the browser (RFC 8291, `aes128gcm`), a signed token that says which server sends it (VAPID, RFC 8292), and an HTTPS request. Go's standard library has ECDH, ECDSA, HKDF and AES-GCM, so it's about 200 lines with RFC 8291's own test vector as a check. The Go libraries for it are as small, rarely released, and would still need the guard below put inside them. So: no new dependency.

### 2. The server's key pair looks after itself

Push services know a server by its VAPID key, and a subscription works only with the key it was made for, so it has to last. The API makes a pair the first time it starts with `INTEGRATION_SECRETS_KEY`, and keeps it in the database, sealed with that key as integrations' secrets are (ADR 0006 §4). An upgrade needs no step.

- **Rejected: a key in `.env`.** It would be a manual step, and one more thing to lose.
- **Changing `INTEGRATION_SECRETS_KEY`** with the old one in `INTEGRATION_SECRETS_KEY_OLD` seals the pair and the devices again. Devices carry on.
- **Losing it** makes the old pair unreadable. The API makes a new one and says so in its log; devices turned on with the old one show as off until they're turned on again. Lists are kept. Putting the right key back brings the old devices back.
- **A backup** has the sealed pair, the sealed subscriptions and the lists. **A restore** beside the same `.env` carries on where the backup was; a device turned on since has to be turned on again. What was waiting when the backup was made is far too late by then, and isn't sent.

### 3. Who gets them

- **A device belongs to the session that turned it on**, as a row that goes with the session's. Signing out, deactivating someone, deleting an account, Authentik's back-channel sign-out and a session unused for 30 days all end a session already, so all of them turn the device off with nothing more to remember. Signing out also drops the browser's own subscription and takes down what it's showing.
- The cost: someone who doesn't open the app for 30 days is signed out, and stops getting notifications. The owner's reminder (section 10) tells them first. The alternative, devices that outlive sessions, would go on sending the archive's news to a phone nobody is signed in on. `docs/phone.md` says it.
- **Signing in again** on the same browser keeps it on for the same person (Authentik's sign-in replaces the session). Anyone else turns it off.
- **Everyone who can sign in sees every page**, so there's nothing to check per alias. Whether the account is active, the session is live and the entry is still wanted are checked when a notification falls due, and again as each is sent.

### 4. Nothing lost, nothing twice, nothing old

- The row for each person to tell is written **in the transaction that stores the page**: both are there or neither. The delay is in the row, from the server's clock, so a receiver's fast clock can't shorten it. Nothing is sent from that transaction.
- **A restart** finds the rows as they were. Sending marks a row before the request and deletes it after, so a send that was cut off isn't known to have arrived and **isn't repeated**: better one missed than two for one job. One refused, or never connected, is tried again.
- **Old pages:** a receiver that was cut off delivers hours of pages at once. One sent over **5 minutes** before it's stored tells nobody, the limit integrations have too. A notification still not sent **15 minutes** after it was due is dropped: long enough to ride out an upgrade or a push service's bad few minutes, short enough that "Paged 14:05" is still news. Push services are told the same limit, so a phone that's off gets nothing stale when it's back.
- **One for each job:** what was told is kept for 30 days, so a page for the same job next week says nothing again.

### 5. Never in ingest's way

Sends go from a worker of their own, 32 at a time, each with its own time limit, and wait on nothing the rest of the API uses. Ingest writes the rows in one statement that looks up the page's alias. Measured on 4,562,500 made-up pages: see A210's numbers in the pull request and, from then on, in A75's job.

Integrations aren't touched. They still send at once.

### 6. What the server will send to

A browser hands the server an address to call, so anyone who can sign in could hand it any address. It goes through the integrations' guard (R51): public addresses only, checked when it's turned on and again at each connection, `https` on port 443, no redirects, the answer's body ignored. There's no list of known push services, since browsers differ and add new ones, and the admins' allow list for integrations doesn't apply: a push service is never private. The API needs to reach the internet on 443, as it does for hosted integrations.

Limits, far above ordinary use: 10 devices a person (an eleventh turns off the oldest), 200 aliases, 20 turn-ons an hour.

### 7. What others can see

The push service (Apple, Google, Mozilla or Microsoft, whichever made the browser) sees that this server sent that browser something, when, and the site's address. It can't read it. The one thing that could hint is length, so every message is padded to the same. The tag that stops a phone showing one job twice is inside the encrypted part, and the header that lets a newer message replace an older one is a hash.

The push address is a secret of sorts (whoever has it and the keys can send), so it's stored sealed, beside a hash to find it by. Neither it, the keys nor what a notification says is ever logged, counted or returned by the API. Logs and `/metrics` have results only (R93g).

On the phone, the notification is on the lock screen unless its owner has set otherwise. That's why it has no address or page text.

### 8. The smaller ones

- **"About how many a day"** counts last week's jobs with an Emergency page to that alias (a page with no job number is its own), divided by 7. The device's switch shows the whole list's, each job once.
- **Type of job** is the event type's label from the profile, or its category, unless that's "Other". **Suburb** is the parsed locality, or the one found for the address. A large event's **area** is from the profile's first layer of areas, "X and 2 more" when it has several.
- **A capcode with no alias sends nothing**, even inside a range that was deleted since.
- **Where an entry goes when aliases change:** a capcode given its own alias becomes that alias's entry; one left with no range goes, and the page says so, as for a deleted alias.
- **No PowerShell.** The routes are for a person's own browser, so the module has no commands for them.
- **No alert.** Sends are best effort, and a failed one isn't the operator's emergency. The metrics are there to look at.

### 9. Admins only, or everyone

- **The server decides**, on every request and from the account as it is then, so an admin who stops being one loses them at once. The routes are refused with the same answer as a path that doesn't exist, the settings' routes too, since "admins only" there would say what's being hidden. The account (`/api/v1/me`) has a `notifications` member only for those they're for; the menu goes by it. The app's pages ask the server as they open, and show what an address with no page shows.
- **What can't be hidden:** the app's own files, the same for everyone, hold the pages' code, and this repository is public. Someone who reads those can learn the feature exists, but not use it.
- **A menu already drawn** keeps its entry until the app is next loaded. The page behind it is gone at once.
- **When sending**, it's read as a page's rows are written, as they fall due, and as each delivery is claimed, retries included. A page that comes while they're closed writes no row for the others, so opening them sends nothing old.
- **Closing deletes nothing.** Sending looks past the others' lists and devices. One thing can be lost meanwhile: a browser that changes its own push address can't say so, and shows as off when they're opened again, until it's turned on.
- **Service accounts** aren't admins here. They have no notifications of their own, so `404` while it's admins only costs them nothing. The settings they read as they read every admin setting: only admins have service accounts.
- **Anything stored but "everyone"** is admins only, as is nothing.

### 10. The reminder

- **How a session is renewed** (R40): any request with its cookie, at most once an hour, makes it end 30 days from then. The service worker makes no request when it's pushed a notification or when one is dismissed, so neither renews anything. A tap opens the app, whose requests do, and that's the point of it. One thing renews a session with nobody there: a browser changing its own push address, which the service worker tells the server. It's rare, and that device is reminded later instead, so it's left.
- **Once for each end.** The device keeps the session's end it was last reminded of, written in the transaction that queues the reminder. Opening the app moves the end, so the next time it's left to run down is another. A restart finds the same end, and one cut off as it was being sent isn't repeated, as for jobs.
- **When:** from 3 days before, when it's next between 9:00 and 20:00 in the deployment's time zone, so 2½ to 3 days before. Someone who gets them only later (notifications opened to everyone with a day to go) is told then.
- **It has until the session ends to arrive**, not 15 minutes, at the push service too: a phone that's off for a day still gets it, perhaps at night if that's when it's turned on. A failed one is tried again soon, then hourly, never at night.
- **Checked again as it's sent:** the session's end is still the one it's about, something is still turned on, and notifications are for them.
- **It's a delivery with no page**, in the same table and through the same sender as the rest, so the guard, encryption, padding, results and log are the same. How long the push service is asked to keep it is longer than a job's, so it could tell the two apart. It can't read either.

## Consequences

- An upgrade needs nothing done: the migration adds empty tables, and the key is made at the next start if `INTEGRATION_SECRETS_KEY` is set. Where it isn't, the page says notifications are off.
- After the upgrade only admins have them, until one chooses Everyone in Administration, Notification settings.
- The server makes connections to Apple's, Google's, Mozilla's and Microsoft's push services once people turn devices on. Until then, none.
- The API now holds something about what each person is interested in: their list. Only they see it. It goes with their account.
- The app's service worker now handles pushes. It still keeps nothing but the shell (R90a).

## Addition (2026-12-22): each entry's event types (R93j)

### The owner's decisions

The owner, 2026-12-22, all settled before building:

1. **Per entry.** Each entry on a person's list gets its own filter, so one busy station can be "structure fires only" while another sends everything.
2. **Categories only.** The choices are the network profile's event categories (R5), shown as ticks with their names. Every category is ticked by default, so existing entries behave exactly as before, and so does a new one until someone unticks something. Raw event-type codes aren't offered; integrations keep them.
3. **A job whose type changes** still notifies once per person, at the job's first page that matches the entry's filter, with the delay, the 5-minute MaxAge skip and the 15-minute Late drop working for that later page. A job already notified never notifies again.
4. **Pages with no event type, or a type in no category, always pass**, so a missing field never hides a page.
5. **Large events aren't filtered.**
6. **The Features gate** (R94) still applies to everything.
7. **Storage:** whichever keeps "all ticked" the default for categories the profile adds later, explained here.

### The builder's decisions

- **The unticked categories are stored**, as `notification_entries.categories_off` (`text[]`, empty by default). An empty list means "everything", which is what every entry had before, so the upgrade writes nothing; a category the profile adds later isn't in anyone's list, so it's ticked for every entry without a write, as decision 7 asks. Storing the ticked ones would have needed every entry rewritten whenever the profile gained a category, and a "none chosen means all" special case besides. A name the profile drops or renames is left in the list and counts for nothing: it matches no page, and the page and the API show only the profile's current categories. The next change to that entry's filter drops it.
- **The migration** (00046) adds the column with a constant default, which PostgreSQL 11 and later record in the catalog only: no row is rewritten, and its lock is held for an instant, whatever the table's size (R91a). The table is one row per entry anyway, not per page.
- **A page's category is worked out in Go**, by `pipeline.Category`, the same function the message list, reports and integrations use (R49), and handed to the queueing and sending queries as one value: the category, or NULL for a page with no event type or one whose category isn't one of the profile's ("Other"), which every filter passes. The queries ask `category IS NULL OR NOT category = ANY (categories_off)` of the entry the page matched. Profiles map codes to categories with prefix patterns, which SQL can't share with the rest of the app without a second copy of the rule.
- **"First matching page" falls out of what was there.** A job notification is a row written per page, per person, skipped once the person has been told of the job. A page that doesn't pass writes no row, so nothing marks the job as handled, and its next page that does pass writes one, with its own due time from its own storing (the delay), its own MaxAge check against its own sent time, and its own Late cut-off. Two passing pages waiting together still send one, as before: the first sent marks the job told, and the other is skipped as it falls due.
- **Checked again as it's sent.** Sending asks the filter again (`StillWanted`), as it already asked about pausing, so unticking a category during the delay stops what's waiting.
- **One change route.** `PATCH /api/v1/notifications/entries/{id}` takes `paused`, `categories_off` or both; what's left out is unchanged, and a body with neither is refused (422). An unknown category, "Other" among them, is refused (422, `bad_category`). Adding takes `categories_off` too, so Undo puts back an entry as it was. The list answers with `categories` (the ticks, in the profile's order) and each entry's `categories_off`.
- **Moves keep it.** An entry that follows its capcode to a new alias, or back to the capcode when the alias becomes a range (R93b), keeps its filter.
- **On the page**, the control is a text button with the filter icon, "All event types", "N of M types" or "No event types", muted while everything's ticked and in the accent colour while something isn't, in its own column on a desktop and under the entry's line on a phone. It opens a sheet of ticks, each a whole 44 px row, saved as it's changed, like the page's switches, with Tick all when something's unticked. A network profile with no categories shows no control.
- **Categories have no icons of their own.** A network's category names come from its profile, so the app can't know which picture fits "Structure fire"; the control carries the filter icon. Giving profile categories an optional icon is a possible later change.

### Consequences

- The upgrade runs one instant migration and needs nothing else: every entry sends what it did, until its owner unticks something.
- Each stored page reads its event type once more while its notifications are queued (a primary-key lookup in the same transaction), and each due notification once more as it's settled.
