package client

// A191 (R15a, ADR 0065): the client checks SERVER_URL is PagerArchive,
// and keeps every page an answer PagerArchive never gives would have lost.

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/server"
)

// healthz answers GET /healthz as PagerArchive does, and says whether it
// did.
func healthz(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || r.URL.Path != "/healthz" {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok","app":"pagerarchive"}` + "\n"))
	return true
}

// otherApp answers everything as an unrelated web app does: 404, in HTML.
func otherApp(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte("<html><body><h1>Not Found</h1>\n<p>Another app.</p></body></html>"))
}

// logBuffer is a log the sender writes to while the test reads it.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// runSender runs a sender of b against url until stop says so or 5 s
// pass, and returns its log.
func runSender(t *testing.T, url string, hc *http.Client, b *Buffer, stop func(log string) bool) string {
	t.Helper()
	logs := &logBuffer{}
	s := &Sender{URL: url, Key: "a191-key", HTTP: hc, Buffer: b, Log: slog.New(slog.NewTextHandler(logs, nil)),
		MinBackoff: time.Millisecond, MaxBackoff: 20 * time.Millisecond, Version: "1.0.0"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for !stop(logs.String()) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	return logs.String()
}

// A server that answers the page's post with 404 (it isn't PagerArchive's
// ingest, whatever its /healthz said a moment before): the page stays,
// the client logs the clear error and checks SERVER_URL again, which then
// fails too; once PagerArchive answers, the page goes, and none is dropped.
func TestA191NotFoundKeepsThePage(t *testing.T) {
	var wrong atomic.Bool
	var checks, posts404 atomic.Int32
	var mu sync.Mutex
	var stored []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			checks.Add(1)
		}
		if wrong.Load() {
			if r.Method == http.MethodPost {
				posts404.Add(1)
			}
			otherApp(w, r)
			return
		}
		if healthz(w, r) {
			// From now on, the other app answers: as a name that reaches
			// two containers would, after the first check.
			if checks.Load() == 1 {
				wrong.Store(true)
			}
			return
		}
		var p Page
		_ = json.NewDecoder(r.Body).Decode(&p)
		mu.Lock()
		stored = append(stored, p.Text)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"outcome":"stored"}`))
	}))
	defer srv.Close()

	b := NewBuffer(10)
	b.Push(Page{Capcode: "0100001", Text: "QDA191 secret one"})
	b.Push(Page{Capcode: "0100001", Text: "QDA191 secret two"})
	log := runSender(t, srv.URL, srv.Client(), b, func(log string) bool {
		return strings.Contains(log, "SERVER_URL isn't a PagerArchive server") && checks.Load() >= 3
	})
	t.Logf("while the other app answered: %d post(s) got 404, %d check(s); client log:\n%s", posts404.Load(), checks.Load(), log)
	if posts404.Load() == 0 {
		t.Fatal("the client never posted to the server that answers 404")
	}
	if b.Len() != 2 {
		t.Errorf("%d page(s) buffered after 404s, want 2: a 404 lost a page", b.Len())
	}
	for _, want := range []string{
		`level=ERROR msg="SERVER_URL answered the page's post as PagerArchive never does`,
		`error="server returned 404"`,
		`level=ERROR msg="SERVER_URL isn't a PagerArchive server`,
		"server_url=" + srv.URL,
		`got="HTTP 404 text/html; charset=utf-8: <html><body><h1>Not Found</h1> <p>Another app.</p></body></html>"`,
		"pagerarchive-api",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the client's log hasn't %s", want)
		}
	}
	if strings.Contains(log, "dropped") || strings.Contains(log, "secret") {
		t.Error("the client's log says a page was dropped, or has page text")
	}

	// PagerArchive answers again: both go, in order.
	wrong.Store(false)
	checks.Store(10)
	log = runSender(t, srv.URL, srv.Client(), b, func(string) bool { return b.Len() == 0 })
	mu.Lock()
	defer mu.Unlock()
	if len(stored) != 2 || stored[0] != "QDA191 secret one" || stored[1] != "QDA191 secret two" {
		t.Errorf("stored %q, want both pages in order", stored)
	}
	if strings.Contains(log, "level=ERROR") {
		t.Errorf("errors with PagerArchive answering: %s", log)
	}
}

// The start-up check against an app that isn't PagerArchive: one clear
// error naming SERVER_URL and what came back, no page posted (so no key
// sent), and the pages kept.
func TestA191CheckFindsAnotherApp(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path+" key="+r.Header.Get("Authorization"))
		mu.Unlock()
		otherApp(w, r)
	}))
	defer srv.Close()

	b := NewBuffer(10)
	b.Push(Page{Capcode: "0100001", Text: "QDA191 secret page"})
	log := runSender(t, srv.URL, srv.Client(), b, func(log string) bool {
		return strings.Count(log, "SERVER_URL isn't a PagerArchive server") >= 2
	})
	t.Logf("client log:\n%s", log)
	mu.Lock()
	defer mu.Unlock()
	for _, r := range seen {
		if r != "GET /healthz key=" {
			t.Errorf("the other app got %q: only key-less checks of /healthz may reach it", r)
		}
	}
	if b.Len() != 1 {
		t.Errorf("%d page(s) buffered, want 1", b.Len())
	}
	first := strings.SplitN(log, "\n", 2)[0]
	for _, want := range []string{"level=ERROR", "server_url=" + srv.URL, `got="HTTP 404 text/html`, "pagerarchive-api"} {
		if !strings.Contains(first, want) {
			t.Errorf("the client's first line hasn't %s: %s", want, first)
		}
	}
	if strings.Contains(log, "secret") {
		t.Error("the client's log has page text")
	}
}

// The start-up check against PagerArchive's own API (its real handler):
// confirmed, quietly, and the page goes.
func TestA191CheckFindsPagerArchive(t *testing.T) {
	api := (&server.Server{Log: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))}).Handler()
	var posted atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/pages" {
			// The real ingest needs a database: a stand-in takes the page.
			posted.Add(1)
			_, _ = w.Write([]byte(`{"outcome":"stored","message_id":1}`))
			return
		}
		api.ServeHTTP(w, r)
	}))
	defer srv.Close()

	v, got := CheckServer(context.Background(), srv.Client(), srv.URL+"/", "1.0.0")
	if v != Confirmed {
		t.Fatalf("PagerArchive's /healthz: verdict %d, got %s", v, got)
	}
	t.Logf("PagerArchive's /healthz: %s", got)
	b := NewBuffer(10)
	b.Push(Page{Capcode: "0100001", Text: "QDA191 page"})
	log := runSender(t, srv.URL, srv.Client(), b, func(string) bool { return b.Len() == 0 })
	if posted.Load() != 1 || b.Len() != 0 {
		t.Errorf("posted %d, buffered %d", posted.Load(), b.Len())
	}
	if log != "" {
		t.Errorf("the client logged with PagerArchive answering: %s", log)
	}
}

// What each /healthz answer is taken for.
func TestA191Verdicts(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		ctype  string
		body   string
		want   Verdict
	}{
		{"PagerArchive", 200, "application/json", `{"status":"ok","app":"pagerarchive"}`, Confirmed},
		{"PagerArchive before it said its name", 200, "application/json", `{"status":"ok"}`, Older},
		{"another app's health", 200, "application/json", `{"status":"ok","version":"3.2"}`, NotPagerArchive},
		{"another app's name", 200, "application/json", `{"status":"ok","app":"other"}`, NotPagerArchive},
		{"a web page", 200, "text/html", `<html>OK</html>`, NotPagerArchive},
		{"not found", 404, "text/plain", `404 page not found`, NotPagerArchive},
		{"a sign-in wall", 401, "text/html", `<html>sign in</html>`, NotPagerArchive},
		{"a proxy with nothing behind it", 502, "text/html", `<html>Bad Gateway</html>`, Unreachable},
		{"busy", 503, "", ``, Unreachable},
		{"slow down", 429, "", ``, Unreachable},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c.ctype != "" {
				w.Header().Set("Content-Type", c.ctype)
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		if v, got := CheckServer(context.Background(), srv.Client(), srv.URL, ""); v != c.want {
			t.Errorf("%s: verdict %d, want %d (%s)", c.name, v, c.want, got)
		}
		srv.Close()
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing listens there now
	if v, got := CheckServer(context.Background(), http.DefaultClient, srv.URL, ""); v != Unreachable {
		t.Errorf("nothing listening: verdict %d (%s)", v, got)
	}
}

// Only PagerArchive's own refusals of the page drop it (400 or 422 with
// its error body, and clock_ahead); every other answer keeps it.
func TestA191OnlyPagerArchiveRejectionsDrop(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		body   string
		drops  bool
	}{
		{"a malformed page", 422, `{"error":"capcode must be 1 to 7 digits"}`, true},
		{"invalid JSON", 400, `{"error":"invalid JSON body"}`, true},
		{"clock ahead", 422, `{"error":"received_at is more than 60 s ahead of the server's clock","code":"clock_ahead"}`, true},
		{"not found", 404, `<html>Not Found</html>`, false},
		{"not found, in JSON", 404, `{"error":"not found"}`, false},
		{"wrong method", 405, ``, false},
		{"a proxy's 400", 400, `<html>Bad Request</html>`, false},
		{"a 422 without PagerArchive's body", 422, ``, false},
		{"another app's 200", 200, ``, false},
		{"another app's 201 in JSON", 201, `{"id":7}`, false},
		{"a key being rotated", 401, `{"error":"unknown or revoked API key"}`, false},
		{"a CLIENT_ID that doesn't match the key", 403, `{"error":"client_id doesn't match the API key"}`, false},
		{"too large for a proxy", 413, `<html>Too Large</html>`, false},
		{"busy", 503, ``, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if healthz(w, r) {
				return
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		s := &Sender{URL: srv.URL, Key: "k", HTTP: srv.Client(), Buffer: NewBuffer(1), Log: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))}
		_, res, _, _ := s.post(context.Background(), Page{Capcode: "0100001", Text: "QDA191"})
		if drops := res == rejected || res == clockAhead; drops != c.drops {
			t.Errorf("%s (%d): result %d, drops %v, want %v", c.name, c.status, res, drops, c.drops)
		}
		srv.Close()
	}
}

// A server that passes every check and answers every post 404: the wait
// doubles to MaxBackoff. A passed check doesn't start it again.
func TestA191BackoffGrowsThroughPassedChecks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthz(w, r) {
			otherApp(w, r)
		}
	}))
	defer srv.Close()
	b := NewBuffer(10)
	b.Push(Page{Capcode: "0000001", Text: "MADE UP PAGE", ReceivedAt: time.Now()})
	log := runSender(t, srv.URL, srv.Client(), b, func(log string) bool {
		return strings.Contains(log, "retry_in=20ms")
	})
	for _, want := range []string{"retry_in=1ms", "retry_in=2ms", "retry_in=4ms", "retry_in=8ms", "retry_in=16ms", "retry_in=20ms"} {
		if !strings.Contains(log, want) {
			t.Errorf("no post waited %s:\n%s", want, log)
		}
	}
	if b.Len() != 1 {
		t.Errorf("%d pages in memory, want the 1 kept", b.Len())
	}
}
