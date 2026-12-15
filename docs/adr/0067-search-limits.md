# ADR 0067: Limits on searches

## Status

Status: Proposed (the implementer's calls, 2026-12-15), for the owner's review on the pull request. The owner approved a time limit and a limit per user that day, after the security review. SPEC.md R33c; A194, A195. No migration and no new route. The PowerShell module needs no change.

## Context

ADR 0017 tries a search up to four ways: as planned (100 ms, or 500 ms with `or:`), bounded to 1,000 pages, as planned again (1 second), and last a second try that reads every page that matches. The last is allowed to be slow. Nothing said how slow, for it, for the bounded try or for a search with no text, which has one try only. Nor did anything limit how many searches one user could have running, and each holds one of the API's database connections. pgx's default is as many connections as the host has CPUs, and at least four, shared with everything else the API does.

What the web app sends, counted in a browser at 1,280 px:

| Page | Searches when it opens | Most at once, with a fast scroll after |
|---|---|---|
| Messages, a message, an alias, a capcode, a job | 2 (the list and the scrubber's counts) | 2 |
| Map, print sheet | 1 | 1 |
| Reports, large events | 0 (reports read their own counts, ADR 0031) | 0 |

It didn't drop a search when another replaced it, so a search nobody was waiting for ran on, and its failure could show over the next one's results.

## Decisions

### 1. 30 seconds for each try that had no limit

`statement_timeout` on the bounded try, the second try and a search with no text (`store.SearchLimit`). It's for each try, not for the whole search: the bounded try warms the caches the second one reads, so a second try cut short because the first was slow would punish the searches ADR 0017 chose to let finish. A search can so take about a minute at the very worst, or 80 seconds with the wait below: inside the 100 to 240 seconds usual proxies allow, and the module's 120.

Slow searches still finish. On A75's 4,562,500 made-up pages, after a restart with PostgreSQL's and the system's caches dropped, on a development box whose spinning disk other work kept busy (45 to 90 ms a read; ADR 0017's own figures were taken on a quieter one):

| Search, its quicker tries left out | Cold |
|---|---|
| a term in a third of the pages | 12.0 s |
| three common terms never together | 0.6 s |
| two `or:` terms | 14.5 s |
| two short terms in most pages | 12.3 s |
| a common term with the busy alias | 11.2 s |
| no text: a category and priority no page has together | 13.3 s |
| no text: an agency no alias has | 12.8 s |

The slowest of A75's own searches in that run, all its tries together, was `alias:sta STN2` at 18.9 s cold, and 15 ms warm. A disk slower still could reach the limit; the search is then worth trying again, as what it read is in the caches, and the message says so. A75's job now runs the table above each time and reports any over 30 seconds (ADR 0046).

### 2. 422 for a search that was stopped

| Answer | Why not |
|---|---|
| 408 | browsers may send the request again by themselves |
| 502, 503, 504 | proxies may try again or put their own page in place of the API's words; a slow search would count as a server error (R72, R89) |
| 200 with no messages | it would say nothing matches |

The API already answers 422 for a request it understands and won't carry out, with a code and a sentence. `search_too_slow` is one more. The scrubber's counts keep their own answer (200, `counted: false`, R81c).

### 3. Four at once for each user, and the rest wait

Four is two pages' worth, so two tabs both on slow searches still run together. It's never more than the API's database connections less one, so one user's searches can't take the last. The count is for the user, not the session: tabs, devices and the module share it.

A fifth waits for its turn, up to 20 seconds, and only then is it refused: `429`, `too_many_searches`. Refusing at once was simpler, but a browser that reopens twenty tabs sends forty searches together, each a few milliseconds' work, and most would have failed. With turns they all answer. Waiting holds no database connection. There's no `Retry-After`, since nobody knows when a slow search ends and it would invite clients to repeat by themselves. The counts wait 2 seconds, as long as they may run, then go without.

Not counted: one message or a print sheet's by ID, a job's messages (both found by an index), live updates, and reports.

The limit is kept in the API's memory, as there's one API process. Several users together can still fill the pool; that would need a limit for everyone, which this doesn't add.

### 4. The web app drops what it no longer needs

The list, the map and the scrubber cancel their request when another replaces it or the page is left. The API sees the request abandoned (R73a) and the database stops the query. So searching again straight away never waits for the search before it, and a late failure can't show over newer results.

A new search that fails no longer leaves the last one's messages under its error.

## Consequences

- Production needs nothing at an upgrade: no migration, setting or step.
- Someone whose search takes over 30 seconds in one try now gets a message and "Try again" instead of a longer wait.
- The log has a WARN, "search stopped" or "search refused", with the code and which view asked, never the search. Both answers are in the request metrics by status (R72).
- "Request abandoned" lines and 499s rise a little, as the web app now cancels searches.
