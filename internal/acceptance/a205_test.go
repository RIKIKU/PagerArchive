package acceptance

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	neturl "net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/accounts"
	"github.com/RIKIKU/PagerArchive/internal/catalog"
	"github.com/RIKIKU/PagerArchive/internal/integrations"
	"github.com/RIKIKU/PagerArchive/internal/notify"
	"github.com/RIKIKU/PagerArchive/internal/notify/pushtest"
	"github.com/RIKIKU/PagerArchive/internal/server"
)

// restartNotifications is the API stopping and starting: a new service on
// the same database.
func (e *env) restartNotifications() {
	e.t.Helper()
	old := e.notif
	e.notif = &notify.Service{Store: old.Store, Network: old.Network, Agencies: old.Agencies, Box: old.Box, Guard: old.Guard, AppURL: old.AppURL,
		Location: old.Location, Log: old.Log, Now: old.Now, AnyPort: true, TLS: old.TLS, EventAreas: old.EventAreas, Features: old.Features}
	if err := e.notif.Start(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	e.srv.Notifications = e.notif
}

func unavailable(w http.ResponseWriter) bool {
	w.WriteHeader(http.StatusServiceUnavailable)
	return true
}

// A205. Nothing lost or sent twice over a restart, and nothing for old pages.
func TestA205NotificationRestartAndOldPages(t *testing.T) {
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
	e.advance(30 * time.Second)
	e.restartNotifications()
	e.after(31 * time.Second)
	want("restarted during the delay", 1)
	if !e.notifications(e.user).Device.On {
		t.Error("a restart turned the device off")
	}
	e.restartNotifications()
	e.after(time.Minute)
	want("restarted after it was sent", 1)

	// The server stopped as one was being sent: it may have been, so it's
	// not sent again.
	e.heard("0100001", firePage("EX0000002"))
	s.Answer(unavailable)
	e.after(time.Minute + time.Second)
	if tag, err := e.st.Pool.Exec(e.ctx, `UPDATE notification_sends SET status = 'sending'`); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("%d deliveries waiting (%v), want 1", tag.RowsAffected(), err)
	}
	s.Answer(nil)
	e.restartNotifications()
	e.after(5 * time.Minute)
	want("stopped while sending", 1)

	// A push service that's down for a while: tried again, and sent once.
	e.heard("0100001", firePage("EX0000003"))
	s.Answer(unavailable)
	e.after(time.Minute + time.Second)
	e.after(10 * time.Second)
	want("while it's down", 1)
	s.Answer(nil)
	e.after(time.Minute)
	e.after(time.Minute)
	want("back up", 2)

	// The API down until past 15 minutes: not sent at all.
	e.heard("0100001", firePage("EX0000004"))
	e.after(17 * time.Minute)
	want("16 minutes after it was due", 2)
	// Pages older than 5 minutes when they arrive: a client's catch-up. With
	// large events on, an old page that opens one too.
	e.done(e.user, http.MethodPut, "/api/v1/notifications/large-events", map[string]bool{"on": true})
	e.mustPost("a", "0100001", firePage("EX0000005"), e.clock().Add(-6*time.Minute))
	e.mustPost("a", "0100001", dgPage("EX0000006", "DG0801", "STN1"), e.clock().Add(-3*time.Hour))
	if len(e.largeEvents(e.user)) != 1 {
		t.Fatal("the old page opened no event")
	}
	e.after(2 * time.Minute)
	want("old pages", 2)
	// A copy from another receiver isn't another page.
	at := e.clock().Truncate(time.Second)
	e.mustPost("a", "0100001", firePage("EX0000007"), at)
	e.mustPost("b", "0100001", firePage("EX0000007"), at.Add(time.Second))
	e.after(2 * time.Minute)
	want("two receivers", 3)

	// The worker itself, with nothing else to call it.
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { e.notif.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	e.heard("0100001", firePage("EX0000008"))
	time.Sleep(300 * time.Millisecond)
	want("the worker, before it's due", 3)
	e.advance(time.Minute)
	e.notif.Wake()
	if !eventually(5*time.Second, func() bool { return len(phone.Got()) == 4 }) {
		t.Errorf("the worker sent %d, want 4", len(phone.Got()))
	}
}

// A206. Only people who can sign in, on the browsers they're signed in on.
func TestA206NotificationAccess(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	newcomer := func(name string) (*member, *pushtest.Browser) {
		t.Helper()
		m := e.newMember(name+"@example.com", accounts.RoleUser, e.admin)
		e.notifyOfAlias(m, "Station 1")
		return m, e.turnOn(m, s)
	}
	job := 100
	fire := func() { t.Helper(); job++; e.heard("0100001", firePage(fmt.Sprintf("EX0000%d", job))) }
	want := func(what string, b *pushtest.Browser, n int) {
		t.Helper()
		if got := len(b.Got()); got != n {
			t.Errorf("%s: %d sent, want %d", what, got, n)
		}
	}

	signedOut, outPhone := newcomer("signed-out")
	deactivated, offPhone := newcomer("deactivated")
	deleted, deletedPhone := newcomer("deleted")
	expired, oldPhone := newcomer("expired")
	barred, barredPhone := newcomer("barred")
	staying, stayPhone := newcomer("staying")
	fire()
	// All of it between the page and its notification.
	e.done(signedOut, http.MethodPost, "/auth/logout", nil)
	e.done(e.admin, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/deactivate", deactivated.id), server.DeactivateRequest{})
	e.done(deleted, http.MethodDelete, "/api/v1/me", nil)
	if _, err := e.st.Pool.Exec(e.ctx, `UPDATE sessions SET expires_at = now() - interval '1 minute' WHERE user_id = $1`, expired.id); err != nil {
		t.Fatal(err)
	}
	// Their session would go too; the account alone is enough.
	if _, err := e.st.Pool.Exec(e.ctx, `UPDATE users SET status = 'deactivated', deactivated_at = now() WHERE id = $1`, barred.id); err != nil {
		t.Fatal(err)
	}
	e.after(2 * time.Minute)
	fire()
	e.after(2 * time.Minute)
	want("signed out", outPhone, 0)
	want("deactivated", offPhone, 0)
	want("deleted", deletedPhone, 0)
	want("expired", oldPhone, 0)
	want("account not active", barredPhone, 0)
	want("still signed in", stayPhone, 2)
	var left int
	if err := e.st.Pool.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM notification_entries WHERE user_id = $1) + (SELECT count(*) FROM notifications WHERE user_id = $1)`, deleted.id).Scan(&left); err != nil || left != 0 {
		t.Errorf("a deleted account left %d rows (%v)", left, err)
	}

	// Someone else turns on the same browser: the first person's stop there.
	next, _ := newcomer("next")
	if code, p := e.register(next, stayPhone); code != http.StatusNoContent {
		t.Fatalf("the next person: %d %s", code, p.Error)
	}
	if e.notifications(staying).Device.On {
		t.Error("one browser is on for two people")
	}

	// A browser the push service no longer has is turned off.
	gone, phone := newcomer("gone")
	phone.Expire()
	fire()
	e.after(2 * time.Minute)
	if e.notifications(gone).Device.On {
		t.Error("a gone browser is still on")
	}
	e.done(next, http.MethodDelete, "/api/v1/notifications/device", nil)
	before := s.Requests()
	fire()
	e.after(2 * time.Minute)
	if n := s.Requests() - before; n != 0 {
		t.Errorf("%d more requests for a gone browser", n)
	}

	// The server's secrets key. With another altogether, devices are off,
	// and on again with the right one back; a rotation keeps them on.
	rotated, phone := newcomer("rotated")
	key := func() string { return base64.StdEncoding.EncodeToString([]byte(randomKey())) }
	use := func(key, old string) {
		t.Helper()
		box, err := integrations.NewBox(key, old)
		if err != nil {
			t.Fatal(err)
		}
		e.notif.Box = box
		e.restartNotifications()
	}
	original, second, third := e.notif.Box, key(), key()
	use(second, "")
	if l := e.notifications(rotated); !l.Enabled || l.Device.On {
		t.Errorf("with another secrets key: %+v", l)
	}
	fire()
	e.after(2 * time.Minute)
	want("with another secrets key", phone, 0)
	e.notif.Box = original
	e.restartNotifications()
	if !e.notifications(rotated).Device.On {
		t.Error("the right secrets key is back, and the device is still off")
	}
	use(second, "")
	onSecond := e.again(rotated)
	tablet := e.turnOn(onSecond, s)
	use(third, second)
	use(third, "")
	if !e.notifications(onSecond).Device.On {
		t.Error("rotating the secrets key turned a device off")
	}
	fire()
	e.after(2 * time.Minute)
	want("after rotating the secrets key", tablet, 1)
}

// A206: signing in again in a browser that's on keeps it on for the same
// person, and turns it off for anybody else.
func TestA206NotificationSignInAgain(t *testing.T) {
	e, ak := combinedSetup(t)
	s := e.pushes()
	signIn := func(m, as *member) *member {
		t.Helper()
		resp := e.get("/auth/login?checked=1")
		st, login := readLoginCookie(t, resp.Cookies())
		ak.mu.Lock()
		ak.sub, ak.sid, ak.nonce = as.claims.Subject, "made-up-sid", st.Nonce
		ak.mu.Unlock()
		resp = e.get("/auth/callback?code=made-up&state="+neturl.QueryEscape(st.State), login, m.cookie)
		c := cookieNamed(resp.Cookies(), "pa_session")
		if c == nil {
			t.Fatalf("no session: %d %s", resp.StatusCode, resp.Header.Get("Location"))
		}
		return &member{e: e, id: as.id, email: as.email, claims: as.claims, cookie: c}
	}
	e.turnOn(e.user, s)
	same := signIn(e.user, e.user)
	if !e.notifications(same).Device.On {
		t.Error("the same person signing in again turned the browser off")
	}
	other := signIn(same, e.admin)
	if e.notifications(other).Device.On || e.notifications(same).Device.On {
		t.Error("somebody else signed in, and the browser is still on")
	}
}

// A207. Aliases that change under a list.
func TestA207NotificationAliasChanges(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	by := catalog.By{Source: catalog.SourceAdmin}
	add := func(pattern, name string) int64 {
		t.Helper()
		id, err := e.cat.CreateAlias(e.ctx, catalog.AliasInput{Pattern: pattern, Name: name}, by)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	edit := func(id int64, pattern, name string) {
		t.Helper()
		if err := e.cat.EditAlias(e.ctx, id, catalog.AliasInput{Pattern: pattern, Name: name}, by); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(id int64) {
		t.Helper()
		if _, err := e.cat.RemoveAlias(e.ctx, id, by); err != nil {
			t.Fatal(err)
		}
	}
	want := func(what string, entries, removed []string) {
		t.Helper()
		l := e.notifications(e.user)
		got := []string{}
		for _, n := range l.Entries {
			got = append(got, n.Name)
		}
		if !slices.Equal(got, entries) {
			t.Errorf("%s: the list has %q, want %q", what, got, entries)
		}
		if !slices.Equal(l.Removed, removed) {
			t.Errorf("%s: it says %q went, want %q", what, l.Removed, removed)
		}
	}
	block := add("0200%", "Example block")
	e.notifyOfAlias(e.user, "Station 1")
	e.notifyOfAlias(e.user, "Station 2")
	e.notifyOf(e.user, notify.Add{Capcode: "0200305"})

	edit(e.aliasID("Station 1"), "0100001", "Quillabrine")
	want("renamed", []string{"Quillabrine", "Station 2", "0200305"}, []string{})
	e.heard("0100001", "@@GRASS FIRE ONE #STN1")
	e.after(2 * time.Minute)
	e.wantTitles("renamed", phone, "Quillabrine")

	e.heard("0100001", "@@GRASS FIRE THREE #STN1")
	entry := fmt.Sprintf("%s/%d", notificationEntries, e.notifications(e.user).Entries[0].ID)
	e.done(e.user, http.MethodPatch, entry, map[string]bool{"paused": true})
	e.after(2 * time.Minute)
	e.wantTitles("paused during the delay", phone, "Quillabrine")
	e.done(e.user, http.MethodPatch, entry, map[string]bool{"paused": false})

	e.heard("0100002", "@@GRASS FIRE TWO #STN2")
	remove(e.aliasID("Station 2"))
	e.after(2 * time.Minute)
	want("deleted", []string{"Quillabrine", "0200305"}, []string{"Station 2"})
	e.wantTitles("deleted during the delay", phone, "Quillabrine")
	e.done(e.user, http.MethodDelete, "/api/v1/notifications/removed", nil)
	want("told", []string{"Quillabrine", "0200305"}, []string{})

	// The capcode gets an alias of its own: its entry becomes that alias's.
	marrowind := add("0200305", "Marrowind")
	want("a capcode given an alias", []string{"Quillabrine", "Marrowind"}, []string{})
	// An alias made into a range: nobody is moved to the whole range.
	edit(marrowind, "02003%", "Marrowind")
	want("an alias made a range", []string{"Quillabrine", "0200305"}, []string{})
	remove(marrowind)
	want("one range deleted, another still covering it", []string{"Quillabrine", "0200305"}, []string{})
	remove(block)
	want("no alias left for it", []string{"Quillabrine"}, []string{"0200305"})
}

// A208. What the server connects to, how much one person can turn on, and
// that a push service can't hold up receiving.
func TestA208NotificationLimits(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	put := func(m *member, endpoint string) int {
		t.Helper()
		l := e.notifications(m)
		b := s.Subscribe(l.PublicKey).JSON()
		b["endpoint"] = endpoint
		code, _ := m.call(http.MethodPut, "/api/v1/notifications/device", map[string]any{"public_key": l.PublicKey, "subscription": b}, nil)
		return code
	}
	allow := e.notif.Guard.Allow
	e.notif.Guard.Allow = nil // as in production
	for _, u := range []string{"https://127.0.0.1/x", "https://10.1.2.3/x", "https://[::1]/x", "https://169.254.1.1/x",
		"http://192.0.2.1/x", "https://u:p@192.0.2.1/x", "ftp://192.0.2.1/"} {
		if code := put(e.user, u); code != http.StatusUnprocessableEntity {
			t.Errorf("a push address of %s: %d, want 422", u, code)
		}
	}
	// Checked again as it's sent, whatever was stored.
	e.notif.Guard.Allow = allow
	phone := e.turnOn(e.user, s)
	e.notifyOfAlias(e.user, "Station 1")
	e.notif.Guard.Allow = nil
	e.heard("0100001", firePage("EX0000001"))
	e.after(2 * time.Minute)
	if n := s.Requests(); n != 0 {
		t.Errorf("%d requests to an address that isn't public", n)
	}
	e.after(20 * time.Minute)
	e.notif.Guard.Allow = allow

	// A redirect isn't followed, and isn't tried again.
	s.Answer(func(w http.ResponseWriter) bool {
		w.Header().Set("Location", s.URL+"/other")
		w.WriteHeader(http.StatusFound)
		return true
	})
	e.heard("0100001", firePage("EX0000002"))
	e.after(2 * time.Minute)
	e.after(2 * time.Minute)
	if n := s.Requests(); n != 1 {
		t.Errorf("a redirect made %d requests, want 1", n)
	}
	s.Answer(nil)

	// One person has 10 devices at most: the oldest goes.
	var second *member
	for i := range 10 {
		m := e.again(e.user)
		if i == 0 {
			second = m
		}
		e.turnOn(m, s)
	}
	if e.notifications(e.user).Device.On || !e.notifications(second).Device.On {
		t.Error("an eleventh device didn't turn only the oldest off")
	}
	// And 20 turn-ons an hour; another person has their own 20.
	last := 0
	for range 12 {
		last, _ = e.register(e.user, phone)
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("turning on again and again: %d, want 429", last)
	}
	if code := put(e.admin, s.URL+"/push/x"); code != http.StatusNoContent {
		t.Errorf("someone else's turn-on: %d", code)
	}
	e.advance(time.Hour + time.Minute)
	if code, _ := e.register(e.user, phone); code != http.StatusNoContent {
		t.Errorf("an hour later: %d", code)
	}
	// A list has an end.
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO aliases (pattern, name) SELECT (2000000 + g)::text, 'Extra ' || g FROM generate_series(1, 200) g`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO notification_entries (user_id, alias_id) SELECT $1, id FROM aliases WHERE name LIKE 'Extra %' AND name <> 'Extra 1'`, e.user.id); err != nil {
		t.Fatal(err)
	}
	extra := e.aliasID("Extra 1")
	if code, p := e.user.call(http.MethodPost, notificationEntries, notify.Add{AliasID: &extra}, nil); code != http.StatusUnprocessableEntity || p.Code != "too_many" {
		t.Errorf("the 201st: %d %s", code, p.Code)
	}

	// A push service that never answers: receiving goes on as usual.
	release := make(chan struct{})
	s.Answer(func(http.ResponseWriter) bool { <-release; return false })
	e.heard("0100001", firePage("EX0000003"))
	e.advance(2 * time.Minute)
	e.notif.Process(e.ctx)
	start := time.Now()
	for i := range 20 {
		e.heard("0100001", firePage(fmt.Sprintf("EX00002%02d", i)))
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("20 pages took %s with a push service hanging", d)
	}
	close(release)
	e.notif.Drain(e.ctx)

	// Off, with no secrets key: pages are stored, and the page says so.
	e.notif.Box = nil
	e.restartNotifications()
	e.heard("0100001", firePage("EX0000300"))
	if l := e.notifications(e.user); l.Enabled || l.Device.On {
		t.Errorf("with no secrets key: %+v", l)
	}
	if code, _ := e.register(e.user, phone); code != http.StatusConflict {
		t.Errorf("turning on with no secrets key: %d, want 409", code)
	}
}

// A209. Counts by result, and nothing about anyone.
func TestA209NotificationMetrics(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	e.notifyOfAlias(e.user, "Station 1")
	e.heard("0100001", firePage("EX0000001"))
	e.after(2 * time.Minute)
	e.heard("0100001", firePage("EX0000002"))
	e.after(20 * time.Minute)
	text, _ := e.scrape()
	for _, want := range []string{`pagerarchive_notifications_total{result="sent"} 1`, `pagerarchive_notifications_total{result="too_late"} 1`,
		`pagerarchive_notifications_total{result="gone"} 0`, "pagerarchive_notification_devices 1"} {
		if !strings.Contains(text, want+"\n") {
			t.Errorf("/metrics has no %s", want)
		}
	}
	for _, no := range append(phone.Keys(), phone.Endpoint(), "Station 1") {
		if strings.Contains(text, no) {
			t.Errorf("/metrics holds %q", no)
		}
	}
}
