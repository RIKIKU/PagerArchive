package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/livechannels"
)

// A173 (R92g): /metrics shows the list's age (since the API started asking,
// before a good answer), its size, the last good answer's time and the
// failures by reason; standalone it shows none of them.
func TestA173LiveChannelsMetrics(t *testing.T) {
	var answer atomic.Int32
	answer.Store(http.StatusInternalServerError)
	radio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code := int(answer.Load()); code != http.StatusOK {
			http.Error(w, "down", code)
			return
		}
		_, _ = w.Write([]byte(`{"channels":[508,7],"as_of":"2026-11-30T10:00:00Z"}`))
	}))
	defer radio.Close()
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	c := &livechannels.Client{URL: radio.URL, Now: func() time.Time { return now }}
	s := &Server{Now: func() time.Time { return now }}
	scrape := func() string {
		var b strings.Builder
		s.liveChannelsMetrics(&exposition{w: &b})
		return b.String()
	}
	if got := scrape(); got != "" {
		t.Fatalf("standalone: %q, want nothing", got)
	}
	s.LiveChannels = c
	c.Fetch(context.Background()) // a 500, before any good answer
	now = now.Add(90 * time.Second)
	got := scrape()
	for _, want := range []string{
		"pagerarchive_live_channels_age_seconds 90\n",
		`pagerarchive_live_channels_fetch_failures_total{reason="status"} 1` + "\n",
		`pagerarchive_live_channels_fetch_failures_total{reason="unreachable"} 0` + "\n",
		`pagerarchive_live_channels_fetch_failures_total{reason="invalid"} 0` + "\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("before a good answer: no %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "pagerarchive_live_channels_listed") || strings.Contains(got, "last_success") {
		t.Errorf("before a good answer: a list's metrics in\n%s", got)
	}
	answer.Store(http.StatusOK)
	c.Fetch(context.Background())
	now = now.Add(30 * time.Second)
	got = scrape()
	for _, want := range []string{
		"pagerarchive_live_channels_age_seconds 30\n",
		"pagerarchive_live_channels_listed 2\n",
		"pagerarchive_live_channels_last_success_timestamp_seconds 1796032890\n", // 10:01:30 UTC
		`pagerarchive_live_channels_fetch_failures_total{reason="status"} 1` + "\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("after a good answer: no %q in\n%s", want, got)
		}
	}
	t.Logf("A173: metrics:\n%s", got)
}
