#!/bin/sh
# Smoke test for the server and client images: replays every raw line from the
# example golden tables through the client container (stdin, no radio) into
# the API container, then checks what was stored and that no container log
# contains page text (P1). Then A192: a client beside another app whose
# container is also called api, on a shared network (R15a).
#
# usage: scripts/ci/client-replay.sh <api-image> <client-image>
set -eu
# The health check's image, pre-pulled by the images job (scripts/ci/pull-images.sh).
CURL_IMAGE=curlimages/curl:latest

API_IMAGE=$1
CLIENT_IMAGE=$2
# Containers and networks are named $P-...; REPLAY_PREFIX sets it (default pa).
P=${REPLAY_PREFIX:-pa}
NET=$P-replay-$$
NET2=$P-shared-$$
# Server images are amd64 only (SPEC.md section 8); on an arm64 host they run under emulation.
SERVER_PLATFORM=linux/amd64
DB_URL="postgres://postgres:test@$P-db-$$:5432/postgres?sslmode=disable"

cleanup() {
	docker rm -f "$P-api-$$" "$P-db-$$" "$P-other-$$" "$P-client-$$" >/dev/null 2>&1 || true
	docker network rm "$NET" "$NET2" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker network create "$NET" >/dev/null
# PostgreSQL logging settings from ADR 0001 section 5 (P1).
docker run -d --platform "$SERVER_PLATFORM" --name "$P-db-$$" --network "$NET" -e POSTGRES_PASSWORD=test postgis/postgis:18-3.6 \
	postgres -c log_statement=none -c log_min_error_statement=panic -c log_error_verbosity=terse >/dev/null
i=0
until docker exec "$P-db-$$" pg_isready -U postgres -h 127.0.0.1 >/dev/null 2>&1; do
	i=$((i + 1)); [ "$i" -lt 60 ] || { echo "database didn't start"; exit 1; }
	sleep 1
done
# The image's init scripts restart PostgreSQL once; wait for the final server.
sleep 3
until docker exec "$P-db-$$" pg_isready -U postgres -h 127.0.0.1 >/dev/null 2>&1; do sleep 1; done
docker exec "$P-db-$$" psql -U postgres -tAc 'SELECT postgis_full_version()' | cut -c1-60

# No Authentik here: the sign-in settings are required but unused, since
# clients post with API keys.
docker run -d --platform "$SERVER_PLATFORM" --name "$P-api-$$" --network "$NET" --network-alias api --network-alias pagerarchive-api -e DATABASE_URL="$DB_URL" \
	-e APP_URL=http://pa-api:8080 -e AUTHENTIK_URL=http://authentik.invalid -e OIDC_CLIENT_SECRET=unused \
	-e AUTHENTIK_API_TOKEN=unused -e ALLOWED_EMAIL_DOMAINS=example.test \
	-v "$PWD/profiles/example:/profiles:ro" "$API_IMAGE" >/dev/null
i=0
until docker run --rm --network "$NET" "$CURL_IMAGE" -sf "http://$P-api-$$:8080/healthz" >/dev/null 2>&1; do
	i=$((i + 1)); [ "$i" -lt 60 ] || { docker logs "$P-api-$$"; echo "API didn't start"; exit 1; }
	sleep 1
done

KEY=$(docker run --rm --platform "$SERVER_PLATFORM" --network "$NET" -e DATABASE_URL="$DB_URL" "$API_IMAGE" client add replay "CI replay" | tail -n 1)

LINES=$(mktemp)
jq -r '.cases[].raw' profiles/example/golden-*.json >"$LINES"
# Every line is a different page, so each is stored once, but for those on the
# example's ignored capcode, 42 (R16). Counted, so a row added to a golden
# table doesn't make the number wrong.
WANT=$(grep -vc 'Address: *42 ' "$LINES")
echo "replaying $(wc -l <"$LINES") lines"
docker run -i --rm --network "$NET" -e SERVER_URL="http://$P-api-$$:8080" -e CLIENT_ID=replay -e CLIENT_KEY="$KEY" \
	"$CLIENT_IMAGE" <"$LINES"

psql() { docker exec "$P-db-$$" psql -U postgres -tAc "$1"; }
STORED=$(psql 'SELECT count(*) FROM messages')
IGNORED_STORED=$(psql "SELECT count(*) FROM messages WHERE capcode = '0000042'")
PARSED=$(psql "SELECT count(*) FROM messages WHERE format IS NOT NULL")
echo "messages stored: $STORED (want $WANT), on the ignored capcode: $IGNORED_STORED (want 0), parsed by a format: $PARSED (want 0: no aliases in this database)"
# One test to a line: set -e ignores one that fails before an && .
[ "$STORED" = "$WANT" ]
[ "$IGNORED_STORED" = 0 ]
[ "$PARSED" = 0 ]

# P1: no page text in any container log.
LOGS=$(mktemp)
docker logs "$P-api-$$" >"$LOGS" 2>&1
docker logs "$P-db-$$" >>"$LOGS" 2>&1
LEAKS=0
N=0
while IFS= read -r line; do
	N=$((N + 1))
	text=${line#*Alpha:   }
	if grep -qF -- "$text" "$LOGS"; then
		echo "page text of replay line $N found in container logs" >&2
		LEAKS=$((LEAKS + 1))
	fi
done <"$LINES"
echo "container log lines checked: $(wc -l <"$LOGS"), page texts found in them: $LEAKS"
[ "$LEAKS" = 0 ]

# A192 (R15a, ADR 0065): two networks, two containers called `api`. The
# API is `api` and `pagerarchive-api` on its own network, as compose.yaml
# names it; on a second network, shared as a monitoring or proxy network
# is, another app is `api` too and answers 404 to everything. A client on
# both networks posts 3 pages each time: by the API's own name, all are
# stored and the other app sees nothing; by `api`, none is dropped, whichever
# answers; and on the shared network alone, the start-up check finds the
# other app, says so, and posts it nothing.
NODE_IMAGE=$(sed -n 's/^FROM \(node:[^ ]*\).*/\1/p' Dockerfile)
docker network create "$NET2" >/dev/null
docker run -d --name "$P-other-$$" --network "$NET2" --network-alias api "$NODE_IMAGE" node -e '
require("http").createServer((q, s) => {
	console.log(q.method + " " + q.url);
	s.writeHead(404, { "Content-Type": "text/html" });
	s.end("<html><h1>Not Found</h1></html>");
}).listen(8080);' >/dev/null
i=0
until docker run --rm --network "$NET2" "$CURL_IMAGE" -s -o /dev/null "http://api:8080/" >/dev/null 2>&1; do
	i=$((i + 1)); [ "$i" -lt 60 ] || { docker logs "$P-other-$$"; echo "the other app didn't start"; exit 1; }
	sleep 1
done
other_posts() { docker logs "$P-other-$$" 2>&1 | grep -c '^POST /api/v1/pages' || true; }
CLOG=$(mktemp)
# a192 NAME SERVER_URL NETWORK...: 3 pages, A192 NAME 1 to 3, posted by a
# client on those networks; its log in $CLOG.
a192() {
	name=$1 url=$2
	shift 2
	docker create -i --name "$P-client-$$" --network "$1" -e SERVER_URL="$url" -e CLIENT_ID=replay -e CLIENT_KEY="$KEY" \
		"$CLIENT_IMAGE" >/dev/null
	shift
	for n in "$@"; do docker network connect "$n" "$P-client-$$"; done
	for n in 1 2 3; do printf 'POCSAG1200: Address:  1234567  Function: 3  Alpha:   A192 %s %s\n' "$name" "$n"; done |
		docker start -ai "$P-client-$$" >"$CLOG" 2>&1 || true
	docker rm -f "$P-client-$$" >/dev/null
}
stored() { psql "SELECT count(*) FROM messages WHERE text LIKE 'A192 $1 %'"; }
unsent() { sed -n 's/.*msg="exiting with unsent pages" buffered=\([0-9]*\).*/\1/p' "$CLOG" | tail -n 1; }

a192 own http://pagerarchive-api:8080 "$NET" "$NET2"
echo "A192 by pagerarchive-api, on both networks: stored $(stored own) (want 3), posts to the other app $(other_posts) (want 0)"
[ "$(stored own)" = 3 ] && [ "$(other_posts)" = 0 ] && ! grep -q 'level=ERROR' "$CLOG" || { cat "$CLOG"; exit 1; }

a192 shared http://api:8080 "$NET" "$NET2"
s=$(stored shared) u=$(unsent)
echo "A192 by api, on both networks: stored $s, still in memory at exit ${u:-0}, dropped $(grep -c dropped "$CLOG" || true); posts to the other app $(other_posts), errors logged $(grep -c 'level=ERROR' "$CLOG" || true)"
[ $((s + ${u:-0})) = 3 ] && ! grep -q dropped "$CLOG" || { cat "$CLOG"; exit 1; }

before=$(other_posts)
a192 other http://api:8080 "$NET2"
echo "A192 by api, on the shared network alone: stored $(stored other) (want 0), still in memory at exit $(unsent) (want 3), posts to the other app $(($(other_posts) - before)) (want 0)"
grep 'level=ERROR' "$CLOG" | head -n 1
grep -q 'level=ERROR msg="SERVER_URL isn'"'"'t a PagerArchive server' "$CLOG" && grep -q 'server_url=http://api:8080 got="HTTP 404 text/html' "$CLOG" &&
	[ "$(stored other)" = 0 ] && [ "$(unsent)" = 3 ] && [ "$(other_posts)" = "$before" ] && ! grep -q dropped "$CLOG" || { cat "$CLOG"; exit 1; }
echo "client replay OK"
