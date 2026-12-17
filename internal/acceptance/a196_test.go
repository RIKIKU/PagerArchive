package acceptance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	pagerarchive "github.com/RIKIKU/PagerArchive"
	"github.com/RIKIKU/PagerArchive/internal/store"
)

// moveTables runs deploy/postgres/own-schema.sql and api-role.sql in one
// transaction, as api-role.sh own-schema does, with its lock and deadlock
// limits, trying again when a table is busy.
func moveTables(ctx context.Context, c *pgx.Conn, to string) error {
	for try := 1; ; try++ {
		err := pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
			for _, sql := range []string{
				`SET LOCAL lock_timeout = '2s'; SET LOCAL deadlock_timeout = '100ms'; SET LOCAL pagerarchive.move_to = '` + to + `'`,
				pagerarchive.OwnSchemaSQL, pagerarchive.APIRoleSQL,
			} {
				if _, err := tx.Exec(ctx, sql); err != nil {
					return err
				}
			}
			return nil
		})
		var pgErr *pgconn.PgError
		if try < 30 && errors.As(err, &pgErr) && (pgErr.Code == "55P03" || pgErr.Code == "40P01") {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		return err
	}
}

// layout is how many of PagerArchive's tables, sequences, indexes (valid
// ones), triggers and functions each schema has; an extension's aren't counted.
func layout(t *testing.T, c *pgx.Conn, schema string) string {
	t.Helper()
	var tables, sequences, indexes, triggers, functions int
	if err := c.QueryRow(context.Background(), `
WITH ext AS (SELECT classid, objid FROM pg_depend WHERE deptype = 'e'),
o AS (SELECT c.oid, c.relkind FROM pg_class c WHERE c.relnamespace = to_regnamespace($1)
	AND NOT EXISTS (SELECT 1 FROM ext WHERE classid = 'pg_class'::regclass AND objid = c.oid))
SELECT count(*) FILTER (WHERE relkind = 'r'), count(*) FILTER (WHERE relkind = 'S'),
	(SELECT count(*) FROM pg_index i WHERE i.indisvalid AND i.indrelid IN (SELECT oid FROM o)),
	(SELECT count(*) FROM pg_trigger g WHERE NOT g.tgisinternal AND g.tgrelid IN (SELECT oid FROM o)),
	(SELECT count(*) FROM pg_proc p WHERE p.pronamespace = to_regnamespace($1)
		AND NOT EXISTS (SELECT 1 FROM ext WHERE classid = 'pg_proc'::regclass AND objid = p.oid))
FROM o`, schema).Scan(&tables, &sequences, &indexes, &triggers, &functions); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d tables, %d sequences, %d indexes, %d triggers, %d functions", tables, sequences, indexes, triggers, functions)
}

const emptyLayout = "0 tables, 0 sequences, 0 indexes, 0 triggers, 0 functions"

// refusedInPublic: the role can make nothing in public, and can beside its tables.
func refusedInPublic(t *testing.T, e *a186DB) {
	t.Helper()
	ctx := context.Background()
	app := e.role(t)
	for what, sql := range map[string]string{
		"a table":       `CREATE TABLE public.pa_a196 (n int)`,
		"a view":        `CREATE VIEW public.pa_a196 AS SELECT 1`,
		"a sequence":    `CREATE SEQUENCE public.pa_a196`,
		"a type":        `CREATE TYPE public.pa_a196 AS (n int)`,
		"a function":    `CREATE FUNCTION public.pa_a196() RETURNS int LANGUAGE sql RETURN 1`,
		"an operator":   `CREATE OPERATOR public.|| (LEFTARG = name, RIGHTARG = name, FUNCTION = pg_catalog.nameeq)`,
		"a moved table": `ALTER TABLE pagerarchive.settings SET SCHEMA public`,
		"a schema":      `CREATE SCHEMA pa_a196`,
	} {
		_, err := app.Exec(ctx, sql)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("the role making %s wasn't refused for want of rights: %v", what, err)
		}
	}
	if _, err := app.Exec(ctx, `CREATE TABLE pa_a196 (n int); DROP TABLE pagerarchive.pa_a196`); err != nil {
		t.Errorf("the role can't make a table beside its own: %v", err)
	}
}

// A196 (R84r, ADR 0068): a new install's tables are in PagerArchive's own
// schema from its first start, with nothing of PagerArchive's in public, where
// the role can make nothing. Running api-role.sql again changes nothing.
func TestA196NewInstallOwnSchema(t *testing.T) {
	e := a186Database(t, "pa_a196_new")
	ctx := context.Background()
	c := e.superuser(t, "")
	own := layout(t, c, store.Schema)
	if strings.HasPrefix(own, "0 ") {
		t.Fatalf("pagerarchive has %s", own)
	}
	if got := layout(t, c, "public"); got != emptyLayout {
		t.Errorf("public has %s", got)
	}
	refusedInPublic(t, e)
	if _, err := c.Exec(ctx, pagerarchive.APIRoleSQL); err != nil {
		t.Fatal(err)
	}
	refusedInPublic(t, e)
	if got := layout(t, c, store.Schema); got != own {
		t.Errorf("after api-role.sql again: %s, want %s", got, own)
	}
	st, err := store.Open(ctx, e.url("pagerarchive", e.password))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if is, err := st.OwnSchema(ctx); err != nil || !is {
		t.Errorf("OwnSchema() = %v, %v", is, err)
	}
	if _, err := st.AddClient(ctx, "a196", ""); err != nil {
		t.Fatal(err)
	}
	t.Logf("a new install: pagerarchive has %s; public has none", own)
}

// A197 (R84r, ADR 0068): an install with its tables in public, where the API
// works as it did, is moved to its own schema and back while the API reads and
// writes: nothing it asks fails, no row is lost, every table, sequence, index,
// trigger and function goes along, and the role can create in public only
// while they're there. The API starts in either place, as the role and as the
// superuser, and finds the same rows.
func TestA197MoveWhileRunning(t *testing.T) {
	e := a186Database(t, "pa_a197_move")
	ctx := context.Background()
	c := e.superuser(t, "")
	before := layout(t, c, store.Schema)
	e.move(t, "public")
	if got := layout(t, c, "public"); got != before {
		t.Fatalf("public has %s, pagerarchive had %s", got, before)
	}
	if got := layout(t, c, store.Schema); got != emptyLayout {
		t.Fatalf("pagerarchive still has %s", got)
	}
	if _, err := e.role(t).Exec(ctx, `CREATE TABLE public.pa_a197 (n int); DROP TABLE public.pa_a197`); err != nil {
		t.Fatalf("with the tables in public, the role can't create there, which its migrations need: %v", err)
	}

	st, err := store.Open(ctx, e.url("pagerarchive", e.password))
	if err != nil {
		t.Fatalf("the API on an install with its tables in public: %v", err)
	}
	defer st.Close()
	if is, err := st.OwnSchema(ctx); err != nil || is {
		t.Errorf("OwnSchema() = %v, %v, with the tables in public", is, err)
	}
	// The API at work: each insert runs the triggers and the search indexes'
	// functions, and discarding and restoring a page the migrations' PL/pgSQL.
	var stored, failed atomic.Int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				text := fmt.Sprintf("MADE UP %d %d", w, n)
				if _, err := st.Pool.Exec(ctx, `INSERT INTO messages (capcode, text, sent_at, dedup_key, job_number) VALUES ('0100001', $1, now(), sha256($1::text::bytea), 'EX1')`, text); err != nil {
					failed.Add(1)
					t.Errorf("storing a page: %v", err)
					return
				}
				stored.Add(1)
				var found int
				if err := st.Pool.QueryRow(ctx, `SELECT count(*) FROM messages WHERE message_search_text(text, extra) ILIKE '%' || $1 || '%'`, text).Scan(&found); err != nil || found < 1 {
					failed.Add(1)
					t.Errorf("finding the page just stored: %d, %v", found, err)
					return
				}
			}
		}()
	}
	mover := e.superuser(t, "")
	for _, to := range []string{store.Schema, "public", store.Schema, "public", store.Schema} {
		time.Sleep(200 * time.Millisecond)
		if err := moveTables(ctx, mover, to); err != nil {
			t.Fatalf("moving to %s: %v", to, err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	close(stop)
	wg.Wait()
	if got := layout(t, c, store.Schema); got != before {
		t.Errorf("pagerarchive has %s, want %s", got, before)
	}
	if got := layout(t, c, "public"); got != emptyLayout {
		t.Errorf("public has %s", got)
	}
	refusedInPublic(t, e)
	count := func(st *store.Store) int64 {
		t.Helper()
		var n int64
		if err := st.Pool.QueryRow(ctx, `SELECT count(*) FROM messages`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(st); n != stored.Load() || n == 0 {
		t.Errorf("%d pages, %d were stored", n, stored.Load())
	}
	// A start, as the role and as the superuser (api-role.sh undo), in both places.
	for _, to := range []string{store.Schema, "public"} {
		e.move(t, to)
		for _, user := range []struct{ name, password string }{{"pagerarchive", e.password}, {e.base.User, e.base.Password}} {
			again, err := store.Open(ctx, e.url(user.name, user.password))
			if err != nil {
				t.Fatalf("starting as %s with the tables in %s: %v", user.name, to, err)
			}
			if n := count(again); n != stored.Load() {
				t.Errorf("as %s with the tables in %s: %d pages, want %d", user.name, to, n, stored.Load())
			}
			again.Close()
			if got := layout(t, c, to); got != before {
				t.Errorf("after a start as %s: %s has %s, want %s", user.name, to, got, before)
			}
		}
	}
	t.Logf("moved 5 times with the API at work: %d pages stored, %d requests failed; %s", stored.Load(), failed.Load(), before)
}

// A197: what would leave half an install is refused, with nothing changed: a
// move that would leave something of the role's behind, and a start on tables
// in public beside an empty schema pagerarchive, where the migrations would
// have made a new, empty archive.
func TestA197Refusals(t *testing.T) {
	e := a186Database(t, "pa_a197_refuse")
	ctx := context.Background()
	c := e.superuser(t, "")
	e.move(t, "public")
	before := layout(t, c, "public")

	if _, err := e.role(t).Exec(ctx, `CREATE OPERATOR public.=== (LEFTARG = name, RIGHTARG = name, FUNCTION = pg_catalog.nameeq)`); err != nil {
		t.Fatal(err)
	}
	if err := moveTables(ctx, c, store.Schema); err == nil || !strings.Contains(err.Error(), "would be left in the schema public") {
		t.Errorf("a move that leaves an operator behind: %v", err)
	}
	if got := layout(t, c, "public"); got != before {
		t.Errorf("after the refused move, public has %s, want %s", got, before)
	}
	if _, err := c.Exec(ctx, `DROP OPERATOR public.=== (name, name)`); err != nil {
		t.Fatal(err)
	}

	if _, err := c.Exec(ctx, `CREATE SCHEMA pagerarchive AUTHORIZATION pagerarchive`); err != nil {
		t.Fatal(err)
	}
	for _, user := range []struct{ name, password string }{{"pagerarchive", e.password}, {e.base.User, e.base.Password}} {
		st, err := store.Open(ctx, e.url(user.name, user.password))
		if err == nil {
			st.Close()
			t.Errorf("as %s, the API started on tables in public beside a schema pagerarchive", user.name)
		} else if !strings.Contains(err.Error(), "own schema") {
			t.Errorf("as %s: %v", user.name, err)
		}
	}
	if got := layout(t, c, store.Schema); got != emptyLayout {
		t.Errorf("the refused start made %s", got)
	}
	// The move puts it right.
	e.move(t, store.Schema)
	st, err := store.Open(ctx, e.url("pagerarchive", e.password))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if got := layout(t, c, store.Schema); got != before {
		t.Errorf("pagerarchive has %s, want %s", got, before)
	}
}
