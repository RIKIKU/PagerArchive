package acceptance

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"
)

// a210Speed is A210 on A75's pages, run by TestA75SearchSpeed: the
// Notifications page with a full list, and finding what to add with how many
// a day, each within 1 second (R33b), warm and straight after a restart with
// both caches cold; and a page stored while 200 people's lists have its alias,
// beside the same without them. The times are a75Speed's (ADR 0046).
func a210Speed(t *testing.T, e *env, container string, speed *a75Speed) {
	e.pushes()
	var last time.Time
	if err := e.st.Pool.QueryRow(e.ctx, `SELECT max(sent_at) FROM messages`).Scan(&last); err != nil {
		t.Fatal(err)
	}
	e.advance(last.Add(time.Minute).Sub(e.clock()))
	e.user = e.again(e.user)
	user := e.user

	store := func(what string) (median, slowest time.Duration) {
		var took []time.Duration
		for i := range 300 {
			text := fmt.Sprintf("@@EX%07d HSF1 SMOKE FROM ROOF @ 12 FICTION ST, MADEUPTON #STN5", 9_000_000+len(what)*1000+i)
			at := e.clock().Truncate(time.Second)
			t0 := time.Now()
			e.mustPost("a", "0100005", text, at)
			took = append(took, time.Since(t0))
		}
		slices.Sort(took)
		return took[len(took)/2], took[len(took)-1]
	}
	store("warm up")
	m0, s0 := store("nobody's list")

	// 200 people with the busy alias and 199 others each; the first is user.
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO users (subject, email, email_key, name, role, invited_by)
		SELECT 'a210-' || g, 'a210-' || g || '@example.test', 'a210-' || g || '@example.test', 'Reader ' || g, 'user', (SELECT min(id) FROM users) FROM generate_series(1, 199) g`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO notification_entries (user_id, alias_id)
		SELECT u.id, a.id FROM users u, (SELECT id FROM aliases ORDER BY (pattern = '0100005') DESC, pattern LIMIT 200) a
		WHERE u.subject LIKE 'a210-%' OR u.email = $1`, user.email); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) SELECT sha256(subject::bytea), id, now() + interval '1 day' FROM users WHERE subject LIKE 'a210-%'`); err != nil {
		t.Fatal(err)
	}
	// A device each, so there's somebody to send to. (What's due is never
	// sent here: the clock stays before it.)
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO notification_devices (uid, session_hash, push_key_id, endpoint_hash, subscription)
		SELECT 'a210-' || s.user_id, s.token_hash, (SELECT max(id) FROM push_keys), sha256(('a210' || s.user_id)::bytea), 'x'::bytea
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE u.subject LIKE 'a210-%'`); err != nil {
		t.Fatal(err)
	}
	m1, s1 := store("two hundred people's lists")
	var queued int
	if err := e.st.Pool.QueryRow(e.ctx, `SELECT count(*) FROM notifications`).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != 300*199 {
		t.Errorf("A210: %d notifications waiting, want %d", queued, 300*199)
	}
	t.Logf("A210: storing a page: %s (slowest %s) on nobody's list, %s (slowest %s) on 200 people's; %d waiting", m0.Round(10*time.Microsecond), s0.Round(time.Millisecond),
		m1.Round(10*time.Microsecond), s1.Round(time.Millisecond), queued)
	speed.note(t, "A210's pages stored with 200 people to notify, the slowest of 300", s1, 2*time.Second, "R32, R93e")

	for _, r := range []struct{ name, path string }{
		{"the page, with 200 aliases", "/api/v1/notifications"},
		{"an alias by name", "/api/v1/notifications/search?q=station+5"},
		{"a capcode", "/api/v1/notifications/search?q=0100005"},
		{"an agency with 2,005 aliases", "/api/v1/notifications/search?q=" + url.QueryEscape("example fire")},
		{"nothing", "/api/v1/notifications/search?q=zznothing"},
	} {
		get := func() time.Duration {
			t0 := time.Now()
			if code, p := user.call(http.MethodGet, r.path, nil, nil); code != http.StatusOK {
				t.Fatalf("%s: %d %s", r.name, code, p.Error)
			}
			return time.Since(t0)
		}
		a75ColdStart(t, e, container)
		cold := get()
		warm := max(get(), get(), get())
		t.Logf("A210: %s: cold %s, warm %s (the slowest of 3)", r.name, cold.Round(time.Millisecond), warm.Round(time.Microsecond))
		speed.note(t, "A210's Notifications page and finding, warm, the slowest of 3 runs", warm, time.Second, r.name+" (R33b)")
		speed.note(t, "A210's Notifications page and finding, the first run after a cold start", cold, time.Second, r.name+" (R33b)")
	}
}
