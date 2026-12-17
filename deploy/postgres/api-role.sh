#!/bin/sh
# Switches an existing install's API from the PostgreSQL superuser to its own
# role, pagerarchive (SPEC.md R84i, ADR 0033; docs/deploy.md, "The API's
# database role"). Part of the release's archive. Run it on the host, from
# anywhere, as the user who runs `docker compose` for this install, with the
# stack running:
#
#   deploy/postgres/api-role.sh          switch over, or check and repair a
#                                        switched install: safe to run again
#   deploy/postgres/api-role.sh undo     back to the superuser
#   deploy/postgres/api-role.sh own-schema        moves PagerArchive's tables
#                                        out of the public schema into their
#                                        own, pagerarchive (R84r, ADR 0068)
#   deploy/postgres/api-role.sh own-schema undo   moves them back
#
# What it does, stopping at the first thing that fails:
#   1. counts every table's rows in PagerArchive's database, and names
#      anything there its migrations didn't make (R84q), changing nothing
#   2. in one transaction, as the superuser: makes the role, hands it
#      PagerArchive's tables, functions and types, takes away what it mustn't
#      have, and sets its password: PAGERARCHIVE_DB_PASSWORD from .env, or a
#      new random one (deploy/postgres/api-role.sql). And the locked-accounts
#      metric's role and function, when AUTHENTIK_METRICS_DB_PASSWORD is set,
#      which the API can no longer make itself (metrics-role.sql)
#   3. signs in as the role and checks it: not a superuser, can't connect to
#      Authentik's database, can't run a program (COPY TO PROGRAM), can read
#      and create PagerArchive's tables
#   4. writes PAGERARCHIVE_DB_USER and PAGERARCHIVE_DB_PASSWORD into .env, and
#      recreates the API only (`up -d --no-deps api`)
#   5. waits for the API to connect as the role, and counts the rows again
# If step 5 fails, .env is put back and the API recreated as it was. Steps 1-3
# change nothing the running API notices: it's the superuser, and objects it
# owned are the role's. The password is never printed or put on a command line.
#
# undo: takes the two lines out of .env and recreates the API, which then
# connects as the superuser again, with a warning on every start. The role and
# its ownership stay: a superuser needs neither. An older release's
# compose.yaml ignores the two lines, so a rollback needs no undo.
#
# own-schema: for an install from before PagerArchive had a schema of its own,
# once the API has its role. A new install's tables are there from the start.
# In one transaction it moves every table, function and type
# (own-schema.sql), which changes only the catalogue, so it takes as long on a
# big archive as a small one, and takes away the role's right to create in
# public (api-role.sql). The API stays up: its queries wait for that moment,
# then find the tables where they are. It needs every table to itself for that
# moment, so when one is busy for 2 s it lets go and tries again, for up to
# two minutes, then gives up with nothing changed. Then it checks the result
# as the role, with the API's own program, and moves everything back if that
# fails. No upgrade does it, so an upgrade's rollback never meets it.
# own-schema undo first, before going back by hand to a release from before
# the schema (docs/deploy.md, "PagerArchive's own schema").
set -eu

DIR=$(cd "$(dirname "$0")/../.." && pwd)
cd "$DIR"
[ -f compose.yaml ] && [ -f .env ] || {
	echo "api-role: run this from an install's folder (compose.yaml and .env next to deploy/)" >&2
	exit 2
}

say() { echo "api-role: $*"; }
fail() {
	echo "api-role: $*" >&2
	exit 1
}

# setting <NAME>: .env's value, as auto-upgrade.sh reads it.
setting() {
	v=$(sed -n "s/^$1=//p" .env | tail -n 1)
	v=${v%\"}
	v=${v#\"}
	printf '%s' "$v"
}

# R84q, ADR 0063: the superuser's sessions find what they call in pg_catalog
# only, never in public, where the role can create, and expand no view, so
# nothing the role made runs as the superuser. Every one gets it.
PG_SAFE='-c search_path=pg_catalog,pg_temp -c restrict_nonsystem_relation_kind=view,foreign-table'

# psql_su <database> [psql arguments]: as the superuser, in the db container.
psql_su() {
	_db=$1
	shift
	docker compose exec -T -e PGOPTIONS="$PG_SAFE" db psql -X -q -v ON_ERROR_STOP=1 -U postgres -d "$_db" "$@"
}

# psql_app <database> [psql arguments]: as the role, over TCP with its password,
# as the API connects.
psql_app() {
	_db=$1
	shift
	PGPASSWORD=$PW docker compose exec -T -e PGPASSWORD db psql -X -q -v ON_ERROR_STOP=1 -h 127.0.0.1 -U pagerarchive -d "$_db" "$@"
}

# Every table in PagerArchive's database and its rows, sorted.
counts() {
	_c=$(psql_su postgres -At -F " " <<'SQL'
SELECT format('SELECT %L, count(*) FROM %I.%I', format('%s.%s', n.nspname, c.relname), n.nspname, c.relname)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind = 'r' AND n.nspname <> 'information_schema' AND n.nspname !~ '^pg_'
ORDER BY 1 \gexec
SQL
	) || return 1
	printf '%s\n' "$_c" | tr -d '\r' | LC_ALL=C sort
}

# The same, without the schema a table of PagerArchive's is in.
bare() { sed -E 's/^(public|pagerarchive)\.//' | LC_ALL=C sort; }

# gone_table and changed_tables <counts before> <counts after>: the first table
# that isn't there after, and those whose rows changed, "name before -> after; ".
gone_table() {
	printf '%s\n' "$1" | awk -v after="$2" 'BEGIN { n = split(after, a, "\n"); for (i = 1; i <= n; i++) { split(a[i], f, " "); got[f[1]] = 1 } }
	NF && !($1 in got) { print $1; exit }'
}
changed_tables() {
	printf '%s\n' "$1" | awk -v after="$2" 'BEGIN { n = split(after, a, "\n"); for (i = 1; i <= n; i++) { split(a[i], f, " "); got[f[1]] = f[2] } }
	NF && got[$1] != $2 { printf "%s %s -> %s; ", $1, $2, got[$1] }'
}

# table_schema: where PagerArchive's tables are, pagerarchive or public; nothing
# when they're in neither.
table_schema() {
	psql_su postgres -At -c "SELECT CASE WHEN to_regclass('pagerarchive.goose_db_version') IS NOT NULL THEN 'pagerarchive' WHEN to_regclass('public.goose_db_version') IS NOT NULL THEN 'public' END" | tr -d '\r'
}

# unexpected: what's in PagerArchive's database that its migrations didn't make.
unexpected() { psql_su postgres -At <deploy/postgres/unexpected-objects.sql | tr -d '\r'; }

# move_tables <pagerarchive|public>: own-schema.sql, then the rights that go
# with it, in one transaction. A lock it waits 2 s for, or a deadlock, which it
# notices before the API's queries do, makes it let go and try again. Sets
# MOVE_TRIES. Its errors name objects at most, never a row.
MOVE_TRY_LIMIT=30
move_tables() {
	MOVE_TRIES=0
	while :; do
		MOVE_TRIES=$((MOVE_TRIES + 1))
		if _m=$({
			echo "SET LOCAL lock_timeout = '2s'; SET LOCAL deadlock_timeout = '100ms'; SET LOCAL pagerarchive.move_to = '$1';"
			cat deploy/postgres/own-schema.sql deploy/postgres/api-role.sql
		} | docker compose exec -T -e PGOPTIONS="$PG_SAFE" db \
			psql -X -q -1 -v ON_ERROR_STOP=1 -v VERBOSITY=verbose -v SHOW_CONTEXT=never -U postgres -d postgres 2>&1 >/dev/null); then
			return 0
		fi
		# 55P03: a lock wasn't free in time. 40P01: a deadlock.
		case $_m in *" 55P03: "* | *" 40P01: "*) ;; *)
			printf '%s\n' "$_m" | sed -n 's/^.*ERROR:  [0-9A-Z]*: /api-role: /p' | head -n 1 >&2
			return 1
			;;
		esac
		[ "$MOVE_TRIES" -lt "$MOVE_TRY_LIMIT" ] || return 1
		sleep 2
	done
}

# own_schema [undo]: see the top.
own_schema() {
	_to=pagerarchive _done="in their own schema, pagerarchive"
	[ "${1:-}" != undo ] || _to=public _done="in the public schema"
	[ "$(setting PAGERARCHIVE_DB_USER)" = pagerarchive ] && [ -n "$(setting PAGERARCHIVE_DB_PASSWORD)" ] ||
		fail "the API connects as the superuser: switch it to its own role first, with deploy/postgres/api-role.sh. Nothing was changed"
	PW=$(setting PAGERARCHIVE_DB_PASSWORD)
	_at=$(table_schema) || fail "couldn't look for PagerArchive's tables: nothing was changed"
	case $_at in
	"$_to")
		say "PagerArchive's tables are $_done already: nothing to do"
		return 0
		;;
	"") fail "PagerArchive's tables aren't there: start the API once first. Nothing was changed" ;;
	esac
	# Not during an upgrade (its lock, R84m), whose rollback would go back to
	# tables that have moved, or a backup, whose dump would lose its tables.
	if [ -r /run/lock/archive-upgrade.lock ] && command -v flock >/dev/null; then
		exec 8</run/lock/archive-upgrade.lock
		flock -n 8 || fail "an automatic upgrade is running on this host: try again when it's done. Nothing was changed"
	fi
	_busy=$(docker compose exec -T backup sh -c 'sed -n "s/^ *\"running_since\": \([0-9]*\),*$/\1/p" /status/status.json 2>/dev/null' 2>/dev/null | tr -d '\r' || true)
	[ "${_busy:-0}" = 0 ] || fail "a backup is running: try again when it's done. Nothing was changed"
	_odd=$(unexpected) || fail "couldn't look for objects that PagerArchive's migrations didn't make: nothing was changed"
	if [ -n "$_odd" ]; then
		printf '%s\n' "$_odd" | sed 's/^/api-role:   /' >&2
		fail "those are in PagerArchive's database, and its migrations didn't make them: look into them first (docs/deploy.md, \"Unexpected objects\"). Nothing was changed"
	fi
	_before=$(counts) || fail "couldn't count the tables' rows: nothing was changed"
	say "counted the rows of $(printf '%s\n' "$_before" | grep -c .) tables"
	move_tables "$_to" || fail "couldn't move the tables (after $MOVE_TRIES tries; a table stayed busy? try again at a quieter time): nothing was changed"
	say "moved in one transaction$([ "$MOVE_TRIES" = 1 ] || echo ", at try $MOVE_TRIES")"
	if ! _why=$(own_schema_check "$_to"); then
		if move_tables "$_at"; then
			fail "$_why: everything is back where it was"
		fi
		fail "$_why, and the tables couldn't be moved back: run deploy/postgres/api-role.sh own-schema$([ "$_to" = public ] || echo " undo")"
	fi
	say "PagerArchive's tables are $_done, with their rows, and the API reads them there"
	if [ "$_to" = public ]; then
		say "the role may create objects in public again, and the API warns of it on every start (back: deploy/postgres/api-role.sh own-schema)"
	else
		say "the role can't create anything in public (undo: deploy/postgres/api-role.sh own-schema undo)"
	fi
}

# own_schema_check <schema>: what's wrong after a move, and a failure, or nothing.
# The API's own program is run beside the API: it opens the database as a start
# would, its migrations included, and reads a table.
own_schema_check() {
	[ "$(table_schema)" = "$1" ] || { echo "the tables aren't in $1" && return 1; }
	_after=$(counts) || { echo "couldn't count the tables' rows again" && return 1; }
	_b=$(printf '%s\n' "$_before" | bare) _a=$(printf '%s\n' "$_after" | bare)
	_g=$(gone_table "$_b" "$_a")
	[ -z "$_g" ] || { echo "the table $_g is gone" && return 1; }
	docker compose exec -T api /usr/local/bin/pagerarchive client list >/dev/null 2>&1 </dev/null ||
		{ echo "the API can't read its tables there" && return 1; }
	[ "$(table_schema)" = "$1" ] || { echo "the API doesn't find its tables there" && return 1; }
	psql_app postgres -c "BEGIN; CREATE TABLE $1.api_role_check (n int); ROLLBACK;" >/dev/null 2>&1 ||
		{ echo "the role can't create tables in $1" && return 1; }
	if [ "$1" != public ] && role_creates_in_public; then echo "the role can still create in public" && return 1; fi
	_c=$(changed_tables "$_b" "$_a")
	[ -z "$_c" ] || say "rows that changed while it ran (new pages, expired sessions): ${_c%; }" >&2
}

role_creates_in_public() { psql_app postgres -c "BEGIN; CREATE TABLE public.api_role_check (n int); ROLLBACK;" >/dev/null 2>&1; }

# drop_env_lines: .env without either setting, its permissions kept.
drop_env_lines() {
	sed -i -E '/^#? ?PAGERARCHIVE_DB_(USER|PASSWORD)=/d' .env
}

# api_uses_role: within 180 s the API is running and connected as the role.
api_uses_role() {
	_i=0
	while [ $_i -lt 90 ]; do
		_state=$(docker inspect -f '{{.State.Status}}' "$(docker compose ps -q api)" 2>/dev/null || true)
		_n=$(psql_su postgres -At -c "SELECT count(*) FROM pg_stat_activity WHERE usename = 'pagerarchive' AND datname = 'postgres'" 2>/dev/null || echo 0)
		if [ "$_state" = running ] && [ "${_n:-0}" -gt 0 ]; then
			return 0
		fi
		_i=$((_i + 1))
		sleep 2
	done
	return 1
}

docker compose ps --status running -q db | grep -q . || fail "the database isn't running: docker compose up -d first"

if [ "${1:-}" = undo ]; then
	if [ -z "$(setting PAGERARCHIVE_DB_USER)$(setting PAGERARCHIVE_DB_PASSWORD)" ]; then
		say "the API already connects as the superuser: nothing to undo"
		exit 0
	fi
	drop_env_lines
	docker compose up -d --no-deps api
	say "PAGERARCHIVE_DB_USER and PAGERARCHIVE_DB_PASSWORD are out of .env, and the API connects as the superuser again, with a warning on every start"
	exit 0
fi
if [ "${1:-}" = own-schema ] && { [ $# -eq 1 ] || { [ $# -eq 2 ] && [ "$2" = undo ]; }; }; then
	own_schema "${2:-}"
	exit 0
fi
[ $# -eq 0 ] || {
	echo "usage: deploy/postgres/api-role.sh [undo | own-schema [undo]]" >&2
	exit 2
}

# 1. The rows before.
before=$(counts) || fail "couldn't count the tables' rows: nothing was changed"
say "counted the rows of $(printf '%s\n' "$before" | grep -c .) tables"
# R84q, ADR 0063: anything in the database that PagerArchive's migrations
# didn't make (an operator, a function, a view), named, for you to look into.
# It changes nothing here: the role is set up either way.
odd=$(unexpected) ||
	say "warning: couldn't look for objects that PagerArchive's migrations didn't make"
if [ -n "$odd" ]; then
	say "warning: $(printf '%s\n' "$odd" | grep -c .) objects in PagerArchive's database that its migrations didn't make (docs/deploy.md, \"Unexpected objects\"):"
	printf '%s\n' "$odd" | sed 's/^/api-role:   /'
fi

# 2. The role, its objects, its password; the metric's role. A new password is
# 32 random bytes in hex, so it needs no escaping in DATABASE_URL. The SQL comes
# from this folder's archive, on standard input; the passwords reach psql
# through the environment (\getenv).
PW=$(setting PAGERARCHIVE_DB_PASSWORD)
new_pw=""
if [ -z "$PW" ]; then
	PW=$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')
	[ ${#PW} -eq 64 ] || fail "couldn't make a password: nothing was changed"
	new_pw=1
fi
# A busy table (a backup's dump, a long report) makes it wait 10 s at most,
# then give up with nothing changed, rather than hold the API up behind it.
if ! {
	echo "SET LOCAL lock_timeout = '10s';"
	cat deploy/postgres/api-role.sql
	printf '%s\n' '\getenv pw PAGERARCHIVE_DB_PASSWORD' "ALTER ROLE pagerarchive PASSWORD :'pw';"
} | PAGERARCHIVE_DB_PASSWORD=$PW docker compose exec -T -e PAGERARCHIVE_DB_PASSWORD -e PGOPTIONS="$PG_SAFE" db \
	psql -X -q -1 -v ON_ERROR_STOP=1 -v VERBOSITY=terse -U postgres -d postgres >/dev/null; then
	fail "couldn't set up the role (a table busy for over 10 s? try again later): nothing was changed"
fi
say "the role pagerarchive owns PagerArchive's tables, functions and types, with only the rights it needs"
MPW=$(setting AUTHENTIK_METRICS_DB_PASSWORD)
if [ -n "$MPW" ]; then
	if ! {
		grep -v '^\\ir ' deploy/postgres/metrics-role.sql
		cat deploy/postgres/locked-accounts.sql
		printf '%s\n' '\getenv pw AUTHENTIK_METRICS_DB_PASSWORD' "ALTER ROLE pagerarchive_metrics PASSWORD :'pw';"
	} | AUTHENTIK_METRICS_DB_PASSWORD=$MPW docker compose exec -T -e AUTHENTIK_METRICS_DB_PASSWORD -e PGOPTIONS="$PG_SAFE" db \
		psql -X -q -1 -v ON_ERROR_STOP=1 -v VERBOSITY=terse -U postgres -d authentik >/dev/null; then
		fail "the API's role is set up, but the locked-accounts metric's role couldn't be: the API still connects as the superuser, and .env is unchanged"
	fi
	say "the locked-accounts metric's role, pagerarchive_metrics, and its function are set up"
fi

# 3. The role, as the API will use it.
q() { psql_app postgres -At -c "$1" 2>/dev/null | tr -d '\r'; }
[ "$(q "SELECT rolsuper OR rolcreaterole OR rolcreatedb FROM pg_roles WHERE rolname = current_user")" = f ] ||
	fail "the role can't sign in, or has rights it mustn't: the API still connects as the superuser, and .env is unchanged"
if psql_app authentik -At -c "SELECT 1" >/dev/null 2>&1; then
	fail "the role can connect to Authentik's database: the API still connects as the superuser, and .env is unchanged"
fi
if psql_app postgres -At -c "COPY (SELECT 1) TO PROGRAM 'true'" >/dev/null 2>&1; then
	fail "the role can run programs: the API still connects as the superuser, and .env is unchanged"
fi
[ "$(q "SELECT count(*) >= 0 FROM messages")" = t ] && psql_app postgres -c "BEGIN; CREATE TABLE api_role_check (n int); ROLLBACK;" >/dev/null 2>&1 ||
	fail "the role can't read or create PagerArchive's tables: the API still connects as the superuser, and .env is unchanged"
at=$(table_schema)
if [ "$at" = pagerarchive ] && role_creates_in_public; then
	fail "the role can still create objects in the public schema: the API still connects as it did, and .env is unchanged"
fi
say "checked: not a superuser, no connection to Authentik's database, no programs, reads and creates PagerArchive's tables"

# 4. .env, then the API alone.
if [ "$(setting PAGERARCHIVE_DB_USER)" != pagerarchive ] || [ -n "$new_pw" ]; then
	cp -p .env .env.api-role-before
	drop_env_lines
	printf '%s\n' "PAGERARCHIVE_DB_USER=pagerarchive" "PAGERARCHIVE_DB_PASSWORD=$PW" >>.env
	say "PAGERARCHIVE_DB_USER and PAGERARCHIVE_DB_PASSWORD are in .env$([ -n "$new_pw" ] && echo ", with a new random password")"
fi
docker compose up -d --no-deps api

# 5. Connected as the role, and the same rows.
if ! api_uses_role; then
	if [ -f .env.api-role-before ]; then
		cp -p .env.api-role-before .env
		docker compose up -d --no-deps api
		fail "the API didn't connect as the role within 3 minutes: .env is as it was and the API connects as the superuser again (docker compose logs api says why)"
	fi
	fail "the API didn't connect as the role within 3 minutes (docker compose logs api says why)"
fi
rm -f .env.api-role-before
after=$(counts) || fail "couldn't count the tables' rows again"
# Every table is still there. Rows can change meanwhile, as the API runs: new
# pages arrive, sessions expire. Each table whose count changed is named, with
# both counts (table names and numbers only, never a row).
gone=$(gone_table "$before" "$after")
[ -z "$gone" ] || fail "after the switch, the table $gone is gone: undo with deploy/postgres/api-role.sh undo, and look into it before trying again"
changed=$(changed_tables "$before" "$after")
if [ -n "$changed" ]; then
	say "rows that changed while it ran (new pages, expired sessions): ${changed%; }"
fi
say "the API connects as pagerarchive, and every table is there with its rows (undo: deploy/postgres/api-role.sh undo)"
[ "$at" != public ] ||
	say "its tables are in the public schema, where the role can still create: move them to their own with deploy/postgres/api-role.sh own-schema (docs/deploy.md, \"PagerArchive's own schema\")"
