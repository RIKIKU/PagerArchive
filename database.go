package pagerarchive

import _ "embed"

// The database set-up the configuration archive holds (deploy/postgres), for
// the API and its tests: one copy of each, the one a deployment runs.

// LockedAccountsSQL makes pagerarchive_locked_accounts() in Authentik's
// database (R52, ADR 0006): run by the database's first-start script, by
// api-role.sh, and by the API while it connects as the superuser.
//
//go:embed deploy/postgres/locked-accounts.sql
var LockedAccountsSQL string

// APIRoleSQL makes the API's own role, pagerarchive, and hands it
// PagerArchive's objects (R84i, ADR 0033). Plain SQL, run as the superuser in
// PagerArchive's database; it sets no password.
//
//go:embed deploy/postgres/api-role.sql
var APIRoleSQL string

// UnexpectedObjectsSQL lists what's in PagerArchive's database that its
// migrations didn't make (R84q, ADR 0063): run as the superuser by the backup
// service before each backup, by api-role.sh, and by `pagerarchive-backup
// objects`. One "kind name" line each; none when all is well.
//
//go:embed deploy/postgres/unexpected-objects.sql
var UnexpectedObjectsSQL string
