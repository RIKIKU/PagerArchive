package acceptance

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/integrations"
	"github.com/RIKIKU/PagerArchive/internal/noise"
	"github.com/RIKIKU/PagerArchive/internal/server"
)

// A166-A168: discarding probably noise, with a quarantine (R35i). Every
// page is made up; each case has its own hour and capcodes, so the cases'
// 10-minute windows don't meet.

// noiseEnv is setup with client C, a discarder on a clock the test moves,
// and the server using it.
type noiseEnv struct {
	*env
	d   *noise.Discarder
	mu  sync.Mutex
	clk time.Time
}

func setupNoise(t *testing.T) *noiseEnv {
	e := setup(t)
	key, err := e.st.AddClient(e.ctx, "c", "Client C")
	if err != nil {
		t.Fatal(err)
	}
	e.keys["c"] = key
	ne := &noiseEnv{env: e, clk: e.now.Add(-72 * time.Hour)}
	ne.d = &noise.Discarder{Store: e.st, Network: e.redactor.Network, Log: e.srv.Log, Now: ne.time, Changed: e.srv.Hub.PublishChange, Reparse: e.worker}
	e.srv.Noise = ne.d
	return ne
}

func (ne *noiseEnv) time() time.Time {
	ne.mu.Lock()
	defer ne.mu.Unlock()
	return ne.clk
}

func (ne *noiseEnv) at(t time.Time) {
	ne.mu.Lock()
	ne.clk = t
	ne.mu.Unlock()
}

// run is one pass of the worker at t.
func (ne *noiseEnv) run(t time.Time) (discarded, removed int64) {
	ne.t.Helper()
	ne.at(t)
	d, r, err := ne.d.RunOnce(ne.ctx)
	if err != nil {
		ne.t.Fatal(err)
	}
	return d, r
}

// setDiscard is the admin's PUT.
func (ne *noiseEnv) setDiscard(on, earlier bool) server.NoiseDiscard {
	ne.t.Helper()
	var out server.NoiseDiscard
	if code, p := ne.admin.call(http.MethodPut, "/api/v1/admin/noise", server.NoiseDiscardChange{Discard: on, Earlier: earlier}, &out); code != http.StatusOK {
		ne.t.Fatalf("PUT admin/noise: %d %s", code, p.Error)
	}
	return out
}

func (ne *noiseEnv) quarantine() server.NoiseDiscard {
	ne.t.Helper()
	var out server.NoiseDiscard
	if code, p := ne.admin.call(http.MethodGet, "/api/v1/admin/noise", nil, &out); code != http.StatusOK {
		ne.t.Fatalf("GET admin/noise: %d %s", code, p.Error)
	}
	return out
}

func (ne *noiseEnv) inQuarantine(id int64) *noise.Quarantined {
	for _, p := range ne.quarantine().Pages {
		if p.ID == id {
			return &p
		}
	}
	return nil
}

// listening posts a page every other receiver hears at t: B and C, or
// those named.
func (ne *noiseEnv) listening(t time.Time, n int, clients ...string) {
	ne.t.Helper()
	if len(clients) == 0 {
		clients = []string{"b", "c"}
	}
	text := fmt.Sprintf("@@EX00166%02d HSF1 SMOKE FROM ROOF @ 12 FICTION ST, MADEUPTON GRID 123456 UNITS T1 #STN1", n)
	for i, c := range clients {
		ne.mustPost(c, "0100001", text, t.Add(time.Duration(i)*200*time.Millisecond))
	}
}

// garbled posts a made-up garbled decode from A: no format, no alias.
func (ne *noiseEnv) garbled(capcode string, n int, t time.Time) int64 {
	ne.t.Helper()
	p := ne.mustPost("a", capcode, garbleText(n), t)
	if !ne.noisy(p.MessageID) {
		ne.t.Fatalf("page %d to %s isn't marked probably noise", p.MessageID, capcode)
	}
	return p.MessageID
}

func garbleText(n int) string { return fmt.Sprintf("QX7#ZK.. ZORBLE%d 4R!P", n) }

func (ne *noiseEnv) listed(id int64) bool {
	ne.t.Helper()
	return ne.getJSON(fmt.Sprintf("/api/v1/messages/%d", id), nil) == http.StatusOK
}

// note is one live event: its kind and its message's ID.
type note struct {
	event string
	id    int64
}

// notes opens a live-update connection and returns every event it gets.
func (e *env) notes() <-chan note {
	e.t.Helper()
	ctx, cancel := context.WithCancel(e.ctx)
	e.t.Cleanup(cancel)
	before := e.srv.Hub.Len()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.url+"/api/v1/stream", nil)
	req.AddCookie(e.as.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		e.t.Fatalf("stream: %v %v", err, resp)
	}
	out := make(chan note, 64)
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		event := "message"
		for sc.Scan() {
			line := sc.Text()
			if v, ok := strings.CutPrefix(line, "event: "); ok {
				event = v
			}
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				var m struct {
					ID int64 `json:"id"`
				}
				if json.Unmarshal([]byte(data), &m) == nil && m.ID != 0 {
					out <- note{event, m.ID}
				}
				event = "message"
			}
		}
	}()
	for e.srv.Hub.Len() <= before {
		time.Sleep(10 * time.Millisecond)
	}
	return out
}

func waitNote(ch <-chan note, want note) bool {
	end := time.After(5 * time.Second)
	for {
		select {
		case n := <-ch:
			if n == want {
				return true
			}
		case <-end:
			return false
		}
	}
}

func TestA166DiscardedPagesLeaveEveryView(t *testing.T) {
	ne := setupNoise(t)
	base := ne.time()
	hour := func(n int) time.Time { return base.Add(time.Duration(n) * time.Hour) }

	// Off by default: a marked page with B and C listening is kept.
	ne.listening(hour(0), 1)
	before := ne.garbled("0940001", 1, hour(0).Add(time.Minute))
	if n, _ := ne.run(hour(0).Add(30 * time.Minute)); n != 0 || !ne.listed(before) {
		t.Fatalf("discarding off: discarded %d, listed %v", n, ne.listed(before))
	}
	if q := ne.quarantine(); q.Discard || q.Since != nil || len(q.Pages) != 0 || q.HoldMinutes != 10 || q.KeepDays != 7 || q.MinListening != 2 {
		t.Fatalf("by default: %+v", q)
	}

	// Turned on at hour 1.
	ne.at(hour(1))
	if q := ne.setDiscard(true, false); !q.Discard || q.Since == nil || !q.Since.Equal(hour(1)) || q.Earlier {
		t.Fatalf("turned on: %+v", q)
	}
	// A user isn't let in.
	if code, _ := ne.user.call(http.MethodGet, "/api/v1/admin/noise", nil, nil); code != http.StatusForbidden {
		t.Errorf("user: GET admin/noise %d, want 403", code)
	}

	t2 := hour(2)
	ne.listening(t2, 2)
	gone := ne.garbled("0940002", 2, t2.Add(time.Minute))
	// Only B listening.
	t3 := hour(3)
	ne.listening(t3, 3, "b")
	few := ne.garbled("0940003", 3, t3.Add(time.Minute))
	// An integration matched it.
	t4 := hour(4)
	ne.allowLoopback()
	ne.createIntegration(ne.user, integrations.Request{Name: "Noise hook", Kind: integrations.Webhook, Capcodes: []string{"0940004"},
		Secrets: integrations.Secrets{URL: "http://127.0.0.1:9/hook"}})
	ne.listening(t4, 4)
	told := ne.garbled("0940004", 4, t4.Add(time.Minute))
	// In an album.
	t5 := hour(5)
	ne.listening(t5, 5)
	kept := ne.garbled("0940005", 5, t5.Add(time.Minute))
	var album server.Album
	name := "Noise album"
	if code, p := ne.user.call(http.MethodPost, "/api/v1/albums", server.AlbumInput{Name: &name}, &album); code >= 300 {
		t.Fatalf("album: %d %s", code, p.Error)
	}
	if code, p := ne.user.call(http.MethodPut, fmt.Sprintf("/api/v1/albums/%d/messages/%d", album.ID, kept), nil, nil); code >= 300 {
		t.Fatalf("add to album: %d %s", code, p.Error)
	}

	live := ne.notes()
	// (1) Not before 10 minutes after its sent time.
	if n, _ := ne.run(t2.Add(time.Minute + 10*time.Minute - time.Second)); n != 0 || !ne.listed(gone) {
		t.Fatalf("at 9:59: discarded %d, listed %v", n, ne.listed(gone))
	}
	if n, _ := ne.run(hour(6)); n != 1 {
		t.Fatalf("discarded %d, want 1", n)
	}
	if !waitNote(live, note{"remove", gone}) {
		t.Error("the live stream didn't drop the discarded page")
	}
	if ne.listed(gone) {
		t.Error("GET messages/{id}: still there")
	}
	for _, id := range []int64{before, few, told, kept} {
		if !ne.listed(id) {
			t.Errorf("page %d was discarded, want it kept", id)
		}
	}
	if ms := ne.list("capcode=0940002"); len(ms) != 0 {
		t.Errorf("capcode list: %d pages", len(ms))
	}
	if ms := ne.list("q=" + url.QueryEscape("ZORBLE2")); len(ms) != 0 {
		t.Errorf("search: %d pages", len(ms))
	}
	var cv server.CapcodeView
	if code := ne.getJSON("/api/v1/capcodes/0940002", &cv); code == http.StatusOK && cv.Messages != 0 {
		t.Errorf("capcode view: %d messages", cv.Messages)
	}
	for _, m := range ne.list("") {
		if m.ID == gone {
			t.Error("the message list has it")
		}
	}

	q := ne.inQuarantine(gone)
	if q == nil {
		t.Fatal("not in the quarantine")
	}
	if q.Text != garbleText(2) || q.ClientID != "a" || q.ClientName != "Client A" || q.Capcode != "0940002" ||
		!q.SentAt.Equal(t2.Add(time.Minute)) || len(q.Listening) != 2 || q.Listening[0].Name != "Client B" || q.Listening[1].Name != "Client C" ||
		!q.DiscardedAt.Equal(hour(6)) || !q.RemoveAfter.Equal(hour(6).Add(7*24*time.Hour)) {
		t.Errorf("quarantined: %+v", q)
	}
	if !strings.Contains(q.Why, "Heard only by Client A while Client B and Client C were listening") {
		t.Errorf("why: %q", q.Why)
	}
	// Each page is decided once: another pass discards nothing more.
	if n, _ := ne.run(hour(7)); n != 0 {
		t.Errorf("second pass discarded %d", n)
	}

	// Earlier pages asked for: the one badged before turning on goes too;
	// the others still have their reasons.
	ne.setDiscard(false, false)
	if q := ne.quarantine(); q.Discard {
		t.Fatalf("turned off: %+v", q)
	}
	ne.at(hour(8))
	if q := ne.setDiscard(true, true); !q.Discard || !q.Earlier {
		t.Fatalf("on with earlier: %+v", q)
	}
	if n, _ := ne.run(hour(9)); n != 1 || ne.listed(before) {
		t.Errorf("with earlier: discarded %d, the earlier page listed %v", n, ne.listed(before))
	}
	for _, id := range []int64{few, told, kept} {
		if !ne.listed(id) {
			t.Errorf("page %d was discarded, want it kept", id)
		}
	}
}

func TestA167RestorePutsItBackExactly(t *testing.T) {
	ne := setupNoise(t)
	base := ne.time()
	ne.setDiscard(true, false)
	t0 := base.Add(time.Hour)
	ne.listening(t0, 1)
	id := ne.garbled("0950001", 1, t0.Add(time.Minute))
	// As if it had a derived locality and an area (it has no address; the
	// restore must bring back whatever it had).
	for _, q := range []string{`INSERT INTO message_localities (message_id, locality) VALUES ($1, 'MADEUPTON')`,
		`INSERT INTO message_areas (message_id, layer, area) VALUES ($1, 'made-up-layer', 'Made-up area')`} {
		if _, err := ne.st.Pool.Exec(ne.ctx, q, id); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() string {
		var s string
		if err := ne.st.Pool.QueryRow(ne.ctx, `SELECT jsonb_build_array(
				(SELECT to_jsonb(m) FROM messages m WHERE m.id = $1),
				(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.client_id, r.received_at) FROM receptions r WHERE r.message_id = $1),
				(SELECT jsonb_agg(to_jsonb(l)) FROM message_localities l WHERE l.message_id = $1),
				(SELECT jsonb_agg(to_jsonb(a)) FROM message_areas a WHERE a.message_id = $1))::text`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	was := snapshot()
	if n, _ := ne.run(t0.Add(time.Hour)); n != 1 || ne.listed(id) {
		t.Fatalf("discarded %d, listed %v", n, ne.listed(id))
	}
	if ne.count(`SELECT count(*) FROM message_localities WHERE message_id = $1`, id)+ne.count(`SELECT count(*) FROM receptions WHERE message_id = $1`, id) != 0 {
		t.Error("its locality or copies stayed behind")
	}
	path := fmt.Sprintf("/api/v1/admin/noise/%d/restore", id)
	if code, _ := ne.user.call(http.MethodPost, path, nil, nil); code != http.StatusForbidden {
		t.Errorf("user restore: %d, want 403", code)
	}
	live := ne.notes()
	if code, p := ne.admin.call(http.MethodPost, path, nil, nil); code != http.StatusOK {
		t.Fatalf("restore: %d %s", code, p.Error)
	}
	if !waitNote(live, note{"update", id}) {
		t.Error("the live stream didn't show it again")
	}
	if now := snapshot(); now != was {
		t.Errorf("restored:\n%s\nwant\n%s", now, was)
	}
	if !ne.listed(id) || !ne.noisy(id) {
		t.Error("not listed again with its badge")
	}
	if ms := ne.list("q=" + url.QueryEscape("ZORBLE1")); len(ms) != 1 || ms[0].ID != id {
		t.Errorf("search: %+v", ms)
	}
	if ne.inQuarantine(id) != nil {
		t.Error("still in the quarantine")
	}
	if code, _ := ne.admin.call(http.MethodPost, path, nil, nil); code != http.StatusNotFound {
		t.Errorf("second restore: %d, want 404", code)
	}
	// Never discarded again, even with earlier pages asked for.
	ne.setDiscard(false, false)
	ne.setDiscard(true, true)
	if n, _ := ne.run(t0.Add(3 * time.Hour)); n != 0 || !ne.listed(id) {
		t.Errorf("restored page discarded again: %d", n)
	}
}

func TestA168SevenDaysRedactionAndCount(t *testing.T) {
	ne := setupNoise(t)
	base := ne.time()
	ne.setDiscard(true, false)
	t0, t1 := base.Add(time.Hour), base.Add(2*time.Hour)
	ne.listening(t0, 1)
	old := ne.garbled("0960001", 1, t0.Add(time.Minute))
	if n, _ := ne.run(t0.Add(time.Hour)); n != 1 {
		t.Fatalf("first: discarded %d", n)
	}
	ne.listening(t1, 2)
	newer := ne.garbled("0960002", 2, t1.Add(time.Minute))
	if n, _ := ne.run(t0.Add(25 * time.Hour)); n != 1 {
		t.Fatalf("second: discarded %d", n)
	}

	scrape, _ := ne.scrape()
	for _, want := range []string{`pagerarchive_noise_discarded_total{client="a"} 2`, `pagerarchive_noise_discarded_total{client="b"} 0`,
		`pagerarchive_noise_discarded_total{client="c"} 0`, `pagerarchive_noise_discard_enabled 1`} {
		if !strings.Contains(scrape, want) {
			t.Errorf("/metrics has no %s", want)
		}
	}

	// P1: as if the quarantined page held a phone number the rules now
	// remove (stored before the rule), in its list text and its row.
	phone := "0412 345 678"
	if _, err := ne.st.Pool.Exec(ne.ctx, `UPDATE discarded_pages SET text = $2, page = jsonb_set(page, '{text}', to_jsonb($2::text)) WHERE message_id = $1`,
		newer, "QX7#ZK.. CALL "+phone+" 4R!P"); err != nil {
		t.Fatal(err)
	}
	if _, err := ne.job.RunOnce(ne.ctx, ne.now); err != nil {
		t.Fatal(err)
	}
	if hits := ne.rowsContaining(phone); len(hits) != 0 {
		t.Errorf("still stored after retroactive redaction: %v", hits)
	}
	if q := ne.inQuarantine(newer); q == nil || !strings.Contains(q.Text, "REDACTED") {
		t.Errorf("quarantined text: %+v", q)
	}

	// Seven days and a minute after the first was discarded, it's removed
	// for good; the second, discarded a day later, stays.
	if _, n := ne.run(t0.Add(time.Hour + 7*24*time.Hour + time.Minute)); n != 1 {
		t.Errorf("removed %d, want 1", n)
	}
	if ne.inQuarantine(old) != nil || ne.inQuarantine(newer) == nil {
		t.Errorf("after 7 days: old there %v, newer there %v", ne.inQuarantine(old) != nil, ne.inQuarantine(newer) != nil)
	}
	if ne.count(`SELECT count(*) FROM discarded_pages WHERE message_id = $1`, old) != 0 {
		t.Error("removed page still stored")
	}
	if code, _ := ne.admin.call(http.MethodPost, fmt.Sprintf("/api/v1/admin/noise/%d/restore", old), nil, nil); code != http.StatusNotFound {
		t.Errorf("restore after removal: %d, want 404", code)
	}
	// The redacted page restores redacted.
	if code, p := ne.admin.call(http.MethodPost, fmt.Sprintf("/api/v1/admin/noise/%d/restore", newer), nil, nil); code != http.StatusOK {
		t.Fatalf("restore: %d %s", code, p.Error)
	}
	if text, _ := ne.messageText(newer); !strings.Contains(text, "REDACTED") || strings.Contains(text, phone) {
		t.Errorf("restored text %q", text)
	}
	if hits := ne.rowsContaining(phone); len(hits) != 0 {
		t.Errorf("stored after restore: %v", hits)
	}
}
