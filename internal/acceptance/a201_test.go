package acceptance

import (
	"fmt"
	"net/http"
	neturl "net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/catalog"
	"github.com/RIKIKU/PagerArchive/internal/features"
	"github.com/RIKIKU/PagerArchive/internal/notify"
	"github.com/RIKIKU/PagerArchive/internal/notify/pushtest"
	"github.com/RIKIKU/PagerArchive/internal/server"
)

// Notifications (R93-R93i, A201-A214, ADR 0069), against a push service that
// checks each request and decrypts it as a browser would.

// access sets who can see notifications, as an admin does on the Features
// page (R93h, R94).
func (e *env) access(who features.Access) {
	e.t.Helper()
	e.done(e.admin, http.MethodPut, "/api/v1/admin/features/"+features.Notifications, server.FeatureChange{Access: who})
}

// pushes starts the push service; every request in the test has to be right.
// Notifications are opened to everyone, which they aren't to begin with
// (A213).
func (e *env) pushes() *pushtest.Server {
	e.t.Helper()
	e.clocked()
	e.access(features.Everyone)
	s := pushtest.New()
	e.notif.TLS = s.TLS()
	e.t.Cleanup(func() {
		s.Close()
		for _, p := range s.Problems() {
			e.t.Errorf("the push service refused a request: %s", p)
		}
	})
	return s
}

func (e *env) notifications(m *member) notify.List {
	e.t.Helper()
	var l notify.List
	if code, p := m.call(http.MethodGet, "/api/v1/notifications", nil, &l); code != http.StatusOK {
		e.t.Fatalf("notifications: %d %s", code, p.Error)
	}
	return l
}

// register turns on browser b for m's session.
func (e *env) register(m *member, b *pushtest.Browser) (int, server.Problem) {
	e.t.Helper()
	return m.call(http.MethodPut, "/api/v1/notifications/device", map[string]any{"public_key": e.notifications(m).PublicKey, "subscription": b.JSON()}, nil)
}

// turnOn turns on a new browser for m's session.
func (e *env) turnOn(m *member, s *pushtest.Server) *pushtest.Browser {
	e.t.Helper()
	b := s.Subscribe(e.notifications(m).PublicKey)
	if code, p := e.register(m, b); code != http.StatusNoContent {
		e.t.Fatalf("turn on: %d %s", code, p.Error)
	}
	return b
}

func (e *env) notifyOf(m *member, add notify.Add) int64 {
	e.t.Helper()
	var out server.NotificationEntry
	if code, p := m.call(http.MethodPost, "/api/v1/notifications/entries", add, &out); code != http.StatusCreated {
		e.t.Fatalf("add %+v: %d %s", add, code, p.Error)
	}
	return out.ID
}

func (e *env) notifyOfAlias(m *member, name string) int64 {
	e.t.Helper()
	id := e.aliasID(name)
	return e.notifyOf(m, notify.Add{AliasID: &id})
}

// done makes a request that has to work.
func (e *env) done(m *member, method, path string, body any) {
	e.t.Helper()
	if code, p := m.call(method, path, body, nil); code >= 300 {
		e.t.Fatalf("%s %s: %d %s", method, path, code, p.Error)
	}
}

// after moves the clock on and sends what's due.
func (e *env) after(d time.Duration) {
	e.advance(d)
	e.notif.Drain(e.ctx)
}

// again is m signed in on another browser.
func (e *env) again(m *member) *member {
	e.t.Helper()
	n, err := e.signIn(m.claims)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

// heard is a page heard now.
func (e *env) heard(capcode, text string) int64 {
	e.t.Helper()
	return e.mustPost("a", capcode, text, e.clock().Truncate(time.Second)).MessageID
}

func (e *env) wantTitles(what string, b *pushtest.Browser, want ...string) {
	e.t.Helper()
	got := []string{}
	for _, m := range b.Got() {
		got = append(got, m.Title)
	}
	if !slices.Equal(got, append([]string{}, want...)) {
		e.t.Errorf("%s: got %q, want %q", what, got, want)
	}
}

// firePage is an Emergency page for a job.
func firePage(job string) string {
	return "@@" + job + " HSF1 SMOKE FROM ROOF @ 12 FICTION ST, MADEUPTON GRID 123456 UNITS T1 T2 #STN1"
}

const notificationEntries = "/api/v1/notifications/entries"

// A201. The list and the device.
func TestA201NotificationListAndDevice(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	if _, err := e.cat.CreateAlias(e.ctx, catalog.AliasInput{Pattern: "0200%", Name: "Example block"}, catalog.By{Source: catalog.SourceAdmin}); err != nil {
		t.Fatal(err)
	}

	// Everything is off until it's turned on.
	l := e.notifications(e.user)
	if !l.Enabled || l.PublicKey == "" || l.Device.On || l.LargeEvents || len(l.Entries) != 0 || l.DelayMinutes != 1 {
		t.Fatalf("a new person's page: %+v", l)
	}
	e.heard("0100001", firePage("EX0000001"))
	e.after(2 * time.Minute)
	if s.Requests() != 0 {
		t.Fatal("something was sent with nothing turned on")
	}

	// Finding: by capcode (with or without its zeros), name and agency;
	// never a range; a capcode a range covers, on its own; one with no alias.
	find := func(q string) notify.SearchResult {
		t.Helper()
		var out notify.SearchResult
		if code, p := e.user.call(http.MethodGet, "/api/v1/notifications/search?q="+neturl.QueryEscape(q), nil, &out); code != http.StatusOK {
			t.Fatalf("search %q: %d %s", q, code, p.Error)
		}
		return out
	}
	for q, want := range map[string][]string{
		"0100002": {"Station 2"}, "100002": {"Station 2"}, "station 3": {"Station 3"},
		"example fire": {"Station 1", "Station 2", "Station 3", "Station 4"},
		"block":        {}, "0200%": {}, "0200305": {"0200305"}, "0999999": {}, "": {}, "nothing": {},
	} {
		got := []string{}
		for _, f := range find(q).Results {
			got = append(got, f.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("finding %q: %q, want %q", q, got, want)
		}
	}
	if r := find("0200305"); r.NoAlias != "" || len(r.Results) != 1 || r.Results[0].Range != "Example block" || r.Results[0].AliasID != nil {
		t.Errorf("a capcode in a range: %+v", r)
	}
	if r := find("0999999"); r.NoAlias != "0999999" {
		t.Errorf("a capcode with no alias: %+v", r)
	}
	// About how many a day: one job last week, however many pages it had.
	e.heard("0100001", "@@EX0000001 HSF1 SECOND PAGE @ 12 FICTION ST, MADEUPTON #STN1")
	e.heard("0100001", "Hb"+firePage("EX0000009")[2:])
	if r := find("station 1"); r.Total != 1 || r.Results[0].PerDay != 1.0/7 {
		t.Errorf("last week's jobs: %+v, want 1 in 7 days", r)
	}

	// Adding: several, each once; a range or an unknown capcode is refused.
	one := e.notifyOfAlias(e.user, "Station 1")
	if again := e.notifyOf(e.user, notify.Add{Capcode: "100001"}); again != one {
		t.Errorf("adding its capcode made a second entry %d beside %d", again, one)
	}
	inRange := e.notifyOf(e.user, notify.Add{Capcode: "0200305"})
	block := e.aliasID("Example block")
	for what, add := range map[string]notify.Add{"a range": {AliasID: &block}, "no alias": {Capcode: "0999999"}, "a pattern": {Capcode: "0200%"}, "nothing": {}} {
		if code, _ := e.user.call(http.MethodPost, notificationEntries, add, nil); code != http.StatusUnprocessableEntity {
			t.Errorf("adding %s: %d, want 422", what, code)
		}
	}
	if r := find("station 1"); r.Results[0].EntryID == nil || *r.Results[0].EntryID != one {
		t.Errorf("finding what's on the list doesn't say so: %+v", r)
	}

	// The list is the account's: another of their browsers has it, and its
	// own device switch.
	phone := e.turnOn(e.user, s)
	if l := e.notifications(e.again(e.user)); len(l.Entries) != 2 || l.Device.On || l.Entries[1].Range != "Example block" {
		t.Errorf("their other browser: %+v", l)
	}
	if l := e.notifications(e.user); !l.Device.On || l.Device.Endpoint == "" || strings.Contains(l.Device.Endpoint, "push") {
		t.Errorf("this device: %+v", l.Device)
	}
	if l := e.notifications(e.admin); len(l.Entries) != 0 {
		t.Errorf("someone else's list: %+v", l)
	}
	entry := fmt.Sprintf("%s/%d", notificationEntries, one)
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		if code, _ := e.admin.call(method, entry, map[string]bool{"paused": true}, nil); code != http.StatusNotFound {
			t.Errorf("%s someone else's entry: %d, want 404", method, code)
		}
	}

	// Pausing, removing, and turning the device off each stop it.
	e.done(e.user, http.MethodPatch, entry, map[string]bool{"paused": true})
	e.heard("0100001", firePage("EX0000002"))
	e.after(2 * time.Minute)
	e.wantTitles("paused", phone)
	e.done(e.user, http.MethodPatch, entry, map[string]bool{"paused": false})
	e.heard("0100001", firePage("EX0000003"))
	e.heard("0200305", firePage("EX0000004"))
	e.after(2 * time.Minute)
	if len(phone.Got()) != 2 {
		t.Errorf("an alias, and a capcode in a range: %d, want 2", len(phone.Got()))
	}
	e.done(e.user, http.MethodDelete, fmt.Sprintf("%s/%d", notificationEntries, inRange), nil)
	e.heard("0200305", firePage("EX0000005"))
	e.after(2 * time.Minute)
	e.done(e.user, http.MethodDelete, "/api/v1/notifications/device", nil)
	e.heard("0100001", firePage("EX0000006"))
	e.after(2 * time.Minute)
	if len(phone.Got()) != 2 {
		t.Errorf("removed, then turned off: %d, want still 2", len(phone.Got()))
	}
	if l := e.notifications(e.user); l.Device.On || len(l.Entries) != 1 {
		t.Errorf("after turning it off: %+v", l)
	}
}

// A202. What's sent: Emergency only, once for a job, and never more than the
// alias, type, suburb and time.
func TestA202NotificationSays(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	laptop := e.turnOn(e.again(e.user), s)
	e.notifyOfAlias(e.user, "Station 1")
	e.notifyOfAlias(e.user, "Station 2")

	// Not Emergency, or not on the list.
	e.heard("0100001", "Hb"+firePage("EX0000020")[2:])
	e.heard("0100001", "QD"+firePage("EX0000021")[2:])
	e.heard("0100003", firePage("EX0000022"))
	e.after(2 * time.Minute)
	e.wantTitles("nothing to say", phone)

	at := e.clock().Truncate(time.Second)
	e.heard("0100002", firePage("EX0000001"))
	e.heard("0100001", "@@EX0000001 GRS3 GRASS FIRE @ SAMPLE RD, MADEUPTON #STN1")
	e.heard("0100002", "@@EX0000001 MED1 ANOTHER THING ENTIRELY @ 12 FICTION ST, MADEUPTON #STN2")
	e.after(2 * time.Minute)
	e.heard("0100001", "@@EX0000001 HSF1 LATER WORDS ABOUT IT @ 12 FICTION ST, MADEUPTON #STN1")
	e.after(2 * time.Minute)
	e.wantTitles("phone", phone, "Station 2") // the first alias paged
	e.wantTitles("laptop", laptop, "Station 2")
	if t.Failed() {
		t.FailNow()
	}
	m := phone.Got()[0]
	if want := "House fire, MADEUPTON. Paged " + at.UTC().Format("15:04") + "."; m.Body != want || m.URL != "/jobs/EX0000001" {
		t.Errorf("it says %q, opening %q; want %q", m.Body, m.URL, want)
	}
	envelope := fmt.Sprint(m.Header, m.Claims)
	e.noPageText("a notification", m.Raw+envelope)
	for _, no := range []string{"FICTION", "100002", "HSF1", "123456", "UNITS", "SMOKE"} {
		if strings.Contains(m.Raw, no) {
			t.Errorf("it holds %q: %s", no, m.Raw)
		}
	}
	// The push service sees the site and that it's encrypted, nothing else.
	for _, no := range []string{"Station", "MADEUPTON", "EX0000001", "House", e.user.email} {
		if strings.Contains(envelope, no) {
			t.Errorf("the push service can read %q: %s", no, envelope)
		}
	}
	// Pages with no job number are each their own.
	e.heard("0100001", "@@GRASS FIRE ONE #STN1")
	e.heard("0100002", "@@HEDGE ALIGHT BY THE GATE #STN2")
	e.after(2 * time.Minute)
	got := phone.Got()
	if len(got) != 3 || got[0].Title != "Station 2" {
		t.Fatalf("pages with no job: got %d notifications, want 3", len(got))
	}
	// Those due together are sent together, in no order.
	two := got[1:]
	slices.SortFunc(two, func(a, b pushtest.Message) int { return strings.Compare(a.Title, b.Title) })
	if two[0].Title != "Station 1" || two[1].Title != "Station 2" {
		t.Errorf("pages with no job: got %q and %q", two[0].Title, two[1].Title)
	}
	if b := two[0]; !strings.HasPrefix(b.URL, "/messages/") || !strings.HasPrefix(b.Body, "Paged ") || b.Size != m.Size {
		t.Errorf("a page with no job: %+v", b)
	}

	// P1: the log holds results only.
	logs := e.logs.String()
	for _, no := range append(append(phone.Keys(), laptop.Keys()...), phone.Endpoint(), laptop.Endpoint(), "/push/", "MADEUPTON", "Station 2") {
		if strings.Contains(logs, no) {
			t.Errorf("the log holds %q", no)
		}
	}
	if !strings.Contains(logs, `"result":"sent"`) {
		t.Error("the log has no results")
	}
	// Nor does the database hold a push address or key in the clear.
	var stored string
	if err := e.st.Pool.QueryRow(e.ctx, `SELECT string_agg(encode(subscription, 'escape') || encode(endpoint_hash, 'escape'), '') FROM notification_devices`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "/push/") || strings.Contains(stored, "p256dh") {
		t.Error("a device's push address is stored in the clear")
	}
}

// A203. On purpose late.
func TestA203NotificationDelay(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	e.notifyOfAlias(e.user, "Station 1")
	want := func(what string, n int) {
		t.Helper()
		if got := len(phone.Got()); got != n {
			t.Errorf("%s: %d sent, want %d", what, got, n)
		}
	}
	e.heard("0100001", firePage("EX0000001"))
	e.after(55 * time.Second)
	want("after 55 seconds", 0)
	e.after(6 * time.Second)
	want("after a minute", 1)

	// A receiver's clock, behind or ahead, can't shorten it.
	e.mustPost("a", "0100001", firePage("EX0000002"), e.clock().Add(-4*time.Minute))
	e.mustPost("b", "0100001", firePage("EX0000003"), e.clock().Add(30*time.Second))
	e.after(50 * time.Second)
	want("with the receivers' clocks out", 1)
	e.after(11 * time.Second)
	want("a minute after they arrived", 3)

	// The admin's setting: 1 to 60, for pages from now on.
	set := func(m *member, n any) int {
		code, _ := m.call(http.MethodPut, "/api/v1/admin/notifications", map[string]any{"delay_minutes": n}, nil)
		return code
	}
	for _, n := range []any{0, -1, 61, 1.5, "1"} {
		if code := set(e.admin, n); code != http.StatusUnprocessableEntity && code != http.StatusBadRequest {
			t.Errorf("a delay of %v: %d", n, code)
		}
	}
	if code := set(e.user, 5); code != http.StatusForbidden {
		t.Errorf("a user changing the delay: %d, want 403", code)
	}
	if code := set(e.admin, 10); code != http.StatusOK || e.notifications(e.user).DelayMinutes != 10 {
		t.Fatalf("a delay of 10: %d", code)
	}
	e.heard("0100001", firePage("EX0000004"))
	e.after(9*time.Minute + 50*time.Second)
	want("before 10 minutes", 3)
	e.after(11 * time.Second)
	want("after 10 minutes", 4)
	// Even written into the database, it's never 0.
	if _, err := e.st.Pool.Exec(e.ctx, `UPDATE settings SET value = '0' WHERE key = 'notification_delay_minutes'`); err != nil {
		t.Fatal(err)
	}
	if d := e.notifications(e.user).DelayMinutes; d != 1 {
		t.Errorf("a stored delay of 0 reads as %d", d)
	}
}

// A204. Large events: once, as it opens.
func TestA204NotificationLargeEvent(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	e.done(e.user, http.MethodPut, "/api/v1/notifications/large-events", map[string]bool{"on": true})
	at := e.clock().Truncate(time.Second)
	e.heard("0100001", strings.Replace(dgPage("EX0000101", "DG0801", "STN1"), "SAMPLE RD", "12 FICTION ST", 1))
	e.after(55 * time.Second)
	e.wantTitles("before a minute", phone)
	e.after(6 * time.Second)
	if len(phone.Got()) != 1 {
		t.Fatalf("got %+v, want one", phone.Got())
	}
	ev := e.largeEvents(e.user)[0]
	m := phone.Got()[0]
	if m.Body != "1 job so far. Started "+at.UTC().Format("15:04")+"." || m.URL != fmt.Sprintf("/large-events/%d", ev.ID) {
		t.Errorf("it says %+v", m)
	}
	if len(ev.Areas) == 0 || !strings.HasPrefix(m.Title, "Large event: ") || !strings.HasSuffix(m.Title, ev.Areas[0].Name) {
		t.Errorf("its title is %q, its areas %+v", m.Title, ev.Areas)
	}
	e.noPageText("a large event's notification", m.Raw)
	for _, no := range []string{"DG0801", "0100001", "FICTION", "Station"} {
		if strings.Contains(m.Raw, no) {
			t.Errorf("it holds %q", no)
		}
	}
	// It grows: never again.
	e.heard("0100002", dgPage("EX0000102", "DG0802", "STN2"))
	e.heard("0100003", dgPage("EX0000103", "DG0803", "STN3"))
	e.after(3 * time.Minute)
	if n := len(phone.Got()); n != 1 {
		t.Errorf("a growing event: %d notifications", n)
	}
	// Turned off meanwhile, it isn't sent.
	e.advance(24 * time.Hour)
	e.heard("0100001", dgPage("EX0000104", "DG0804", "STN1"))
	if n := len(e.largeEvents(e.user)); n != 2 {
		t.Fatalf("%d events, want a second", n)
	}
	e.done(e.user, http.MethodPut, "/api/v1/notifications/large-events", map[string]bool{"on": false})
	e.after(2 * time.Minute)
	if n := len(phone.Got()); n != 1 {
		t.Errorf("turned off during the delay: %d notifications", n)
	}
}
