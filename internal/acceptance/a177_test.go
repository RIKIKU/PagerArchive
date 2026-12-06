package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/RIKIKU/PagerArchive/internal/search"
	"github.com/RIKIKU/PagerArchive/internal/seeddata"
	"github.com/RIKIKU/PagerArchive/internal/server"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// A177 (R82, R87c; ADR 0027): an album's and a large event's pages are
// looked up first and found by id, so listing them doesn't read the newer
// pages of the whole archive. The pages listed, their order and every way
// of paging through them are those of the query before A177, with other
// filters too, in plans made with the values and without them (generic
// plans). Its speed on A75's 4,562,500 pages is a177Speed's, in A75's job.

// a177Set is an album or a large event of A177's, with how it's named in
// an address.
type a177Set struct {
	name  string
	param string
	album *int64
	event *int64
}

// a177Sets makes A177's album and events from the oldest pages that are in
// no large event yet: an event and an album of 20 pages each, and an event of
// 5,000 (one page in 7 of 35,000).
func a177Sets(t *testing.T, e *env) []a177Set {
	t.Helper()
	const free = `SELECT id FROM messages m WHERE NOT EXISTS (SELECT 1 FROM large_event_messages l WHERE l.message_id = m.id)
ORDER BY sent_at, id`
	event := func(ids []int64) int64 {
		var id int64
		if err := e.st.Pool.QueryRow(e.ctx, `WITH ev AS (
    INSERT INTO large_events (first_at, last_at)
    SELECT min(sent_at), max(sent_at) FROM messages WHERE id = ANY($1::bigint[]) RETURNING id
), p AS (INSERT INTO large_event_messages (message_id, event_id) SELECT unnest($1::bigint[]), (SELECT id FROM ev))
SELECT id FROM ev`, ids).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	small := event(e.rowsOf(free + ` OFFSET 100 LIMIT 20`))
	var big []int64
	for i, id := range e.rowsOf(free + ` OFFSET 1000 LIMIT 35000`) {
		if i%7 == 0 {
			big = append(big, id)
		}
	}
	if len(big) != 5000 {
		t.Fatalf("A177's big event has %d pages, want 5,000", len(big))
	}
	large := event(big)
	album := e.as.newAlbum("A177", nil)
	for _, id := range e.rowsOf(free + ` OFFSET 500 LIMIT 20`) {
		e.as.addTo(album.ID, id)
	}
	return []a177Set{
		{"an event of 20 old pages", fmt.Sprintf("event=%d", small), nil, &small},
		{"an album of 20 old pages", fmt.Sprintf("album=%d", album.ID), &album.ID, nil},
		{"an event of 5,000 old pages", fmt.Sprintf("event=%d", large), nil, &large},
	}
}

// a177Filter is one of the filters A177 combines a set with.
type a177Filter struct {
	query string
	f     search.Filter
}

var a177Filters = []a177Filter{
	{"", search.Filter{}},
	{"q=smoke", search.Filter{Text: "smoke"}},
	{"q=st", search.Filter{Text: "st"}},
	{"alias=" + url.QueryEscape("Station 2"), search.Filter{Alias: []string{"Station 2"}}},
	{"priority=Emergency", search.Filter{Priority: []string{"Emergency"}}},
}

// filter is the set's filter with f's.
func (s a177Set) filter(f search.Filter) search.Filter {
	f.Ignored, f.Album, f.Event = true, s.album, s.event
	return f
}

// a177Before is the query before A177: the album's or event's pages found
// through album_id or event_id alone, newest first, up to limit.
func a177Before(t *testing.T, e *env, f search.Filter, before *search.Cursor, limit int) []db.SearchMessagesRow {
	t.Helper()
	p, err := f.Params(e.srv.Ingest.Network, before, limit)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := e.st.Queries.SearchMessages(e.ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func a177IDs(rows []db.SearchMessagesRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

// a177Page is one page of the message list.
func a177Page(t *testing.T, e *env, query string) server.MessagePage {
	t.Helper()
	var page server.MessagePage
	if code := e.getJSON("/api/v1/messages?"+query, &page); code != 200 {
		t.Fatalf("GET messages?%s: %d", query, code)
	}
	return page
}

// a177Store is a Store whose connections plan each query in mode (a
// plan_cache_mode), and send every plan the search runs to plans
// (auto_explain), to check what it reads.
type a177Store struct {
	*store.Store
	mu    sync.Mutex
	plans []string
}

func newA177Store(t *testing.T, e *env, mode string) *a177Store {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(os.Getenv("PAGERARCHIVE_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	s := &a177Store{}
	cfg.ConnConfig.RuntimeParams["plan_cache_mode"] = mode
	cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		if strings.Contains(n.Message, `"Relation Name": "messages"`) {
			s.mu.Lock()
			s.plans = append(s.plans, n.Message)
			s.mu.Unlock()
		}
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		for _, stmt := range []string{"LOAD 'auto_explain'", "SET auto_explain.log_min_duration = 0",
			"SET auto_explain.log_level = notice", "SET auto_explain.log_format = json"} {
			if _, err := c.Exec(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	}
	pool, err := pgxpool.NewWithConfig(e.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s.Store = &store.Store{Pool: pool, Queries: db.New(pool)}
	return s
}

// lastPlan is how the last search this store ran read messages: each node
// that reads the table, as "node type" or "node type on index".
func (s *a177Store) lastPlan(t *testing.T) []string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.plans) == 0 {
		t.Fatal("no plan of a search on messages")
	}
	msg := s.plans[len(s.plans)-1]
	var out struct{ Plan map[string]any }
	if err := json.Unmarshal([]byte(msg[strings.Index(msg, "{"):]), &out); err != nil {
		t.Fatalf("plan: %v\n%s", err, msg)
	}
	var reads []string
	var walk func(n map[string]any)
	walk = func(n map[string]any) {
		if n["Relation Name"] == "messages" {
			r := fmt.Sprint(n["Node Type"])
			if ix, ok := n["Index Name"]; ok {
				r += " on " + fmt.Sprint(ix)
			}
			reads = append(reads, r)
		}
		children, _ := n["Plans"].([]any)
		for _, c := range children {
			if m, ok := c.(map[string]any); ok {
				walk(m)
			}
		}
	}
	walk(out.Plan)
	return reads
}

// checkPlan fails if the last search read messages in sent order
// (messages_sent_idx) or all of it: it found the set's pages by id.
func (s *a177Store) checkPlan(t *testing.T, what string) []string {
	t.Helper()
	reads := s.lastPlan(t)
	for _, r := range reads {
		if strings.HasSuffix(r, "messages_sent_idx") || strings.HasPrefix(r, "Seq Scan") {
			t.Errorf("%s: reads messages by %s, want by id (all: %v)", what, r, reads)
		}
	}
	return reads
}

// A177 at a size every pull request can run: 40,000 of A75's pages.
func TestA177EventAlbumPages(t *testing.T) {
	e := setup(t)
	if _, _, err := seeddata.Seed(e.ctx, e.st.Pool, 40_000); err != nil {
		t.Fatal(err)
	}
	sets := a177Sets(t, e)
	custom, generic := newA177Store(t, e, "force_custom_plan"), newA177Store(t, e, "force_generic_plan")
	for _, set := range sets {
		for _, fl := range a177Filters {
			f := set.filter(fl.f)
			what := set.name
			if fl.query != "" {
				what += ", " + fl.query
			}
			want := a177Before(t, e, f, nil, 10_000)
			if set.event != nil && *set.event == *sets[2].event && fl.query == "" && len(want) != 5000 {
				t.Fatalf("%s: the query before lists %d", what, len(want))
			}
			// Every page, through the API, 200 at a time (before).
			var got []int64
			for q := ""; ; {
				page := a177Page(t, e, set.param+"&ignored=true&limit=200&"+fl.query+q)
				for _, m := range page.Messages {
					got = append(got, m.ID)
				}
				if page.Next == "" {
					break
				}
				q = "&before=" + url.QueryEscape(page.Next)
			}
			if !slices.Equal(got, a177IDs(want)) {
				t.Errorf("%s: lists %d pages %v, the query before %d %v", what, len(got), head(got), len(want), head(a177IDs(want)))
			}
			if len(want) < 3 {
				continue
			}
			// The pages just newer than one in the middle (after), and
			// those just older (before), 50 at a time at most.
			mid := len(want) / 2
			cur := search.EncodeCursor(search.Cursor{SentAt: want[mid].SentAt, ID: want[mid].ID})
			newer := a177Page(t, e, set.param+"&ignored=true&limit=50&"+fl.query+"&after="+url.QueryEscape(cur))
			if w := a177IDs(want[max(0, mid-50):mid]); !slices.Equal(serverIDs(newer.Messages), w) {
				t.Errorf("%s: after the middle lists %v, want %v", what, head(serverIDs(newer.Messages)), head(w))
			}
			older := a177Page(t, e, set.param+"&ignored=true&limit=50&"+fl.query+"&before="+url.QueryEscape(cur))
			if w := a177IDs(want[mid+1 : min(len(want), mid+51)]); !slices.Equal(serverIDs(older.Messages), w) {
				t.Errorf("%s: before the middle lists %v, want %v", what, head(serverIDs(older.Messages)), head(w))
			}
			// In both plan modes, more than 5 times (a prepared statement's
			// plan may change after 5): the first page, the page newer than
			// the middle, a live update's and a catch-up's (only_ids: the
			// set's pages and others), and the scrubber's counts.
			p, err := f.Params(e.srv.Ingest.Network, nil, 50)
			if err != nil {
				t.Fatal(err)
			}
			others := e.rowsOf(`SELECT id FROM messages ORDER BY id DESC LIMIT 5`)
			only := append(slices.Clone(others), want[0].ID, want[mid].ID, want[len(want)-1].ID)
			bounds := []time.Time{want[len(want)-1].SentAt, want[mid].SentAt, want[0].SentAt.Add(time.Second)}
			counts := []int64{0, 0}
			for _, r := range want {
				if r.SentAt.Before(bounds[1]) {
					counts[0]++
				} else {
					counts[1]++
				}
			}
			for _, st := range []*a177Store{custom, generic} {
				mode := "custom plans"
				if st == generic {
					mode = "generic plans"
				}
				for range 7 {
					rows, err := st.SearchMessages(e.ctx, p)
					if err != nil {
						t.Fatal(err)
					}
					if w := a177IDs(want[:min(50, len(want))]); !slices.Equal(a177IDs(rows), w) {
						t.Errorf("%s, %s: the first page %v, want %v", what, mode, head(a177IDs(rows)), head(w))
					}
				}
				if fl.query == "" {
					t.Logf("%s, %s: reads messages by %v", what, mode, st.checkPlan(t, what+", "+mode))
				}
				np := p
				np.AfterSent, np.AfterID = &want[mid].SentAt, &want[mid].ID
				rows, err := st.SearchNewer(e.ctx, np)
				if err != nil {
					t.Fatal(err)
				}
				w := a177IDs(want[max(0, mid-50):mid])
				slices.Reverse(w)
				if !slices.Equal(a177IDs(rows), w) {
					t.Errorf("%s, %s: newer than the middle %v, want %v", what, mode, head(a177IDs(rows)), head(w))
				}
				op := p
				op.OnlyIds = only
				rows, err = st.SearchMessages(e.ctx, op)
				if err != nil {
					t.Fatal(err)
				}
				if w := []int64{want[0].ID, want[mid].ID, want[len(want)-1].ID}; !slices.Equal(a177IDs(rows), w) {
					t.Errorf("%s, %s: of %v lists %v, want %v", what, mode, only, a177IDs(rows), w)
				}
				c, err := st.CountMessages(e.ctx, p, bounds, store.CountsTimeout)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(c, counts) {
					t.Errorf("%s, %s: counts %v, want %v", what, mode, c, counts)
				}
			}
		}
	}
	// The album stays its owner's (ADR 0026).
	c := e.inviteAndEnrol(e.user, "c@example.com")
	if code, _ := c.call("GET", "/api/v1/messages?"+sets[1].param, nil, nil); code != 404 {
		t.Errorf("another user lists the album: %d, want 404", code)
	}
}

func serverIDs(ms []server.Message) []int64 {
	out := []int64{}
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return out
}

// head is the start of a long list, for a message.
func head(ids []int64) []int64 { return ids[:min(len(ids), 8)] }

// a177Speed is A177 on A75's pages, run by TestA75SearchSpeed: each set's
// first page, newest first, within 100 ms warm (the slowest of 3 runs) and
// 1 second straight after a restart with both caches cold (R33b), in plans
// made with the values (through the API, as it runs) and without them
// (generic plans); listing what the query before A177 lists; and, the part a
// slow runner can't fail, reading messages by id, never in sent order or all
// of it. Times are a75Speed's (ADR 0046).
func a177Speed(t *testing.T, e *env, container string, speed *a75Speed) {
	sets := a177Sets(t, e)
	custom, generic := newA177Store(t, e, "force_custom_plan"), newA177Store(t, e, "force_generic_plan")
	for _, set := range sets {
		f := set.filter(search.Filter{})
		t0 := time.Now()
		want := a177IDs(a177Before(t, e, f, nil, 50))
		before := time.Since(t0)
		query := set.param + "&ignored=true"
		p, err := f.Params(e.srv.Ingest.Network, nil, 50)
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range []*a177Store{custom, generic} {
			mode := "through the API (custom plans)"
			run := func() []int64 { return serverIDs(e.list(query)) }
			if st == generic {
				mode = "generic plans"
				run = func() []int64 {
					rows, err := st.SearchMessages(e.ctx, p)
					if err != nil {
						t.Fatal(err)
					}
					return a177IDs(rows)
				}
			}
			a75ColdStart(t, e, container)
			generic.Pool.Reset()
			custom.Pool.Reset()
			t0 := time.Now()
			got := run()
			cold := time.Since(t0)
			if !slices.Equal(got, want) {
				t.Errorf("%s, %s, cold: lists %v, the query before %v", set.name, mode, head(got), head(want))
			}
			var times []string
			var slowest time.Duration
			for range 3 {
				t0 := time.Now()
				got = run()
				d := time.Since(t0)
				slowest = max(slowest, d)
				times = append(times, d.Round(time.Microsecond).String())
				if !slices.Equal(got, want) {
					t.Errorf("%s, %s: lists %v, the query before %v", set.name, mode, head(got), head(want))
				}
			}
			// The plan, from the same search on this store's connections.
			if _, err := st.SearchMessages(e.ctx, p); err != nil {
				t.Fatal(err)
			}
			reads := st.checkPlan(t, set.name+", "+mode)
			t.Logf("%-28s %-31s cold %s, warm %s; reads messages by %v (the query before A177, run once first: %s)", set.name, mode,
				cold.Round(time.Microsecond), strings.Join(times, " "), reads, before.Round(time.Millisecond))
			speed.note(t, "A177's album and event pages, warm, the slowest of 3 runs", slowest, 100*time.Millisecond, set.name+", "+mode)
			speed.note(t, "A177's album and event pages, the first run after a cold start", cold, time.Second, set.name+", "+mode)
		}
	}
}
