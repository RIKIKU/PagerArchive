package monitortest

import (
	"context"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/dontstore"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// A241's stack part (R96c, R96d, R76): a real deletion of a "Don't store
// pages" template's stored pages, in the stack's API, over a few thousand
// made-up pages and held part way by a lock on one of them, shows on
// Requests and load as running, with its progress, pages a minute and time
// left, and the graph of pages to delete and deleted; let go, it finishes,
// and the row says Idle. Counts only.
func TestA241DontStoreInGrafana(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	const pages, held = 3000, 1500 // held is the 1,500th page: two batches of 500 are done before it
	const capcode = "0912360"
	if _, err := s.st.Pool.Exec(ctx, `INSERT INTO messages (capcode, text, sent_at, dedup_key)
		SELECT $2, 'MADE-UP A241 PAGE ' || g, timestamptz '2020-01-01 00:00:00+00' + g * interval '1 minute', sha256(('a241 ' || g)::bytea)
		FROM generate_series(1, $1::int) g`, pages, capcode); err != nil {
		t.Fatal(err)
	}
	var heldID int64
	if err := s.st.Pool.QueryRow(ctx, `SELECT id FROM messages WHERE capcode = $1 ORDER BY id OFFSET $2 LIMIT 1`, capcode, held-1).Scan(&heldID); err != nil {
		t.Fatal(err)
	}
	// A lock that holds the batch with the held page in it, as it deletes it.
	if _, err := s.st.Pool.Exec(ctx, `
		CREATE TABLE a241_held (id bigint);
		CREATE FUNCTION a241_hold() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$ BEGIN
			IF OLD.id IN (SELECT id FROM a241_held) THEN PERFORM pg_advisory_xact_lock(241241); END IF;
			RETURN NULL;
		END $$;
		CREATE TRIGGER a241_hold AFTER DELETE ON messages FOR EACH ROW EXECUTE FUNCTION a241_hold()`); err != nil {
		t.Fatal(err)
	}
	var tplID int64
	t.Cleanup(func() {
		_, _ = s.st.Pool.Exec(ctx, `DROP TRIGGER IF EXISTS a241_hold ON messages; DROP FUNCTION IF EXISTS a241_hold(); DROP TABLE IF EXISTS a241_held`)
		_, _ = s.st.Pool.Exec(ctx, `DELETE FROM aliases WHERE template_id = $1`, tplID)
		_, _ = s.st.Pool.Exec(ctx, `DELETE FROM templates WHERE id = $1`, tplID)
		_, _ = s.st.Pool.Exec(ctx, `DELETE FROM messages WHERE capcode = $1`, capcode)
	})
	if _, err := s.st.Pool.Exec(ctx, `INSERT INTO a241_held VALUES ($1)`, heldID); err != nil {
		t.Fatal(err)
	}
	lock, err := s.st.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if !released {
			_, _ = lock.Exec(ctx, `SELECT pg_advisory_unlock(241241)`)
			lock.Release()
			released = true
		}
	}
	defer release()
	if _, err := lock.Exec(ctx, `SELECT pg_advisory_lock(241241)`); err != nil {
		t.Fatal(err)
	}

	// The made-up template with the setting on and an alias for the capcode,
	// confirmed as the API confirms it: the count, then the run started.
	before, err := dontstore.Covered(ctx, s.st.Queries)
	if err != nil {
		t.Fatal(err)
	}
	if tplID, err = s.st.CreateTemplate(ctx, db.CreateTemplateParams{Name: "A241 Test service", Agency: "A241 Test Service"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.st.Pool.Exec(ctx, `UPDATE templates SET dont_store = true WHERE id = $1`, tplID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.st.CreateAlias(ctx, db.CreateAliasParams{Pattern: capcode, Name: "A241 test pager", TemplateID: &tplID}); err != nil {
		t.Fatal(err)
	}
	var counted int64
	if err := s.st.InTx(ctx, func(q *db.Queries) error {
		counted, err = dontstore.Guard(ctx, q, before, true, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if counted != pages {
		t.Fatalf("the change covers %d stored pages, want %d", counted, pages)
	}

	one := func(promql string) (float64, bool) {
		v, ok := s.values(t, promql, "")[""]
		return v, ok
	}
	metrics := func() (float64, float64, float64) {
		r, _ := one(`max(pagerarchive_dont_store_running{job="pagerarchive"})`)
		d, _ := one(`max(pagerarchive_dont_store_run_messages_done{job="pagerarchive"})`)
		n, _ := one(`max(pagerarchive_dont_store_run_messages{job="pagerarchive"})`)
		return r, d, n
	}
	// The API's worker finds the run within its poll, and Prometheus has it
	// running, held at the batch with the held page.
	if !waitFor(3*time.Minute, func() bool { r, d, n := metrics(); return r == 1 && d == 1000 && n == pages }) {
		r, d, n := metrics()
		t.Fatalf("Prometheus didn't see the deletion held at 1,000 of %d within 3 minutes: running %v, %v of %v", pages, r, d, n)
	}
	t.Logf("A241: Prometheus has the deletion running, 1,000 of %d deleted", pages)

	// The dashboard's row, as Grafana runs its panels.
	wantRunning := map[string]func(float64) bool{
		"Don't store pages: deletion": func(v float64) bool { return v == 1 },
		"Deletion progress":           func(v float64) bool { return v > 33.3 && v < 33.4 }, // 1,000 of 3,000
		"Deleted per minute":          func(v float64) bool { return v > 0 },
		"Deletion time left":          func(v float64) bool { return v > 0 },
	}
	var got map[string][]float64
	ok := waitFor(time.Minute, func() bool {
		got = s.panelLasts(t, "pa-requests")
		for title, good := range wantRunning {
			if v := got[title]; len(v) != 1 || !good(v[0]) {
				return false
			}
		}
		g := got["Don't store pages: pages to delete and deleted"]
		return len(g) == 2 && g[0] == pages && g[1] == 1000
	})
	if !ok {
		t.Errorf("while it runs, the dashboard's deletion panels say %v, graph %v", pick(got, wantRunning), got["Don't store pages: pages to delete and deleted"])
	} else {
		t.Logf("A241: while it runs: %v, graph %v", pick(got, wantRunning), got["Don't store pages: pages to delete and deleted"])
	}

	// Let go: it finishes, and the row says Idle.
	release()
	if !waitFor(2*time.Minute, func() bool { r, d, _ := metrics(); return r == 0 && d == pages }) {
		r, d, n := metrics()
		t.Fatalf("Prometheus didn't see the deletion finish within 2 minutes of letting it go: running %v, %v of %v", r, d, n)
	}
	ok = waitFor(time.Minute, func() bool {
		got = s.panelLasts(t, "pa-requests")
		if v := got["Don't store pages: deletion"]; len(v) != 1 || v[0] != 0 {
			return false
		}
		// No value: the panels show their "Idle" and "Not running".
		return len(got["Deletion progress"])+len(got["Deleted per minute"])+len(got["Deletion time left"]) == 0
	})
	if !ok {
		t.Errorf("after it, the dashboard's deletion panels say %v, want the deletion 0 and the others no value (Idle)", pick(got, wantRunning))
	} else {
		t.Log("A241: after it: the deletion 0 (Idle), and progress, per minute and time left no value")
	}
	var left int64
	_ = s.st.Pool.QueryRow(ctx, `SELECT count(*) FROM messages WHERE capcode = $1`, capcode).Scan(&left)
	if left != 0 {
		t.Errorf("%d of the covered pages are still stored", left)
	}
	if n := s.lokiCount(t, `{service_name="pagerarchive"} |= "MADE-UP"`); n > 0 {
		t.Errorf("Loki has %d lines with the made-up pages' text", n)
	}
}
