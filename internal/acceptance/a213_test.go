package acceptance

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/accounts"
	"github.com/RIKIKU/PagerArchive/internal/features"
	"github.com/RIKIKU/PagerArchive/internal/notify"
	"github.com/RIKIKU/PagerArchive/internal/notify/pushtest"
	"github.com/RIKIKU/PagerArchive/internal/store"
)

// answer is the status and body m gets.
func (m *member) answer(method, path string, body any) string {
	m.e.t.Helper()
	resp, err := m.do(method, m.e.url+path, body)
	if err != nil {
		m.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return fmt.Sprint(resp.StatusCode, " ", resp.Header, " ", string(b))
}

// sameAnswer takes out what differs between any two answers.
func sameAnswer(a string) string {
	i, j := strings.Index(a, " Date:["), strings.Index(a, " GMT]")
	if i < 0 || j < i {
		return a
	}
	return a[:i] + a[j+len(" GMT]"):]
}

// A213. Who notifications are for: admins only, until one opens them to
// everyone on the Features page (R93h, R94).
func TestA213NotificationAudience(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	// As a new install has it: nobody has set anything, so the feature is at
	// its declaration's Admins (R94).
	if _, err := e.st.Pool.Exec(e.ctx, `DELETE FROM settings WHERE key LIKE 'notification%'; DELETE FROM feature_access`); err != nil {
		t.Fatal(err)
	}
	const settings = "/api/v1/admin/notifications"
	var set notify.Settings
	if code, _ := e.admin.call(http.MethodGet, settings, nil, &set); code != http.StatusOK || set != (notify.Settings{DelayMinutes: 1}) {
		t.Fatalf("a new install's settings: %d %+v", code, set)
	}

	// hidden: nothing tells m there are any. Each route answers exactly as
	// one that doesn't exist, and changes nothing.
	station := e.aliasID("Station 1")
	hidden := func(what string, m *member) {
		t.Helper()
		if me := m.answer(http.MethodGet, "/api/v1/me", nil); !strings.HasPrefix(me, "200 ") || strings.Contains(me, "notif") {
			t.Errorf("%s: their account says %s", what, me)
		}
		for _, r := range []struct {
			method, path string
			body         any
		}{
			{http.MethodGet, "/api/v1/notifications", nil},
			{http.MethodGet, "/api/v1/notifications/search?q=station", nil},
			{http.MethodPost, notificationEntries, notify.Add{AliasID: &station}},
			{http.MethodPatch, notificationEntries + "/1", map[string]bool{"paused": true}},
			{http.MethodDelete, notificationEntries + "/1", nil},
			{http.MethodPut, "/api/v1/notifications/large-events", map[string]bool{"on": true}},
			{http.MethodPut, "/api/v1/notifications/device", map[string]any{"public_key": "x"}},
			{http.MethodDelete, "/api/v1/notifications/device", nil},
			{http.MethodDelete, "/api/v1/notifications/removed", nil},
			{http.MethodGet, settings, nil},
			{http.MethodPut, settings, notify.Settings{DelayMinutes: 5}},
		} {
			got, want := sameAnswer(m.answer(r.method, r.path, r.body)), sameAnswer(m.answer(r.method, "/api/v1/there-is-no-such-thing", r.body))
			if got != want || !strings.HasPrefix(got, "404 ") {
				t.Errorf("%s: %s %s: %s, want as for a route there isn't: %s", what, r.method, r.path, got, want)
			}
		}
	}
	hidden("a new install", e.user)
	iss := newIssuer(t, "https://auth.example.test/application/o/pagerarchive-service/")
	e.useServiceAccounts(iss)
	sa, _, err := e.acc.CreateServiceAccount(e.ctx, "report-bot", e.admin.email)
	if err != nil {
		t.Fatal(err)
	}
	// A service account has none either, and reads the setting as it reads
	// every admin's.
	bot := func(path string, want int) {
		t.Helper()
		if code, p := e.bearerJSON(http.MethodGet, path, iss.saToken(t, e.subjectOf(sa.ID)), nil); code != want {
			t.Errorf("a service account's GET %s: %d %s, want %d", path, code, p.Error, want)
		}
	}
	bot("/api/v1/notifications", http.StatusNotFound)
	bot("/api/v1/notifications/search?q=station", http.StatusNotFound)
	bot(settings, http.StatusOK)

	// Admins have them.
	if me := e.admin.answer(http.MethodGet, "/api/v1/me", nil); !strings.Contains(me, `"features":["notifications"]`) {
		t.Errorf("an admin's account says %s", me)
	}
	second := e.newMember("second-admin@example.com", accounts.RoleAdmin, e.admin)
	adminPhone, secondPhone := e.turnOn(e.admin, s), e.turnOn(second, s)
	e.notifyOfAlias(e.admin, "Station 1")
	e.notifyOfAlias(second, "Station 1")
	job := 100
	fire := func() { t.Helper(); job++; e.heard("0100001", firePage(fmt.Sprintf("EX0000%d", job))) }
	want := func(what string, b *pushtest.Browser, n int) {
		t.Helper()
		if got := len(b.Got()); got != n {
			t.Errorf("%s: %d sent, want %d", what, got, n)
		}
	}
	fire()
	e.after(2 * time.Minute)
	want("an admin, admins only", adminPhone, 1)

	// Opened to everyone, at once.
	e.access(features.Everyone)
	if me := e.user.answer(http.MethodGet, "/api/v1/me", nil); !strings.Contains(me, `"features":["notifications"]`) {
		t.Errorf("for everyone, a user's account says %s", me)
	}
	if code, _ := e.user.call(http.MethodGet, settings, nil, nil); code != http.StatusForbidden {
		t.Errorf("for everyone, a user reading the settings: %d, want 403", code)
	}
	bot("/api/v1/notifications", http.StatusOK)
	phone := e.turnOn(e.user, s)
	e.notifyOfAlias(e.user, "Station 1")
	e.done(e.user, http.MethodPut, "/api/v1/notifications/large-events", map[string]bool{"on": true})
	fire()
	e.after(2 * time.Minute)
	want("a user, for everyone", phone, 1)
	devices := func(n string) {
		t.Helper()
		if text, _ := e.scrape(); !strings.Contains(text, "pagerarchive_notification_devices "+n+"\n") {
			t.Errorf("/metrics doesn't count %s devices", n)
		}
	}
	devices("3")

	// Back to admins only, while one waits out its delay, and while one
	// waits to be tried again.
	fire()
	e.access(features.Admins)
	e.after(2 * time.Minute)
	want("a user, closed during the delay", phone, 1)
	want("an admin, closed during the delay", adminPhone, 3)
	hidden("closed again", e.user)
	devices("2")
	e.access(features.Everyone)
	s.Answer(unavailable)
	fire()
	e.after(time.Minute + time.Second)
	e.access(features.Admins)
	s.Answer(nil)
	e.after(time.Minute)
	want("a user, closed before another try", phone, 1)
	want("an admin, tried again", adminPhone, 4)
	// And one that came while they were closed, opened before it's due; a
	// large event too.
	e.heard("0100001", dgPage("EX0000901", "DG0801", "STN1"))
	if len(e.largeEvents(e.user)) != 1 {
		t.Fatal("no large event")
	}
	e.access(features.Everyone)
	e.after(2 * time.Minute)
	want("a user, opened after the page", phone, 1)

	// Their list and their device were kept.
	if l := e.notifications(e.user); !l.Device.On || len(l.Entries) != 1 || !l.LargeEvents {
		t.Errorf("opened again: %+v", l)
	}
	fire()
	e.after(2 * time.Minute)
	want("a user, opened again", phone, 2)

	// An admin who stops being one is like anybody else.
	e.access(features.Admins)
	before := len(secondPhone.Got())
	fire()
	e.done(e.admin, http.MethodPut, fmt.Sprintf("/api/v1/admin/users/%d/role", second.id), map[string]string{"role": accounts.RoleUser})
	e.after(2 * time.Minute)
	fire()
	e.after(2 * time.Minute)
	want("no longer an admin", secondPhone, before)
	hidden("no longer an admin", second)
	// The setting notifications had of their own before the Features page
	// (never released) does nothing.
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO settings (key, value) VALUES ('notification_audience', 'everyone') ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`); err != nil {
		t.Fatal(err)
	}
	hidden("the old setting", e.user)
}

// A214. One reminder to a device whose session is about to end, in the
// daytime.
func TestA214NotificationReminder(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	melbourne, err := time.LoadLocation("Australia/Melbourne")
	if err != nil {
		t.Fatal(err)
	}
	e.notif.Location = melbourne
	// The delay is for pages: a reminder doesn't wait for it.
	e.done(e.admin, http.MethodPut, "/api/v1/admin/notifications", notify.Settings{DelayMinutes: 60})

	// to moves the clock to the next time it's h:m there, and sends what's due.
	to := func(h, m int) time.Time {
		t.Helper()
		now := e.clock().In(melbourne)
		at := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, melbourne)
		if !at.After(now) {
			at = time.Date(now.Year(), now.Month(), now.Day()+1, h, m, 0, 0, melbourne)
		}
		e.after(at.Sub(now))
		return at
	}
	const days = 24 * time.Hour
	ends := func(m *member, at time.Time) {
		t.Helper()
		tag, err := e.st.Pool.Exec(e.ctx, `UPDATE sessions SET expires_at = $1, last_used_at = now() - interval '27 days' WHERE token_hash = $2`, at, store.HashKey(m.cookie.Value))
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("%d sessions (%v)", tag.RowsAffected(), err)
		}
	}
	endsAt := func(m *member) (at time.Time) {
		t.Helper()
		if err := e.st.Pool.QueryRow(e.ctx, `SELECT expires_at FROM sessions WHERE token_hash = $1`, store.HashKey(m.cookie.Value)).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	newcomer := func(name string) (*member, *pushtest.Browser) {
		t.Helper()
		m := e.newMember(name+"@example.com", accounts.RoleUser, e.admin)
		return m, e.turnOn(m, s)
	}
	reader := func(name string) (*member, *pushtest.Browser) {
		t.Helper()
		m, b := newcomer(name)
		e.notifyOfAlias(m, "Station 1")
		return m, b
	}
	// receipt is a phone's service worker handing back a reminder's receipt
	// as it shows it: with no cookie, so it renews nothing (R93i).
	receipt := func(r string) string {
		t.Helper()
		resp, err := http.Post(e.url+"/api/v1/notifications/received", "application/json", strings.NewReader(`{"receipt":"`+r+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return fmt.Sprint(resp.StatusCode, " ", string(b))
	}
	handed := map[string]bool{}
	// shown is b showing every reminder it has had, as a phone that's on
	// does.
	shown := func(b *pushtest.Browser) {
		t.Helper()
		for _, m := range b.Got() {
			if m.Receipt != "" && !handed[m.Receipt] {
				handed[m.Receipt] = true
				if got := receipt(m.Receipt); !strings.HasPrefix(got, "204 ") {
					t.Errorf("a reminder's receipt: %s", got)
				}
			}
		}
	}
	// want counts what a phone that's on has shown.
	want := func(what string, b *pushtest.Browser, n int) {
		t.Helper()
		if got := len(b.Got()); got != n {
			t.Errorf("%s: %d sent, want %d", what, got, n)
		}
		shown(b)
	}
	// ttl is how long the push service was to keep the last one b had.
	ttl := func(b *pushtest.Browser) time.Duration {
		t.Helper()
		got := b.Got()
		if len(got) == 0 {
			t.Fatal("nothing sent")
		}
		n, _ := strconv.Atoi(got[len(got)-1].Header.Get("TTL"))
		return time.Duration(n) * time.Second
	}
	// until is how long from now to h:00 today there.
	until := func(h int) time.Duration {
		now := e.clock().In(melbourne)
		return time.Date(now.Year(), now.Month(), now.Day(), h, 0, 0, 0, melbourne).Sub(now)
	}
	near := func(a, b time.Duration) bool { return (a - b).Abs() < 10*time.Second }

	// Three days before, once, and what it says.
	noon := to(12, 0)
	end := noon.Add(3*days + 10*time.Minute).Truncate(time.Second)
	plain, phone := reader("plain")
	ends(plain, end)
	e.after(9 * time.Minute)
	want("over three days before", phone, 0)
	e.after(2 * time.Minute)
	want("three days before", phone, 1)
	if t.Failed() {
		t.FailNow()
	}
	m := phone.Got()[0]
	if m.Title != "Notifications are about to stop" || m.URL != "/notifications" ||
		m.Body != "Open PagerArchive to keep getting notifications here. They stop on "+end.In(melbourne).Format("Monday 2 January")+"." {
		t.Errorf("it says %+v", m)
	}
	// The push service keeps it until 20:00 there, so a phone that's off
	// until the night doesn't show it then.
	if got := ttl(phone); !near(got, until(20)) {
		t.Errorf("kept by the push service for %s, want until 20:00 (%s)", got, until(20))
	}
	// Its receipt is taken once, and says nothing else to anyone: another,
	// or the same again, gets what a path that isn't there gets.
	none := receipt("there-is-no-such-receipt")
	if got := receipt(m.Receipt + "x"); got != none || !strings.HasPrefix(got, "401 ") {
		t.Errorf("a made-up receipt: %s, want as for no such route: %s", got, none)
	}
	shown(phone)
	if got := receipt(m.Receipt); got != none {
		t.Errorf("a receipt handed back twice: %s, want %s", got, none)
	}
	// Being sent one renews nothing, and it isn't sent again, restarted or not.
	if !endsAt(plain).Equal(end) {
		t.Error("a reminder changed when the session ends")
	}
	e.restartNotifications()
	e.after(time.Hour)
	to(12, 0)
	want("the day after", phone, 1)
	// Opening the app, as a tap on it does, renews the session; left to run
	// down again, there's another.
	e.notifications(plain)
	if left := time.Until(endsAt(plain)); left < 29*days {
		t.Errorf("opening the app left the session %s", left)
	}
	e.after(time.Minute)
	want("the app opened", phone, 1)
	ends(plain, e.clock().Add(2*days))
	e.after(time.Minute)
	want("left to run down again", phone, 2)
	// Like a job's, it's one length, and the log has nothing of it.
	e.done(e.admin, http.MethodPut, "/api/v1/admin/notifications", notify.Settings{DelayMinutes: 1})
	e.heard("0100001", firePage("EX0000001"))
	e.after(2 * time.Minute)
	if got := phone.Got(); len(got) != 3 || got[2].Size != m.Size || got[2].Receipt != "" {
		t.Errorf("a job's notification beside a reminder: %+v", got)
	}
	if logs := e.logs.String(); strings.Contains(logs, "about to stop") || !strings.Contains(logs, `"kind":"reminder","result":"sent"`) {
		t.Error("the log has what it says, or no result")
	}

	// Who doesn't get one.
	soon := e.clock().Add(2 * days)
	nothing, nothingPhone := newcomer("nothing-on")
	paused, pausedPhone := newcomer("paused")
	entry := e.notifyOfAlias(paused, "Station 1")
	e.done(paused, http.MethodPatch, fmt.Sprintf("%s/%d", notificationEntries, entry), map[string]bool{"paused": true})
	events, eventsPhone := newcomer("events-only")
	e.done(events, http.MethodPut, "/api/v1/notifications/large-events", map[string]bool{"on": true})
	out, outPhone := reader("signed-out")
	off, offPhone := reader("turned-off")
	barred, barredPhone := reader("barred")
	expired, expiredPhone := reader("expired")
	for _, m := range []*member{nothing, paused, events, out, off, barred} {
		ends(m, soon)
	}
	ends(expired, time.Now().Add(-time.Minute))
	e.done(out, http.MethodPost, "/auth/logout", nil)
	e.done(off, http.MethodDelete, "/api/v1/notifications/device", nil)
	ends(off, soon) // turning it off was using the app
	if _, err := e.st.Pool.Exec(e.ctx, `UPDATE users SET status = 'deactivated', deactivated_at = now() WHERE id = $1`, barred.id); err != nil {
		t.Fatal(err)
	}
	e.after(time.Minute)
	want("nothing turned on", nothingPhone, 0)
	want("only a paused alias", pausedPhone, 0)
	want("large events only", eventsPhone, 1)
	want("signed out", outPhone, 0)
	want("turned off", offPhone, 0)
	want("account not active", barredPhone, 0)
	want("session over", expiredPhone, 0)

	// Not for someone notifications aren't for; once they are, while there's
	// still time.
	userPhone, adminPhone := e.turnOn(e.user, s), e.turnOn(e.admin, s)
	e.notifyOfAlias(e.user, "Station 1")
	e.notifyOfAlias(e.admin, "Station 1")
	e.access(features.Admins)
	ends(e.user, e.clock().Add(2*days))
	ends(e.admin, e.clock().Add(2*days))
	e.after(time.Minute)
	want("a user, admins only", userPhone, 0)
	want("an admin, admins only", adminPhone, 1)
	e.access(features.Everyone)
	e.after(time.Minute)
	want("opened to everyone", userPhone, 1)

	// At night it waits for 9:00 there.
	to(12, 0)
	night, nightPhone := reader("night")
	ends(night, to(20, 30).Add(3*days))
	to(23, 0)
	to(8, 59)
	want("at night", nightPhone, 0)
	to(9, 0)
	want("in the morning", nightPhone, 1)

	// A phone that's off all evening never shows it: once the push service
	// stops keeping it, at 20:00, it's sent again at 9:00, for that day.
	// Once it's shown, no more.
	to(12, 0)
	dark, darkPhone := reader("phone-off")
	ends(dark, e.clock().Add(2*days+time.Hour))
	e.after(time.Minute)
	if n := len(darkPhone.Got()); n != 1 {
		t.Errorf("a phone that's off: %d sent, want 1", n)
	}
	// It never showed it: its receipt is never handed back.
	for _, m := range darkPhone.Got() {
		handed[m.Receipt] = true
	}
	to(19, 59)
	to(20, 1)
	to(8, 59)
	if n := len(darkPhone.Got()); n != 1 {
		t.Errorf("a phone that was off, at night: %d sent, want 1", n)
	}
	to(9, 0)
	want("a phone that was off, the next morning", darkPhone, 2)
	if got := ttl(darkPhone); !near(got, 11*time.Hour) {
		t.Errorf("sent again, kept by the push service for %s, want 11 h", got)
	}
	to(20, 1)
	to(12, 0)
	want("shown the second time", darkPhone, 2)
	// A session that ends before 20:00: kept only until then, and not sent
	// again after it.
	early, earlyPhone := reader("ends-early")
	ends(early, e.clock().Add(3*time.Hour))
	e.after(time.Minute)
	if n := len(earlyPhone.Got()); n != 1 {
		t.Errorf("a session ending today: %d sent, want 1", n)
	}
	if got := ttl(earlyPhone); !near(got, 3*time.Hour-time.Minute) {
		t.Errorf("a session ending today: kept for %s, want until it ends", got)
	}
	to(9, 0)
	to(12, 0)
	if n := len(earlyPhone.Got()); n != 1 {
		t.Errorf("a session that has ended: %d sent, want 1", n)
	}

	// A push service that's down in the evening: tried again, but not at
	// night, and sent once. One whose person has opened the app meanwhile, or
	// paused everything, isn't.
	retried, retriedPhone := reader("retried")
	opened, openedPhone := reader("opened")
	quiet, quietPhone := reader("quiet")
	to(19, 58)
	s.Answer(unavailable)
	for _, m := range []*member{retried, opened, quiet} {
		ends(m, e.clock().Add(2*days))
	}
	e.after(time.Second)
	to(19, 59)
	s.Answer(nil)
	e.notifications(opened)
	if _, err := e.st.Pool.Exec(e.ctx, `UPDATE notification_entries SET paused = true WHERE user_id = $1`, quiet.id); err != nil {
		t.Fatal(err)
	}
	e.advance(5 * time.Minute)
	e.restartNotifications()
	e.after(0)
	to(3, 0)
	want("tried again at night", retriedPhone, 0)
	to(9, 0)
	to(12, 0)
	want("tried again in the morning", retriedPhone, 1)
	want("the app opened before another try", openedPhone, 0)
	want("everything paused before another try", quietPhone, 0)

	// Stopped as one was being sent: it may have been, so never again.
	cut, cutPhone := reader("cut-off")
	s.Answer(unavailable)
	ends(cut, e.clock().Add(2*days))
	e.after(time.Second)
	if tag, err := e.st.Pool.Exec(e.ctx, `UPDATE notification_sends SET status = 'sending' WHERE user_id = $1`, cut.id); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("%d deliveries waiting (%v), want 1", tag.RowsAffected(), err)
	}
	s.Answer(nil)
	e.restartNotifications()
	e.after(time.Hour)
	to(12, 0)
	want("stopped while sending", cutPhone, 0)
}
