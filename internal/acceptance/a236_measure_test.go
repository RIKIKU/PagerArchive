package acceptance

import (
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/ingest"
)

// TestA236DeletionMeasured measures R96c's deletion at size (ADR 0072): about
// a million made-up pages, each with a reception, about 50,000 of them to
// the "Test service" aliases, deleted while new pages keep arriving through
// the API. It runs only when PAGERARCHIVE_DONTSTORE_MEASURE is set (it takes
// minutes); PAGERARCHIVE_DONTSTORE_PAGES and _COVERED change the sizes.
func TestA236DeletionMeasured(t *testing.T) {
	if os.Getenv("PAGERARCHIVE_DONTSTORE_MEASURE") == "" {
		t.Skip("set PAGERARCHIVE_DONTSTORE_MEASURE to measure the deletion at size")
	}
	size := func(name string, def int) int {
		if n, err := strconv.Atoi(os.Getenv(name)); err == nil && n > 0 {
			return n
		}
		return def
	}
	pages, covered := size("PAGERARCHIVE_DONTSTORE_PAGES", 1_000_000), size("PAGERARCHIVE_DONTSTORE_COVERED", 50_000)
	e := dsSetup(t)

	start := time.Now()
	// Every 20th page is covered, alternately 0200001 and one of 03000__,
	// spread over the years as a real archive's would be; the rest go to
	// 400 uncovered capcodes.
	every := pages / covered
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO messages (capcode, text, sent_at, dedup_key)
		SELECT CASE WHEN g % $2::int = 0 THEN CASE WHEN g % (2 * $2::int) = 0 THEN '0200001' ELSE '03000' || lpad((g % 100)::text, 2, '0') END
		            ELSE (5000000 + g % 400)::text END,
		       'MADE-UP MEASURE PAGE ' || g,
		       timestamptz '2017-01-01 00:00:00+00' + g * interval '5 minutes', sha256(('ds measure ' || g)::bytea)
		FROM generate_series(1, $1::int) g`, pages, every); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO receptions (message_id, client_id, received_at) SELECT id, 'a', sent_at FROM messages;
		ANALYZE messages; ANALYZE receptions`); err != nil {
		t.Fatal(err)
	}
	t.Logf("seeded %d pages, %d covered, in %s", e.count("SELECT count(*) FROM messages"),
		e.count("SELECT count(*) FROM messages WHERE capcode = '0200001' OR capcode LIKE '03000__'"), time.Since(start).Round(time.Second))

	asked := time.Now()
	code, n := e.setDontStore(e.admin, dsTemplate, true, false)
	if code != http.StatusConflict {
		t.Fatalf("turning on: %d", code)
	}
	countTook := time.Since(asked)
	confirmed := time.Now()
	if code, _ := e.setDontStore(e.admin, dsTemplate, true, true); code != http.StatusOK {
		t.Fatalf("confirmed: %d", code)
	}
	t.Logf("count %d pages in %s; confirmed in %s", n, countTook.Round(time.Millisecond), time.Since(confirmed).Round(time.Millisecond))

	// Pages keep arriving while it runs: one every 100 ms, alternately to an
	// uncovered capcode (stored) and a covered one (not stored).
	var stored, dropped, slowest atomic.Int64
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-done:
				return
			case <-time.After(100 * time.Millisecond):
			}
			c := "5000001"
			if i%2 == 1 {
				c = "0300077"
			}
			t0 := time.Now()
			code, pr := e.post("a", c, "MADE-UP ARRIVING PAGE "+strconv.Itoa(i), time.Now().Truncate(time.Second))
			if took := time.Since(t0).Milliseconds(); took > slowest.Load() {
				slowest.Store(took)
			}
			switch {
			case code != http.StatusOK:
				t.Errorf("a page arriving meanwhile: %d", code)
			case pr.Outcome == ingest.NotStored:
				dropped.Add(1)
			default:
				stored.Add(1)
			}
		}
	}()

	ran := time.Now()
	e.deleteNow()
	took := time.Since(ran)
	close(done)
	wg.Wait()

	st := e.dsStatus()
	left := e.count("SELECT count(*) FROM messages WHERE capcode = '0200001' OR capcode LIKE '03000__'")
	orphans := e.count("SELECT count(*) FROM receptions r WHERE NOT EXISTS (SELECT 1 FROM messages m WHERE m.id = r.message_id)")
	t.Logf("deleted %d of %d in %s (%.0f pages a second); %d covered left, %d orphaned receptions; meanwhile %d pages stored and %d not stored, the slowest answer %d ms",
		st.Done, st.Total, took.Round(time.Millisecond), float64(st.Done)/took.Seconds(), left, orphans, stored.Load(), dropped.Load(), slowest.Load())
	if left != 0 || orphans != 0 || st.Done != n {
		t.Errorf("left %d, orphans %d, done %d of %d", left, orphans, st.Done, n)
	}
	if stored.Load() == 0 || dropped.Load() == 0 {
		t.Errorf("no pages arrived meanwhile: %d stored, %d not stored", stored.Load(), dropped.Load())
	}
}
