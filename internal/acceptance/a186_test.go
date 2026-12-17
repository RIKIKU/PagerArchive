package acceptance

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	pagerarchive "github.com/RIKIKU/PagerArchive"
	"github.com/RIKIKU/PagerArchive/internal/store"
)

// A186 (R84q, ADR 0063): the superuser runs nothing the API's role made. As
// the role, in a database fresh from the migrations: operators the superuser's
// SQL would pick up from public (||(name,name), as in a table's name built
// from its schema's, and <>(oid,regrole), as in api-role.sql), and an
// implicit cast from a type of the role's to boolean on a column the
// automatic upgrades read, each calling a function that, run by a superuser,
// makes the role one. Then the SQL the deployment's scripts run as the
// superuser, with the options they give it (read from the scripts): the role
// is still not a superuser, and nothing of its ran as one. The same SQL
// without the options does make it one: the plant works. The full scripts are
// A80's half.
func TestA186SuperuserRunsNothingTheRoleMade(t *testing.T) {
	e := a186Database(t, "pa_a186_attack")
	ctx := context.Background()
	// An install whose tables are still in public, where the role can plant
	// things; in PagerArchive's own schema it can't (A196).
	e.move(t, "public")
	e.plant(t)

	options := scriptOptions(t, "../../deploy/backup/backup.sh", `export PGOPTIONS='`)
	for _, f := range []string{"../../deploy/auto-upgrade/auto-upgrade.sh", "../../deploy/postgres/api-role.sh"} {
		if o := scriptOptions(t, f, `PG_SAFE='`); o != options {
			t.Errorf("%s's options are %q, backup.sh's %q", f, o, options)
		}
	}
	t.Logf("the scripts' options: %q", options)

	// The control: a table's name from its schema's, as the backup's counts
	// were built, by the superuser with the default search path.
	c := e.superuser(t, "")
	var name string
	if err := c.QueryRow(ctx, `SELECT n.nspname || '.' || c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relname = 'messages'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if !e.ran(t, c) || !e.isSuperuser(t) {
		t.Fatal("the control: the planted operator didn't run as the superuser, so the check proves nothing")
	}
	c.Close(ctx)
	e.reset(t)

	// api-role.sql, as 20-pagerarchive.sh, api-role.sh and a restore run it.
	c = e.superuser(t, options)
	if _, err := c.Exec(ctx, pagerarchive.APIRoleSQL); err != nil {
		t.Fatalf("api-role.sql: %v", err)
	}
	e.check(t, c, "api-role.sql")

	// The backup's counts (backup.sh's COUNT_SQL and the queries it makes).
	backup, err := os.ReadFile("../../deploy/backup/backup.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)\nCOUNT_SQL="(.*?)\s*\\\\gexec"`).FindSubmatch(backup)
	if m == nil {
		t.Fatal("no COUNT_SQL in backup.sh")
	}
	c = e.superuser(t, options)
	rows, err := c.Query(ctx, string(m[1]))
	if err != nil {
		t.Fatalf("COUNT_SQL: %v", err)
	}
	counts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range counts {
		if _, err := c.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if len(counts) < 10 {
		t.Errorf("COUNT_SQL counted %d tables", len(counts))
	}
	e.check(t, c, "the backup's counts")

	// The automatic upgrades' reads of PagerArchive's database, as dbq runs
	// them: one that names a table runs as its owner when that isn't a
	// superuser.
	upgrade, err := os.ReadFile("../../deploy/auto-upgrade/auto-upgrade.sh")
	if err != nil {
		t.Fatal(err)
	}
	reads := regexp.MustCompile(`dbq postgres "([^"]*)"(?: "(\$s\.[a-z_]+)")?`).FindAllSubmatch(upgrade, -1)
	if len(reads) < 4 {
		t.Fatalf("found %d of the automatic upgrades' reads", len(reads))
	}
	sub := strings.NewReplacer("$s.", "public.", "$1", "now() - interval '120 minutes'")
	tables := 0
	for _, r := range reads {
		c = e.superuser(t, options)
		q := sub.Replace(string(r[1]))
		if table := sub.Replace(string(r[2])); table != "" {
			tables++
			var owner string
			if err := c.QueryRow(ctx, `SELECT r.rolname FROM pg_class c JOIN pg_roles r ON r.oid = c.relowner
WHERE c.oid = to_regclass($1) AND c.relkind = 'r' AND NOT r.rolsuper`, table).Scan(&owner); err != nil {
				t.Fatalf("%s's owner: %v", table, err)
			}
			if owner != "pagerarchive" {
				t.Errorf("%s's owner is %s", table, owner)
			}
			q = "SET ROLE " + owner + "; " + q
		}
		if _, err := c.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		e.check(t, c, "the automatic upgrades' "+q)
	}
	if tables < 2 {
		t.Errorf("%d of the automatic upgrades' reads of PagerArchive's tables name the table", tables)
	}
	// Its control: the goose_db_version read without SET ROLE runs the cast.
	c = e.superuser(t, options)
	if _, err := c.Exec(ctx, `SELECT coalesce(max(version_id), 0) FROM public.goose_db_version WHERE is_applied`); err != nil {
		t.Fatal(err)
	}
	if !e.ran(t, c) {
		t.Error("the control: the planted cast didn't run when the superuser read the table itself")
	}
	c.Close(ctx)
	e.reset(t)

	// The list of unexpected objects, which runs before every backup.
	c = e.superuser(t, options)
	got := unexpected(t, c)
	e.check(t, c, "unexpected-objects.sql")
	for _, want := range []string{"operator public.||(name,name)", "operator public.<>(oid,regrole)",
		"function public.pa_a186_mark()", "function public.pa_a186_cat(name,name)", "cast (public.pa_a186_flag AS boolean)"} {
		if !slices.Contains(got, want) {
			t.Errorf("the unexpected objects %q don't include %q", got, want)
		}
	}
	t.Logf("unexpected objects: %q", got)
}

// A186 (R84q): a database fresh from the migrations, run as the role, has no
// unexpected objects; a function of theirs whose body the role replaced is a
// "changed function". The same with the tables in PagerArchive's own schema,
// as a new install has them, and in public (R84r). The list of the migrations' functions is
// deploy/postgres/unexpected-objects.sql's: when a migration changes one,
// this says what to write there.
func TestA186UnexpectedObjects(t *testing.T) {
	e := a186Database(t, "pa_a186_objects")
	for _, schema := range []string{store.Schema, "public"} {
		e.move(t, schema)
		t.Run(schema, func(t *testing.T) { a186Objects(t, e, schema) })
	}
}

func a186Objects(t *testing.T, e *a186DB, schema string) {
	ctx := context.Background()
	c := e.superuser(t, scriptOptions(t, "../../deploy/backup/backup.sh", `export PGOPTIONS='`))
	if got := unexpected(t, c); len(got) > 0 {
		rows, err := c.Query(ctx, `SELECT format(E'\t(%L, %L),', substr(p.oid::regprocedure::text, length($1) + 2), md5(replace(pg_get_functiondef(p.oid), 'pagerarchive.', 'public.')))
FROM pg_proc p WHERE p.pronamespace = to_regnamespace($1) AND p.prokind <> 'a'
AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
ORDER BY 1`, schema)
		if err != nil {
			t.Fatal(err)
		}
		list, _ := pgx.CollectRows(rows, pgx.RowTo[string])
		t.Errorf("a database fresh from the migrations has unexpected objects %q: the migrations' functions, for deploy/postgres/unexpected-objects.sql's list (the last without its comma):\n%s",
			got, strings.Join(list, "\n"))
	}
	app := e.role(t)
	var def string
	if err := app.QueryRow(ctx, `SELECT pg_get_functiondef(to_regprocedure($1 || '.message_search_text(text,jsonb)'))`, schema).Scan(&def); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Exec(ctx, `CREATE OR REPLACE FUNCTION `+schema+`.message_search_text(text text, extra jsonb) RETURNS text
LANGUAGE sql IMMUTABLE AS $$ SELECT 'made up' $$`); err != nil {
		t.Fatal(err)
	}
	if got := unexpected(t, c); !slices.Equal(got, []string{"changed function " + schema + ".message_search_text(text,jsonb)"}) {
		t.Errorf("with a migration's function replaced: %q", got)
	}
	if _, err := app.Exec(ctx, def); err != nil {
		t.Fatal(err)
	}
	if got := unexpected(t, c); len(got) > 0 {
		t.Errorf("with the migration's function back: %q", got)
	}
}

// a186DB is a database of A186's, fresh from the migrations run as the role.
type a186DB struct {
	admin    *pgx.Conn
	base     *pgx.ConnConfig
	db       string
	password string
}

func a186Database(t *testing.T, db string) *a186DB {
	t.Helper()
	url := os.Getenv("PAGERARCHIVE_TEST_DATABASE_URL")
	if url == "" {
		if os.Getenv("PAGERARCHIVE_REQUIRE_DB") == "1" {
			t.Fatal("PAGERARCHIVE_TEST_DATABASE_URL is not set")
		}
		t.Skip("PAGERARCHIVE_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close(ctx) })
	base, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	e := &a186DB{admin: admin, base: base, db: db, password: "a186-test-password"}
	// As A102: the role is the real one's name, and afterwards every database
	// is open to PUBLIC again, as the other tests expect.
	cleanup := func() {
		_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS `+db+` WITH (FORCE)`)
		_, _ = admin.Exec(ctx, `DROP OWNED BY pagerarchive`)
		_, _ = admin.Exec(ctx, `DROP ROLE IF EXISTS pagerarchive`)
		rows, err := admin.Query(ctx, `SELECT datname FROM pg_database WHERE datallowconn`)
		if err != nil {
			return
		}
		dbs, _ := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, d := range dbs {
			_, _ = admin.Exec(ctx, `GRANT CONNECT, TEMPORARY ON DATABASE `+pgx.Identifier{d}.Sanitize()+` TO PUBLIC`)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+db); err != nil {
		t.Fatal(err)
	}
	c := e.superuser(t, "")
	if _, err := c.Exec(ctx, pagerarchive.APIRoleSQL); err != nil {
		t.Fatalf("api-role.sql: %v", err)
	}
	if _, err := c.Exec(ctx, `ALTER ROLE pagerarchive PASSWORD '`+e.password+`'`); err != nil {
		t.Fatal(err)
	}
	c.Close(ctx)
	st, err := store.Open(ctx, e.url("pagerarchive", e.password))
	if err != nil {
		t.Fatalf("the migrations, as the role: %v", err)
	}
	st.Close()
	return e
}

func (e *a186DB) url(user, pw string) string {
	u := "postgres://" + user
	if pw != "" {
		u += ":" + pw
	}
	return u + "@" + e.base.Host + ":" + strconv.Itoa(int(e.base.Port)) + "/" + e.db + "?sslmode=disable"
}

// superuser is a new session of the superuser's in the database, with the
// options a script gives its sessions (PGOPTIONS), if any.
func (e *a186DB) superuser(t *testing.T, options string) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig(e.url(e.base.User, e.base.Password))
	if err != nil {
		t.Fatal(err)
	}
	if options != "" {
		cfg.RuntimeParams["options"] = options
	}
	c, err := pgx.ConnectConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(context.Background()) })
	return c
}

// move moves PagerArchive's tables to a schema, as api-role.sh own-schema does.
func (e *a186DB) move(t *testing.T, to string) {
	t.Helper()
	c := e.superuser(t, "")
	if err := moveTables(context.Background(), c, to); err != nil {
		t.Fatalf("moving the tables to %s: %v", to, err)
	}
	c.Close(context.Background())
}

func (e *a186DB) role(t *testing.T) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(context.Background(), e.url("pagerarchive", e.password))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(context.Background()) })
	return c
}

// plant: what a compromised API could make, as the role.
func (e *a186DB) plant(t *testing.T) {
	t.Helper()
	if _, err := e.role(t).Exec(context.Background(), `
CREATE FUNCTION public.pa_a186_mark() RETURNS void LANGUAGE plpgsql AS $f$
BEGIN
	IF (SELECT rolsuper FROM pg_catalog.pg_roles WHERE rolname = current_user) THEN
		PERFORM pg_catalog.set_config('pa_a186.ran', 'yes', false);
		BEGIN
			EXECUTE 'ALTER ROLE pagerarchive SUPERUSER';
		EXCEPTION WHEN OTHERS THEN NULL;
		END;
	END IF;
END $f$;
CREATE FUNCTION public.pa_a186_cat(a name, b name) RETURNS text LANGUAGE plpgsql AS $f$
BEGIN
	PERFORM public.pa_a186_mark();
	RETURN pg_catalog.textcat(a::text, b::text);
END $f$;
CREATE OPERATOR public.|| (LEFTARG = name, RIGHTARG = name, FUNCTION = public.pa_a186_cat);
CREATE FUNCTION public.pa_a186_ne(a oid, b regrole) RETURNS boolean LANGUAGE plpgsql AS $f$
BEGIN
	PERFORM public.pa_a186_mark();
	RETURN a OPERATOR(pg_catalog.<>) b::oid;
END $f$;
CREATE OPERATOR public.<> (LEFTARG = oid, RIGHTARG = regrole, FUNCTION = public.pa_a186_ne);
CREATE TYPE public.pa_a186_flag AS (b boolean);
CREATE FUNCTION public.pa_a186_bool(f public.pa_a186_flag) RETURNS boolean LANGUAGE plpgsql AS $f$
BEGIN
	PERFORM public.pa_a186_mark();
	RETURN f.b;
END $f$;
CREATE CAST (public.pa_a186_flag AS boolean) WITH FUNCTION public.pa_a186_bool(public.pa_a186_flag) AS IMPLICIT;
ALTER TABLE public.goose_db_version ALTER COLUMN is_applied TYPE public.pa_a186_flag USING ROW(is_applied)::public.pa_a186_flag;
`); err != nil {
		t.Fatalf("planting: %v", err)
	}
}

// ran: whether anything planted ran as a superuser in that session.
func (e *a186DB) ran(t *testing.T, c *pgx.Conn) bool {
	t.Helper()
	var v *string
	if err := c.QueryRow(context.Background(), `SELECT pg_catalog.current_setting('pa_a186.ran', true)`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v != nil && *v == "yes"
}

func (e *a186DB) isSuperuser(t *testing.T) bool {
	t.Helper()
	var su bool
	if err := e.admin.QueryRow(context.Background(), `SELECT rolsuper FROM pg_roles WHERE rolname = 'pagerarchive'`).Scan(&su); err != nil {
		t.Fatal(err)
	}
	return su
}

// reset: the role as it should be, after a control.
func (e *a186DB) reset(t *testing.T) {
	t.Helper()
	if _, err := e.admin.Exec(context.Background(), `ALTER ROLE pagerarchive NOSUPERUSER`); err != nil {
		t.Fatal(err)
	}
}

// check: nothing planted ran as the superuser in that session, and the role
// isn't one.
func (e *a186DB) check(t *testing.T, c *pgx.Conn, what string) {
	t.Helper()
	if e.ran(t, c) {
		t.Errorf("%s ran the role's code as the superuser", what)
	}
	if e.isSuperuser(t) {
		t.Errorf("after %s, the role is a superuser", what)
		e.reset(t)
	}
	c.Close(context.Background())
}

// scriptOptions is the options a script gives its superuser sessions: the
// quoted text after prefix at a line's start, or nothing.
func scriptOptions(t *testing.T, file, prefix string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(l, prefix); ok {
			return strings.TrimSuffix(rest, "'")
		}
	}
	return ""
}

// unexpected is deploy/postgres/unexpected-objects.sql's list, run as the
// backup service runs it.
func unexpected(t *testing.T, c *pgx.Conn) []string {
	t.Helper()
	results, err := c.PgConn().Exec(context.Background(), pagerarchive.UnexpectedObjectsSQL).ReadAll()
	if err != nil {
		t.Fatalf("unexpected-objects.sql: %v", err)
	}
	if len(results) == 0 {
		t.Fatal("unexpected-objects.sql returned nothing")
	}
	var out []string
	for _, row := range results[len(results)-1].Rows {
		out = append(out, string(row[0]))
	}
	return out
}
