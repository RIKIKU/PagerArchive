# Monitoring: telemetry and the example Grafana stack

PagerArchive can send **telemetry** (traces, logs and metrics) to a monitoring stack you run next to it, for troubleshooting: following one page from the receiver to the database, finding where time goes, tying high load to what users were doing, and being told when a receiver goes quiet. It's off until you turn it on, and PagerArchive itself never sends alerts (SPEC.md section 4); the monitoring stack does.

Every [release](https://github.com/RIKIKU/PagerArchive/releases) includes a complete example stack: Grafana Alloy, Tempo, Loki, Prometheus and Grafana, upstream's images unchanged, with data sources, six dashboards and ten alert rules already set up. You don't need a copy of the source repository. This page explains what each part does, how to start it, how to point PagerArchive at it, and how to use it when something goes wrong. It assumes you know Docker and Docker Compose, but not this stack.

- [The parts](#the-parts)
- [What telemetry contains, and what it never does](#what-telemetry-contains-and-what-it-never-does)
- [Starting the stack](#starting-the-stack)
- [Pointing the API at it](#pointing-the-api-at-it)
- [Pointing a receiving client at it](#pointing-a-receiving-client-at-it)
- [The dashboards](#the-dashboards)
- [Authentik](#authentik)
- [Radio health](#radio-health)
- [Alerts, and where they go](#alerts-and-where-they-go)
- [Your first incident](#your-first-incident)
- [Memory and disk](#memory-and-disk)
- [The OTEL settings](#the-otel-settings)
- [When something doesn't show up](#when-something-doesnt-show-up)
- [Upgrading the stack](#upgrading-the-stack)

## The parts

```
 receiving client ──OTLP──┐                    ┌──► Tempo ──────┐
                          ▼                    │   (traces)     │
 PagerArchive API ──OTLP──► Grafana Alloy ─────┼──► Loki ───────┼──► Grafana ──► you
        ▲                  (collects, keeps    │   (logs)       │   (dashboards,
        └─── /metrics ◄────  only what's       └──► Prometheus ─┘    alerts)
             (scraped)       allowed)              (metrics)
```

| Part | What it does | Do you talk to it? |
|---|---|---|
| **Grafana Alloy** | The collector. Receives traces, logs and metrics over OTLP (the OpenTelemetry protocol) from the API and clients, scrapes the API's `/metrics` every 15 s, drops any attribute it doesn't know (a second line of defence, see below), and passes each kind on to its store | No |
| **Tempo** | Stores **traces**: one trace per page or per request, made of **spans** (timed steps, like "parse" or "send") | Through Grafana |
| **Loki** | Stores **logs**: the same lines the API and clients print, each with the ID of the trace it belongs to | Through Grafana |
| **Prometheus** | Stores **metrics**: numbers over time, such as requests per second, memory, or when each client was last heard | Through Grafana |
| **Grafana** | The web interface: dashboards, searching traces and logs, and **alert rules** that notify you | Yes, it's the only part with a published port |

Some words you'll meet:

- **Trace / span.** A trace is everything that happened for one piece of work. Each step in it is a span with a start, a duration and a few attributes (a route, a status code). Spans nest: the API's request span contains its "ingest" span, which contains "parse", and so on.
- **OTLP.** The OpenTelemetry protocol. PagerArchive sends it over HTTP to port 4318.
- **Exemplar.** A sample request attached to a point on a metrics chart, so you can jump from "requests were slow at 14:05" to one of those slow requests' traces.
- **Contact point / notification policy.** In Grafana, where alerts are sent (email, Pushover, a webhook) and which alerts go where.

## What telemetry contains, and what it never does

Nothing exported contains page text, search terms or other query values, redacted details, tokens, cookies, client keys, secrets, email addresses or names (SPEC.md R70, P1). PagerArchive makes sure of that itself:

- **Every** span, log record and metric leaves through an **allowlist** in the app (`internal/telemetry/filter.go`): only listed attribute keys are kept, values are checked to be codes, numbers or IDs, and span names must be route patterns (`GET /api/v1/messages/{id}`), query names (`InsertMessage`) or known steps (`ingest.parse`). Anything else is dropped or renamed `unnamed`, whatever a library or a new line of code adds.
- Requests are named by their **route pattern**, never the real path or its query string. Database calls by the **query's name**, never its SQL or values. Errors by their **kind** (`SQLSTATE 23505`, `HTTP 503`), never their text.
- A signed-in request's span carries the user's **number and role**, nothing else about them. Spans for what users do never carry message, alias or job IDs; the one exception is the ingest span, which records the stored message's ID.
- The API continues a trace sent with a request (W3C `traceparent`) **only from a receiving client** with a valid key. Browser and PowerShell requests always start their own trace.
- The client's console page text (`PRINT_PAGES=true`) is never sent.

**Alloy's allowlist is the backup, not the rule.** `alloy/config.alloy` also drops attributes it doesn't know and every span event. If a future version slipped, that would still catch it, but the guarantee is the app's.

**Grafana access is for the deployment's admins.** Telemetry shows receiving clients' IDs (and so, possibly, where receivers are) and users' numeric IDs next to what they requested. Give Grafana accounts only to the people who are admins in PagerArchive. Anonymous access is off.

## Starting the stack

The stack is a separate application that other apps can use too. It owns a Docker network named `monitoring`, as a reverse proxy owns its `proxy`, and each app joins that network with a `compose.override.yaml` of its own. So start the stack first.

You need PagerArchive's folder ([Deploying the server](deploy.md)), with `METRICS_TOKEN` set in its `.env`.

1. The stack's files are in the archive you unpacked for PagerArchive, under `deploy/monitoring`. From that folder (the one with PagerArchive's `compose.yaml`), get its compose file and settings file:

   ```sh
   cd deploy/monitoring
   base=https://github.com/RIKIKU/PagerArchive/releases/latest/download
   curl -fL -o compose.yaml $base/monitoring-compose.yaml
   curl -fL -o .env $base/monitoring-env.example
   ```

2. In `.env`, set:
   - `GRAFANA_ADMIN_PASSWORD`: a long password for Grafana's `admin` account;
   - `PA_METRICS_TOKEN`: the same value as `METRICS_TOKEN` in PagerArchive's `.env`;
   - `GRAFANA_BIND`: `127.0.0.1:3000` keeps Grafana on this machine; use the server's LAN address (`192.168.1.20:3000`) to open it from other computers. **Never publish it to the internet.**
   - `GRAFANA_ROOT_URL`: the address you open Grafana at, so change it with `GRAFANA_BIND` (`http://192.168.1.20:3000`, or the server's name on your network). The links in alert notifications use it; left at `http://localhost:3000`, they only work on the server itself.

   Keep `.env` readable only by you (`chmod 600 .env`): it holds the admin password and the metrics token.

3. Start it:

   ```sh
   docker compose up -d
   docker compose ps     # five services, all "running"
   ```

   The first start takes a few minutes: Grafana sets up its database.

4. Join PagerArchive to the stack's network. In the folder with PagerArchive's `compose.yaml`, in its `compose.override.yaml` (see [Your own changes](deploy.md#your-own-changes), and merge this in if you already have one):

   <!-- monitoring:override -->
   ```yaml
   services:
     api:
       networks:
         default:
         monitoring:
           aliases: [pagerarchive]
     authentik-server:
       networks:
         default:
         monitoring-authentik:
           aliases: [pagerarchive-authentik-server]
     authentik-worker:
       networks:
         default:
         monitoring-authentik:
           aliases: [pagerarchive-authentik-worker]

   networks:
     monitoring:
       external: true
     monitoring-authentik:
       external: true
   ```

   and run `docker compose up -d` there. Keep `default`, or the API and Authentik lose the database. The aliases are what Alloy scrapes (`PA_API_ADDRESS`, default `pagerarchive:8080`, and `PA_AUTHENTIK_SERVER_ADDRESS` and `PA_AUTHENTIK_WORKER_ADDRESS`): other stacks on a shared network can have a service named `api` too. From now on the stack has to be there before PagerArchive starts, or Compose says `network monitoring declared as external, but could not be found`.

   Authentik's server and worker join a network of their own, `monitoring-authentik`, because their metrics (port 9300) need no password. Only Alloy and those two containers are on it, it has no way out, and nothing is published on the host, so other apps on `monitoring`, your LAN and the internet can't read them. Your reverse proxy forwards Authentik's port 9000, which has no metrics. See [Authentik](#authentik).

5. Open Grafana (`http://localhost:3000`, or the address you chose) and sign in as `admin` with your password. **Dashboards → PagerArchive** has the six dashboards. The "client" panels fill in once Alloy has scraped the API (15 s). Traces and logs appear once you point the API at Alloy (next section).

Stop it with `docker compose down` (keeps the data) or `docker compose down -v` (deletes it).

The stack is **LAN-only**: Grafana's port is the only one published. Tempo, Loki and Prometheus sit on an internal Docker network with no way out, and nothing in the stack calls home (usage reports, update checks and plugin downloads are switched off). Of the stack, only Alloy is on the `monitoring` network, so an app that joins it can send telemetry and be scraped, and can't reach the stores or Grafana. Alloy is also the stack's only part on `monitoring-authentik`, where it scrapes Authentik (see [Authentik](#authentik)).

**Another app** joins the same way, with its own override and an alias of its own, and brings its own scrape config or OTLP receiver ([A companion app](#a-companion-app)). Port 4318 is PagerArchive's: metrics another app sends there are dropped.

### If you made a network named `monitoring` by hand

Until 0.16 the stack joined PagerArchive's network instead. If you made a `monitoring` network yourself to run it, Compose won't take over one it didn't make (`network monitoring was found but has incorrect label`). Switch once, after getting this release's stack files, from `deploy/monitoring`:

```sh
docker compose down                 # keeps the data
docker network rm monitoring
docker compose up -d
```

If `docker network rm` says the network has active endpoints, something else is still on it: `docker network inspect monitoring` shows what, so stop that first, as PagerArchive's `api` may be. Then `docker compose up -d` in PagerArchive's folder joins it again.

If you ran the stack before, without any override, add the one above when you upgrade: `PAGERARCHIVE_NETWORK` is gone, and Alloy can't scrape the API until the API joins. The stack's old `pagerarchive-monitoring_monitoring` network is removed by `docker compose up -d --remove-orphans`, or stays unused and harmless.

## Pointing the API at it

In PagerArchive's `.env` (not the monitoring stack's), add:

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=http://alloy:4318
```

and recreate the API: `docker compose up -d api`. The API reaches Alloy by name because of the override, which put it on the `monitoring` network. Its log then says `telemetry on`, with `traces` and `logs` true and `metrics` false (`docker compose logs api | grep telemetry`). Its metrics stay on `/metrics`, which Alloy scrapes (R75); they're never pushed.

To turn telemetry off again, remove the line (or set `OTEL_SDK_DISABLED=true`) and recreate the API.

## Pointing a receiving client at it

A client on the **same machine** as the monitoring stack (in Docker on PagerArchive's network) uses `http://alloy:4318` too. It's then on two networks, PagerArchive's `pagerarchive_default` and `monitoring`, so it must reach the API as `SERVER_URL=http://pagerarchive-api:8080`, a name only PagerArchive's own network has. Not `http://api:8080`: another app joined to `monitoring` can have a service called `api` too, and Docker's DNS would send some of the client's pages to it ([Reaching the server](client.md#reaching-the-server)). A client on **another machine** (the Raspberry Pi by the antenna) needs Alloy's OTLP port published on the LAN:

1. Next to the stack's `compose.yaml`, create a `compose.override.yaml` with the server's LAN address and a port. An upgrade leaves this file alone:

   ```yaml
   services:
     alloy:
       ports:
         - "192.168.1.20:4318:4318"
   ```

2. Apply it: `docker compose up -d`.
3. On the client, add to its settings:

   ```sh
   docker run ... \
     -e OTEL_EXPORTER_OTLP_ENDPOINT=http://192.168.1.20:4318 \
     ghcr.io/rikiku/pagerarchive-client
   ```

   (For the binary on a Pi, put the same line in its systemd unit's `Environment=`.) The client sends its metrics every 15 s, the stack's step, unless `OTEL_METRIC_EXPORT_INTERVAL` says otherwise: the dashboard's rates need more than one sample a minute.

Anyone who can reach that port can send telemetry into your stack: it asks for no credentials. So publish it on one LAN address, as above, never on the internet, or reach it over the same VPN the client uses for the server (docs/client.md). Metrics sent there can't pass for the API's own (R76b): Alloy keeps only the names the client sends and puts them all under the job `pagerarchive-client`, so nothing pushed keeps "API unreachable" or "Client not receiving" quiet. What someone on your LAN still could do is send made-up traces and log lines, or numbers in a client's name, which the client panels, "Radio stalled" and "Radio not decoding" would believe ([ADR 0066](adr/0066-pushed-metrics-are-the-clients.md) says why there's no password, and how to add one).

The client sends its traces (each page from decode to the server's answer), its log lines and its metrics: lines read, pages decoded and sent, failed sends and retries, pages buffered and dropped, when it last decoded a page and last sent one, and whether the radio pipeline is running (R74). A client that runs the radio itself (`RADIO_FREQUENCY` set) also sends its [radio health](#radio-health). Its `service.instance.id`, and so the `instance` label on its metrics, is its client ID.

## The dashboards

All six are in **Dashboards → PagerArchive**: **Failures**, **A page's path**, **Requests and load**, **Clients**, **Backups and upgrades**, and **Authentik**. They're files (`grafana/dashboards/*.json`): edits made in Grafana don't stick, and an upgrade replaces the files, so save a copy under another name.

Each dashboard starts with **How to read this**, and each panel's **i** (next to its title) says what it shows, what normal looks like and when to worry.

**Links to Explore keep the dashboard's time range.** On a graph from traces, click a line to pin its tooltip: **Open in Explore (this time range)** opens Explore with that series' spans (that user's requests, that query's runs, that step, those failed deliveries) in the dashboard's time range, as fixed times. In the tables, a span ID's **Open the trace (this time range)** opens that trace, and so does a Prometheus dot on **Slowest 10 % of requests** (in a new tab). Grafana's own links can't be given the time range: a dot on a graph from traces (**View trace**) opens Explore at its default **Last 1 hour**. The trace still opens, whatever its age: the Tempo data source looks a trace up by its ID across everything Tempo keeps, not only Explore's range. A log line's **Open the trace** keeps the range it was opened from.

**A page's path.** Where time goes between a receiver decoding a page and it being stored, shown live and sent on: the slowest 10 % of each step (decode, buffer, send, the API's redact, parse, dedup, locate and store, the live update, each integration delivery), pages by outcome, a table of recent pages (click a span ID to open that page's trace), integration deliveries and **failed delivery attempts by kind and cause**, and the log lines from pages and requests (click one for its trace).

Each delivery attempt's span says why it failed, as a kind, never the error's text (R70): `error.type` is the cause (`connection_refused`, `dns_lookup_failed`, `connection_reset`, `network_unreachable`, `timeout`, `tls_not_trusted`, `tls_not_tls`, `tls_handshake_failed`, `address_not_allowed`, `auth_refused`, `mqtt_protocol_refused`, `mqtt_unavailable`, `no_answer`, `bad_request`, `secrets_unreadable`, `too_old`, or the answer's HTTP status such as `HTTP 503`), and `pagerarchive.delivery.failure` what it means for the page: `retryable` (tried again), `refused` (not tried again) or `no_answer` (sent, maybe received, never tried again). In **Explore → Tempo**, `{name="integration.deliver" && span.error.type="connection_refused"}` finds those attempts.

![A page's path](monitoring/dashboard-page-path.png)

One page's trace, opened from that table. The client's `buffer` span is long because the API was unreachable for 20 s; the failed `send` attempts sit inside it, and the one that worked continues into the API's spans:

![A page's trace in Tempo](monitoring/trace.png)

**Requests and load.** Requests per second by route and status, the slowest 10 % by route (the dots are exemplars: click one for that request's trace), requests by user ID from traces, errors, abandoned requests, the slowest database queries, the database pool (connections in use, idle and the most it opens, and how often a request had to wait for one), open live-update connections, and the API's memory (with the 256 MiB budget line), CPU and goroutines (the API's lightweight threads: a count that climbs and never falls back means something is stuck or leaking). At the bottom, **Re-parse**: after an alias, template or profile change the API re-parses the stored messages in the background (a changed profile re-parses the whole archive, which takes hours on a large one), and this row shows how far it has got, how many it does a minute and about how long it has left, or **Idle**. The graph below it has each run's messages to do and done. The API logs the same every 30 s: in **Explore → Loki**, `{service_name="pagerarchive"} |= "re-parse"` has the start line (its reasons and total), a progress line every 30 s (`done`, `total`, `percent`, `per_minute`, `eta_seconds`) and the finished line (SPEC.md R23b, ADR 0041). The state shows too: **Paused** or **Stopped** when an admin paused or stopped it (Administration → Archive → Re-parse, or the PowerShell module), with its progress held where it is. A restart or an upgrade carries a run on from its last batch; a changed profile starts it again from the beginning (SPEC.md R23c, ADR 0043). Each change of state is logged: `|= "re-parse"` finds "re-parse paused", "re-parse resumed", "re-parse stopped" and "re-parse started again" (with the admin's user ID in `by`), "re-parse carried on" after a restart, and the line for a profile change. Below it, **Retroactive redaction** shows the same for the nightly run's check of every stored message after the redaction rules change (SPEC.md R45a, ADR 0044): its state, messages checked of those stored when it started, checked per minute, time left, and a graph of each run. Each changed message's new text and its re-parse are written together, so a run cut short leaves nothing half done; a restart carries it on at once, the next nightly run starts a stopped one again, and a paused one waits for an admin. In Loki, `|= "retroactive redaction"` has its start, progress (every 30 s), carried-on and finished lines, and each admin's change with their user ID in `by`. Last, **Don't store pages** shows the same for the deletion of a template's stored pages after an admin turned its "Don't store pages" on, or put an alias on such a template, and confirmed (SPEC.md R96c, R96d, ADR 0072): its state, pages deleted of those it had to delete, deleted per minute, time left, and a graph of each run. Counts only: never a page or a capcode. In Loki, `|= "dont store deletion"` has its start, progress (every 30 s), carried-on and finished lines.

**Abandoned requests** (SPEC.md R73a). When a browser or client goes away before the API has answered (a tab closed, a phone that lost its signal, someone who gave up waiting), the request's database work stops and the request is **abandoned**: not an error. The API logs it at INFO as `request abandoned` with its route pattern (never the path or query), answers 499 (nginx's "client closed request"; nobody reads it), so it isn't a 5xx in `pagerarchive_http_requests_total` or the Failures dashboard, and counts it in `pagerarchive_http_requests_abandoned_total{route}`, a counter by route pattern. **Abandoned requests per minute, by route** on Requests and load graphs it. A few now and then are normal. A route whose abandoned rate keeps rising has pages slow enough that people give up: look at its line in **Slowest 10 % of requests**. A page post (`POST /api/v1/pages`) that the client abandons isn't a refused page: the client keeps the page and sends it again. A time limit of the API's own is never an abandoned request: what happens then is unchanged (the scrubber leaves its counts out, for one), and an error from one is still logged as an ERROR.

![Requests and load](monitoring/dashboard-requests.png)

**Clients.** Each client as the server sees it (last heard, receiving or not, clock ahead), each client's own numbers, and the radio's health. **Radio: pipeline restarts by reason** counts the times a client started `rtl_fm` and `multimon-ng` again by itself after the dongle dropped out or stalled (R13b): now and then is a hiccup it got over, steadily is a dongle that keeps going. **Pages decoded: the last 30 minutes against the usual** puts each client's count beside what it usually decodes then (the same half hour on the 7 days before, the busiest left out) and a dashed line at a quarter of that, where **Radio not decoding** fires: audio fine and that line near the dashed one is the signal, not the dongle. **Lines read** stopping means the radio or decoder has stopped; lines still read but **failed sends** climbing and pages **buffered** means the network or the server. **Client versions and automatic upgrades** has, beside the **Server version**, each client's version (R14c), how long it has been **behind** the server (**Behind for**: an older release than the server's; **Client behind the server** fires after a day), and for a client whose host has [automatic upgrades](client.md#automatic-upgrades) on, its last check and result, a run going now (its step) and whether its last upgrade failed (R84p). These come from the server's `/metrics`, not the client's telemetry, so they work for a client with telemetry off: `pagerarchive_client_version_info{client,version}`, `pagerarchive_client_behind_since_timestamp_seconds{client}`, and `pagerarchive_client_auto_upgrade_*{client}` (`enabled`, `reported_timestamp_seconds`, `last_check_timestamp_seconds`, `last_check_result{result}`, `last_success_timestamp_seconds{from,to}`, `failures_total`, `failing`, and while a run is going `run{step}`, `run_start_timestamp_seconds` and `target_info{to}`). **Pages discarded as probably noise, per hour, by receiver** (`pagerarchive_noise_discarded_total{client}`, from the server) counts the pages the server discarded into its 7-day quarantine while an admin has discarding turned on (R35i): a few a day is normal; a burst from one receiver is its antenna, and **Noise burst from one receiver** fires past 20 in an hour.

"Each client's own view" keeps a client that has **stopped reporting**: it shows the last values it sent in the dashboard's time range, and **Last report** says how long ago they came (orange after 5 minutes). Without that, a switched-off client would drop out of the table after 5 minutes, just when you want to see what it said last. A client reading stdin shows *not run by the client* in the radio columns.

![Clients](monitoring/dashboard-clients.png)

**Backups.** How long since the last good backup (orange after 26 hours, a night missed; red after 36, when **Backup failing** fires), whether the last one failed, and each good night's three numbers: the size of both dumps, how long the dumps took and how long the check took (R86d). The check restores everything, so it grows with the archive, and a check that takes more than 12 hours fails the night: this is where you see that coming. See [Backups](deploy.md#backups).

The same dashboard (**Backups and upgrades**) shows **automatic upgrades**, when they're on (R84h; [Automatic upgrades](deploy.md#automatic-upgrades)). At the very top, **Automatic upgrade running now** says plainly when a run is going: "Upgrading to 1.19.0: backing-up" with the time since it started (orange after 2 hours), and **Upgrade run started** the time it started; a run still checking shows "Automatic upgrade: checking", as it doesn't know the release yet. Idle, they say "No upgrade running" and "Idle". A run that upgrades spends most of its time **backing-up**: the same backup and check as the nightly one, so on a big archive (millions of pages) tens of minutes is normal; the nightly dump and check times on the same dashboard say how long to expect. A step that stays put for hours, with nothing else moving, is a run that stopped part way (the host restarted): the next hourly run marks it, and **Last upgrade** turns red. Below them: how long since the last check, which is when a run last checked for a release, at its start, so during a run it counts from that run's start (orange after 2 hours, red after 3, when Administration says they've stopped), whether the last upgrade failed (red while it did: rolled back, or needing you, when **Upgrade failed** fires), the last successful upgrade with its versions, how many failed and were rolled back, and the version history: the version the API reported over time. The upgrade script runs on the host, so its log comes in as a file: in **Explore → Loki**, `{service_name="pagerarchive-auto-upgrade"}` has one line per step (check, verify, backup, upgrade, health, rollback, restore), labelled with `step`, `result` and `level`, with the versions and, on a failure, the reason. Only those fields are kept: Alloy rebuilds each line from them, and drops any line that isn't one of the script's. For that, the stack mounts the script's status folder read-only: set `AUTO_UPGRADE_STATUS_DIR` in this stack's `.env` to the same folder as in PagerArchive's, as an absolute path. That needs the stack on the same host as PagerArchive; on another host the metrics, the dashboard and the alert still work, through the API, and only the log lines are missing.

**Failures.** One place that answers "is anything failing, and what?" (R89). At the top, the alerts firing now, then one square per kind of failure, green while there's none: the API's server errors (5xx) and pages refused in the last hour, clients not receiving, radios stalled or not decoding, clients' failed sends, failed integration deliveries, accounts locked, the last nightly run, backups, automatic upgrades, a database extension update waiting to be run by hand, Authentik down, failed sign-ins and Authentik's errors. Below them, graphs of when (server errors by route, refused pages by status, clients' failed sends, retries and dropped pages, failed deliveries by kind, Authentik's failed sign-ins and errors), the clients holding pages they couldn't send yet, and the API's and clients' **ERROR and WARN log lines counted by message**, with the lines themselves (click one for its trace) and the automatic upgrades' failed steps. A log line's message is always a fixed text from the code, never page text, search terms, names or addresses (R70), so counting by it is safe. Each panel's **(i)** says what it counts; the other dashboards have the detail.

Geocoding has no square of its own: it runs in PagerArchive's database, so a failure there fails the page's whole ingest, and shows as a server error on `POST /api/v1/pages`. An address that isn't found isn't a failure.

**Authentik.** Whether Authentik's server and worker are up, sign-ins that worked and failed (by where they failed: the password, the second factor, or other; never who or from where), accounts locked, Authentik's errors by kind, its requests by status, the 5xx by view and the slowest 10 % by view, flows started (a sign-in, an enrolment, a recovery), the worker's tasks (run, failed, retried, given up) and the tasks that failed, the queue, and its database connections and errors. See [Authentik](#authentik) for how the stack reaches it.

## Notifications

The API's metrics count [notifications](phone.md#notifications) (SPEC.md R93g), never by person or by what they say:

| Metric | What it is |
|---|---|
| `pagerarchive_notification_devices` | Phones and browsers turned on, of the people [they're for](deploy.md#notifications) (admins only, or everyone) |
| `pagerarchive_notifications_total{result}` | Sends since the API started: `sent` (the push service took it), `gone` (the browser's subscription has ended, so the device was turned off), `refused` (the push service won't take it), `failed` (sent, but never answered, so it isn't sent again), `too_late` (still not sent after 15 minutes: the push service couldn't be reached or kept failing, or the API was stopped; for the reminder that a phone's are about to stop, not sent before they did) and `cancelled` (the person signed out, paused it or lost access during the delay, or opened the app before a reminder was sent) |

A rise in `too_late` with few `sent` usually means the API can't reach the internet on port 443, or a push service is down. There's no alert for it: notifications are best effort.

## Authentik

Authentik signs everyone in (SPEC.md R40), so the stack watches it too (R89a): a [dashboard](#the-dashboards) and three alerts, **Authentik down**, **Failed sign-ins** and **Authentik tasks failing**.

**Its metrics.** Authentik's server and worker each serve Prometheus metrics on port 9300 inside their containers, with no password. So they're never published on the host: the [override](#starting-the-stack) joins the two containers to a network of their own, `monitoring-authentik`, which the stack makes. Only Alloy and those two containers are on it, and it has no way out. Other apps on `monitoring`, your LAN and the internet can't read the metrics; your reverse proxy forwards Authentik's port 9000, which has none (`/metrics` there says 404). Alloy keeps only the series the dashboard and alerts use, with only known labels: Authentik's others name policy bindings (which can be a user's or a group's name) and property mappings. Alloy finds them at `PA_AUTHENTIK_SERVER_ADDRESS` and `PA_AUTHENTIK_WORKER_ADDRESS` (`pagerarchive-authentik-server:9300` and `pagerarchive-authentik-worker:9300`, the override's aliases). Set both to nothing in the stack's `.env` (`PA_AUTHENTIK_SERVER_ADDRESS=`) to watch no Authentik: the panels say *Not watched* and the alert stays quiet.

**Sign-ins and Authentik's errors** aren't in Authentik's metrics, so PagerArchive's API counts them from Authentik's event log, the way it counts locked accounts: through the role `pagerarchive_metrics`, which may call two functions and read nothing else (R89b). `pagerarchive_authentik_events_5m{action, reason}` is how many of each kind of event there were in the last 5 minutes, every kind every time (0 included): `login`, `login_failed` (with `reason` `password`, `second_factor` or `other`), `system_exception`, `system_task_exception` (a worker task failed, such as an email), `configuration_error`, `policy_exception` and `property_mapping_exception`. Only the counts leave the database: never a username, an address or an event's text. It needs `AUTHENTIK_METRICS_DB_PASSWORD`, as the locked-accounts metric does ([Metrics](deploy.md#metrics)).

**Its logs aren't collected.** Alloy only receives OTLP and reads the automatic upgrades' log file; Authentik's container logs would need Docker's socket or Docker's log folder in Alloy, which is root on the host, and Authentik's lines carry usernames, email addresses and client IP addresses in their fields (P1, R70). The counts above, and the dashboard, say when to look; Authentik's own admin interface (**Events → Logs**, **System → Tasks**) says who and why, to those who may see it.

**The stack on another host.** The network is on one host. To watch an Authentik on another, publish its port 9300 on a LAN address only that host can reach, in PagerArchive's `compose.override.yaml` (`ports: ["192.168.1.20:9300:9300"]` under `authentik-server`; another port for the worker), firewall it to the monitoring host, and set the two addresses. Its metrics have no password, so never publish them more widely.

### An install that already runs the stack

When you upgrade the stack to this release ([Upgrading the stack](#upgrading-the-stack)), it makes the `monitoring-authentik` network and starts scraping Authentik. Until PagerArchive's containers join it, **Authentik down** fires for the server and the worker. In PagerArchive's folder:

1. Add the `authentik-server` and `authentik-worker` parts and the `monitoring-authentik` network to `compose.override.yaml`, as in [the override](#starting-the-stack). Merge them in by hand if your override has other changes (a client service, a proxy network).
2. `docker compose up -d`. Compose recreates the two Authentik containers (sign-ins pause for under a minute) and nothing else. **Authentik down** resolves within a minute or two.
3. If the API connects as its own role (`PAGERARCHIVE_DB_USER` set in `.env`, [The API's database role](deploy.md#the-apis-database-role)), run `deploy/postgres/api-role.sh` once more: it makes the sign-ins function, which the API can't make itself. It changes nothing else and doesn't recreate the API. Until then the sign-in panels say *Not counted* and the API's log says `metrics: Authentik's events unavailable` at most once a minute. An install whose API still connects as the superuser makes it on the API's next start.

Or, to not watch Authentik, set `PA_AUTHENTIK_SERVER_ADDRESS=` and `PA_AUTHENTIK_WORKER_ADDRESS=` in the stack's `.env` before upgrading.

## Radio health

A client that runs `rtl_fm` and `multimon-ng` itself (`RADIO_FREQUENCY` set) passes the audio from one to the other and measures it on the way (R74a). None of the audio is kept or sent anywhere; only these numbers are:

| Number | Metric | What it means |
|---|---|---|
| **Audio** per second | `pagerarchive_client_radio_audio_bytes_total` (its rate) | How much audio came from `rtl_fm`. At its 22,050 samples a second that's **44,100 bytes a second** while the dongle works; anything much less means it's dropping out |
| **Audio level** | `pagerarchive_client_radio_level` | The audio's loudness (RMS) in dBFS since the last report, 0 being full scale. With squelch deliberately off, the receiver hears loud hiss, so expect roughly −20 to −10 dBFS; a level stuck far lower suggests the dongle is giving silence |
| **Radio silent for** | `pagerarchive_client_radio_silent_seconds` | Seconds since audio last came. A few hundredths of a second while it works |
| **rtl_fm messages by kind** | `pagerarchive_client_radio_messages_total{kind}` | `rtl_fm`'s messages, counted: `no_device`, `open_failed`, `usb_transfer_failed`, `tuner_not_locked`, and `other` for anything else, its normal start-up lines included (about 13 each time it starts). Their text goes to the client's own log as before (`docker logs`), never to the stack |
| **Radio restarts** by reason | `pagerarchive_client_radio_restarts_total{reason}` | Times the client started `rtl_fm` and `multimon-ng` again by itself (R13b, [When the dongle drops out](client.md#when-the-dongle-drops-out)): `lost_device` (`rtl_fm` said the dongle was lost, missing or couldn't be opened, and no audio followed), `stalled` (no audio for 30 seconds, nothing said) or `exited` (one of them ended). 0 while the dongle works. A restart now and then is a USB hiccup the client got over; a steady climb is a dongle that's gone or keeps dropping out |

The client deliberately runs `rtl_fm` **with squelch off** (no `-l`), and that matters: a working dongle then always produces audio, hiss included, even when the network sends nothing. With squelch on, a quiet channel would be silence too, and the numbers couldn't tell it from a stuck dongle. Paging decoders usually run without squelch anyway, as it can clip the start of a transmission. Don't add squelch to the client.

Measuring never slows or changes what `multimon-ng` gets: the client copies each chunk to `multimon-ng` first and only then adds it to a few counters, with no locks and nothing waiting on the exporter.

**Three cases, and what to do:**

1. **No audio** (Audio at 0, Radio silent for growing): the dongle has stopped, often after a USB hiccup (`usb_transfer_failed` going up first). The client starts `rtl_fm` again by itself within 30 seconds, and keeps trying while the dongle is missing (**Radio restarts** climbing, Radio running flicking to *STOPPED* between tries); in Docker, once a dongle that worked won't start again 5 times in a row, it exits so that Docker starts it afresh (R13b). If the audio isn't back after 2 minutes, the **Radio stalled** alert fires: the dongle is gone and the client can't bring it back. Reset the dongle: unplug it and plug it back in, or restart the client (`docker restart <client>`); if it keeps happening, try another USB port, a powered hub or a shorter cable.
2. **Audio, but no pages, or far fewer than usual** (Audio about 44 kB/s, Lines read flat or low, **Pages decoded: the last 30 minutes against the usual** down near its dashed line): the dongle is fine, but little comes out of it. Usually the signal: check the antenna and its cable, `RADIO_GAIN` (a fixed gain too low or too high; the audio level moving away from where it usually sits is a hint) and `RADIO_PPM`; a restart of the client (`docker restart <client>`) is worth a try. Or the network is quiet: check another receiver, or wait for the next heartbeat page. **Radio not decoding** fires when the client's last 30 minutes hold under a quarter of the pages it usually decodes then and, with other receivers giving audio, under a third of what the busiest of them decoded (the chart's dotted line), for 30 minutes (R74b): every receiver down together is a quiet network, and doesn't fire it; "Client not receiving" fires only after 30 minutes with no page at all, and a garbled page now and then keeps it quiet.
3. **rtl_fm errors by kind:** `no_device`: the dongle isn't plugged in or isn't passed into the container (`--device /dev/bus/usb`). `open_failed`: something else has it, usually Linux's DVB-T driver (docs/client.md) or a second client. `usb_transfer_failed`: the USB link dropped; expect case 1 next. `tuner_not_locked`: the tuner couldn't tune to the frequency; check `RADIO_FREQUENCY` and `RADIO_PPM`, and the dongle's temperature.

A client reading `multimon-ng` output on stdin has no radio of its own, so it reports no radio health; the dashboard says *not run by the client*.

## Alerts, and where they go

Thirteen alert rules come provisioned (`grafana/provisioning/alerting/rules.yaml`), in the **PagerArchive** folder of **Alerting → Alert rules**:

| Rule | Fires when | Clears when |
|---|---|---|
| **Client not receiving** | a client has sent no page of any kind (heartbeats included) for more than 30 minutes (R39). One alert per client | the client is heard again |
| **Client behind the server** | a client has run an older release than the server's for more than a day (R14b, R14c): the server knows each client's version from its posts and from its host's automatic upgrades ([Receiving client](client.md#automatic-upgrades)), and keeps since when it's been behind across its own restarts. One alert per client; a client from before R14c, which never says its version, raises nothing | the client runs the server's version (or a newer one) |
| **Noise burst from one receiver** | while an admin has discarding probably noise turned on (R35i, off by default), more than 20 pages heard by one receiver alone, with two or more others listening, were discarded in the last hour: that receiver's antenna, cable or dongle, not the network. One alert per client; Administration, Discarded noise, lists the pages for 7 days and can restore any that were real | an hour with 20 or fewer |
| **Radio stalled** | a client running the radio has had no audio from `rtl_fm` for more than 2 minutes, while it still reports: a stuck dongle, or the pipeline not running (R74a). One alert per client. A client that's switched off is "Client not receiving"'s job, not this one's | audio flows again |
| **Radio not decoding** | a client's radio gives audio (about 44,100 bytes a second, so not "Radio stalled"), but in the last 30 minutes it decoded under a quarter of what it usually decodes in that half hour and, with other receivers giving audio, under a third of what the busiest of them decoded in the same 30 minutes, both for 30 minutes (R74b). The second test keeps it quiet when the network itself is quiet (every receiver down together); with one receiver only, there's nothing to compare with and the usual alone decides. A dip that's over within the 30 minutes doesn't fire it. "Usually" is its average for the same half hour on the 7 days before (the days it has), with the busiest of them left out, so one busy day doesn't make the next day's normal traffic look like a fault: its own normal, quiet nights included, with no number about your network in the rule. A client with fewer than two days of history yet, or a usual under 20 pages in the half hour (too few to tell a fault from a quiet spell), raises nothing. Garbled pages count as decoded. All receivers on one PagerArchive are taken to hear one network. One alert per client; its summary says what the busiest other receiver decoded | its last 30 minutes are back above half the usual, or above two thirds of the busiest other receiver's |
| **API unreachable** | Alloy's scrape of `/metrics` has failed for 30 s: the API is down, unreachable, or `METRICS_TOKEN` changed | the scrape works again |
| **Backup failing** | the last nightly backup failed, or the last good one is more than 36 hours old (R86a; [Backups](deploy.md#backups)). It clears after the next good backup. The API works this out, so Administration shows the same thing, and the 36 hours aren't in `rules.yaml` |
| **Upgrade failed** | an automatic upgrade failed and was rolled back, its rollback failed too, or a run stopped part way (R84h; [Automatic upgrades](deploy.md#automatic-upgrades)). The API works this out, so Administration shows the same thing | a later release upgrades, or you run `deploy/auto-upgrade/auto-upgrade.sh clear` after looking |
| **Database extension update pending** | the database image provides a newer version of an extension (PostGIS's, or `pg_trgm`) than the database has registered: `pagerarchive_db_extension_update_pending{extension}` is 1 (R84c). The API checks at start and every hour. Its own role isn't the superuser, so it can't run the update (ADR 0033), and it works on the older version meanwhile: this is a **hand step**. On the server, in PagerArchive's folder, run `docker compose exec backup pagerarchive-backup objects && docker compose exec -e PGOPTIONS='-c search_path=pg_catalog,pg_temp -c restrict_nonsystem_relation_kind=view,foreign-table' db psql -U postgres -c 'ALTER EXTENSION <name> UPDATE;'` with the extension the alert names (postgis first). The first half checks that nothing PagerArchive's migrations didn't make is in the database, and stops there if something is ([Unexpected objects](deploy.md#unexpected-objects)). One alert per extension; no series (the API down, or `/metrics` off) raises nothing ([Upgrading](deploy.md#upgrading)) | the API's next check after the update, within the hour, or at once if you restart the API (`docker compose restart api`) |
| **Authentik down** | Alloy's scrape of Authentik's server or worker has failed for a minute: it has stopped, or isn't on the `monitoring-authentik` network (R89a; [Authentik](#authentik)). One alert per part (`instance`: `server` or `worker`). The server down means nobody can sign in; the worker down, that no email goes out | the scrape works again |
| **Failed sign-ins** | more than 10 sign-ins failed in the last 5 minutes, any account, any reason (R89b): more than mistyping explains | the 5 minutes before hold 10 or fewer |
| **Authentik tasks failing** | one of Authentik's worker tasks failed in the last 5 minutes, such as sending a code or an invitation (R89b) | 5 minutes after the last failure |
| **Live channels stale** | beside RadioArchive (`RADIOARCHIVE_URL` set), PagerArchive has had no good list of the channels the radio has live for more than 15 minutes, or, before a first one, has been asking for 15 minutes (R92g): `pagerarchive_live_channels_age_seconds` is over 900. Listen links then use the last list (or carry every channel). `pagerarchive_live_channels_fetch_failures_total{reason}` says why (`unreachable`, `status` or `invalid`), and the API logs a WARN ([Beside RadioArchive](deploy.md#beside-radioarchive)). Standalone, there is no series, and nothing is raised | the radio gives a good list again |

![A firing alert](monitoring/alert-firing.png)

**The thresholds** are the numbers in `params:` in `rules.yaml`, in seconds: `[1800]` for "Client not receiving", `[120]` for "Radio stalled"; "Failed sign-ins"'s `[10]` is a count. "Radio not decoding" has three, each marked THE THRESHOLD SETTING: the window (`[30m]`, in its four queries, 29 times: change them together), the floor (`>= 20` usual pages in the window) and the lines: `score` measures the client against a quarter of its usual (`* 4`) and a third of the busiest receiver (`* 3`), and the rule fires under `[1]` (under both) and clears over `[2]` (back over twice either: half the usual, two thirds of the busiest). Its `for: 30m` is how long under the lines before it fires. On a quiet network, a longer window (`[1h]`, keeping the floor at 20) lets it watch a network half as busy, at the cost of firing later. The Clients chart and the Failures square have the same numbers in their queries, for the dashboards to match. Change them and restart Grafana (`docker compose restart grafana`). An upgrade replaces this file, so change them again afterwards. They're in the file because Grafana doesn't fill in settings inside an alert rule's query. "Radio stalled" can take up to one client metrics interval (`OTEL_METRIC_EXPORT_INTERVAL`) plus 30 s longer than its threshold to fire.

**Where alerts go.** Out of the box, **nowhere**: Grafana 13 starts with no contact point, and its default notification policy sends to one named `empty` that does nothing. The rules still fire and show in **Alerting → Alert rules**, but nobody is told until you add a contact point and make it the default policy's. Credentials stay in Grafana, never in the repository. In Grafana:

- **Pushover:** **Alerting → Contact points → + Add contact point**. Name it, choose **Integration: Pushover**, paste your Pushover **API token** (from an application you create at pushover.net) and **user key**, and **Test** it.
- **Email:** Grafana needs a mail server first. Add to the `grafana` service's `environment` in `compose.yaml` (or a `compose.override.yaml` next to it): `GF_SMTP_ENABLED: "true"`, `GF_SMTP_HOST: smtp.example.org:587`, `GF_SMTP_USER`, `GF_SMTP_PASSWORD` (from `.env`, like the admin password) and `GF_SMTP_FROM_ADDRESS`, then `docker compose up -d grafana`. Then add a contact point with **Integration: Email** and your address, and **Test** it.
- **Webhook** (your own receiver, or a chat service that takes webhooks): add a contact point with **Integration: Webhook** and the receiver's URL. Grafana POSTs JSON with each alert's status, labels (`client`), summary and a link back to the rule (built from `GRAFANA_ROOT_URL`). Grafana is the only part of the stack with a way out, so the receiver only has to be reachable from the server.

Then, whichever you chose: **Alerting → Notification policies**, edit the **Default policy**, and set its contact point to the new one. Within about a minute any alert that is already firing is sent there.

Like integrations, these alerts are a convenience for you as the operator, not operational alerting (SPEC.md section 4).

## Your first incident

The shed receiver's antenna cable has worked loose. Here's how the stack tells you, and how you find out why.

1. **The alert.** Pushover says: *Client not receiving — Client shed-receiver has sent nothing for 31m*. The server hasn't heard anything from that client, heartbeats included, for over 30 minutes.
2. **Is it the radio or the network?** Open **Clients**. In "Each client's own view", the shed receiver's **Last page decoded** is 31 minutes ago, but **Last send that worked** is too, and **Radio running** says *running*. In "Lines read from the decoder", its line stops at the same time. The client is up and talking to the monitoring stack, so the network is fine; the decoder has stopped producing pages. That points at the radio: the antenna, the dongle or interference. (If instead lines were still being read and decoded, with **failed sends** climbing and pages **buffered**, the problem would be between the client and the server.)
3. **What happened just before?** Open **A page's path**, and in "Recent pages" find the last page from `shed-receiver` (the `pagerarchive.client.id` column). Click its span ID to open its trace, which shows the client's decode, buffer and send, then the API's steps. All normal: the last page arrived fine.
4. **The logs around it.** In the trace view, a span's **Logs for this span** button opens Loki with that trace's log lines; or in **Explore**, choose **Loki** and run `{service_name="pagerarchive-client", service_instance_id="shed-receiver"}`. Nothing but "page" lines, then silence: no errors from the client itself.
5. **Fix and confirm.** You reseat the cable. Within a minute the client decodes a heartbeat, the server hears it, and the alert sends *Resolved*.

The same steps work the other way round. Slow pages? **A page's path** shows which step is slow, and the trace shows whether it was the database (an `InsertMessage` span), geocoding (`ingest.locate`) or a slow integration endpoint (`integration.deliver`). High load? **Requests and load** shows which route and which user ID; click an exemplar dot for a slow request's trace, and from there its log lines.

## Memory and disk

Measured on the test machine (`scripts/monitoring-checks.sh`, two runs on 2026-10-30), as Docker reports each container's memory, sampled every 10 s. "Idle" is the first 2 minutes after starting; "during A65" is the alert check (clients posting, the API stopped and started); "viewing dashboards" is while test data was fed in and the screenshots on this page were taken, which runs TraceQL queries in Tempo:

| Container | Idle | During A65 | Viewing dashboards |
|---|---|---|---|
| Grafana | 372–552 MiB | 353–578 MiB | 574–786 MiB |
| Tempo | 58–75 MiB | 108–111 MiB | 188–224 MiB |
| Loki | 52–75 MiB | 56–76 MiB | 63–121 MiB |
| Alloy | 50–52 MiB | 49–51 MiB | 50–109 MiB |
| Prometheus | 40–44 MiB | 42–46 MiB | 85–94 MiB |
| **All five** (sum of each one's peak) | **618–752 MiB** | **638–832 MiB** | **960–1,334 MiB** |

Grafana is most of it, and varies most between runs. Plan on about 1 GB, more while someone has dashboards open. (These runs used Tempo 2.10.10. Tempo 3.1.1, now in the stack's `compose.yaml`, used about a quarter as much idle: 34 MiB against 127 MiB, measured side by side with nothing else running.)

**After an hour in use** (the test machine on 2026-10-31, Tempo 3.1.1: a PagerArchive with one receiving client posting a page every 30 s, both sending telemetry, and nobody looking at Grafana; sampled every minute for 65 minutes): all five used **845 MiB** at 60 minutes. Grafana 222 MiB, Alloy 278, Tempo 224, Prometheus 62, Loki 59. Tempo grew over the first 35 minutes, from 98 MiB, as it kept the newest traces, then stayed between 190 and 236 MiB. The others hardly moved.

**Why Alloy's number varies so much** (50 MiB in one run, 270 to 410 in another): Alloy is a single 543 MiB program, and Docker counts the parts of it the kernel has read and cached as memory of the first container that read them. Alloy's own memory was 48 MiB of its 278. That cache isn't Alloy growing, and the kernel gives it back when the machine needs it. To see the split, read `anon` (the program's own) and `active_file` (cache) in the container's `memory.stat` (`/sys/fs/cgroup/system.slice/docker-<container ID>.scope/memory.stat` on most Linux machines).

The stack isn't counted in PagerArchive's resource budget (like Authentik). On disk, traces are kept 7 days (`tempo/tempo.yaml`'s `block_retention`), logs for `LOGS_RETENTION` and metrics for `METRICS_RETENTION`, both in the stack's `.env` (defaults `168h`, 7 days, and `30d`). At hobby scale (about a page a minute) that's well under a gigabyte.

**How long logs are kept.** `LOGS_RETENTION` is a number and a unit, `h`, `d`, `w` or `y`: `2160h` and `90d` are both 90 days. A bare number (`90`) stops Loki from starting, and `docker compose logs loki` says why. Unset, or left out of an `.env` from before the setting, it's `168h`. Loki's compactor deletes logs older than that, checking every 15 minutes and deleting 2 hours after it marks them. Change it, then `docker compose up -d`, which recreates Loki with the new value. To see the value Loki is using (it writes durations its own way: `168h` as `1w`, `2160h` as `90d`):

```sh
docker compose exec grafana wget -qO- http://loki:3100/config |
  awk '/^limits_config:/ { on = 1; next } /^[^ ]/ { on = 0 } on && $1 == "retention_period:"'
```

(Loki's image has no shell or `wget`; Grafana's, on the same internal network, has. Loki's own `/config?mode=diff` fails in Loki 3.7.)

Logs' disk grows about in step with how long they're kept. On a production install, Loki held **8.6 MB for 7 days** of PagerArchive's logs, about 1.2 MB a day, so 90 days is roughly 110 MB. A companion app sending its own logs ([below](#a-companion-apps-otlp)) adds its own share, at its own volume.

## The OTEL settings

PagerArchive uses the standard OpenTelemetry environment variables. The ones you're likely to need:

| Variable | Meaning |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Where to send everything, e.g. `http://alloy:4318`. **Unset: telemetry is off**, nothing is sent and nothing tries to connect |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, `..._LOGS_ENDPOINT`, `..._METRICS_ENDPOINT` | One signal somewhere else (the full URL, ending `/v1/traces` and so on) |
| `OTEL_SDK_DISABLED=true` | Everything off, whatever else is set |
| `OTEL_TRACES_EXPORTER`, `OTEL_LOGS_EXPORTER`, `OTEL_METRICS_EXPORTER` | `none` turns that signal off; `otlp` (the default) is the only other choice |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` (the default) or `http/json`. `grpc` isn't supported: that signal stays off and the log says so |
| `OTEL_SERVICE_NAME` | Defaults to `pagerarchive` and `pagerarchive-client` |
| `OTEL_RESOURCE_ATTRIBUTES` | Extra labels, e.g. `deployment.environment.name=home`. Only standard keys are kept: `service.*`, `deployment.environment(.name)`, `host.name`, `host.arch` |
| `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` | Every trace is kept by default; e.g. `parentbased_traceidratio` with `0.1` keeps one in ten |
| `OTEL_EXPORTER_OTLP_TIMEOUT` | How long one export may take, in ms (default 10000). A batch that doesn't make it is dropped |
| `OTEL_EXPORTER_OTLP_HEADERS` | Headers for a collector that wants them (`Authorization=Bearer ...`) |
| `OTEL_BSP_*`, `OTEL_BLRP_*`, `OTEL_METRIC_EXPORT_INTERVAL` | Batching and how often the client sends its metrics (the client's default is 15000 ms; at the standard 60000 the clients dashboard's rates show no data) |

Trace context travels as W3C `traceparent` only; `OTEL_PROPAGATORS` is ignored and baggage is never read or sent, because it could carry anything into a span.

**When the collector is down or slow**, nothing waits for it: spans and log lines go into bounded queues and are sent in batches in the background, and a batch the collector doesn't take in time is dropped. The API and client say so in their own log at most once a minute: `telemetry: the collector isn't taking data; dropping telemetry (said at most once a minute)`, with how many items were dropped. Pages, requests and deliveries are never delayed or lost because of it (R69, A64).

## When something doesn't show up

- **No data at all in the client panels or "up" alerts firing:** Alloy can't scrape the API. Check `PA_METRICS_TOKEN` matches the API's `METRICS_TOKEN`, and `docker compose logs alloy`. The API must be on the `monitoring` network, with the alias in `PA_API_ADDRESS` (`docker network inspect monitoring`; [the override](#starting-the-stack)).
- **Authentik's panels say "Not watched", or "Authentik down" fires:** Alloy can't scrape Authentik. Its server and worker must be on the `monitoring-authentik` network, with the aliases in `PA_AUTHENTIK_SERVER_ADDRESS` and `PA_AUTHENTIK_WORKER_ADDRESS` ([the override](#starting-the-stack); `docker network inspect monitoring-authentik`). **"Not counted"** on the sign-in panels: the API can't read Authentik's events: `AUTHENTIK_METRICS_DB_PASSWORD` isn't set, or an API with its own role needs `deploy/postgres/api-role.sh` run once more ([Authentik](#an-install-that-already-runs-the-stack)).
- **Metrics but no traces or logs:** `OTEL_EXPORTER_OTLP_ENDPOINT` isn't set on the API (after adding it, `docker compose up -d api` recreates the API with it). The API's log says `telemetry on` when it's set.
- **The API's log says "dropping telemetry":** it can't reach Alloy. Is the monitoring stack running? `docker compose ps` in `deploy/monitoring`.
- **Traces and metrics but no new log lines:** Loki stops taking logs when the disk holding its data is more than 90% full, and says `disk usage exceeded threshold, throttling writes` once, then refuses every write (`docker compose logs loki | grep -c "Ingester is shutting down"` counts them; Alloy logs `Exporting failed. Dropping data.` for `otelcol.exporter.otlphttp.loki`). Lines sent meanwhile are lost. Free space on that disk, then `docker compose restart loki`.
- **Few client log lines:** that's normal. A client logs when it starts, when it can't reach the API, and when it stops (with why); a page decoded or sent isn't a log line (it's a span and a metric).
- **No client metrics:** the client needs `OTEL_EXPORTER_OTLP_ENDPOINT`, and a client on another machine needs Alloy's port published and reachable (see [Pointing a receiving client at it](#pointing-a-receiving-client-at-it)). It sends metrics every `OTEL_METRIC_EXPORT_INTERVAL` (default a minute).
- **Tempo logs `error calling scheduler` … `no jobs found`** about once a minute: its background worker asking for compaction or retention work when there is none. It's harmless.
- **A trace from the last 30 seconds isn't found yet:** Tempo 3 leaves the newest 30 s out of searches (`query_end_cutoff`) while it's still being written. Wait a moment and search again.
- **A span named `unnamed`:** the app saw a span name that isn't on its allowlist. Report it: it's a bug, and nothing private left with it.

## A companion app

Another app on the same host (see [Deploying](deploy.md#a-companion-app)) can use this stack too, with its own scrape config, alert rules and dashboards, by dropping them into three folders in the stack's folder (`deploy/monitoring`):

| Folder | Files | How they load |
|---|---|---|
| `include/alloy.d/` | `*.alloy` | At Alloy's start, with `alloy/config.alloy`, as one configuration: a file here can send to the stack's components, such as `prometheus.remote_write.prometheus.receiver`, and its own components need names nobody else uses |
| `include/alerts.d/` | Grafana alert rule files (`*.yaml`, `*.yml`, `*.json`, provisioning format) | At Grafana's start, with the stack's own rules. Give its rules their own folder, group and UIDs |
| `include/dashboards.d/` | `*.json` dashboards | Read every minute. One in a subfolder goes in the Grafana folder of that name (`Companion/calls.json` in **Companion**); one at the top, in **General**. Give them their own UIDs |

For example, a scrape of the other app's server, on the `monitoring` network that app joins as PagerArchive does:

```alloy
prometheus.scrape "companion" {
  targets    = [{"__address__" = "companion:8080"}]
  job_name   = "companion"
  forward_to = [prometheus.remote_write.prometheus.receiver]
}
```

After changing a file in `include/alloy.d/` or `include/alerts.d/`, restart that service: `docker compose restart alloy` or `docker compose restart grafana`. Their logs list each included file (`include: ...`) as they start. A file Alloy can't read stops Alloy, as a broken `config.alloy` would: `docker compose logs alloy` says where.

The folders come empty in the release's archive, so a new install has them, and an upgrade, by hand or automatic, never writes, replaces or deletes anything in them; nor does a rollback. Each is mounted read-only. Files there must be readable by Grafana's and Alloy's users: `chmod -R a+rX include` after copying them in.

### A companion app's OTLP

A companion app that sends its own OTLP (traces, logs or metrics) gets **its own receiver and its own allowlist**, in its own file in `include/alloy.d/`. It never sends to PagerArchive's receiver (port 4318), and never adds to PagerArchive's allowlist in `alloy/config.alloy`: that allowlist is PagerArchive's own (ADR 0013 §3), and only what PagerArchive itself is allowed to send is on it. The companion's file says which of its own attributes may be kept, and an upgrade of this stack leaves it alone.

Its receiver listens on a port of its own, which needn't be published: the companion reaches it on the `monitoring` network, as `alloy:<port>`. Its components' names start with the app's name, since they share one configuration with the stack's. A minimal example for logs, for a made-up app named `companion` that sends to `http://alloy:4319`:

```alloy
// companion's own OTLP, on its own port (unpublished; on the monitoring network).
otelcol.receiver.otlp "companion" {
  http {
    endpoint = "0.0.0.0:4319"
  }
  output {
    logs = [otelcol.processor.transform.companion_allowlist.input]
  }
}

// companion's allowlist: only these resource and log attributes are kept.
otelcol.processor.transform "companion_allowlist" {
  error_mode = "ignore"
  log_statements {
    context    = "resource"
    statements = [
      `keep_keys(resource.attributes, ["service.name", "service.version", "service.instance.id"])`,
    ]
  }
  log_statements {
    context    = "log"
    statements = [
      `keep_keys(log.attributes, ["companion.job_id", "companion.outcome"])`,
    ]
  }
  output {
    logs = [otelcol.exporter.otlphttp.loki.input]
  }
}
```

Its logs go to the stack's Loki, kept for `LOGS_RETENTION` like PagerArchive's. Loki turns the dots in an attribute's name into underscores (`companion.job_id` is `companion_job_id` in a query) and keeps service.name as the `service_name` label: `{service_name="companion"}`. Traces or metrics need their own `trace_statements` or `metric_statements` and outputs (`otelcol.exporter.otlphttp.tempo.input`, `otelcol.exporter.prometheus.default.input`). Metrics sent that way can't use the job (service.name) `pagerarchive`, `pagerarchive-client` or `authentik`: those are dropped (R76b). The stack's check (A145) loads a file like this and sends it a record with one allowed and two other attributes: only the allowed one reaches Loki.

## Upgrading the stack

From the folder with PagerArchive's `compose.yaml`, get the new release's archive, then the stack's compose file, and pull and start:

```sh
base=https://github.com/RIKIKU/PagerArchive/releases/latest/download
curl -fL $base/pagerarchive-config.tar.gz | tar -xz
cd deploy/monitoring
curl -fL -o compose.yaml $base/monitoring-compose.yaml
docker compose pull && docker compose up -d
```

`.env` and `compose.override.yaml` stay as they are, and so do the stack's data and what another app put in `include/` ([A companion app](#a-companion-app)). `docker compose up -d` recreates the services whose image or files changed.

A patch release of PagerArchive changes nothing here, so that's only needed when a new minor or major version comes out. In between, `docker compose pull && docker compose up -d` in this folder gets upstream's patches for Loki and Grafana, which are named by their major.minor tags. Alloy, Tempo and Prometheus publish no such tag, so they stay at the exact version in `compose.yaml` until a release changes it.
