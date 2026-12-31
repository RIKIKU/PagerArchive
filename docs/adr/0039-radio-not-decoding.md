# ADR 0039: Told when a radio stops decoding

## Status

Proposed (2026-11-17). The owner: "add that alert ... let's start doing that now". SPEC.md R74b, with A119. On the branch `decode-alert` from main; the pull request is labelled `feature`. It adds to the telemetry decisions of ADR 0013 (R74a's "Radio stalled"). Amended 2026-11-19 (owner): the usual leaves the busiest of the 7 days out (the section of that date, on the branch `alert-tune`). Amended 2027-01-01 (owner): compared with the other receivers too, and a 30-minute wait (the section of that date, on the branch `radio-not-decoding-quieter`, with A242 and A243).

## Context

Twice on 2026-11-17 a production receiver kept giving audio (about 44 kB a second, its level normal) while its decoding collapsed, and nothing fired:

- **00:23 to 01:04 UTC**: from about 5 to 20 pages decoded in 5 minutes to 0 to 3, a few of them garbled. "Client not receiving" (R39: 30 minutes with no page of any kind) didn't fire, because a garbled page every so often reset it; "Radio stalled" (R74a) didn't, because audio flowed.
- **01:15 to 03:53 UTC**: a fixed `RADIO_GAIN` lowered the audio level by about 3.5 dB and the owner missed many pages.

The client already counts what it decodes (`pagerarchive_client_pages_decoded_total`, R74: each line multimon-ng gives that is a page) and the audio it gets (`pagerarchive_client_radio_audio_bytes_total`, R74a). What was missing is a rule that compares the first with what's normal for that client, with the audio still there.

A fixed number of pages a minute can't go in the rule: the repo is public and generic, and a network's traffic differs from another's by orders of magnitude, and within one network between 3 am and 3 pm.

## Decisions

### 1. "Radio not decoding": the client's last 30 minutes against its own usual for that half hour

`rules.yaml`, uid `pa-radio-not-decoding`, one alert per client (the `client` label, from `instance`, as "Radio stalled"):

- **`decoded`**: `increase(pagerarchive_client_pages_decoded_total[30m])` by client, only for clients whose `rate(pagerarchive_client_radio_audio_bytes_total[5m])` is over **40,000** bytes a second. rtl_fm runs at 22,050 samples a second, so a working dongle gives 44,100; 40,000 is that less 10 %. That isn't a number about the network: it's the client's own. A client with no audio is "Radio stalled"'s, and a client reading stdin has no audio series, so neither is this rule's.
- **`usual`**: the average of the same `increase(...[30m])` at `offset 1d`, `2d` ... `7d`, each day labelled and averaged by client (`or` of seven `label_replace`s), so a day the client has no numbers for (it didn't exist, or Prometheus has lost it) isn't counted as zero. With no day at all there is no usual, and no alert: a new client raises nothing for its first day.
- **The floor**: `usual >= 20`. With fewer than 20 usual pages in the half hour, a quarter of it is 5 or fewer, which chance gives too often to call a fault (for a Poisson count averaging 20, 4 or fewer is about 1 in 60,000; for one averaging 8, 1 or fewer is about 1 in 330, and real traffic is burstier than Poisson). So a quiet network, or a quiet hour of a busy one, is left to "Client not receiving".
- **`share`** = `decoded / usual`; the condition is a threshold on it: **under 0.25** to fire, and a recovery threshold (`unloadEvaluator`) of **over 0.5** to clear, so a client hovering near one line doesn't fire and clear over and over; **`for: 5m`**, so a 5-minute lull doesn't fire it.
- `noDataState: OK`: no share means no client with audio and a usual worth comparing (new, quiet, stalled, switched off), each another rule's job or nobody's. `execErrState: Error`, as the other client rules.

The window, the floor and the lines are settings, each marked THE THRESHOLD SETTING in the file (docs/monitoring.md, "Alerts, and where they go").

Rejected:

- **The client's average over the last day, whatever the hour.** Simpler, but traffic follows the day: on the history below, a night is often under a quarter of the day's average. In a simulation over the history below (1-minute steps, the same window, lines, floor and `for`), it fires 27 times besides 00:23 against 15 for the same half hour's average, for 1,442 minutes against 686, the extra mostly at night.
- **A 20-minute window.** In the same simulation it fires 2 minutes sooner on 00:23, and 21 other times against 15.
- **A floor in pages a minute**, or a fixed fall in pages: numbers about one network.
- **Requiring both a ratio and a statistical bound** (fewer than usual less 3 or 4 square roots of it): about the same firings as the floor of 20 on this history, and harder to read and to set.

### 2. Garbled pages count

The rule counts what the client decoded, garbled pages too. The server can tell a page that matched one of the profile's formats from one that matched none (`pagerarchive_messages_flagged{flag="parse_failed"}`), but:

- it's the number of stored messages flagged now, over all clients, not per client, so it can't be set against one client's decodes without new code in the API;
- on that receiver it went up by 0 to 3 an hour throughout, the two windows included: the garbled pages the owner saw mostly still matched a format, so the API couldn't tell them either;
- in the 00:23 window the decode count itself fell to a few pages in 30 minutes, which a few garbled pages don't hide: the rule is a share, not "any page", as R39 is.

So using the server's flag wouldn't be small, and on this history wouldn't have changed a firing. Not done.

### 3. On the dashboards

- **Clients**: "Pages decoded: the last 30 minutes against the usual", each client's 30-minute count, its usual and a dashed line at a quarter of it (the alert line), beside the audio panels: audio normal and the count at the dashed line is this alert at a glance.
- **Failures**: a square for **Radio not decoding** (clients under the line now, the rule's own query without its `for` and recovery line) and one for **Radio stalled**, which had none; both are in A115's list of panels that must run.

## The history check

Every number below is from the production Prometheus (read-only queries of the rule's own two expressions, at 1-minute steps, the rule's state then worked out with its thresholds, recovery line and `for`); numbers and times only, no page, capcode or address.

- Prometheus holds the receiver's metrics from **2026-11-09 00:11 UTC**; the rule has a usual from **2026-11-10 00:13**, so it could have run for **7.2 days**, to 2026-11-17 05:07.
- **00:23 to 01:04 UTC on 2026-11-17: it fires**, at **00:54** (31 minutes after decoding fell: the 30 minutes drop under a quarter at 00:49, then 5 minutes), until 01:06, when the client was restarted and decoding came back. The share at five-minute points: 0.97 at 00:35, 0.40 at 00:45, 0.25 at 00:50, 0.17 at 00:55, 0.14 at 01:00, against a usual of 33 to 40 pages in the half hour.
- **01:15 to 03:53 UTC (the gain): it doesn't fire, and can't.** The client decoded as many lines as usual or more (0.7 to 2.8 times its usual through the window): the low gain garbled pages and cost parts of them, but didn't lower the count, and the API's parse-failed flag didn't move either (decision 2). What did change is the audio level: about −11 dBFS for 8 days, −13 to −16 dBFS in that window. An alert on the level moving away from its own usual would see it; that's a separate decision for the owner, not made here.
- **Other firings over the 7.2 days: 14** (UTC, start and how long it fired, and the lowest share):
  2026-11-10 07:06 (19 min, 0.12), 20:30 (155 min, 0.00); 11-11 00:02 (10 min, 0.15), 00:22 (48 min, 0.21), 08:17 (13 min, 0.19), 09:03 (28 min, 0.10), 12:16 (3 min, 0.00), 19:08 (23 min, 0.00); 11-12 02:52 (15 min, 0.06), 03:20 (225 min, 0.00), 09:10 (83 min, 0.05), 21:24 (31 min, 0.00); 11-13 19:18 (11 min, 0.09); 11-14 09:58 (13 min, 0.19).
  Prometheus alone can't say which were faults: there's no second receiver in it. But most look like 00:23, not like quiet: audio normal throughout, and whole half hours with no page at all at times of day when this client usually decodes 20 to 50, for hours at a time (2026-11-10 20:30 to 23:06, 2026-11-12 03:20 to 07:06, with two client restarts at 03:17 on 11-12). The short ones at 0.15 to 0.21 are the likeliest to be quiet spells. Checking those times against another receiver (or Pagermon) would settle it.
- With the rule's own queries: without `for: 5m` it would have fired 25 times in all; with a floor of 16 instead of 20, 21.

## The busiest day left out of the usual (owner, 2026-11-19)

The owner, 2026-11-19: "yes", to a backtest's recommendation. **`usual` is now the average of the 7 days with the busiest of them left out**: the same seven labelled `increase(...[30m] offset Nd)` series as before, summed, less their largest, over their count less one:

```
(sum by (client) (X) - max by (client) (X)) / (count by (client) (X) - 1) >= 20
```

Everything else stays: the 30-minute window, the floor of 20, under 0.25 to fire and over 0.5 to clear, `for: 5m`, the audio check, the rule's uid, title, labels and annotations, and the notification policy it goes to. The Clients chart's usual and alert line, and the Failures square, use the same expression, so the dashboards still match the alert.

**Why.** One busy day (a big incident, a storm) lifts the plain average of the 7 days for that half hour, and the next days' normal traffic at that hour then looks like under a quarter of it. The backtest emulated the rule each minute over the archive's stored pages (7.3 years, about 3.2 million pages, one receiver; counts and times only), the same window, mean, floor, lines, `for` and recovery line. It reproduces 13 of the 15 firings of the Prometheus check above, the 00:23 collapse among them. Each firing was counted as an *outage* (it overlaps a silence of over 30 minutes when pages or heartbeats were due), a *strong drop* (under half the lowest of the 7 days before at that half hour) or *normal for the hour* (within the 7 days' range, so most likely a false alarm):

| | Firings a year, whole history | Last 365 days (outage / strong drop / normal for the hour) | The receiver now in use (the last 4 years): firings a year (outage / strong / normal) | Since this archive went live (9.6 days) |
|---|---|---|---|---|
| Plain average (as shipped) | 377 | 394 (70 / 177 / 147) | 374 (90 / 153 / 131) | 17 |
| **Busiest day left out** | **236** | **220 (53 / 112 / 55)** | **232 (80 / 109 / 42)** | **12** |

The normal-for-the-hour firings fall by about two thirds (147 to 55 over the last year; 131 to 42 a year on the current receiver), and most outages and strong drops are still caught. The 00:23 collapse still fires at the same minute as with the plain average. "The receiver now in use" starts where the history changes character: before it, silences of over 30 minutes came about 520 times a year and ones when pages or heartbeats were due about 200; after, 60 and 46.

Rejected, on the same backtest:

- **The median of the 7 days**: about as many firings as the plain average (379 over the last year).
- **Anything stricter**: `for: 15m`, firing under 0.10 or 0.20, a floor of 40, a 60-minute window, or counting minutes with a page rather than pages each lose the 00:23 collapse, whose share only fell to 0.14 to 0.17.
- **`for: 10m` as well**: 130 a year, but 5 minutes later on the collapse. The owner can still choose it; `for` is a setting.

**In PromQL, not recording rules.** The expression needs the seven days three times (sum, max and count), so Prometheus works out 21 `increase()`s over 30 minutes per evaluation instead of 7: for each client, about 120 samples each, every 30 seconds. That's small, and it reads the series already kept. A recording rule for the 30-minute count would mean one query instead of three, but it would have no history for its first 7 days after an upgrade (recording rules aren't backfilled), so the alert would go quiet for a week, and A119's remote-written history would never pass through it.

**With fewer than two days** there's no usual: `count - 1` is 0, so `0 / 0` gives NaN, which `>= 20` drops. A new client is unwatched for two days, not one.

A119 has two more made-up clients: one whose decoding collapses to 15 % of its usual (36 pages, its busier day's 48 left out), as the real one did, and fires; and one with a normal quiet half hour (30 pages) the day after a busy one (240, against 45 the day before), which the plain average (142.5) would fire on and this one (45) doesn't. A mutation (`scripts/mutation-checks.sh`) puts the plain average back, and A119 catches it.

## Compared with the other receivers, and 30 minutes (owner, 2027-01-01)

**Why.** In production the rule fired 24 times in 6 days, about 4 a day, and the owner had stopped reading it. Going through those firings (counts only): some came when *both* receivers were quiet at the same time (both at 18 pages in the half hour, or both at 4), which is the network being quiet, not a fault; half cleared within 15 minutes of firing, so within about 20 minutes of going under the line; and most of the rest were real, one receiver decoding far less than the other at the same moment (7 against 63, 1 against 32).

The owner's decisions:

1. **Compare with the other receivers.** A client counts as not decoding only if it is *also* well below what the other receivers decoded in the same 30 minutes.
2. **Wait 30 minutes instead of 5** (`for: 30m`).
3. Every other rule stays as it is.

**The rule now.** Two tests, both of which must hold for 30 minutes:

- **Against its usual** (unchanged): its last 30 minutes under a quarter of its usual for that half hour (the busiest of the 7 days left out, the floor of 20).
- **Against the busiest receiver** (new): under a third of what the busiest receiver giving audio decoded in the same 30 minutes. `peer` is the client's count over the busiest one's, the client itself included: when the client is the busiest that's 1, never under the line, so it comes to the same as comparing with the busiest *other* receiver, and it needs no pairing of every client with every other in PromQL. When no receiver decoded anything at all, `peer` is 1 (a silent network). With **only one** receiver giving audio, `peer` is 0, so the usual alone decides, as before: a single-receiver install still gets the alert. A receiver whose radio has stalled, or that is switched off, has no audio and isn't one to compare with.
- **One number for both**, so that one threshold with a recovery line can hold them (Grafana's recovery line is on a threshold of one expression): `score = max(4 × decoded / usual, 3 × peer)`, written `(a + b + abs(a - b)) / 2` because Grafana's math has `abs` but no `max`. Under 1 it fires (under both lines); over 2 it clears (back over twice either: half the usual, as before, or two thirds of the busiest).
- `best`, the busiest receiver's count, is queried for the summary only: "..., and the busiest other receiver decoded 63". It's said only when the busiest is another receiver (`best` over `decoded`), which is always so when the rule fires with two or more.

**Why a third.** The real faults in the evidence were at 0.11 and 0.03 of the other receiver; the quiet-network ones at about 1. Two receivers on one network but on different antennas or at different sites don't decode the same: one hearing half of what the other does is normal, so a half would fire on that; a third keeps that well clear and still catches the real faults with room to spare. A quarter, as for the usual, would also have caught both; a third leaves a little more room for a fault that is less complete than those two. Clearing at two thirds keeps the usual's hysteresis (twice the firing line).

**Why both tests, not the comparison alone.** The comparison alone would fire on a receiver that always decodes less than another, for example on a weaker antenna or further from the transmitters: under a third of the other every day, normal for it. The usual test says the client has changed from its own normal; the comparison says the network hasn't. Each one alone gives the false alarms the other removes, so both must hold: fewer alerts, and truer ones. The cost is that a fault that only halves a receiver's decoding, or one hitting every receiver at once (a shared antenna, the same bad setting rolled out to all), isn't told of by this rule; "Client not receiving" still catches silence.

**Why 30 minutes.** Half the production firings cleared within about 20 minutes of going under the line. The real ones lasted far longer. The rule now fires about an hour after a collapse (the 30-minute window must fall under the line, roughly 20 minutes, then the wait), against about 35 minutes before: the owner's choice, for alerts worth reading. The 2026-11-19 section rejected `for: 15m` because it lost the 2026-11-17 collapse, whose share only fell to 0.14 to 0.17 for 12 minutes before the client was restarted. That collapse would not be told of now either, unless it lasted 30 minutes; the owner chose fewer alerts knowing that a short collapse is missed.

**On the dashboards.** The Clients chart has a dotted line, a third of the busiest receiver (with two or more giving audio), beside the dashed quarter of each client's usual: the rule fires when a client's line is under both for 30 minutes. The Failures square counts clients under both now (without the wait or the recovery line), as before.

**Tests.** The rule waits 30 minutes; the checks would sit through half an hour for each case that fires and for each that shouldn't. Grafana's wait can't be sped up by back-dating samples, as A119 does with the window, because Grafana times it itself. So the checks' copy of the stack waits 2 minutes (`scripts/monitoring-checks.sh` changes the copy it installs, and checks it did), the checks read the wait from Grafana and test against that, and `TestA242ShippedRuleWaitsHalfAnHour` (a unit check, no stack) holds the shipped file to `for: 30m`, its score and its lines. A119 has a client whose decoding stops as A's does and comes back while the rule waits, which never fires. A242 has the cases where the other receivers matter: one receiver alone collapses and it fires; two fall together and it doesn't; one of them comes back and it fires for the other. A243 plays the rule's own queries from `rules.yaml` over a made-up week shaped like the evidence (Prometheus range queries at 1-minute steps over 6 days, the thresholds, recovery line and wait played over them in the test), for the rule before and after:

| | Firings | Quiet network | Short dips (25 to 40 minutes) | Faults |
|---|---|---|---|---|
| Before (the usual alone, `for: 5m`) | 23 | 8 (4 spells, both receivers) | 10 | 5 |
| **Now** | **5** | 0 | 0 | 5 |

(cld01, 2027-01-01, a standalone Prometheus and Grafana of the stack's images: `A243: over the 6 days ..., before 2027-01-01 (the usual alone, 5 minutes): 23 firings (quiet network 8, short dips 10, faults 5, nothing 0)`; `now (and a third of the busiest receiver, 30m0s): 5 firings (quiet network 0, short dips 0, faults 5, nothing 0)`.) The week is made up; its dips and spells are shaped to the counts above, so it shows the rule does what it was changed to do, not how often production will fire.

**Production.** Nothing to do by hand: an upgrade replaces `rules.yaml` and the dashboards, and Grafana reads them when it's recreated (the release's files carry new config hashes). A firing "Radio not decoding" re-evaluates under the new rule, and clears if the other receiver was quiet too.

## Consequences

- A client that is new, or on a network with fewer than about 40 pages an hour, isn't watched by this rule (docs/monitoring.md says how to lengthen the window for a quiet network). "Client not receiving" still catches silence.
- It fires about 30 minutes after decoding collapses, the same order as "Client not receiving" for silence; a shorter window fires sooner and more often.
- A change of daylight-saving time shifts the usual by an hour for a week; a network's traffic changing for good (a new pager group) moves the usual with it within a week.
- The test stack's Prometheus takes samples up to 9 days old (`deploy/monitoring/test/prometheus-test.yml`, `out_of_order_time_window`), and publishes its port on 127.0.0.1, both for A119 only: a deployment's doesn't. A119 writes its made-up clients' numbers straight into Prometheus with remote write (protobuf and snappy, built in the test with `protowire` and snappy's literal-only form, so no new module), because Alloy's OTLP path takes only current samples: a test client can then have days of history, and have stopped decoding before the test starts. The rule reads only Prometheus, so it's the rule that's tested.
- `scripts/monitoring-checks.sh` takes `PA_MON_WEBHOOK_PORT` for a host where 18099 is taken.

## Evidence

The runs below were made while this check was numbered A118 (main gave that number to map layers the same day, so it is A119 now); their lines are quoted as they were printed.

cld01, from the branch's files (`PA_MON_WEBHOOK_PORT=18199 PA_MON_RUN="TestA78|TestA118" sh scripts/monitoring-checks.sh`; 18099 is taken there):

- A78, installed from the release's files: `alert rules: ["Client not receiving" "Backup failing" "Upgrade failed" "Radio stalled" "Radio not decoding" "API unreachable" "Authentik down" "Failed sign-ins" "Authentik tasks failing"]`.
- A118 (`--- PASS: TestA118ToldWhenARadioStopsDecoding (594.86s)`):
  - `wrote two days' history at this time of day for dec-a-163544, dec-b-163544, dec-c-163544 and dec-e-163544, none for dec-d-163544 (new); dec-a-163544 and dec-d-163544 stopped decoding at 16:15:30, dec-c-163544's radio stalled then`
  - `"Radio not decoding" fired for dec-a-163544 7m37s after the test started (27m37s after it stopped decoding)`; the alert's summary in Grafana then: `Client dec-a-163544 decoded 40 pages in the last 30 minutes; it usually decodes 180 then` (while pending)
  - `"Pages decoded: the last 30 minutes against the usual" for dec-a-163544: last 30 minutes 12, usual 180, alert line 45; for dec-b-163544 180 against 180`
  - `with a third of the usual decoded, still firing 90 s later`; `it resolved 28s after decoding came back to two thirds of the usual`
  - `fired for dec-a-163544 only; not for dec-b-163544 (as usual), dec-c-163544 (radio stalled: "Radio stalled" did), dec-d-163544 (no history) or dec-e-163544 (too quiet to tell); no "Client not receiving"`
- **Mutations** (cld01, `PA_MON_WEBHOOK_PORT=18199 PA_MUT_ONLY="radio not decoding" sh scripts/mutation-checks.sh`), each caught by A118:
  - the rule's query broken (`pagerarchive_client_pages_decode_total`): `a118_test.go:275: no "Radio not decoding" alert for dec-a-165322 within 13 minutes; got 1 notifications`
  - without its audio check (`>= 0` for `> 40000`): `a118_test.go:302: "Radio not decoding" fired for dec-c-171127 too`
  - without its floor (`>= 0` for `>= 20`): `a118_test.go:302: "Radio not decoding" fired for dec-e-172625 too`
- **CI** (run 44026897102, the first commit): every check passed. The monitoring job took 40 minutes against its 60, its tests 1,951 s against `go test`'s 45 minutes, A118 604 s: `"Radio not decoding" fired for dec-a-165805 7m37s after the test started`, `it resolved 29s after decoding came back to two thirds of the usual`; A65, A67, A80, A90, A113 and A115 (with the two new Failures squares in its list) passed after it.
- **CI** (run 44032941573, the second commit): every check passed but **A76's speed**, `FAIL: 455 pages a second, under 500 (R83f)`, and on its automatic re-run `467`. This branch changes nothing A76 runs (no import, API or database code); main's own run after #72's merge (44036302861) failed the same way the same hour, `451 pages a second`, and the first run on this branch passed it.
