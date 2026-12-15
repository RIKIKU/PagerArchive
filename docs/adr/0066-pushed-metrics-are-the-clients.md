# ADR 0066: Pushed metrics are the clients', never the API's

## Status

Status: Proposed (the implementer's calls, 2026-12-15), for the owner's review on the pull request. It closes a low-severity finding of the security review. SPEC.md R76b; A193. No migration, no setting and no change to the API or the client.

## Context

The example monitoring stack (R76) gets metrics two ways. Alloy **scrapes** the API's `/metrics` with a token (R75), and receiving clients **push** theirs over OTLP to port 4318 (R74). That port asks for no credentials. Any app on the `monitoring` network can reach it, and so can the whole LAN once it's published for a client on another machine, as docs/monitoring.md explains.

Both ended up in Prometheus the same way. Alloy's exporter makes the `job` label from the sender's `service.name` and `instance` from its `service.instance.id`, so a sender calling itself `pagerarchive` got `job="pagerarchive"`, the scrape's own. "API unreachable" is `max(up{job="pagerarchive"})`: pushing `up` as 1 kept it quiet while the API was down.

The attribute allowlist already took the `client` label off anything pushed, so a forged last-seen time couldn't be given to one client, and "Client not receiving" still fired. That was luck, not a rule.

The port can't be closed: clients on other machines use it, and one that nobody reconfigures has to keep working after an upgrade.

## Decisions

### 1. The collector says whose pushed metrics are

PagerArchive's OTLP metrics go through a step of their own (`prometheus.relabel "clients"`) that:

- **keeps only the metrics the client sends**, by their Prometheus names. `up`, the API's metrics and anything made up are dropped. A test compares the list with the client's code, so a metric added to one and not the other fails CI.
- **sets `job` to `pagerarchive-client`**, whatever the sender's `service.name` was.

`pagerarchive-client` is what a client's metrics were already called, so their series carry on across the upgrade, and "Radio not decoding" keeps its 7 days of history. A new name, such as `pagerarchive-otlp`, would have started every series again for nothing.

No dashboard or alert rule changes. Those on scraped metrics already ask for `job="pagerarchive"`, which nothing pushed can have now. Those on the clients' own metrics ask for no job, so they also find what a client with its own `OTEL_SERVICE_NAME` sent before the upgrade.

Pinning the alert rules to the scrape's `instance` as well was the other way. Refused: the address is a setting (`PA_API_ADDRESS`), Grafana doesn't fill settings into a rule's query, and a sender can choose its `instance` anyway.

### 2. A companion app's metrics keep their names, not our jobs

A companion app's own receiver (R76a) may send metrics to `otelcol.exporter.prometheus.default`. That name stays, so a companion's file works unchanged. Series whose job is `pagerarchive`, `pagerarchive-client` or `authentik` are dropped there.

A companion's file can also write straight to `prometheus.remote_write.prometheus`. Nothing is checked there: the file is the operator's own configuration.

### 3. No password on the port, for now

Recommended against building one in:

- What mattered, alerts silenced by anyone on the LAN, is closed without it.
- The token would go over the LAN in plain HTTP with every push, so someone able to listen there would have it.
- It would be optional, because existing clients have none, and an optional setting protects only those who find it.

What it would still buy is keeping made-up traces, log lines and client numbers out. An operator who wants that can have it today, without a change here. Put a second receiver in `include/alloy.d/`, which upgrades leave alone:

```alloy
otelcol.auth.bearer "remote_clients" {
  token = sys.env("CLIENT_OTLP_TOKEN")
}

otelcol.receiver.otlp "remote_clients" {
  http {
    endpoint = "0.0.0.0:4320"
    auth     = otelcol.auth.bearer.remote_clients.handler
  }
  output {
    traces  = [otelcol.processor.filter.no_events.input]
    logs    = [otelcol.processor.transform.allowlist.input]
    metrics = [otelcol.processor.transform.allowlist.input]
  }
}
```

Then, in the stack's `compose.override.yaml`, give `alloy` the `CLIENT_OTLP_TOKEN` variable and publish 4320 instead of 4318; and on each remote client set `OTEL_EXPORTER_OTLP_ENDPOINT` to the new port and `OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer <token>"`. Tried by hand on Alloy 1.22.1 and 1.23.0: no token or a wrong one gets 401, the right one 200. Port 4318 stays open to the `monitoring` network, where the API uses it.

## Consequences

- An upgrade needs nothing on any client. The stack's Alloy is recreated with the new file.
- An install that keeps its own copy of `config.alloy` has to take this change into it by hand.
- Metrics that something other than a PagerArchive client sent to port 4318 are no longer kept. The docs used to allow another app to do that; it gets its own receiver (R76a). `target_info`, which nothing here used, goes too.
- A client newer than the stack that sends a metric this list doesn't have loses that metric until the stack is upgraded.
- Someone who can reach the port can still push a client's own metrics in that client's name, so "Radio stalled" and "Radio not decoding" can be misled, and can push traces and log lines. "Client not receiving", which comes from the API, can't be misled that way.
