package livechannels

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// radio is a stand-in for the radio's live-channels endpoint (A173): it
// answers with whatever answer is set to now.
type radio struct {
	mu     sync.Mutex
	answer func(w http.ResponseWriter, r *http.Request)
	asked  int
}

func (r *radio) set(f func(w http.ResponseWriter, r *http.Request)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answer = f
}

func (r *radio) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	f := r.answer
	r.asked++
	r.mu.Unlock()
	if req.URL.Path != Path {
		http.NotFound(w, req)
		return
	}
	f(w, req)
}

func body(cc, s string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if cc != "" {
			w.Header().Set("Cache-Control", cc)
		}
		_, _ = w.Write([]byte(s))
	}
}

const good = `{"channels":[508,540,508,7],"as_of":"2026-11-30T10:00:00Z","extra":true}`

func standIn(t *testing.T) (*radio, *Client) {
	t.Helper()
	r := &radio{}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return r, &Client{URL: srv.URL, Timeout: 300 * time.Millisecond}
}

// A173: before any answer there's no list; a good answer is the list, each
// number once, with its as_of.
func TestA173GoodAnswerIsTheList(t *testing.T) {
	r, c := standIn(t)
	if s := c.Last(); s.Known || s.Channels != nil {
		t.Fatalf("before any answer: %+v, want no list", s)
	}
	r.set(body("", good))
	if next := c.Fetch(context.Background()); next != DefaultEvery {
		t.Errorf("no max-age: asks again after %s, want %s", next, DefaultEvery)
	}
	s := c.Last()
	if !s.Known || !slices.Equal(s.Channels, []int64{508, 540, 7}) || !s.AsOf.Equal(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("after a good answer: %+v, want 508, 540, 7 as of 10:00", s)
	}
	t.Logf("A173: good answer: %v as of %s", s.Channels, s.AsOf.Format(time.RFC3339))
	// An empty list is a good answer: nothing live.
	r.set(body("", `{"channels":[],"as_of":"2026-11-30T10:02:00+11:00"}`))
	c.Fetch(context.Background())
	if s := c.Last(); !s.Known || len(s.Channels) != 0 || s.Channels == nil {
		t.Fatalf("an empty list: %+v, want known and empty", s)
	}
}

// A173: each bad answer counts one failure of its reason and keeps the last
// good list.
func TestA173FailuresKeepTheLastGoodList(t *testing.T) {
	r, c := standIn(t)
	r.set(body("", good))
	c.Fetch(context.Background())
	huge := `{"as_of":"2026-11-30T10:00:00Z","channels":[` + strings.Repeat("1,", MaxBody/2) + `1]}`
	many := make([]string, MaxChannels+1)
	for i := range many {
		many[i] = fmt.Sprint(i)
	}
	cases := []struct {
		name, reason string
		answer       func(w http.ResponseWriter, r *http.Request)
	}{
		{"500", ReasonStatus, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", 500) }},
		{"302", ReasonStatus, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) }},
		{"slower than the timeout", ReasonUnreachable, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}},
		{"not JSON", ReasonInvalid, body("", `<html>radio</html>`)},
		{"an array", ReasonInvalid, body("", `[508]`)},
		{"channels missing", ReasonInvalid, body("", `{"as_of":"2026-11-30T10:00:00Z"}`)},
		{"channels null", ReasonInvalid, body("", `{"channels":null,"as_of":"2026-11-30T10:00:00Z"}`)},
		{`"508"`, ReasonInvalid, body("", `{"channels":["508"],"as_of":"2026-11-30T10:00:00Z"}`)},
		{"5.5", ReasonInvalid, body("", `{"channels":[5.5],"as_of":"2026-11-30T10:00:00Z"}`)},
		{"-1", ReasonInvalid, body("", `{"channels":[-1],"as_of":"2026-11-30T10:00:00Z"}`)},
		{"1e3", ReasonInvalid, body("", `{"channels":[1e3],"as_of":"2026-11-30T10:00:00Z"}`)},
		{"1000000000", ReasonInvalid, body("", `{"channels":[1000000000],"as_of":"2026-11-30T10:00:00Z"}`)},
		{"10,001 numbers", ReasonInvalid, body("", `{"channels":[`+strings.Join(many, ",")+`],"as_of":"2026-11-30T10:00:00Z"}`)},
		{"as_of missing", ReasonInvalid, body("", `{"channels":[1]}`)},
		{"as_of not RFC 3339", ReasonInvalid, body("", `{"channels":[1],"as_of":"30/11/2026 10:00"}`)},
		{"over 64 KiB", ReasonInvalid, body("", huge)},
	}
	want := map[string]uint64{}
	for _, tc := range cases {
		r.set(tc.answer)
		if next := c.Fetch(context.Background()); next != DefaultRetry {
			t.Errorf("%s: asks again after %s, want %s", tc.name, next, DefaultRetry)
		}
		want[tc.reason]++
		s := c.Last()
		if !s.Known || !slices.Equal(s.Channels, []int64{508, 540, 7}) {
			t.Errorf("%s: %+v, want the last good list kept", tc.name, s)
		}
		if s.Failures[tc.reason] != want[tc.reason] {
			t.Errorf("%s: failures %v, want %s counted (%v)", tc.name, s.Failures, tc.reason, want)
		}
	}
	// No server at all.
	c.URL = "http://127.0.0.1:1"
	c.Fetch(context.Background())
	want[ReasonUnreachable]++
	if s := c.Last(); s.Failures[ReasonUnreachable] != want[ReasonUnreachable] || !slices.Equal(s.Channels, []int64{508, 540, 7}) {
		t.Errorf("no server: %+v", s)
	}
	t.Logf("A173: %d bad answers kept 508, 540, 7; failures %v", len(cases)+1, c.Last().Failures)
}

// A173: the list is read at once while an ask hangs.
func TestA173LastNeverWaits(t *testing.T) {
	r, c := standIn(t)
	c.Timeout = 3 * time.Second
	r.set(body("", good))
	c.Fetch(context.Background())
	release := make(chan struct{})
	r.set(func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	})
	done := make(chan struct{})
	go func() { c.Fetch(context.Background()); close(done) }()
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	s := c.Last()
	if took := time.Since(start); took > 50*time.Millisecond || !slices.Equal(s.Channels, []int64{508, 540, 7}) {
		t.Errorf("while an ask hangs: %+v after %s", s, took)
	}
	close(release)
	<-done
}

// A173: max-age shorter than Every is followed, but never under the floor.
func TestA173CacheControl(t *testing.T) {
	r, c := standIn(t)
	for _, tc := range []struct {
		cc   string
		want time.Duration
	}{
		{"public, max-age=60", 60 * time.Second},
		{"max-age=1", DefaultFloor},
		{"max-age=600", DefaultEvery},
		{"no-store", DefaultEvery},
		{"max-age=junk", DefaultEvery},
	} {
		r.set(body(tc.cc, good))
		if got := c.Fetch(context.Background()); got != tc.want {
			t.Errorf("Cache-Control %q: asks again after %s, want %s", tc.cc, got, tc.want)
		}
	}
}

// A173: Run asks at once, then as Fetch says, and stops with its context.
func TestA173RunAsksAgain(t *testing.T) {
	r, c := standIn(t)
	c.Floor = 20 * time.Millisecond
	r.set(body("max-age=1", good))
	c.Every = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		n := r.asked
		r.mu.Unlock()
		if n >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("asked %d times in 5 s", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if s := c.Last(); !s.Known || s.Since.IsZero() {
		t.Errorf("after Run: %+v", s)
	}
}
