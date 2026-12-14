#!/bin/sh
# Creates Authentik's role and database in the shared PostgreSQL container
# (SPEC.md R40, ADR 0001 section 5). Part of the release's archive; runs once,
# when the data volume is new. PagerArchive's own database setup, the metrics
# role included, is the API's (R84).
set -eu
# R84q, ADR 0063: as 20-pagerarchive.sh's, given to psql alone.
PG_SAFE='-c search_path=pg_catalog,pg_temp -c restrict_nonsystem_relation_kind=view,foreign-table'
PGOPTIONS=$PG_SAFE psql -v ON_ERROR_STOP=1 -v pw="$AUTHENTIK_DB_PASSWORD" --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
CREATE ROLE authentik LOGIN PASSWORD :'pw';
CREATE DATABASE authentik OWNER authentik;
SQL
