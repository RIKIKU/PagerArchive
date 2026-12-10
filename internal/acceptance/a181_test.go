package acceptance

import (
	"net/http"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/RIKIKU/PagerArchive/internal/server"
)

// A181 (R44d, ADR 0059), the app's half: Profile's Add a passkey goes to
// the app's /auth/passkey, which signs in through Authentik first (no
// prompt=none, so a person whose Authentik session has ended is asked to
// sign in) and then sends the browser on to Authentik's page for adding a
// passkey. The sign-in's state and nonce are checked as any sign-in's; the
// new session replaces the one it was opened from; the page's return is
// the server's own. The browser's half, against the real Authentik, is in
// web/tests/stack.spec.ts.
func TestA181PasskeySignsInFirst(t *testing.T) {
	e, ak := combinedSetup(t)
	const setupURL = "http://auth.example.test/if/flow/pagerarchive-passkey-setup/?return=http%3A%2F%2Fpager.example.test%2Faccount%2Fprofile"
	meta := func(m *member) server.Meta {
		t.Helper()
		var out server.Meta
		if code, p := m.call(http.MethodGet, "/api/v1/meta", nil, &out); code != http.StatusOK {
			t.Fatalf("meta: %d %s", code, p.Error)
		}
		return out
	}
	signedIn := func() *member {
		t.Helper()
		token, err := e.acc.NewSession(e.ctx, e.user.id, "")
		if err != nil {
			t.Fatal(err)
		}
		return &member{e: e, id: e.user.id, email: e.user.email, cookie: &http.Cookie{Name: "pa_session", Value: token}}
	}
	works := func(c *http.Cookie) bool {
		code, _ := (&member{e: e, cookie: c}).call(http.MethodGet, "/api/v1/me", nil, nil)
		return code == http.StatusOK
	}

	// With no page for adding one, there's no link and no route.
	old := signedIn()
	if m := meta(old); m.PasskeyURL != "" {
		t.Errorf("no setup page: meta's passkey_url %q", m.PasskeyURL)
	}
	if resp := e.get("/auth/passkey", old.cookie); resp.StatusCode != http.StatusNotFound {
		t.Errorf("no setup page: /auth/passkey %d, want 404", resp.StatusCode)
	}

	e.srv.PasskeySetupURL = setupURL
	// Beside RadioArchive too, where a first sign-in is the silent check:
	// adding a passkey must be able to ask for the sign-in.
	e.srv.RadioArchiveURL = "http://radio.example.test"
	if m := meta(old); m.PasskeyURL != "/auth/passkey" {
		t.Fatalf("meta's passkey_url %q, want /auth/passkey", m.PasskeyURL)
	}

	start := func() (loginState, *http.Cookie) {
		t.Helper()
		resp := e.get("/auth/passkey?return=https://evil.example.test/", old.cookie)
		loc, err := neturl.Parse(resp.Header.Get("Location"))
		if err != nil || resp.StatusCode != http.StatusFound || !strings.HasPrefix(loc.String(), ak.srv.URL+"/application/o/authorize/") {
			t.Fatalf("/auth/passkey went to %d %q, want Authentik's authorize endpoint", resp.StatusCode, resp.Header.Get("Location"))
		}
		q := loc.Query()
		if q.Has("prompt") || q.Get("nonce") == "" || q.Get("code_challenge") == "" || q.Get("state") == "" {
			t.Errorf("the authorize request's query: %v", q)
		}
		if cookieNamed(resp.Cookies(), "pa_silent") != nil {
			t.Error("adding a passkey was made the silent check")
		}
		st, login := readLoginCookie(t, resp.Cookies())
		if !st.Passkey || st.Silent || st.State != q.Get("state") {
			t.Errorf("the sign-in cookie: %+v", st)
		}
		return st, login
	}

	// The state and nonce are checked: a wrong one signs no one in and
	// doesn't reach the page.
	st, login := start()
	if resp := e.get("/auth/callback?code=made-up&state=not-"+neturl.QueryEscape(st.State), login); resp.Header.Get("Location") != "/signin?error=expired" {
		t.Errorf("a wrong state went to %q", resp.Header.Get("Location"))
	}
	st, login = start()
	ak.mu.Lock()
	ak.sub, ak.sid, ak.nonce = "fixture-user@example.com", "made-up-sid", "not-"+st.Nonce
	ak.mu.Unlock()
	resp := e.get("/auth/callback?code=made-up&state="+neturl.QueryEscape(st.State), login)
	if resp.Header.Get("Location") != "/signin?error=expired" || cookieNamed(resp.Cookies(), "pa_session") != nil {
		t.Errorf("a wrong nonce went to %q", resp.Header.Get("Location"))
	}
	// Authentik refusing the sign-in: not the page either.
	st, login = start()
	if resp := e.get("/auth/callback?error=access_denied&state="+neturl.QueryEscape(st.State), login); resp.Header.Get("Location") != "/signin?error=refused" {
		t.Errorf("a refused sign-in went to %q", resp.Header.Get("Location"))
	}
	if !works(old.cookie) {
		t.Fatal("a failed passkey sign-in ended the session")
	}

	// Signed in at Authentik (straight through, or after its sign-in page):
	// on to the setup page, with the server's return, and a new session in
	// place of the old one.
	st, login = start()
	ak.mu.Lock()
	ak.nonce = st.Nonce
	ak.mu.Unlock()
	resp = e.get("/auth/callback?code=made-up&state="+neturl.QueryEscape(st.State), login, old.cookie)
	session := cookieNamed(resp.Cookies(), "pa_session")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != setupURL || session == nil {
		t.Fatalf("the passkey sign-in: %d %q, session %v", resp.StatusCode, resp.Header.Get("Location"), session != nil)
	}
	if !works(session) {
		t.Error("the new session doesn't work")
	}
	if works(old.cookie) {
		t.Error("the session Add a passkey was opened from still works")
	}
	t.Logf("A181: /auth/passkey signed in through Authentik (no prompt=none, state and nonce checked) and went on to %s", setupURL)

	// An ordinary sign-in still ends where it was asked to.
	resp = e.get("/auth/login?checked=1&return=/jobs")
	st, login = readLoginCookie(t, resp.Cookies())
	if st.Passkey {
		t.Error("an ordinary sign-in is marked as adding a passkey")
	}
	ak.mu.Lock()
	ak.nonce = st.Nonce
	ak.mu.Unlock()
	if resp := e.get("/auth/callback?code=made-up&state="+neturl.QueryEscape(st.State), login); resp.Header.Get("Location") != "/jobs" {
		t.Errorf("an ordinary sign-in went to %q, want /jobs", resp.Header.Get("Location"))
	}
}
