# ADR 0065: The client checks it reached PagerArchive, and keeps pages a wrong server answers

## Status

Status: Accepted (owner, 2026-12-15): the client stays up and retries with exponential backoff, up to a limit. The owner decided on 2026-12-15 that the client must notice a wrong server at start and after repeated failures, that a `404` must not drop pages, and that the docs reach the API by a container-specific name. SPEC.md R15a; A191, A192. No migration. `/healthz` gains a field; nothing is removed.

## Context

On one install, a receiving client ran in Docker on the server's host with `SERVER_URL=http://api:8080`. It was on two networks: PagerArchive's own and a shared monitoring network. On the shared network another, unrelated stack's container was also called `api`. Docker's DNS gave both addresses, so about half of the pages went to the other app, which answered `404`. The client treated every `4xx` but `401`, `408` and `429` as "the server will never accept this page", logged `page rejected by server, dropped`, and dropped them. Nothing at start or in health said `SERVER_URL` was wrong.

Two things failed: the name (fixed by docs and examples), and the delivery rule, which let an answer from something that isn't PagerArchive decide a page's fate.

## Decisions

### 1. `/healthz` says what it is

`GET /healthz` answers `{"status":"ok","app":"pagerarchive"}`. It was already public and unauthenticated, and a reverse proxy already forwards it (the automatic upgrades check it). A new endpoint would need proxies to learn a new path. Nothing more goes in: no version, no state, as the endpoint is public (ADR 0064's hardening).

Probing `POST /api/v1/pages` without a key, and expecting PagerArchive's `401 {"error":"missing API key"}`, would have worked with old servers too, but every start would add a `401` to the Failures dashboard's refused pages, which is the line people are told to worry about, and it pins an error message's wording as an interface.

### 2. The client checks, without its key

`internal/client.CheckServer` asks `SERVER_URL/healthz` (10 s timeout, the client's User-Agent, no `Authorization`), so an app that isn't PagerArchive never gets the key from the check. Its verdicts:

- **Confirmed**: `200`, JSON, `app` is `pagerarchive`.
- **Older**: `200`, JSON, exactly `{"status":"ok"}`: a PagerArchive server from before this change. Allowed, with one warning. R14b says a client is never newer than its server, so this only happens when that rule was broken; refusing to post would turn a version slip into an outage.
- **Unreachable**: no answer, `5xx`, `408` or `429`. This says nothing about what's there (a proxy with the API restarting answers `502`).
- **Not PagerArchive**: anything else.

It runs when the sender starts, before it waits for the first page (so a quiet network still shows a wrong `SERVER_URL` at once), and again after an answer PagerArchive never gives (section 3) or after 5 failed posts in a row (`RecheckAfter`), so a name that reaches two containers is caught even when the first check happened to reach the right one.

### 3. On a failed check: keep running, post nothing, say so each time

The client logs an **error**, `SERVER_URL isn't a PagerArchive server`, with `server_url` (password redacted), `got` (status, content type and up to 100 printable characters of the body: the other app's text, never page text, since the check sends none), how many pages wait, and when it asks again. It posts nothing, so the key isn't sent there either, and checks again with the sender's backoff (1 s doubling to 1 minute), logging the error each time. The failed check also counts as a failed send in the client's metrics, so "failed sends climbing, pages buffered" still points at the server.

It doesn't exit. Exiting loses the in-memory buffer (R15), Compose would restart it in a loop that resets the radio's health numbers, and a client upgraded automatically would be rolled back for a server-side mistake (ADR 0054's check is "still running a minute later"). Staying up with the pages held and an error every minute is loud and loses nothing while it lasts: a name that sometimes reaches PagerArchive delivers them as soon as a check passes. Recreating the client to fix `SERVER_URL` loses what it holds, as any restart does (R15).

When the check is Unreachable and pages are waiting, the client posts as before: the post's failure logs `server unreachable, will retry` and counts, as R15 always did. With nothing waiting it keeps checking with backoff, warning `server unreachable, will check again`.

### 4. Only PagerArchive's own answers take a page out of memory

This changes the delivery contract (R15, R15a). Before, every `4xx` except `401`, `408` and `429` dropped the page, and every `2xx` counted as delivered. Now the client takes a page out of its buffer only when the answer is one PagerArchive gives for that page:

| Answer | Before | Now |
|---|---|---|
| `2xx` with `outcome` (stored, duplicate, ignored) | delivered | delivered |
| `2xx` without `outcome` | delivered | **kept**, wrong server |
| `422` `clock_ahead` | dropped, NTP warning | dropped, NTP warning |
| `400` or `422` with PagerArchive's `{"error": ...}` | dropped | dropped |
| `400` or `422` without it | dropped | **kept**, wrong server |
| `401` with PagerArchive's error | kept | kept |
| `403` with PagerArchive's error (`client_id` doesn't match the key) | dropped | **kept**: a setting to fix, as a rotated key is |
| `404`, `405`, `413`, any other `4xx`, `3xx` | dropped | **kept**, wrong server |
| `408`, `429`, `5xx`, no answer | kept | kept |

"Wrong server" answers log an error, `SERVER_URL answered the page's post as PagerArchive never does`, with `server_url` and the status (never the body: the post carried page text and an app could echo it), close idle connections so the next attempt dials afresh, and start the check again before the next post.

`400` and `422` stay drops because PagerArchive sends them only for what the page holds: invalid JSON, a capcode or text out of range, no receive time, a receive time ahead of the clock. Retrying those would block the queue for good. Requiring PagerArchive's error body for the drop is what keeps a proxy's `400` page from costing a page.

`403` moves to kept: PagerArchive sends it only when the page's `client_id` isn't the key's, which is the same for every page the client sends; dropping meant losing all of them until someone noticed.

A page kept in error retries with backoff (1 s doubling to 1 minute; a passed check does not start it again, only a page taken does) and, like any page waiting, can still fall out of the bounded buffer when it's full (R15). The difference is that the reason is now visible: an error at least once a minute, buffered pages climbing, failed sends climbing.

### 5. Docs and examples reach the API by `pagerarchive-api`

`compose.yaml` already names the API `pagerarchive-api` on its own network only (R92d, for Authentik). A client in Docker on the server's host uses `SERVER_URL=http://pagerarchive-api:8080` (docs/client.md, docs/monitoring.md, docs/deploy.md, the client's `.env` example), with a plain warning that `api` can reach another stack's container on a shared network. The test scripts that ran a client by `api` (the browser stack checks, the monitoring screenshots) now use the specific names too.

## Upgrading

- **Server first**, as always (R14b). A server with this change answers the check; the client from before ignores the new field.
- An install whose client reaches the API as `http://api:8080` should change it to `http://pagerarchive-api:8080` and recreate the client. The name already exists in every `compose.yaml` since R92d, so nothing else changes; an override that lists `default:` for `api` keeps it.
- An install whose proxy blocks `/healthz` must forward it, or a client with this change posts nothing and logs the error every minute.

## Consequences

- A wrong `SERVER_URL` shows at start as an error naming it, and no page is lost to it.
- A misconfigured `CLIENT_ID` no longer loses every page; it retries, warning, until fixed.
- The key never goes to a server that fails the check; it can still go to one while the check passes and a post lands elsewhere (a name that reaches two containers), until the post's answer starts the check again. Using the specific name is the fix for that.
