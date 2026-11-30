package server

import (
	"net/http"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/accounts"
	"github.com/RIKIKU/PagerArchive/internal/livechannels"
	"github.com/RIKIKU/PagerArchive/internal/store"
)

// LiveChannels is GET /api/v1/radio/live-channels's answer (R92g): the
// radio's last good list of live channels, or null before one (the browser
// then links every channel: failing open).
type LiveChannels struct {
	Channels []int64   `json:"channels"`
	AsOf     time.Time `json:"as_of,omitzero"`
}

// getLiveChannels gives the list to those who see the Listen link (R77f,
// R92a): 404 standalone, 403 for anyone else. It never waits on the radio.
func (s *Server) getLiveChannels(w http.ResponseWriter, r *http.Request) {
	if s.RadioArchiveURL == "" || s.LiveChannels == nil {
		problem(w, http.StatusNotFound, "PagerArchive stands alone: there's no radio beside it")
		return
	}
	u := currentUser(r)
	if accounts.IsServiceAccount(u) {
		problem(w, http.StatusForbidden, "the radio's channels are only for those who see the switcher")
		return
	}
	show, err := s.showSwitcher(r.Context(), u)
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("switcher", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	if !show {
		problem(w, http.StatusForbidden, "the radio's channels are only for those who see the switcher")
		return
	}
	last := s.LiveChannels.Last()
	out := LiveChannels{}
	if last.Known {
		out.Channels, out.AsOf = last.Channels, last.AsOf
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// liveChannelsMetrics are the radio's list's health (R92g), with
// RADIOARCHIVE_URL set only.
func (s *Server) liveChannelsMetrics(m *exposition) {
	if s.LiveChannels == nil {
		return
	}
	last := s.LiveChannels.Last()
	now := s.Now()
	since := last.Since
	if last.Known {
		since = last.OKAt
	}
	if !since.IsZero() {
		m.family("pagerarchive_live_channels_age_seconds", "gauge", "How old the radio's last good list of live channels is; before one, how long the API has been asking (R92g).")
		m.sample("pagerarchive_live_channels_age_seconds", nil, max(0, now.Sub(since).Seconds()))
	}
	if last.Known {
		m.family("pagerarchive_live_channels_last_success_timestamp_seconds", "gauge", "When the radio last gave a good list of live channels (R92g).")
		m.sample("pagerarchive_live_channels_last_success_timestamp_seconds", nil, float64(last.OKAt.UnixMilli())/1000)
		m.family("pagerarchive_live_channels_listed", "gauge", "The channels on the radio's last good list of live channels (R92g).")
		m.sample("pagerarchive_live_channels_listed", nil, float64(len(last.Channels)))
	}
	m.family("pagerarchive_live_channels_fetch_failures_total", "counter", "Asks for the radio's live channels that gave no good list since the API started, by reason (R92g).")
	for _, reason := range livechannels.Reasons {
		m.sample("pagerarchive_live_channels_fetch_failures_total", labels{"reason", reason}, float64(last.Failures[reason]))
	}
}
