#!/bin/sh
# A65, A67, A80's alert, A83's alert, A90's Grafana part, A113, A115, A119, A122's Grafana part, A123's and A124's stack parts, A145, A175, A193, A241, A242 and A243 against the example
# monitoring stack itself (deploy/monitoring): the API, its database, Authentik
# and the backup services from the compose file at the top, joined to the
# stack's `monitoring` and `monitoring-authentik` networks by the override
# docs/monitoring.md gives (R76, R89a), as a deployment runs it, and a webhook
# contact point that the test receives on the host. A67's clients run in the
# client image on the API's network, with a stand-in for rtl_fm
# (internal/radio/standin). Memory of the monitoring stack's containers is
# sampled throughout, idle first and then during the checks.
#
# The monitoring stack is installed as a deployment does it (R84, A78): a folder
# with only the release's archive, compose file and filled-in settings, and
# only upstream's images. It's checked like that before the test's own
# overlay is added for the alert checks.
#
# usage: scripts/monitoring-checks.sh [-o OUT] [-s SCREENSHOTS]
#   -o OUT          where the memory samples and summary go (default monitoring-results)
#   -s SCREENSHOTS  also feed the stack test data and take screenshots of a
#                   page's trace, the three dashboards and a firing alert into
#                   this folder (needs Node with web/'s dependencies and
#                   Playwright's Chromium)
# PA_MON_RUN, if set, runs only the checks it matches (go test -run), e.g.
# TestA67; mutation-checks.sh uses it.
# needs: Docker with compose, Go, curl, and no network named monitoring or
# monitoring-authentik (the stack owns those names, on the whole host). Uses
# 127.0.0.1:18091, :19091 (Authentik), :18026, :13001, :14319, :19090 (Prometheus, for A119), :55437 and
# 0.0.0.0:18099 (the webhook, which Grafana reaches through the Docker host's gateway;
# PA_MON_WEBHOOK_PORT another port, on a host where 18099 is taken).
set -eu
cd "$(dirname "$0")/.."

OUT=monitoring-results SHOTS=""
while getopts o:s: opt; do
	case $opt in
	o) OUT=$OPTARG ;; s) SHOTS=$OPTARG ;; *) exit 2 ;;
	esac
done
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)

# Test-only settings, as the stack checks use (deploy/test/stack.vars).
while IFS= read -r line; do
	case $line in "" | "#"*) continue ;; esac
	eval "set_already=\${${line%%=*}+x}"
	[ -n "$set_already" ] || export "$line"
done <deploy/test/stack.vars

for net in monitoring monitoring-authentik; do
	if docker network inspect "$net" >/dev/null 2>&1; then
		echo "a network named $net already exists here: the stack owns that name" >&2
		exit 1
	fi
done

P=pa-mon-$$
BACKUPS=$(mktemp -d)
export BACKUP_DIR="$BACKUPS" BACKUP_UID="$(id -u)" BACKUP_GID="$(id -g)"
# The automatic upgrades' status folder (R84h), which the API and Alloy both
# mount read-only, as docs/deploy.md has a deployment set it. A90's Grafana
# check writes in it as the host's script does.
AUTOUP=$(mktemp -d)
chmod 755 "$AUTOUP"
export AUTO_UPGRADE_STATUS_DIR="$AUTOUP"
export PAGERARCHIVE_VERSION=montest API_BIND=127.0.0.1:18091 AUTHENTIK_BIND=127.0.0.1:19091 MAILPIT_BIND=127.0.0.1:18026 PA_MON_DB_BIND=127.0.0.1:55437
GRAFANA_ADMIN_PASSWORD=test-grafana-admin-password
WEBHOOK_PORT=${PA_MON_WEBHOOK_PORT:-18099}
. ./scripts/install-lib.sh
MONROOT=$(mktemp -d)
MONDIR=$MONROOT/deploy/monitoring
OVERRIDE=$MONROOT/pagerarchive-override.yaml
APP_FILES="-f $PWD/compose.yaml -f $PWD/deploy/test/compose.yaml -f $PWD/deploy/monitoring/test/pagerarchive.yaml -f $OVERRIDE"
app() { docker compose -p "$P" --project-directory "$PWD" $APP_FILES "$@"; }
mon() { in_folder "$MONDIR" -p "$P-mon" "$@"; }

SAMPLER=""
BIN=$(mktemp -d)
cleanup() {
	[ -n "$SAMPLER" ] && kill "$SAMPLER" 2>/dev/null || true
	docker ps -aq --filter "label=pagerarchive.montest=$P" | xargs -r docker rm -f >/dev/null 2>&1 || true
	rm -rf "$BIN"
	mon logs --no-color >"$OUT/monitoring-stack.log" 2>&1 || true
	app logs --no-color api >"$OUT/api.log" 2>&1 || true
	if [ -z "${MON_KEEP:-}" ]; then
		# PagerArchive first: the stack can't remove its network while it's joined.
		app down -v --remove-orphans >/dev/null 2>&1 || true
		mon down -v --remove-orphans >/dev/null 2>&1 || true
		rm -rf "$MONROOT" "$BACKUPS" "$AUTOUP"
	fi
}
trap cleanup EXIT

# The override from the docs, as it's written there, without the list item's indent.
awk '/<!-- monitoring:override -->/ { found = 1; next } found && /^ *```yaml/ { on = 1; next } on && /^ *```/ { exit } on { sub(/^   /, ""); print }' \
	docs/monitoring.md >"$OVERRIDE"
grep -q 'external: true' "$OVERRIDE" || { echo "no override example found in docs/monitoring.md" >&2; exit 1; }

echo "--- building the API and client images and rtl_fm's stand-in ($P)"
app build -q api
docker build -q -f Dockerfile.client -t "pagerarchive-client:montest" . >/dev/null
CGO_ENABLED=0 go build -o "$BIN/rtl_fm" ./internal/radio/standin
export PA_MON_CLIENT_IMAGE=pagerarchive-client:montest PA_MON_STANDIN="$BIN/rtl_fm" PA_MON_NETWORK=monitoring \
	PA_MON_API_ADDRESS=pagerarchive:8080 PA_MON_LABEL="pagerarchive.montest=$P"

# mon_up: `docker compose up -d` in the folder, and Grafana answering.
mon_up() {
	start=$(date +%s)
	if ! out=$(mon up -d 2>&1); then
		printf '%s\n' "$out" | tail -n 30 >&2
		exit 1
	fi
	until curl -sf http://127.0.0.1:13001/api/health >/dev/null; do
		[ $(($(date +%s) - start)) -gt 300 ] && { echo "Grafana didn't start" >&2; mon logs grafana | tail -20 >&2; exit 1; }
		sleep 2
	done
	echo "--- monitoring stack ready after $(($(date +%s) - start)) s: $(mon ps --format '{{.Service}}' | sort | tr '\n' ' ')"
}

echo "--- installing the monitoring stack from the release's files, with no checkout ($P-mon)"
sh scripts/ci/release-assets.sh "$MONROOT/assets"
tar -xzf "$MONROOT/assets/pagerarchive-config.tar.gz" -C "$MONROOT"
cp "$MONROOT/assets/monitoring-compose.yaml" "$MONDIR/compose.yaml"
cp "$MONROOT/assets/monitoring-env.example" "$MONDIR/.env"
cat >"$MONROOT/vars" <<VARS
GRAFANA_ADMIN_PASSWORD=$GRAFANA_ADMIN_PASSWORD
PA_METRICS_TOKEN=$METRICS_TOKEN
GRAFANA_BIND=127.0.0.1:13001
GRAFANA_ROOT_URL=http://127.0.0.1:13001
AUTO_UPGRADE_STATUS_DIR=$AUTOUP
VARS
fill_env "$MONDIR/.env" "$MONROOT/vars"
# A175: first as an .env from before LOGS_RETENTION was a setting, without
# it: Loki keeps its default. (The example's value is that default: a unit
# check, TestA175RetentionExampleIsTheDefault.)
sed -i '/^LOGS_RETENTION=/d' "$MONDIR/.env"
chmod -R a+rX "$MONROOT"
listing "$MONROOT" >"$MONROOT.before"
mon_up
status=0

# in_grafana <command...>: run it in the stack's Grafana container, on its
# internal network, where Loki and Alloy are. Loki's image has no shell, and
# nothing of theirs is published; Grafana's image has busybox's wget.
in_grafana() { docker exec "$P-mon-grafana-1" "$@"; }
# a175 <want> <why>: Loki's /config says it keeps logs for <want>, as Loki
# writes a duration (168h is 1w, 2160h is 90d): limits_config's
# retention_period, which the compactor deletes by.
a175() {
	i=0
	until got=$(in_grafana wget -qO- http://loki:3100/config 2>/dev/null |
		awk '/^limits_config:/ { on = 1; next } /^[^ ]/ { on = 0 } on && $1 == "retention_period:" { print $2 }') && [ -n "$got" ]; do
		i=$((i + 1))
		[ $i -lt 60 ] || break
		sleep 2
	done
	if [ "$got" = "$1" ]; then
		echo "--- A175: Loki's /config: limits_config.retention_period: $got ($2)"
	else
		echo "FAIL: A175: Loki keeps logs for '$got', want $1 ($2)" >&2
		status=1
	fi
}
a175 1w "LOGS_RETENTION unset: the default, 168h"

# The stack first, as the docs say: PagerArchive's override needs its network.
echo "--- PagerArchive joins the stack's network through the docs' override"
cat "$OVERRIDE"
app up -d db api backup backup-check authentik-server authentik-worker mailpit >/dev/null 2>&1 ||
	{ app up -d db api backup backup-check authentik-server authentik-worker mailpit; exit 1; }
i=0
until curl -sf http://127.0.0.1:18091/healthz >/dev/null; do
	i=$((i + 1))
	[ $i -gt 120 ] && { echo "API didn't start" >&2; app logs api | tail -20 >&2; exit 1; }
	sleep 1
done
# Authentik makes its tables on its first start (a backup refuses a database
# with none).
i=0
until curl -sf http://127.0.0.1:19091/-/health/ready/ >/dev/null; do
	i=$((i + 1))
	[ $i -gt 300 ] && { echo "Authentik didn't start" >&2; app logs authentik-server | tail -20 >&2; exit 1; }
	sleep 1
done
# Only Alloy: what else other apps on the network could reach (R76).
on_network=$(docker network inspect monitoring -f '{{range .Containers}}{{.Name}} {{end}}')
echo "--- on the monitoring network: $on_network"
case $on_network in *tempo* | *loki* | *prometheus* | *grafana*) echo "FAIL: more than Alloy is on the monitoring network" >&2; status=1 ;; esac
case $on_network in *-db-*) echo "FAIL: PagerArchive's database is on the monitoring network" >&2; status=1 ;; esac
# Authentik's metrics have no credentials: only Alloy and Authentik's server
# and worker are on their network (R89a), and nothing publishes port 9300.
on_ak=$(docker network inspect monitoring-authentik -f '{{range .Containers}}{{.Name}} {{end}}')
echo "--- on the monitoring-authentik network: $on_ak"
for name in $on_ak; do
	case $name in *-mon-alloy-* | *-authentik-server-* | *-authentik-worker-*) ;; *) echo "FAIL: $name is on the monitoring-authentik network" >&2; status=1 ;; esac
done
[ $(echo "$on_ak" | wc -w) -eq 3 ] || { echo "FAIL: want Alloy and Authentik's server and worker on monitoring-authentik" >&2; status=1; }
if docker ps --filter "label=com.docker.compose.project=$P" --format '{{.Ports}}' | grep -q 9300; then
	echo "FAIL: a container publishes port 9300" >&2
	status=1
fi
if listing "$MONROOT" | diff "$MONROOT.before" - >&2; then
	echo "--- the folder holds what it did before up -d"
else
	echo "FAIL: the folder changed" >&2
	status=1
fi
rm -f "$MONROOT.before"
IMAGE_TAG=none check_images "$P-mon" grafana/alloy grafana/tempo grafana/loki prom/prometheus grafana/grafana || status=1
PA_MON_GRAFANA_URL=http://127.0.0.1:13001 PA_MON_GRAFANA_PASSWORD="$GRAFANA_ADMIN_PASSWORD" \
	go test -count=1 -v -run TestA78MonitoringInstalled ./internal/monitortest/ || status=1

# From here on, the test's own overlay: a webhook contact point and Alloy's OTLP port.
# A145 (R76a): a companion app's Alloy config, alert rules and dashboard,
# dropped in the include folders the release made (empty), load with the
# stack's own: a scrape job of Alloy itself, a rule that never fires, and a
# dashboard in a folder of its own.
for d in alloy.d alerts.d dashboards.d; do
	[ -d "$MONDIR/include/$d" ] && [ -z "$(ls -A "$MONDIR/include/$d")" ] || { echo "FAIL: the release's include/$d isn't there, empty" >&2; status=1; }
done
cat >"$MONDIR/include/alloy.d/a145.alloy" <<'ALLOY'
// A145: a made-up companion's scrape, sent on with the stack's own component.
prometheus.scrape "a145_made_up_companion" {
  targets         = [{"__address__" = "127.0.0.1:12345"}]
  job_name        = "a145-made-up-companion"
  scrape_interval = "15s"
  forward_to      = [prometheus.remote_write.prometheus.receiver]
}

// A145: the companion's own OTLP (docs/monitoring.md, "A companion app's
// OTLP"): its own receiver and allowlist, out to the stack's Loki exporter.
otelcol.receiver.otlp "a145_companion" {
  http {
    endpoint = "0.0.0.0:4319"
  }
  output {
    logs = [otelcol.processor.transform.a145_companion_allowlist.input]
  }
}

otelcol.processor.transform "a145_companion_allowlist" {
  error_mode = "ignore"
  log_statements {
    context    = "resource"
    statements = [
      `keep_keys(resource.attributes, ["service.name"])`,
    ]
  }
  log_statements {
    context    = "log"
    statements = [
      `keep_keys(log.attributes, ["companion.job_id"])`,
    ]
  }
  output {
    logs = [otelcol.exporter.otlphttp.loki.input]
  }
}
ALLOY
cat >"$MONDIR/include/alerts.d/a145.yaml" <<'YAML'
# A145: a made-up companion's alert rule, which never fires.
apiVersion: 1
groups:
  - orgId: 1
    name: A145 made-up companion
    folder: A145 companion
    interval: 1m
    rules:
      - uid: a145-made-up-companion
        title: A145 made-up companion rule
        condition: never
        data:
          - refId: zero
            relativeTimeRange: {from: 300, to: 0}
            datasourceUid: prometheus
            model: {refId: zero, instant: true, range: false, expr: "vector(0)"}
          - refId: never
            datasourceUid: __expr__
            model:
              refId: never
              type: threshold
              expression: zero
              conditions:
                - evaluator: {type: gt, params: [1]}
        noDataState: OK
        execErrState: OK
        for: 0s
YAML
mkdir -p "$MONDIR/include/dashboards.d/A145 companion"
cat >"$MONDIR/include/dashboards.d/A145 companion/a145.json" <<'JSON'
{"uid": "a145-made-up-companion", "title": "A145 made-up companion", "schemaVersion": 39, "panels": []}
JSON
chmod -R a+rX "$MONDIR/include"
cp deploy/monitoring/test/compose.yaml "$MONDIR/compose.override.yaml"
mkdir -p "$MONDIR/test"
cp deploy/monitoring/test/alerting-test.yaml deploy/monitoring/test/prometheus-test.yml "$MONDIR/test/"
chmod -R a+rX "$MONDIR/test"
# A119, A242: "Radio not decoding" waits 30 minutes under its lines before
# it fires. The checks' copy waits 2 instead, so they don't sit through
# half an hour each time it should fire (and again for each case that
# shouldn't); TestA242ShippedRuleWaitsHalfAnHour holds the shipped file to
# 30m, and the checks read the wait they test from Grafana.
RULES=$MONDIR/grafana/provisioning/alerting/rules.yaml
sed -i '/uid: pa-radio-not-decoding/,/^        for: 30m$/ s/^        for: 30m$/        for: 2m/' "$RULES"
awk '/uid: pa-radio-not-decoding/ { on = 1 } on && /^        for: / { print $2; exit }' "$RULES" | grep -qx 2m ||
	{ echo "FAIL: couldn't shorten \"Radio not decoding\"'s wait in the checks' copy" >&2; exit 1; }
chmod a+r "$RULES"
cat >"$MONROOT/vars" <<VARS
ALLOY_OTLP_BIND=127.0.0.1:14319
PA_ALERT_WEBHOOK_URL=http://host.docker.internal:$WEBHOOK_PORT/alert
PROMETHEUS_TEST_BIND=127.0.0.1:19090
LOGS_RETENTION=2160h
VARS
fill_env "$MONDIR/.env" "$MONROOT/vars"
mon_up
a175 90d "LOGS_RETENTION=2160h"

echo "--- A145: the include folders' files load with the stack's own (R76a)"
grafana_get() { curl -sf -u "admin:$GRAFANA_ADMIN_PASSWORD" "http://127.0.0.1:13001$1"; }
i=0
until grafana_get /api/dashboards/uid/a145-made-up-companion | grep -q '"folderTitle":"A145 companion"'; do
	i=$((i + 1))
	[ $i -lt 60 ] || { echo "FAIL: the dashboard in include/dashboards.d isn't in its folder after 120 s" >&2; status=1; break; }
	sleep 2
done
grafana_get /api/v1/provisioning/alert-rules/a145-made-up-companion | grep -q '"title":"A145 made-up companion rule"' ||
	{ echo "FAIL: the rule in include/alerts.d isn't provisioned" >&2; status=1; }
grafana_get /api/v1/provisioning/alert-rules/pa-backup-failing | grep -q '"uid":"pa-backup-failing"' ||
	{ echo "FAIL: the stack's own rules went with the included one" >&2; status=1; }
i=0
until curl -sf 'http://127.0.0.1:19090/api/v1/query?query=up%7Bjob%3D%22a145-made-up-companion%22%7D' | grep -q '"value":\[[0-9.]*,"1"\]'; do
	i=$((i + 1))
	[ $i -lt 60 ] || { echo "FAIL: include/alloy.d's scrape reached no Prometheus after 120 s" >&2; mon logs --tail 20 alloy >&2; status=1; break; }
	sleep 2
done
echo "--- A145: the companion's own OTLP receiver keeps only its allowlist's attributes"
now=$(date +%s)000000000
record='{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"a145-companion"}},{"key":"companion.build","value":{"stringValue":"not-kept"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"'$now'","severityText":"INFO","body":{"stringValue":"a145 companion record"},"attributes":[{"key":"companion.job_id","value":{"stringValue":"job-42"}},{"key":"companion.caller","value":{"stringValue":"not-kept"}}]}]}]}]}'
i=0
until in_grafana wget -qO- --header 'Content-Type: application/json' --post-data "$record" http://alloy:4319/v1/logs >/dev/null 2>&1; do
	i=$((i + 1))
	[ $i -lt 30 ] || { echo "FAIL: A145: the companion's OTLP port 4319 took nothing after 60 s" >&2; mon logs --tail 20 alloy >&2; status=1; break; }
	sleep 2
done
i=0
until stream=$(in_grafana wget -qO- 'http://loki:3100/loki/api/v1/query_range?since=1h&query=%7Bservice_name%3D%22a145-companion%22%7D' 2>/dev/null) &&
	printf '%s' "$stream" | grep -q 'a145 companion record'; do
	i=$((i + 1))
	[ $i -lt 30 ] || { echo "FAIL: A145: the companion's record isn't in Loki after 60 s" >&2; status=1; break; }
	sleep 2
done
printf '%s\n' "$stream" | grep -o '"stream":{[^}]*}' | head -1
printf '%s' "$stream" | grep -q '"companion_job_id":"job-42"' ||
	{ echo "FAIL: A145: the companion's allowed attribute companion.job_id isn't in Loki" >&2; status=1; }
if printf '%s' "$stream" | grep -q 'not-kept'; then
	echo "FAIL: A145: an attribute the companion's allowlist doesn't name reached Loki" >&2
	status=1
fi
echo "--- A145: its dashboard in A145 companion, its rule, its Alloy scrape in Prometheus and its OTLP in Loki, beside the stack's own"
mon logs --no-color alloy grafana | grep 'include: ' || true

# Loki refuses every write above 90% disk use (its WAL's disk_full_threshold),
# so A67 would find no client lines (ADR 0014): stop now if the disk is close.
disk_used() { df -P "$(docker info -f '{{.DockerRootDir}}')" | awk 'NR == 2 { sub("%", "", $5); print $5 }'; }
echo "--- disk use under Docker's data: $(disk_used)% (Loki refuses writes above 90%)"
if [ "$(disk_used)" -ge 85 ]; then
	echo "the disk is $(disk_used)% full: Loki would stop taking logs during the checks; free some space first" >&2
	exit 1
fi
export PA_MON_LOKI_CONTAINER="$P-mon-loki-1"

# Memory of each monitoring container: seconds, phase, container, MiB.
PHASE_FILE=$(mktemp)
echo idle >"$PHASE_FILE"
T0=$(date +%s)
echo "t,phase,container,mem_mib" >"$OUT/monitoring-stats.csv"
(
	while :; do
		t=$(($(date +%s) - T0))
		p=$(cat "$PHASE_FILE")
		ids=$(docker ps -q --filter "label=com.docker.compose.project=$P-mon")
		[ -n "$ids" ] && docker stats --no-stream --format '{{.Name}},{{.MemUsage}}' $ids 2>/dev/null |
			awk -F, -v t="$t" -v p="$p" -v proj="$P-mon-" '{
				name = $1; sub(proj, "", name); sub(/-[0-9]+$/, "", name)
				split($2, m, " "); v = m[1]; mib = v + 0
				if (v ~ /GiB/) mib = mib * 1024; else if (v ~ /KiB/) mib = mib / 1024
				printf "%s,%s,%s,%.1f\n", t, p, name, mib
			}' >>"$OUT/monitoring-stats.csv"
		sleep 10
	done
) &
SAMPLER=$!

echo "--- idle for 2 minutes (memory)"
sleep 120
echo checks >"$PHASE_FILE"

PA_MON_REQUIRE=1 PA_MON_API_URL=http://127.0.0.1:18091 PA_MON_GRAFANA_URL=http://127.0.0.1:13001 \
	PA_MON_GRAFANA_PASSWORD="$GRAFANA_ADMIN_PASSWORD" PA_MON_WEBHOOK_ADDR=0.0.0.0:$WEBHOOK_PORT PA_MON_PROMETHEUS_URL=http://127.0.0.1:19090 \
	PA_MON_DB_URL="postgres://postgres:$POSTGRES_PASSWORD@127.0.0.1:55437/postgres?sslmode=disable" \
	PA_MON_KILL_API="docker compose -p $P --project-directory $PWD $APP_FILES kill api" \
	PA_MON_STOP_API="docker compose -p $P --project-directory $PWD $APP_FILES stop api" \
	PA_MON_START_API="docker compose -p $P --project-directory $PWD $APP_FILES start api" \
	PA_MON_STOP_DB="docker compose -p $P --project-directory $PWD $APP_FILES stop db" \
	PA_MON_START_DB="docker compose -p $P --project-directory $PWD $APP_FILES start db" \
	PA_MON_BACKUP_NOW="docker compose -p $P --project-directory $PWD $APP_FILES exec -T backup pagerarchive-backup now" \
	PA_MON_AUTO_UPGRADE_DIR="$AUTOUP" \
	PA_MON_AUTHENTIK_URL=http://127.0.0.1:19091 \
	PA_MON_OTLP_URL=http://127.0.0.1:14319 \
	PA_MON_STOP_AUTHENTIK="docker compose -p $P --project-directory $PWD $APP_FILES stop authentik-server" \
	PA_MON_START_AUTHENTIK="docker compose -p $P --project-directory $PWD $APP_FILES start authentik-server" \
	go test -count=1 -timeout 65m -v -run "${PA_MON_RUN:-TestA65|TestA67|TestA80|TestA83|TestA90|TestA113|TestA115|TestA119|TestA122|TestA123|TestA124|TestA157|TestA193|TestA241|TestA242|TestA243}" ./internal/monitortest/ || status=1
echo "--- disk use under Docker's data after the checks: $(disk_used)%"

if [ -n "$SHOTS" ]; then
	echo shots >"$PHASE_FILE"
	sh scripts/monitoring-screenshots.sh "$SHOTS" "$P" || status=1
fi

kill "$SAMPLER" 2>/dev/null || true
SAMPLER=""
awk -F, '
	NR == 1 { next }
	{ k = $2 SUBSEP $3; if ($4 > peak[k]) peak[k] = $4; seen[$3] = 1; phases[$2] = 1 }
	END {
		for (p in phases) {
			total = 0
			for (c in seen) { total += peak[p SUBSEP c] }
			printf "%-6s total of the containers'"'"' peaks: %6.1f MiB (", p, total
			sep = ""
			for (c in seen) { printf "%s%s %.1f", sep, c, peak[p SUBSEP c]; sep = ", " }
			print ")"
		}
	}' "$OUT/monitoring-stats.csv" | sort >"$OUT/monitoring-memory.txt"
cat "$OUT/monitoring-memory.txt"
rm -f "$PHASE_FILE"
exit $status
