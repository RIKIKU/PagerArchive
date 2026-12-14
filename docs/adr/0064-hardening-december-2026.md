# ADR 0064: Hardening after the December 2026 review

## Status

Status: Proposed (the implementer's calls, 2026-12-14), for the owner's review on the pull request. The owner approved fixing four low-severity findings of the security review of 2026-12-14 on that day. SPEC.md R19c, R35m, R40c and R62b; A187-A190. No migration, no new route and no change to the PowerShell module; a release with it is a patch.

## Context

The review found four things a fix should close, each needing something already hard to get (a receiving client's API key, a former admin's saved credential, an admin's restore after a rule change, or a shared computer after someone signed out):

1. A near duplicate (R19a, ADR 0050) can replace a message's text, and a client chooses its own receive time. So a client's key could rewrite any stored message.
2. A service account (R62a, ADR 0048) reads as an admin on its owner's behalf, but nothing checked its owner after it was made: deactivating or demoting the owner on their own left it working until its credential expired.
3. Restoring a page from the noise quarantine (R35i, ADR 0056) put back parsed fields from before the redaction rules changed, and retroactive redaction never looked at it again (P1).
4. After signing out, the browser's Back could bring back the previous person's page whole from its back/forward cache.

## Decisions

### 1. A client's copy replaces only a message the server stored moments ago (R19c)

R19a lets a better copy replace a message's text, and chooses the message by the copy's receive time, which the client sends. So a better copy could be matched to a message stored long ago, and change it: its text, its parsed fields, its events and the integrations told of it. A truncated copy is near any text it starts, so "better" is easy to meet.

The receive time can't bound this, because it's the client's. The server's own clock can: `messages.created_at`, when the server stored the message. A client's copy may replace a message's text only while `created_at` is no more than **1 minute** before the server's `now()` (the database's clock, which wrote `created_at`): R19's 10 seconds between copies, and time for the later copy to arrive through a retry or two. A copy that would otherwise replace an older message's text is kept as its client's copy with its own text, as R19a keeps any copy that doesn't win ("the first stored"), and the message is left as it was. The ingest log line says `late`.

Options considered:

- **Bound the receive time** (a copy no more than a minute behind the server's clock may swap). Refused: a client whose clock is behind could never swap, and two receivers that both buffered through an outage (R15) and come back together couldn't put right a truncated copy stored a second before, though both copies are new to the server.
- **Cap how much longer the longer copy may be.** Refused: a truncated copy can be any length, and R19a's rule for it is the owner's ("B + the message with the most bytes wins"). Within the minute, a key holder could post the same text as a page of its own anyway, which a client's key has always been able to do, so a cap would buy nothing there.
- **Stop the longer copy winning at all.** Refused for the same reason: the truncated first copy is the case the rule is for, and it stays working inside the minute.

What's given up: a receiver whose better copy reaches the server more than a minute after the first copy was stored (a long outage of that receiver alone) no longer puts the message right; its copy is still kept, and shown on the message (R19a). An import runs from the server's shell (R83a) and merges as ADR 0050 says.

### 2. A service account works only while its owner is an active admin (R62b)

The API already checks a service account's own status and its credential's expiry on every request (ADR 0048). It now also checks its owner (`invited_by`): the owner must exist and be active with the role `admin`, or the request is refused, 401 with `service_account_owner`. One more read of a user by its key, on each of the service account's requests.

A live check, rather than deactivating the service accounts when their owner is deactivated or demoted:

- it covers demotion, and any way an owner stops being an active admin, with one rule, and needs no step in each path that changes a user;
- reactivating or promoting the owner again lets the service account carry on, with nothing to undo; deactivating the service account itself stays the admin's own act, recorded as theirs;
- a service account whose owner is stopped still shows as active in Administration, but its owner's state is beside it in `service-account list`.

Deactivating or demoting an owner also closes their service accounts' live streams, as it closes the owner's own, so an open stream doesn't run on until its 5-minute token expires. Deactivating the owner's tree and deleting their account still deactivate or revoke the service account itself, as ADR 0048 says.

### 3. Restoring a page the redaction rules changed parses it again (R35m)

Retroactive redaction re-parses a stored page in the same transaction as its new text (R45a, ADR 0044), but a quarantined page is a saved row (`discarded_pages.page`), and only its text was redacted. A probably-noise page matches no format, yet the network's job pattern and fireground channel pattern still read it, so its saved `job_number` and `fireground_channels` could hold what a new rule removes, both in the quarantine (P1) and, after a restore, in the archive, where retroactive redaction never re-parses it (its text no longer changes).

- **In the quarantine:** when retroactive redaction changes a quarantined page's own text, it drops from the saved row what was parsed and placed from the old text: the parsed fields, the location (and its generated coordinates) and the derived locality and areas. A restore then gives those columns their defaults. The page's ID, text, copies, alias, sent time and badge stay. Re-parsing it inside the quarantine was the other way: it would need the re-parse's alias and profile choice against a JSON row instead of a message, for a page that may never come back.
- **On restore:** a page whose fields were dropped, or whose text the rules change as it's restored, is parsed and placed again from the text it has, in the restore's transaction, with the re-parse that retroactive redaction uses (`ReparseInTx`); the large events around it are rebuilt afterwards if the re-parse calls for it (R87f). Any other page comes back exactly as it was (A167), as before.

The marker that a page's fields were dropped is the saved row itself: a row saved with `to_jsonb(messages)` always has `job_number`, so one without it was redacted in the quarantine. That needs no migration.

### 4. Nothing of a signed-in person is kept for Back (R40c)

The app's page was sent `no-cache, private` and the API's answers with no caching header, so a browser could keep a signed-in page whole in its back/forward cache, and Back after signing out could show it until its next request was refused.

- **`no-store`.** The app's page is sent `no-store, private`; every request through the API's sign-in check (`signedIn`) gets `Cache-Control: no-store` before its handler runs, the refusals included, and the live streams say `no-store` too. Browsers keep no copy of such pages for later, and Chrome leaves them out of its back/forward cache (or drops them when cookies change). Nothing was lost: the service worker never cached pages or `/api/` (R90), and nothing in the API used conditional requests but the map.
- **What's the same for everyone keeps its caching.** A handler that serves operator data sets its own header over the default: the map's areas and stations (`private`, kept for a year at their version and revalidated by ETag without it), the map's tiles (`private`, a day) and template icons (named by their content, a year). None of these is a person's data.
- **A page brought back whole anyway** (a browser that keeps `no-store` pages in its back/forward cache): the page hides itself on `pagehide` when it may be kept, and when signing out; on `pageshow` with `persisted` it stays hidden while it asks `/api/v1/me` (not cached), shows itself again if the same person is still signed in, and otherwise reloads, which sends a signed-out browser to sign in. A signed-in person going Back sees the page a moment later than before; that's the cost. Reloading on every return was the simpler choice, refused because it throws away the page's state for everyone who didn't sign out.
- This changes nothing anyone sees in normal use, so the pull request has no screenshots.

## Consequences

- Production needs nothing at an upgrade: no migration, setting or step.
- A receiver's better copy that reaches the server more than a minute after the first copy was stored no longer changes the message; it's kept, and shown on it.
- A service account whose owner is deactivated on their own or demoted is refused until the owner is an active admin again; nothing about the service account itself changes.
- A page restored after the redaction rules changed its text in quarantine comes back parsed and placed from its redacted text, not as it was; any other restore is unchanged.
- Browsers keep no copy of the app's page or of signed-in answers, so each visit fetches the page (it was revalidated before), and Back after signing out ends on the sign-in page.
