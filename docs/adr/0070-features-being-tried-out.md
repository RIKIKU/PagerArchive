# ADR 0070: Features being tried out

## Status

Accepted (owner, 2026-12-17) for the decision in the first section. The rest was left to the builder (Claude) and is marked so; it's open to change. SPEC.md R94-R94f (section 7.32), R93h, R93i; A213-A220; migration 00045. It replaces notifications' own "Admins only / Everyone" (ADR 0069, section 9), which was never released.

This design is meant to be copied into a second app later, so it's written to stand on its own.

## The owner's decision

Twice the owner wanted a new feature in production but hidden until it was ready, and twice it was a one-off:

- the app switcher, behind an Authentik group and a setting of its own (ADR 0055; both since removed);
- notifications, behind their own "Admins only / Everyone" setting (ADR 0069).

They considered a hosted feature flag service, and decided on 2026-12-17: **"go with the setting inside each app."** From now on every such feature uses one mechanism, inside PagerArchive.

**A hosted feature flag service, considered and turned down:**

- It's another service to run or pay for, and one more thing the app depends on at every request. The setting inside the app needs nothing new: the app's own database, which it can't run without anyway.
- Each person who sees a feature would be told to a third party (who they are, or an identifier for them), from an app whose principles keep what it holds about people to itself.
- What it offers beyond this (percentages, experiments, targeting rules, scheduled roll-outs) isn't needed: a handful of people try a feature, then everyone has it.
- It would need its own keys in `.env`, its own outage handling and its own way of being tested offline. The acceptance checks here run against a database alone.

## The builder's decisions

### 1. Four choices, one setting

Who can see a feature: **Off** (nobody, admins included), **Admins**, **Chosen testers** (admins, and people chosen by name for that feature) or **Everyone** (everyone signed in, service accounts included). One choice, saved as it's made, read afresh on every request and by every background job, so it works at once with no restart and no cache to go stale.

- **Off hides it from admins too**, so a feature can be in a release and invisible while its own settings are filled in another way, or while it's being pulled.
- **Admins always count among the testers**, so choosing Chosen testers never takes it away from the admins who were trying it. They aren't offered on the page.
- **Testers are kept whatever the choice**, so Admins and back to Chosen testers keeps them.
- **No percentages, dates or groups.** Roll-outs here are a few people, then everyone.

### 2. Declared in the code

A feature is one entry in `internal/features/features.go` (`Declared`): a key, its name, a line of description, and who sees it at first. The page lists what's declared and nothing else; nobody makes a feature up on it. A setting for a key that isn't declared opens nothing.

- **The database holds only what an admin chose**: `feature_access` (one row per feature once it's been changed; no row means the declared start) and `feature_testers`.
- **When a feature is open for good**, a later release takes its declaration and its checks out, and the code that called them. What's left in the two tables is deleted when the API next starts, with one line in the log. No migration is needed for it.
- **Its key appears once more**, in SQL that decides for many people at once (`feature_open(…, 'notifications', …)`), and the web app's `FeatureKey` type. Both go with the declaration.

### 3. The server enforces it; the web app follows

To anybody a feature isn't open to there's no trace of it: no menu entry or card, its pages answer as an address with no page, and its routes as ones that don't exist (the same status, headers and body). "Admins only" would say what's being hidden.

Three helpers, so a feature behind it takes a few lines (`docs/features.md`):

- **Routes:** `s.feature(key, handler)`, and `s.featureAdmin(key, handler)` for the feature's own admin settings.
- **Background work:** `Gate.Access(ctx, key)`, read once per run and passed to SQL's `feature_open(access, key, user, role, kind)`, which decides for every person a query touches. It's read on two connections of its own, never inside the caller's transaction: a failure there can't undo the caller's work, and a caller holding a connection in a transaction never waits on the others for it (with the API's own few connections all in such transactions, it would wait for ever).
- **The web app:** a menu entry's `feature` field, `featureOpen(me, key)`, and `orNoPage` in a page's load. The account (`/api/v1/me`) has `features`, the keys open to that person, and only those.

**What can't be hidden:** the app's own files are the same for everyone, and the repository is public. Someone who reads them can learn a feature exists, but not use it. A menu already drawn keeps an entry until the app next loads; the page behind it is gone at once.

### 4. Safe when it can't be read

If the setting can't be read (the database is unwell, a table is locked or missing), the feature counts as **Off** and the failure is logged. Nothing else is touched: the read is its own, so a page being stored, a request for anything else and `/metrics` carry on. The Features page itself says it can't read them rather than show a choice that may not be so.

### 5. Who counts as what

- **An admin** is a person whose role is admin *now*, on that request. One made a user stops counting at once, unless chosen as a tester.
- **A tester** is an active person chosen for that feature. Deactivating or deleting someone takes them off every feature (a trigger on `users`, so every way of doing it is covered: one person, an invite tree, deleting their own account). Reactivated, they aren't a tester again: someone has to choose them.
- **A service account** is never an admin or a tester here: it has a feature once it's for everyone. It reads a feature's admin settings, as it does every admin setting, unless the feature is Off. On the Features page it reads who can see each, but not who the testers are (R62a), and changes nothing.

### 6. Recorded as every admin change is

The log has who changed a feature, from what, to what (`feature access changed`) and each tester added or taken off, by user ID; the log line has when. `feature_access` also keeps the last change's who and when. There's no history table: no other admin setting has one, and the log is where admins look.

### 7. Its look

One card per feature in Administration, Features (not left off the phone, unlike most admin pages: choosing who sees a feature is something an admin may do from a phone). The four choices are radio buttons drawn as one row of whole targets (two by two on a phone), each at least `--target` (44 px in Harbour), the chosen one with a tick and a heavier edge as well as the accent colour. No dropdowns. The testers, and a box that finds people by name with the matches listed under it, show only while Chosen testers is the choice. With nothing declared the page says nothing is being tried out.

### 8. Notifications, the first

- **They start at Admins**, as their own setting did. They and this page are released together.
- **Everything their own setting did still holds** (A213, A218): checked as a notification is queued, as it falls due and as each delivery is claimed, retries included; closing them to someone stops theirs at once; their lists and devices are kept. Chosen testers works as for any feature.
- **Their delay stays on their own settings page.** It's lasting, not a roll-out.
- **Their own setting is gone.** It was never released (`notification_audience` in `settings`), so migration 00045 deletes the key and nothing is carried over.

### 9. A reminder that doesn't arrive at night

Found while moving notifications on: a reminder that notifications are about to stop (R93i) was kept by the push service until the session's end, so a phone that was off came back on at night and showed it then.

- **Its push now lives until 20:00** that day in the server's time zone, or the session's end if that's sooner (the `TTL` header).
- **The server learns whether it arrived.** Web Push says nothing of delivery once the push service has taken a message, so the reminder carries a random receipt, and the service worker hands it back as it shows it (`POST /api/v1/notifications/received`, with no cookie: a receipt mustn't keep the session going, which is the reminder's whole point). Only its SHA-256 is kept. An unknown receipt gets what any path under `/api/` that isn't there gets.
- **One not handed back by 20:00 is sent again** the next day from 9:00, kept until 20:00 again, while the session lasts. One handed back is done.
- **The cost:** a phone that showed it but couldn't reach the server just then (offline a moment later) is reminded again the next day. That's rare, and a second reminder is better than none.

## Consequences

- An upgrade needs nothing done: migration 00045 adds two empty tables, a function and a trigger, and a column to `notification_sends`, all instant. Notifications start at Admins, as they would have.
- Any later feature hidden until it's ready uses this, and gets the page, the checks and the record without new work. `docs/features.md` is the recipe.
- A feature's key lives in a few places (the declaration, SQL that calls `feature_open`, the web app's `FeatureKey`); taking a feature out means taking all of them out. `go vet` and `npm run check` catch what's left in Go and TypeScript; a SQL query left with an undeclared key finds the feature Off.
