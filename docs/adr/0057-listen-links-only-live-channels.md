# ADR 0057: Listen links carry only the channels the radio has live

## Status

Status: Proposed (the implementer's calls, 2026-12-01), for the owner's review on the pull request. The owner decided on 2026-11-30 to drop from the Listen link the numbers the radio doesn't have live, to fail open, and that the radio's endpoint is public with no token. SPEC.md R92, R92g; A172-A174. RadioArchive's half is its #217. No migration; one new route and one new optional setting, so a release with it is a minor version.

## Context

R92g's Listen link carries every channel a page names, and the radio quietly notes the ones it can't offer. People tapping a link for a quiet or hidden channel get a radio with nothing to play. The radio now answers `GET /api/v1/fireground/available` with `{"channels":[…],"as_of":"…"}`: a number is listed only while it maps to a public talkgroup that isn't quiet. Hidden talkgroups are absent, so P1 stays the radio's business.

## Decisions

### 1. The server asks, not the browser

The browser could ask the radio itself, but that needs CORS on the radio, ties every page view to the radio's load, and goes through the public proxy. The API asks instead, from server to server, at `RADIOARCHIVE_INTERNAL_URL` (else `RADIOARCHIVE_URL`), in one background loop (`internal/livechannels`). On the production host the radio is a service on a Docker network the API can join, so no traffic leaves the host. The browser reads the API's copy from `GET /api/v1/radio/live-channels`, gated as the Listen link is (R77f), so the list is never given to anyone who can't see the link.

### 2. When it asks

At start, then every 2 minutes. A good answer's `Cache-Control: max-age` shortens that (the radio sends about 60 s), but never below 5 s, so a radio that says `max-age=1` can't make the API hammer it. After a failure it asks again within 30 s. Each ask has a 5-second timeout and runs in its own goroutine, so no request ever waits on the radio: the handler only reads the last result under a mutex.

### 3. Strict answers, failing open

An answer counts only if it's a `200` (redirects aren't followed), at most 64 KiB, a JSON object with `channels` an array of at most 10,000 plain-digit whole numbers up to 999,999,999 (R92a's limit) and `as_of` an RFC 3339 time. Unknown members are ignored, so the radio can add some. Anything else is a failure, counted by reason: `unreachable`, `status` or `invalid`.

A failure never empties the list. After a good answer the API keeps that list, however old: an old list is closer to the truth than none. Before any good answer the endpoint says `{"channels":null}` and the browser links every channel, as it did before this change. The radio still says "This channel isn't available" for anything it can't offer, so failing open costs one tap, never a missing link that should be there.

### 4. Filtering happens in the browser, before the cap

`listen()` in `web/src/lib/listen.ts` takes the live set as a third argument and drops numbers not in it before counting the 10 that fit in a link, so 12 channels with two quiet still give 10 live ones. No list (`null`) means no filtering. Each Listen link waits for the list on the view's first load, so a link never shows a channel and then drops it. The list is read again once it's a minute old. Any failure to read it in the browser is also "no list".

The filtering is judged by now, whatever the page's age: the link is for live listening, so a channel that was live during the job but is quiet now gets no link.

### 5. Watched

`/metrics` has the list's age (`pagerarchive_live_channels_age_seconds`, counted from the API's start before a first good answer, so a radio that never answers still ages), the time of the last good answer, how many channels are on it, and the failures by reason. The example stack alerts **Live channels stale** above 15 minutes, and the Failures dashboard shows the age. The series exist only with `RADIOARCHIVE_URL` set, so a standalone install raises nothing. The log has one WARN when asking starts failing and one INFO when it works again, not one line every 30 s.

## Consequences

- Standalone, nothing changes: no client is made, nothing is asked, the route is `404`, and there are no new series.
- The radio's list is cached twice: up to 2 minutes (or its max-age) in the API, and up to a minute in the browser. A channel that goes live can take up to about 3 minutes to get a link; one that goes quiet keeps its link as long, and the radio then says it isn't available.
- If the radio's answer changes shape, links fall back to the last good list and the alert fires after 15 minutes, rather than links vanishing.
