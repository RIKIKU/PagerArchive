package acceptance

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib" // database/sql for goose
	"github.com/pressly/goose/v3"

	"github.com/RIKIKU/PagerArchive/internal/livechannels"
	"github.com/RIKIKU/PagerArchive/internal/server"
	"github.com/RIKIKU/PagerArchive/internal/store"
)

// A176 at the API level (R77e, R77f; owner, 2026-12-05): RadioArchive is
// generally available, so with RADIOARCHIVE_URL set everyone signed in sees
// the app switcher and the fireground chip, in no group and with nothing
// set; a service account doesn't; standalone, nobody does. The browser's
// half is A140's (web/tests/e2e.spec.ts).
func TestA176SwitcherForEveryone(t *testing.T) {
	e := setup(t)
	iss := newIssuer(t, "https://auth.example.test/application/o/pagerarchive-service/")
	e.useServiceAccounts(iss)
	sa, _, err := e.acc.CreateServiceAccount(e.ctx, "report-bot", e.admin.email)
	if err != nil {
		t.Fatal(err)
	}
	tok := iss.saToken(t, e.subjectOf(sa.ID))
	other := e.newMember("other@example.com", "user", e.admin)

	show := func(m *member) bool {
		t.Helper()
		var me server.Me
		if code, p := m.call(http.MethodGet, "/api/v1/me", nil, &me); code != http.StatusOK {
			t.Fatalf("%s: me: %d %s", m.email, code, p.Error)
		}
		return me.ShowSwitcher
	}
	serviceShows := func() bool {
		t.Helper()
		var me server.Me
		if code, p := e.bearerJSON(http.MethodGet, "/api/v1/me", tok, &me); code != http.StatusOK || !me.ServiceAccount {
			t.Fatalf("service account: me: %d %+v %+v", code, p, me)
		}
		return me.ShowSwitcher
	}
	meta := func() server.Meta {
		t.Helper()
		var m server.Meta
		if code, p := e.user.call(http.MethodGet, "/api/v1/meta", nil, &m); code != http.StatusOK {
			t.Fatalf("meta: %d %s", code, p.Error)
		}
		return m
	}
	live := func(m *member) int {
		t.Helper()
		code, _ := m.call(http.MethodGet, "/api/v1/radio/live-channels", nil, nil)
		return code
	}

	// Standalone: no RadioArchive in meta, and nobody sees the switcher.
	if m := meta(); m.RadioArchiveURL != "" || m.RadioArchiveName != "" {
		t.Errorf("standalone meta: %q %q, want neither", m.RadioArchiveURL, m.RadioArchiveName)
	}
	if show(e.user) || show(other) || show(e.admin) || serviceShows() {
		t.Error("standalone: a switcher shown")
	}
	if code := live(e.user); code != http.StatusNotFound {
		t.Errorf("standalone live channels: %d, want 404", code)
	}

	// Beside RadioArchive: every person, in no group and with no setting,
	// sees it; the service account doesn't. A switcher_everyone row left
	// from before (migration 43 deletes it) changes nothing.
	e.srv.RadioArchiveURL, e.srv.RadioArchiveName = "http://radio.example.test", "Radio"
	e.srv.LiveChannels = &livechannels.Client{URL: "http://127.0.0.1:1"}
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO settings (key, value) VALUES ('switcher_everyone', 'false') ON CONFLICT (key) DO UPDATE SET value = 'false'`); err != nil {
		t.Fatal(err)
	}
	if m := meta(); m.RadioArchiveURL != "http://radio.example.test" || m.RadioArchiveName != "Radio" {
		t.Errorf("combined meta: %q %q", m.RadioArchiveURL, m.RadioArchiveName)
	}
	if !show(e.user) || !show(other) || !show(e.admin) {
		t.Errorf("combined: user %v, other %v, admin %v; want all true", show(e.user), show(other), show(e.admin))
	}
	if serviceShows() {
		t.Error("combined: the service account sees the switcher")
	}
	// The fireground chip's list follows the switcher.
	if code := live(e.user); code != http.StatusOK {
		t.Errorf("combined live channels for a person: %d, want 200", code)
	}
	if code, _ := e.bearerJSON(http.MethodGet, "/api/v1/radio/live-channels", tok, nil); code != http.StatusForbidden {
		t.Errorf("combined live channels for the service account: %d, want 403", code)
	}

	// What chose who saw it is gone.
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/switcher"},
		{http.MethodPut, "/api/v1/admin/switcher"},
		{http.MethodPut, "/api/v1/admin/users/" + itoa(other.id) + "/switcher"},
	} {
		if code, _ := e.admin.call(c.method, c.path, map[string]any{"everyone": true, "sees_switcher": true}, nil); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: %d, want gone (404 or 405)", c.method, c.path, code)
		}
	}
	var users []map[string]any
	if code, _ := e.admin.call(http.MethodGet, "/api/v1/admin/users", nil, &users); code != http.StatusOK || len(users) == 0 {
		t.Fatalf("users: %d", code)
	}
	for _, u := range users {
		if _, ok := u["sees_switcher"]; ok {
			t.Errorf("%v: the users list still says sees_switcher", u["email"])
		}
	}
}

// A176's upgrade (R77f): migration 43 drops what only the group's choice
// read, the marks still waiting to move into it and the "Show the switcher
// to everyone" setting, and leaves every other setting alone.
func TestA176Upgrade(t *testing.T) {
	url := os.Getenv("PAGERARCHIVE_TEST_DATABASE_URL")
	if url == "" {
		if os.Getenv("PAGERARCHIVE_REQUIRE_DB") == "1" {
			t.Fatal("PAGERARCHIVE_TEST_DATABASE_URL is not set")
		}
		t.Skip("PAGERARCHIVE_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	count := func(sql string) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, sql).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
	}
	exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	sqlDB, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, os.DirFS("../store/migrations"), goose.WithLogger(goose.NopLogger()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 42); err != nil {
		t.Fatal(err)
	}
	// Made up: B's mark still waiting, everyone on, and another setting.
	exec(`INSERT INTO users (subject, email, email_key) VALUES (NULL, 'b@example.com', 'b@example.com')`)
	exec(`INSERT INTO switcher_marks_to_move (user_id) SELECT id FROM users WHERE email = 'b@example.com'`)
	exec(`INSERT INTO settings (key, value) VALUES ('switcher_everyone', 'true'), ('a176_other', 'kept')`)

	// The upgrade: what the API runs on start.
	st, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if n := count(`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'switcher_marks_to_move'`); n != 0 {
		t.Error("switcher_marks_to_move is still there")
	}
	if n := count(`SELECT count(*) FROM settings WHERE key = 'switcher_everyone'`); n != 0 {
		t.Error("the switcher_everyone setting is still there")
	}
	if n := count(`SELECT count(*) FROM settings WHERE key = 'a176_other'`); n != 1 {
		t.Error("another setting went too")
	}
	if n := count(`SELECT count(*) FROM users WHERE email = 'b@example.com'`); n != 1 {
		t.Error("the marked user went too")
	}

	// Down puts the table back, empty, and up again drops it.
	if _, err := provider.DownTo(ctx, 42); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM switcher_marks_to_move`); n != 0 {
		t.Errorf("down: %d waiting, want 0", n)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	exec(`DELETE FROM settings WHERE key = 'a176_other'`)
}
