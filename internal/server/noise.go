package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/noise"
	"github.com/RIKIKU/PagerArchive/internal/store"
)

// noiseListMax is how many quarantined pages Administration lists at once.
const noiseListMax = 500

// NoiseDiscard is GET /api/v1/admin/noise (R35i): the setting, the rule's
// numbers, and the quarantine, newest first.
type NoiseDiscard struct {
	Discard bool `json:"discard"`
	// Since is when discarding was last turned on, while it's on.
	Since   *time.Time `json:"since"`
	Earlier bool       `json:"earlier"`
	// HoldMinutes: a page is decided this long after its sent time;
	// KeepDays: a discarded page stays this long in quarantine;
	// MinListening: other receivers that must have been listening.
	HoldMinutes  int                 `json:"hold_minutes"`
	KeepDays     int                 `json:"keep_days"`
	MinListening int                 `json:"min_listening"`
	Total        int64               `json:"total"`
	Pages        []noise.Quarantined `json:"pages"`
}

// NoiseDiscardChange is the body of PUT /api/v1/admin/noise.
type NoiseDiscardChange struct {
	Discard bool `json:"discard"`
	Earlier bool `json:"earlier"`
}

func (s *Server) getNoise(w http.ResponseWriter, r *http.Request) {
	if s.Noise == nil {
		problem(w, http.StatusNotFound, "not found")
		return
	}
	set, err := s.Noise.GetSetting(r.Context())
	var pages []noise.Quarantined
	var total int64
	if err == nil {
		pages, total, err = s.Noise.List(r.Context(), noiseListMax)
	}
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.ErrorContext(r.Context(), "discarded noise", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	out := NoiseDiscard{Discard: set.Discard, Earlier: set.Discard && set.Earlier,
		HoldMinutes: int(noise.Hold / time.Minute), KeepDays: int(noise.Keep / (24 * time.Hour)), MinListening: noise.MinListening,
		Total: total, Pages: pages}
	if set.Discard {
		since := set.Since
		out.Since = &since
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) putNoise(w http.ResponseWriter, r *http.Request) {
	if s.Noise == nil {
		problem(w, http.StatusNotFound, "not found")
		return
	}
	var req NoiseDiscardChange
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		problem(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	set, err := s.Noise.SetDiscard(r.Context(), req.Discard, req.Discard && req.Earlier)
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.ErrorContext(r.Context(), "discarded noise", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "couldn't save")
		return
	}
	s.Log.Info("discarding probably noise changed", "user", currentUser(r).ID, "discard", set.Discard, "earlier", set.Earlier)
	s.getNoise(w, r)
}

func (s *Server) restoreNoise(w http.ResponseWriter, r *http.Request) {
	if s.Noise == nil {
		problem(w, http.StatusNotFound, "not found")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		problem(w, http.StatusNotFound, "not found")
		return
	}
	ok, err := s.Noise.Restore(r.Context(), id, currentUser(r).ID)
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.ErrorContext(r.Context(), "restore discarded page", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "couldn't restore")
		return
	}
	if !ok {
		problem(w, http.StatusNotFound, "That page isn't in the quarantine: it was restored already, or removed for good.")
		return
	}
	s.Log.Info("discarded page restored", "user", currentUser(r).ID, "message", id)
	writeJSON(w, http.StatusOK, map[string]int64{"id": id})
}

// noiseMetrics adds R35i's families to m, for every client.
func (s *Server) noiseMetrics(r *http.Request, m *exposition, clients []string) {
	if s.Noise == nil {
		return
	}
	counts := s.Noise.Counts()
	m.family("pagerarchive_noise_discarded_total", "counter", "Pages discarded as probably noise since the API started, by the receiver that heard them (R35i).")
	for _, id := range clients {
		m.sample("pagerarchive_noise_discarded_total", labels{"client", id}, float64(counts[id]))
	}
	set, err := s.Noise.GetSetting(r.Context())
	if err != nil {
		s.Log.Error("metrics: discarding probably noise", "error", store.SafeError(err))
		return
	}
	m.family("pagerarchive_noise_discard_enabled", "gauge", "1 while an admin has discarding probably noise turned on, 0 while it's off (R35i).")
	m.sample("pagerarchive_noise_discard_enabled", nil, b2f(set.Discard))
}
