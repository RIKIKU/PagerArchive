package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/RIKIKU/PagerArchive/internal/server"
	"github.com/RIKIKU/PagerArchive/internal/store"
)

// a194Hold keeps the messages from being read until the test ends or
// release is called, so every search of them runs until something stops it.
func a194Hold(e *env) (release func()) {
	e.t.Helper()
	conn, err := pgx.Connect(e.ctx, os.Getenv("PAGERARCHIVE_TEST_DATABASE_URL"))
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := conn.Exec(e.ctx, "BEGIN; LOCK TABLE messages IN ACCESS EXCLUSIVE MODE"); err != nil {
		e.t.Fatal(err)
	}
	release = sync.OnceFunc(func() { conn.Close(e.ctx) })
	e.t.Cleanup(release)
	return release
}

type a194Answer struct {
	status int
	body   struct {
		Error   string `json:"error"`
		Code    string `json:"code"`
		Counted *bool  `json:"counted"`
	}
	err error
}

// a194Get asks as m, for 10 seconds at most.
func a194Get(e *env, m *member, path string) (a a194Answer) {
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.url+path, nil)
	req.AddCookie(m.cookie)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.err = err
		return a
	}
	defer res.Body.Close()
	a.status, a.err = res.StatusCode, json.NewDecoder(res.Body).Decode(&a.body)
	return a
}

// A194 (R33c, ADR 0067). A search that reaches its time limit is stopped and
// answered 422 search_too_slow, whichever try it was in.
func TestA194SearchTimeLimit(t *testing.T) {
	if store.SearchLimit != 30*time.Second {
		t.Errorf("a search's limit is %s, want 30s", store.SearchLimit)
	}
	e := setup(t)
	e.mustPost("a", "0100001", row1, e.now.Add(-time.Hour))
	cursor := url.QueryEscape(func() string {
		var page server.MessagePage
		if code := e.getJSON("/api/v1/messages?at="+url.QueryEscape(e.now.Add(-2*time.Hour).Format(time.RFC3339)), &page); code != http.StatusOK || page.Newer == "" {
			t.Fatalf("a cursor: %d, %+v", code, page)
		}
		return page.Newer
	}())
	e.st.SearchLimit = 300 * time.Millisecond
	release := a194Hold(e)
	for _, c := range []struct {
		name, path string
		second     bool
	}{
		{"a text search", "/api/v1/messages?q=smoke", false},
		{"its second try", "/api/v1/messages?q=smoke", true},
		{"a term too short for a trigram", "/api/v1/messages?q=st", false},
		{"filters with no text", "/api/v1/messages?priority=Emergency", false},
		{"the messages after a position", "/api/v1/messages?q=smoke&after=" + cursor, true},
		{"the map", "/api/v1/map?q=smoke", false},
	} {
		e.st.SecondTryOnly = c.second
		t0 := time.Now()
		a := a194Get(e, e.user, c.path)
		if a.err != nil || a.status != http.StatusUnprocessableEntity || a.body.Code != server.CodeSearchTooSlow || !strings.Contains(a.body.Error, "took too long") {
			t.Errorf("%s: %+v, want 422 %s", c.name, a, server.CodeSearchTooSlow)
		}
		t.Logf("%s: %d %s after %s: %s", c.name, a.status, a.body.Code, time.Since(t0).Round(time.Millisecond), a.body.Error)
	}
	e.st.SecondTryOnly = false
	if logs := e.logs.String(); !strings.Contains(logs, `"msg":"search stopped"`) || strings.Contains(logs, `"level":"ERROR"`) {
		t.Errorf("the log should have \"search stopped\" and no ERROR:\n%s", logs)
	}
	release()
	for _, q := range []string{"q=smoke", "q=st", "priority=Emergency"} {
		if n := len(e.list(q)); n != 1 {
			t.Errorf("afterwards, %s lists %d messages, want 1", q, n)
		}
	}
}

// A195 (R33c, ADR 0067). One user's searches run a few at a time; the others
// wait their turn, and one that waits too long is answered 429
// too_many_searches. Nobody else's are held up.
func TestA195SearchesPerUser(t *testing.T) {
	e := setup(t)
	e.mustPost("a", "0100001", row1, e.now.Add(-time.Hour))
	most := max(1, min(4, int(e.st.Pool.Config().MaxConns)-1))
	const search = "/api/v1/messages?priority=Emergency"
	release := a194Hold(e)

	// running waits until this many searches are in the database.
	running := func(want int) {
		t.Helper()
		var n int
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			conn, err := pgx.Connect(e.ctx, os.Getenv("PAGERARCHIVE_TEST_DATABASE_URL"))
			if err != nil {
				t.Fatal(err)
			}
			err = conn.QueryRow(e.ctx, `SELECT count(*) FROM pg_locks WHERE relation = 'messages'::regclass AND NOT granted`).Scan(&n)
			conn.Close(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if n == want {
				return
			}
		}
		t.Fatalf("%d searches are running, want %d", n, want)
	}
	var wg sync.WaitGroup
	ask := func(m *member, what, path string) {
		wg.Go(func() {
			if a := a194Get(e, m, path); a.err != nil || a.status != http.StatusOK {
				t.Errorf("%s: %+v, want 200", what, a)
			}
		})
	}
	for i := range most {
		ask(e.user, fmt.Sprintf("the user's search %d", i+1), search)
	}
	running(most)

	e.srv.SearchWait = 200 * time.Millisecond
	for _, path := range []string{search, "/api/v1/map"} {
		a := a194Get(e, e.user, path)
		if a.err != nil || a.status != http.StatusTooManyRequests || a.body.Code != server.CodeTooManySearches || !strings.Contains(a.body.Error, "several searches running") {
			t.Errorf("%s with %d running: %+v, want 429 %s", path, most, a, server.CodeTooManySearches)
		}
		t.Logf("%s with %d running: %d %s: %s", path, most, a.status, a.body.Code, a.body.Error)
	}
	// The scrubber's counts are an extra: none, not an error.
	if a := a194Get(e, e.user, "/api/v1/messages/counts"); a.err != nil || a.status != http.StatusOK || a.body.Counted == nil || *a.body.Counted {
		t.Errorf("the counts with %d running: %+v, want 200, not counted", most, a)
	}
	if a := a194Get(e, e.user, "/api/v1/me"); a.status != http.StatusOK {
		t.Errorf("another request of the user's: %+v, want 200", a)
	}
	e.srv.SearchWait = 0
	ask(e.user, "a search that waits its turn", search)
	ask(e.admin, "another user's search", search)
	running(most + 1) // the other user's, not the one waiting
	release()
	wg.Wait()

	// Twenty tabs opened together, each its list and its counts.
	for i := range 20 {
		ask(e.user, fmt.Sprintf("tab %d's list", i+1), search)
		ask(e.user, fmt.Sprintf("tab %d's counts", i+1), "/api/v1/messages/counts?priority=Emergency")
	}
	wg.Wait()
}

// a194Speed runs slow searches on A75's pages, each from a cold start and with
// no quicker try to answer first, and checks each still finishes (R33c): text
// searches as their second try, reading every page that matches, and filters
// the planner may read the whole table for. Their limit is lifted, so a slow
// runner is reported (ADR 0046) and doesn't fail.
func a194Speed(t *testing.T, e *env, container string, speed *a75Speed) {
	e.st.SearchLimit = 10 * time.Minute
	defer func() { e.st.SearchLimit, e.st.SecondTryOnly = 0, false }()
	for _, s := range []struct {
		name, query string
		second      bool
	}{
		{"a term in a third of the pages", "q=smoke", true},
		{"three common terms never together", "q=hoses+grass+pump", true},
		{"two or: terms", "q=" + url.QueryEscape(`"Smoke showing" or:"grass fire"`), true},
		{"two short terms in most pages", "q=st+12", true},
		{"a common term with the busy alias", "q=fire&alias=" + url.QueryEscape("Station 5"), true},
		{"a filter no page has", "category=Medical&priority=Admin", false},
		{"an agency no alias has", "agency=Nowhere", false},
	} {
		e.st.SecondTryOnly = s.second
		ids, took, disk := a75ColdRun(t, e, container, s.query)
		t.Logf("A194: %s, cold: %d listed in %s%s", s.name, len(ids), took.Round(time.Millisecond), disk)
		speed.note(t, "A194's slow searches, the first run after a cold start", took, store.SearchLimit, s.name+" (R33c)")
	}
}
