#!/bin/sh
# Runs the account checks A23-A28 and A33, the checks beside RadioArchive
# (A148-A152 and A170, with a made-up companion app), the locked-accounts metric (R52)
# and the PowerShell module's checks (A20, A21, A51-A55, A59, A130) (internal/stacktest)
# against the full compose stack: API, PostgreSQL, Authentik and a Mailpit
# mail catcher, from a fresh install with A23's settings. Never uses a real
# mail server.
#
# usage: scripts/stack-checks.sh [go test arguments]
# needs: Docker with compose, Go. Uses ports 8080, 9000, 8025 and 8026 on 127.0.0.1.
# The PowerShell checks need pwsh (PA_STACK_PWSH, default: pwsh on PATH) and
# a module path (PA_STACK_PS_MODULES) holding Microsoft.PowerShell.SecretManagement
# and Microsoft.PowerShell.SecretStore; without pwsh they're skipped.
#
# PA_STACK_PART runs one part on its own stack, for CI's parallel jobs:
# "accounts" (the account checks), or "secretstore" or "none" (the module's
# checks with that vault). Each part sets up the first admin (the first
# phase) and restarts the API before its checks, as the whole run does.
# Default: every part, one after the other, on one stack.
set -eu
cd "$(dirname "$0")/.."

part=${PA_STACK_PART:-all}
case $part in
all) vaults="secretstore none" ;;
accounts) vaults="" ;;
secretstore | none) vaults=$part ;;
*)
	echo "PA_STACK_PART is all, accounts, secretstore or none, not $part" >&2
	exit 2
	;;
esac

export COMPOSE_PROJECT_NAME="pa-stack-$$"
export PAGERARCHIVE_VERSION=stacktest
# A made-up companion app's OIDC clients and its back-channel logout
# receiver, for the checks beside RadioArchive (A148-A152).
export STACK_OVERLAYS="${STACK_OVERLAYS:-} -f deploy/test/companion.yaml"
# A23's Given: allowed domain example.com, first admin owner@example.org.
export ALLOWED_EMAIL_DOMAINS=example.com INITIAL_ADMIN_EMAIL=owner@example.org
. ./scripts/stack-lib.sh

trap '[ -n "${STACK_KEEP:-}" ] || stack_down' EXIT
stack_up

export PA_STACK_APP_URL=http://localhost:8080 PA_STACK_AUTHENTIK_URL=http://localhost:9000 \
	PA_STACK_MAILPIT_URL=http://localhost:8025 PA_STACK_AUTHENTIK_TOKEN="$AUTHENTIK_API_TOKEN" \
	PA_STACK_AKADMIN_EMAIL="$AUTHENTIK_ADMIN_EMAIL" PA_STACK_AKADMIN_PASSWORD="$AUTHENTIK_ADMIN_PASSWORD" \
	PA_STACK_METRICS_TOKEN="$METRICS_TOKEN" PA_STACK_METRICS_DB_PASSWORD="$AUTHENTIK_METRICS_DB_PASSWORD" \
	PA_STACK_LOGOUT_RECEIVER_URL=http://localhost:8026 PA_STACK_LOOK_COOKIE_DOMAIN=localhost
# A receiving client, to post pages for A55.
PA_STACK_CLIENT_KEY=$(stack_compose exec -T api /usr/local/bin/pagerarchive client add stack-ps "Stack receiver" | tail -n 1)
export PA_STACK_CLIENT_KEY
export PA_STACK_PWSH="${PA_STACK_PWSH:-$(command -v pwsh || true)}"
export PA_STACK_PS_MODULES="${PA_STACK_PS_MODULES:-${PSModulePath:-}}"
status=0

# R44c, before anyone has enrolled: different addresses don't warn. The same
# address (in other case, as Authentik's forms match) warns, and set-up is refused.
if [ "$part" = all ] || [ "$part" = accounts ]; then
	stack_check_address_warning none "different addresses" || status=1
	shared=$(printf '%s' "$AUTHENTIK_ADMIN_EMAIL" | tr '[:lower:]' '[:upper:]')
	(export INITIAL_ADMIN_EMAIL="$shared"; stack_compose up -d api >/dev/null 2>&1)
	stack_wait_api
	stack_check_address_warning warn "the same address, before enrolment" || status=1
	if ! curl -s -X POST -H 'Sec-Fetch-Site: same-origin' http://127.0.0.1:8080/auth/first-admin | grep -q 'error=address_shared'; then
		echo "FAIL: first-admin set-up wasn't refused with the address shared" >&2
		status=1
	fi
	stack_compose up -d api >/dev/null 2>&1
	stack_wait_api
fi

PA_STACK_PHASE=first go test -count=1 -v ./internal/stacktest/ "$@" || status=1

# R44c, the state the first production install was in: the first admin has
# enrolled, and akadmin holds their address. Then the fix from docs/deploy.md.
if [ "$part" = all ] || [ "$part" = accounts ]; then
	if stack_set_akadmin_address "$INITIAL_ADMIN_EMAIL"; then
		stack_compose up -d --force-recreate api >/dev/null 2>&1
		stack_wait_api
		stack_check_address_warning warn "two accounts with one address" || status=1
	else
		status=1
	fi
	if stack_set_akadmin_address "$AUTHENTIK_ADMIN_EMAIL"; then
		stack_compose up -d --force-recreate api >/dev/null 2>&1
		stack_wait_api
		stack_check_address_warning none "after the fix in docs/deploy.md" || status=1
	else
		status=1
	fi
fi

echo "--- restarting the API with INITIAL_ADMIN_EMAIL=second@example.org"
(export INITIAL_ADMIN_EMAIL=second@example.org; stack_compose up -d api >/dev/null 2>&1)
stack_wait_api
stack_compose exec -T api /usr/local/bin/pagerarchive version >/dev/null
if [ "$part" = all ] || [ "$part" = accounts ]; then
	PA_STACK_PHASE=restarted go test -count=1 -v ./internal/stacktest/ "$@" || status=1
	# R92b-R92e: beside a made-up RadioArchive, with the look cookie on the
	# app's parent domain (here its host), then standalone again.
	echo "--- restarting the API beside RadioArchive (RADIOARCHIVE_URL, LOOK_COOKIE_DOMAIN)"
	(export INITIAL_ADMIN_EMAIL=second@example.org RADIOARCHIVE_URL=http://radio.example.test LOOK_COOKIE_DOMAIN=localhost; stack_compose up -d api >/dev/null 2>&1)
	stack_wait_api
	PA_STACK_PHASE=combined go test -count=1 -v ./internal/stacktest/ "$@" || status=1
	(export INITIAL_ADMIN_EMAIL=second@example.org; stack_compose up -d api >/dev/null 2>&1)
	stack_wait_api
fi

# The PowerShell module, saving the sign-in in a SecretStore vault, then
# with no vault at all (R61, A51).
if [ -z "$vaults" ]; then
	:
elif [ -n "$PA_STACK_PWSH" ]; then
	for vault in $vaults; do
		echo "--- PowerShell module checks, vault: $vault ($("$PA_STACK_PWSH" -NoProfile -Command '$PSVersionTable.PSVersion.ToString()'))"
		PA_STACK_PHASE=restarted PA_STACK_PS_VAULT=$vault go test -count=1 -v -run 'TestPowerShell' ./internal/stacktest/ "$@" || status=1
	done
elif [ "$part" = all ]; then
	echo "--- PowerShell module checks skipped: no pwsh (set PA_STACK_PWSH)"
else
	echo "--- PowerShell module checks: no pwsh (set PA_STACK_PWSH)" >&2
	status=1
fi

stack_check_logs || status=1
exit $status
