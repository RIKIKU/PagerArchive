package acceptance

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/accounts"
	"github.com/RIKIKU/PagerArchive/internal/features"
	"github.com/RIKIKU/PagerArchive/internal/notify"
	"github.com/RIKIKU/PagerArchive/internal/server"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Features being tried out (R94, A216-A219, ADR 0070): one "Who can see
// this?" setting for each, on the Features page.

const featuresPage = "/api/v1/admin/features"

// feature is a feature as m reads it on the Features page.
func (e *env) feature(m *member, key string) (features.State, bool) {
	e.t.Helper()
	var p server.FeaturesPage
	if code, prob := m.call(http.MethodGet, featuresPage, nil, &p); code != http.StatusOK {
		e.t.Fatalf("the Features page: %d %s", code, prob.Error)
	}
	for _, f := range p.Features {
		if f.Key == key {
			return f, true
		}
	}
	return features.State{}, false
}

// meFeatures is what m's account says is open to them.
func (e *env) meFeatures(m *member) []string {
	e.t.Helper()
	var me server.Me
	if code, p := m.call(http.MethodGet, "/api/v1/me", nil, &me); code != http.StatusOK {
		e.t.Fatalf("/api/v1/me: %d %s", code, p.Error)
	}
	return me.Features
}

// noRoute is what m gets for a path under /api/ that isn't there.
func (m *member) noRoute(method string, body any) string {
	return sameAnswer(m.answer(method, "/api/v1/there-is-no-such-thing", body))
}

// A216. The Features page at the API: what's being tried out, who can see
// each, and who changed it.
func TestA216FeaturesPage(t *testing.T) {
	e := setup(t)
	key := features.Notifications

	// Every declared feature, as declared, at its starting choice.
	var p server.FeaturesPage
	if code, _ := e.admin.call(http.MethodGet, featuresPage, nil, &p); code != http.StatusOK || len(p.Features) != len(features.Declared) {
		t.Fatalf("the Features page: %d %+v", code, p)
	}
	for i, d := range features.Declared {
		if f := p.Features[i]; f.Key != d.Key || f.Name != d.Name || f.Description == "" || f.Description != d.Description || f.Access != d.Start || f.Testers == nil || len(f.Testers) != 0 {
			t.Errorf("feature %d: %+v, declared %+v", i, f, d)
		}
	}
	if f, _ := e.feature(e.admin, key); f.Access != features.Admins {
		t.Errorf("notifications start at %q, want admins", f.Access)
	}

	// Each choice, saved at once.
	for _, a := range []features.Access{features.Off, features.Testers, features.Everyone, features.Admins} {
		var got features.State
		if code, prob := e.admin.call(http.MethodPut, featuresPage+"/"+key, server.FeatureChange{Access: a}, &got); code != http.StatusOK || got.Access != a {
			t.Errorf("choosing %s: %d %s %+v", a, code, prob.Error, got)
		}
		if f, _ := e.feature(e.admin, key); f.Access != a {
			t.Errorf("chose %s, the page says %s", a, f.Access)
		}
	}
	for _, bad := range []any{map[string]string{"access": "nobody"}, map[string]string{"access": ""}, map[string]string{"access": "Everyone"}} {
		if code, _ := e.admin.call(http.MethodPut, featuresPage+"/"+key, bad, nil); code != http.StatusUnprocessableEntity {
			t.Errorf("choosing %v: %d, want 422", bad, code)
		}
	}
	if code, _ := e.admin.call(http.MethodPut, featuresPage+"/"+key, map[string]any{"access": "admins", "testers": []int{1}}, nil); code != http.StatusBadRequest {
		t.Errorf("a field it doesn't know: %d, want 400", code)
	}
	// A feature that isn't declared isn't there.
	for _, path := range []string{featuresPage + "/made-up", fmt.Sprintf("%s/made-up/testers/%d", featuresPage, e.user.id)} {
		if got, want := sameAnswer(e.admin.answer(http.MethodPut, path, server.FeatureChange{Access: features.Everyone})), e.admin.noRoute(http.MethodPut, server.FeatureChange{Access: features.Everyone}); got != want {
			t.Errorf("PUT %s: %s, want as for no such route: %s", path, got, want)
		}
	}

	// Testers, chosen by name from the app's people: never a service account
	// or someone whose account isn't active.
	iss := newIssuer(t, "https://auth.example.test/application/o/pagerarchive-service/")
	e.useServiceAccounts(iss)
	sa, _, err := e.acc.CreateServiceAccount(e.ctx, "report-bot", e.admin.email)
	if err != nil {
		t.Fatal(err)
	}
	gone := e.newMember("gone@example.com", accounts.RoleUser, e.admin)
	e.done(e.admin, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/deactivate", gone.id), server.DeactivateRequest{})
	testers := fmt.Sprintf("%s/%s/testers/", featuresPage, key)
	var f features.State
	for range 2 {
		if code, prob := e.admin.call(http.MethodPut, testers+fmt.Sprint(e.user.id), nil, &f); code != http.StatusOK {
			t.Fatalf("choosing a tester: %d %s", code, prob.Error)
		}
	}
	if len(f.Testers) != 1 || f.Testers[0].ID != e.user.id || f.Testers[0].Name == "" {
		t.Errorf("chosen twice: %+v", f.Testers)
	}
	for _, id := range []int64{sa.ID, gone.id, 999999} {
		if code, _ := e.admin.call(http.MethodPut, testers+fmt.Sprint(id), nil, nil); code != http.StatusUnprocessableEntity {
			t.Errorf("choosing account %d: %d, want 422", id, code)
		}
	}
	if f, _ := e.feature(e.admin, key); len(f.Testers) != 1 {
		t.Errorf("testers after the refused: %+v", f.Testers)
	}

	// Only admins change it; a user is refused as from any admin page.
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, featuresPage, nil},
		{http.MethodPut, featuresPage + "/" + key, server.FeatureChange{Access: features.Everyone}},
		{http.MethodPut, testers + fmt.Sprint(e.user.id), nil},
		{http.MethodDelete, testers + fmt.Sprint(e.user.id), nil},
	} {
		if code, _ := e.user.call(r.method, r.path, r.body, nil); code != http.StatusForbidden {
			t.Errorf("a user: %s %s: %d, want 403", r.method, r.path, code)
		}
	}
	// A service account reads who can see each, but not who the testers are,
	// and changes nothing.
	token := iss.saToken(t, e.subjectOf(sa.ID))
	if code, _ := e.bearerJSON(http.MethodGet, featuresPage, token, &p); code != http.StatusOK || len(p.Features) == 0 || p.Features[0].Testers != nil {
		t.Errorf("a service account reads the Features page: %d %+v", code, p)
	}
	if code, _ := e.bearerJSON(http.MethodPut, featuresPage+"/"+key, token, nil); code != http.StatusForbidden {
		t.Errorf("a service account changing it: %d, want 403", code)
	}

	// Taken off, once.
	if code, _ := e.admin.call(http.MethodDelete, testers+fmt.Sprint(e.user.id), nil, &f); code != http.StatusOK || len(f.Testers) != 0 {
		t.Errorf("taking a tester off: %d %+v", code, f.Testers)
	}
	if code, _ := e.admin.call(http.MethodDelete, testers+fmt.Sprint(e.user.id), nil, &f); code != http.StatusOK || len(f.Testers) != 0 {
		t.Errorf("taking them off again: %d %+v", code, f.Testers)
	}

	// Who changed it, from what, to what and when: the log, as for every
	// admin setting.
	logs := e.logs.String()
	for _, want := range []string{
		fmt.Sprintf(`"msg":"feature access changed","feature":"notifications","by":%d,"from":"admins","to":"off"`, e.admin.id),
		fmt.Sprintf(`"msg":"feature access changed","feature":"notifications","by":%d,"from":"everyone","to":"admins"`, e.admin.id),
		fmt.Sprintf(`"msg":"feature tester added","feature":"notifications","by":%d,"user":%d`, e.admin.id, e.user.id),
		fmt.Sprintf(`"msg":"feature tester removed","feature":"notifications","by":%d,"user":%d`, e.admin.id, e.user.id),
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log has no %s", want)
		}
	}
	if n := strings.Count(logs, `"msg":"feature tester added"`); n != 1 {
		t.Errorf("%d tester added lines, want 1: choosing someone again changes nothing", n)
	}
	var at time.Time
	var by int64
	if err := e.st.Pool.QueryRow(e.ctx, `SELECT changed_at, changed_by FROM feature_access WHERE feature = $1`, key).Scan(&at, &by); err != nil || by != e.admin.id || time.Since(at) > time.Minute {
		t.Errorf("the change's record: %v by %d (%v)", at, by, err)
	}
}

// A217. Who can see a feature, in each of its four states: an admin, a
// tester, a tester of another feature, an ordinary user and a service
// account, at the API.
func TestA217FeatureAccess(t *testing.T) {
	e := setup(t)
	key := features.Notifications
	// A second feature, for testers chosen for each feature.
	e.features.Declared = append(slices.Clone(features.Declared), features.Feature{Key: "example-trial", Name: "Example trial", Description: "A made-up feature.", Start: features.Off})
	tester := e.newMember("tester@example.com", accounts.RoleUser, e.admin)
	otherTester := e.newMember("other-tester@example.com", accounts.RoleUser, e.admin)
	e.done(e.admin, http.MethodPut, fmt.Sprintf("%s/%s/testers/%d", featuresPage, key, tester.id), nil)
	e.done(e.admin, http.MethodPut, fmt.Sprintf("%s/example-trial/testers/%d", featuresPage, otherTester.id), nil)
	e.done(e.admin, http.MethodPut, featuresPage+"/example-trial", server.FeatureChange{Access: features.Testers})
	iss := newIssuer(t, "https://auth.example.test/application/o/pagerarchive-service/")
	e.useServiceAccounts(iss)
	sa, _, err := e.acc.CreateServiceAccount(e.ctx, "report-bot", e.admin.email)
	if err != nil {
		t.Fatal(err)
	}
	token := iss.saToken(t, e.subjectOf(sa.ID))

	const settings = "/api/v1/admin/notifications"
	// sees checks everything m is told, and every route of the feature.
	// settingsWant is what its admin settings answer: 200, 403, or 0 for as
	// a route that isn't there.
	sees := func(state string, m *member, who string, want bool, settingsWant int) {
		t.Helper()
		what := state + ", " + who
		if got := slices.Contains(e.meFeatures(m), key); got != want {
			t.Errorf("%s: their account says notifications: %v, want %v", what, got, want)
		}
		if me := m.answer(http.MethodGet, "/api/v1/me", nil); !want && strings.Contains(me, "notif") {
			t.Errorf("%s: their account names them: %s", what, me)
		}
		for _, r := range []struct {
			method, path string
			body         any
		}{
			{http.MethodGet, "/api/v1/notifications", nil},
			{http.MethodGet, "/api/v1/notifications/search?q=station", nil},
			{http.MethodPut, "/api/v1/notifications/large-events", map[string]bool{"on": false}},
		} {
			got := sameAnswer(m.answer(r.method, r.path, r.body))
			if none := m.noRoute(r.method, r.body); want == (got == none) || !want && !strings.HasPrefix(got, "404 ") {
				t.Errorf("%s: %s %s: %s", what, r.method, r.path, got)
			}
		}
		got := sameAnswer(m.answer(http.MethodGet, settings, nil))
		switch settingsWant {
		case 0:
			if none := m.noRoute(http.MethodGet, nil); got != none {
				t.Errorf("%s: the settings: %s, want as for no such route: %s", what, got, none)
			}
		default:
			if !strings.HasPrefix(got, fmt.Sprint(settingsWant, " ")) {
				t.Errorf("%s: the settings: %s, want %d", what, got, settingsWant)
			}
		}
	}
	bot := func(state, path string, want int) {
		t.Helper()
		if code, _ := e.bearerJSON(http.MethodGet, path, token, nil); code != want {
			t.Errorf("%s, a service account: GET %s: %d, want %d", state, path, code, want)
		}
	}
	for _, c := range []struct {
		access                         features.Access
		admin, tester, other, user, sa bool
		testerSettings, userSettings   int
		saSettings                     int
	}{
		{features.Off, false, false, false, false, false, 0, 0, http.StatusNotFound},
		{features.Admins, true, false, false, false, false, 0, 0, http.StatusOK},
		{features.Testers, true, true, false, false, false, http.StatusForbidden, 0, http.StatusOK},
		{features.Everyone, true, true, true, true, true, http.StatusForbidden, http.StatusForbidden, http.StatusOK},
	} {
		state := string(c.access)
		e.access(c.access) // at once: no restart
		adminSettings := 0
		if c.admin {
			adminSettings = http.StatusOK
		}
		sees(state, e.admin, "an admin", c.admin, adminSettings)
		sees(state, tester, "a tester", c.tester, c.testerSettings)
		sees(state, otherTester, "another feature's tester", c.other, c.userSettings)
		sees(state, e.user, "a user", c.user, c.userSettings)
		saWant := http.StatusNotFound
		if c.sa {
			saWant = http.StatusOK
		}
		bot(state, "/api/v1/notifications", saWant)
		bot(state, settings, c.saSettings)
		if me := e.meFeatures(otherTester); !slices.Contains(me, "example-trial") || slices.Contains(e.meFeatures(tester), "example-trial") {
			t.Errorf("%s: the other feature is the other tester's only", state)
		}
	}

	// At Chosen testers, admins always count among them; one who stops being
	// an admin doesn't, unless chosen.
	e.access(features.Testers)
	second := e.newMember("second-admin@example.com", accounts.RoleAdmin, e.admin)
	sees("testers", second, "a second admin", true, http.StatusOK)
	e.done(e.admin, http.MethodPut, fmt.Sprintf("/api/v1/admin/users/%d/role", second.id), map[string]string{"role": accounts.RoleUser})
	sees("testers", second, "an admin made a user", false, 0)

	// A tester who's deactivated drops out, and isn't one again when
	// reactivated; so does one whose account is deleted.
	e.done(e.admin, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/deactivate", tester.id), server.DeactivateRequest{})
	if f, _ := e.feature(e.admin, key); len(f.Testers) != 0 {
		t.Errorf("a deactivated tester is still listed: %+v", f.Testers)
	}
	// An account that isn't active has no feature, whatever it was, even
	// to background work that holds it from before.
	for _, a := range features.Accesses {
		if e.features.OpenAt(e.ctx, key, a, db.User{ID: tester.id, Role: accounts.RoleAdmin, Kind: "person", Status: "deactivated"}) {
			t.Errorf("%s: open to a deactivated admin", a)
		}
	}
	e.done(e.admin, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/reactivate", tester.id), nil)
	if f, _ := e.feature(e.admin, key); len(f.Testers) != 0 {
		t.Errorf("a reactivated tester is listed again: %+v", f.Testers)
	}
	back, err := e.signIn(tester.claims)
	if err != nil {
		t.Fatal(err)
	}
	sees("testers", back, "a tester deactivated and reactivated", false, 0)
	e.done(e.admin, http.MethodPut, fmt.Sprintf("%s/example-trial/testers/%d", featuresPage, e.user.id), nil)
	if _, err := e.st.Pool.Exec(e.ctx, `UPDATE users SET status = 'deleted', deleted_at = now(), email = NULL, email_key = NULL, name = NULL, subject = NULL WHERE id = $1`, otherTester.id); err != nil {
		t.Fatal(err)
	}
	if f, _ := e.feature(e.admin, "example-trial"); len(f.Testers) != 1 || f.Testers[0].ID != e.user.id {
		t.Errorf("a deleted tester is still listed: %+v", f.Testers)
	}
}

// A218. Notifications for chosen testers: checked as each is queued and
// again as it's sent, so taking a tester off stops theirs at once; their
// list and device are kept.
func TestA218NotificationsForTesters(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	tester := e.newMember("tester@example.com", accounts.RoleUser, e.admin)
	testerPath := fmt.Sprintf("%s/%s/testers/%d", featuresPage, features.Notifications, tester.id)
	e.done(e.admin, http.MethodPut, testerPath, nil)
	testerPhone, userPhone := e.turnOn(tester, s), e.turnOn(e.user, s)
	e.notifyOfAlias(tester, "Station 1")
	e.notifyOfAlias(e.user, "Station 1")
	e.access(features.Testers)
	job := 300
	fire := func() { t.Helper(); job++; e.heard("0100001", firePage(fmt.Sprintf("EX0000%d", job))) }
	want := func(what string, n, m int) {
		t.Helper()
		if got := len(testerPhone.Got()); got != n {
			t.Errorf("%s: the tester has %d, want %d", what, got, n)
		}
		if got := len(userPhone.Got()); got != m {
			t.Errorf("%s: a user has %d, want %d", what, got, m)
		}
	}
	fire()
	e.after(2 * time.Minute)
	want("chosen testers", 1, 0)

	// Taken off during the delay, and while one waits to be tried again.
	fire()
	e.done(e.admin, http.MethodDelete, testerPath, nil)
	e.after(2 * time.Minute)
	want("taken off during the delay", 1, 0)
	e.done(e.admin, http.MethodPut, testerPath, nil)
	s.Answer(unavailable)
	fire()
	e.after(time.Minute + time.Second)
	e.done(e.admin, http.MethodDelete, testerPath, nil)
	s.Answer(nil)
	e.after(time.Minute)
	want("taken off before another try", 1, 0)

	// Chosen again: their list and device are as they were.
	e.done(e.admin, http.MethodPut, testerPath, nil)
	if l := e.notifications(tester); !l.Device.On || len(l.Entries) != 1 {
		t.Errorf("chosen again: %+v", l)
	}
	fire()
	e.after(2 * time.Minute)
	want("chosen again", 2, 0)
	// Off stops everyone's, admins' too.
	adminPhone := e.turnOn(e.admin, s)
	e.notifyOfAlias(e.admin, "Station 1")
	fire()
	e.access(features.Off)
	e.after(2 * time.Minute)
	if n := len(adminPhone.Got()); n != 0 {
		t.Errorf("off: an admin has %d", n)
	}
	want("off", 2, 0)
	if text, _ := e.scrape(); !strings.Contains(text, "pagerarchive_notification_devices 0\n") {
		t.Error("/metrics counts devices of people notifications are closed to")
	}
}

// A219. A feature whose declaration is gone, nothing being tried out, and a
// setting that can't be read.
func TestA219FeatureLeftovers(t *testing.T) {
	e := setup(t)
	// A feature tried out before, open for good now: its declaration and
	// checks came out, and its setting and testers were left.
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO feature_access (feature, access) VALUES ('old-trial', 'testers')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO feature_testers (feature, user_id) VALUES ('old-trial', $1)`, e.user.id); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.feature(e.admin, "old-trial"); ok {
		t.Error("a feature no longer declared is listed")
	}
	if slices.Contains(e.meFeatures(e.user), "old-trial") {
		t.Error("a feature no longer declared is open to its old tester")
	}
	if a := e.features.Access(e.ctx, "old-trial"); a != features.Off {
		t.Errorf("background work finds a feature no longer declared %s, want off", a)
	}
	if got, want := sameAnswer(e.admin.answer(http.MethodPut, featuresPage+"/old-trial", server.FeatureChange{Access: features.Off})), e.admin.noRoute(http.MethodPut, server.FeatureChange{Access: features.Off}); got != want {
		t.Errorf("changing a feature no longer declared: %s, want %s", got, want)
	}
	// The API's next start cleans it up, without fuss.
	if err := e.features.Prune(e.ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := e.st.Pool.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM feature_access WHERE feature = 'old-trial') + (SELECT count(*) FROM feature_testers WHERE feature = 'old-trial')`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d rows of it left (%v)", left, err)
	}
	if !strings.Contains(e.logs.String(), `"msg":"the settings of features no longer being tried out were removed","settings":1,"testers":1`) {
		t.Error("the clean-up isn't in the log")
	}

	// Nothing being tried out: the page has nothing to list.
	e.features.Declared = []features.Feature{}
	var p server.FeaturesPage
	if code, _ := e.admin.call(http.MethodGet, featuresPage, nil, &p); code != http.StatusOK || p.Features == nil || len(p.Features) != 0 {
		t.Errorf("nothing declared: %d %+v", code, p)
	}
	if me := e.admin.answer(http.MethodGet, "/api/v1/me", nil); strings.Contains(me, `"features"`) {
		t.Errorf("nothing declared, the account says %s", me)
	}
	e.features.Declared = nil

	// A setting that can't be read: the feature is off for everyone, admins
	// too, and nothing else suffers.
	e.access(features.Everyone)
	if _, err := e.st.Pool.Exec(e.ctx, `ALTER TABLE feature_access RENAME TO feature_access_away`); err != nil {
		t.Fatal(err)
	}
	restored := false
	restore := func() {
		if !restored {
			restored = true
			if _, err := e.st.Pool.Exec(e.ctx, `ALTER TABLE feature_access_away RENAME TO feature_access`); err != nil {
				t.Fatal(err)
			}
		}
	}
	defer restore()
	for _, m := range []*member{e.admin, e.user} {
		if f := e.meFeatures(m); len(f) != 0 {
			t.Errorf("unreadable: the account says %v", f)
		}
		if got := sameAnswer(m.answer(http.MethodGet, "/api/v1/notifications", nil)); got != m.noRoute(http.MethodGet, nil) {
			t.Errorf("unreadable: notifications answer %s", got)
		}
	}
	if code, _ := e.admin.call(http.MethodGet, "/api/v1/admin/notifications", nil, nil); code != http.StatusNotFound {
		t.Errorf("unreadable: the notification settings: %d, want 404", code)
	}
	if code, prob := e.admin.call(http.MethodGet, featuresPage, nil, nil); code != http.StatusInternalServerError || prob.Error == "" {
		t.Errorf("unreadable: the Features page: %d %q, want 500 saying so", code, prob.Error)
	}
	if r := e.mustPost("a", "0100001", firePage("EX0000999"), e.clock().Truncate(time.Second)); r.MessageID == 0 {
		t.Error("unreadable: a page wasn't stored")
	}
	if code, _ := e.user.call(http.MethodGet, "/api/v1/messages", nil, nil); code != http.StatusOK {
		t.Errorf("unreadable: the messages: %d", code)
	}
	if text, _ := e.scrape(); !strings.Contains(text, "pagerarchive_notification_devices 0\n") {
		t.Error("unreadable: /metrics")
	}
	if !strings.Contains(e.logs.String(), `"msg":"a feature's setting can't be read, so it's off","feature":"notifications"`) {
		t.Error("unreadable: not in the log")
	}
	restore()
	if !slices.Contains(e.meFeatures(e.user), features.Notifications) {
		t.Error("readable again, still off")
	}
}

// A219 too (R94d): who can see a feature is read on connections of its own,
// so work holding the API's last connection in a transaction (storing a page,
// settling what's due) still has its answer, and never waits for ever.
func TestA219ReadsOfTheirOwn(t *testing.T) {
	e := setup(t)
	e.access(features.Everyone)
	id := e.heard("0100001", "@@J1 HSF1 SMOKE FROM ROOF #STN1")
	cfg := e.st.Pool.Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(e.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	one := &store.Store{Pool: pool, Queries: db.New(pool)}
	reads := e.st.Queries // the API has a pool of its own for these
	svc := &notify.Service{Store: one, Box: e.notif.Box, Network: e.notif.Network, Agencies: e.notif.Agencies, AppURL: e.notif.AppURL, Guard: e.notif.Guard, AnyPort: true,
		Location: time.UTC, Log: slog.Default(), Now: e.clock,
		Features: &features.Gate{Store: one, Reads: reads}}
	if err := svc.Start(e.ctx); err != nil || !svc.Enabled() {
		t.Fatalf("notifications off: %v", err)
	}
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	if err := one.InTx(ctx, func(q *db.Queries) error { return svc.Enqueue(ctx, q, id) }); err != nil || ctx.Err() != nil {
		t.Fatalf("a page stored with the last connection: %v, %v", err, ctx.Err())
	}
	svc.Process(ctx)
	if ctx.Err() != nil {
		t.Fatal("settling what's due with the last connection waited for ever")
	}
}
