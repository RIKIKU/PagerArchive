package server

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/RIKIKU/PagerArchive/internal/accounts"
	"github.com/RIKIKU/PagerArchive/internal/features"
	"github.com/RIKIKU/PagerArchive/internal/store"
)

// Features being tried out (R94, ADR 0070): one "Who can see this?" setting
// for each, on the Features page. docs/features.md says how to put a new
// feature behind it.

// feature puts a route behind a feature: to anybody it isn't open to, the
// route answers exactly as one that doesn't exist. The server decides, on
// each request, so a change works at once.
func (s *Server) feature(key string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.Features.Open(r.Context(), key, currentUser(r)) {
			noSuchRoute(w, r)
			return
		}
		h(w, r)
	}
}

// featureAdmin puts a feature's own admin settings behind it. Admins (and
// service accounts, which read every admin setting) have them unless the
// feature is Off; anybody else it's open to is refused as from any admin
// page, and to the rest they don't exist.
func (s *Server) featureAdmin(key string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a := s.Features.Access(r.Context(), key)
		switch {
		case a == features.Off:
			noSuchRoute(w, r)
		case s.isAdmin(r):
			h(w, r)
		case s.Features.OpenAt(r.Context(), key, a, currentUser(r)):
			problem(w, http.StatusForbidden, "admins only")
		default:
			noSuchRoute(w, r)
		}
	}
}

// FeaturesPage is the Features page: each feature being tried out.
type FeaturesPage struct {
	Features []features.State `json:"features"`
}

// FeatureChange is the body of PUT /api/v1/admin/features/{key}.
type FeatureChange struct {
	Access features.Access `json:"access"`
}

func (s *Server) featuresFailed(w http.ResponseWriter, r *http.Request, what string, err error) {
	if s.abandoned(w, r, err) {
		return
	}
	s.Log.Error("features failed", "step", what, "error", store.SafeError(err))
	problem(w, http.StatusInternalServerError, "the features' settings can't be read or changed just now")
}

func (s *Server) getFeatures(w http.ResponseWriter, r *http.Request) {
	list, err := s.Features.List(r.Context())
	if err != nil {
		s.featuresFailed(w, r, "list", err)
		return
	}
	// A service account reads the settings, not who the testers are (R62a).
	if accounts.IsServiceAccount(currentUser(r)) {
		for i := range list {
			list[i].Testers = nil
		}
	}
	writeJSON(w, http.StatusOK, FeaturesPage{Features: list})
}

// writeFeature answers with one feature as it is now.
func (s *Server) writeFeature(w http.ResponseWriter, r *http.Request, key string) {
	list, err := s.Features.List(r.Context())
	if err != nil {
		s.featuresFailed(w, r, "list", err)
		return
	}
	for _, f := range list {
		if f.Key == key {
			writeJSON(w, http.StatusOK, f)
			return
		}
	}
	noSuchRoute(w, r)
}

func (s *Server) putFeature(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if _, ok := s.Features.Find(key); !ok {
		noSuchRoute(w, r)
		return
	}
	var req FeatureChange
	if !decodeIntegration(w, r, &req) {
		return
	}
	by := currentUser(r).ID
	from, err := s.Features.Set(r.Context(), key, req.Access, by)
	switch {
	case errors.Is(err, features.ErrAccess):
		problem(w, http.StatusUnprocessableEntity, "Choose who can see it: off, admins, chosen testers or everyone.")
		return
	case err != nil:
		s.featuresFailed(w, r, "change", err)
		return
	}
	// Who, from what, to what; the log line has when (R94).
	s.Log.Info("feature access changed", "feature", key, "by", by, "from", string(from), "to", string(req.Access))
	s.writeFeature(w, r, key)
}

// testerOf is the feature and person a testers route names; false once
// it has answered.
func (s *Server) testerOf(w http.ResponseWriter, r *http.Request) (string, int64, bool) {
	key := r.PathValue("key")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, ok := s.Features.Find(key); !ok || err != nil {
		noSuchRoute(w, r)
		return "", 0, false
	}
	return key, id, true
}

func (s *Server) putFeatureTester(w http.ResponseWriter, r *http.Request) {
	key, id, ok := s.testerOf(w, r)
	if !ok {
		return
	}
	by := currentUser(r).ID
	added, err := s.Features.AddTester(r.Context(), key, id, by)
	switch {
	case errors.Is(err, features.ErrNoPerson):
		problem(w, http.StatusUnprocessableEntity, "Only someone whose account is active can be chosen: not a service account.")
		return
	case err != nil:
		s.featuresFailed(w, r, "add tester", err)
		return
	}
	if added {
		s.Log.Info("feature tester added", "feature", key, "by", by, "user", id)
	}
	s.writeFeature(w, r, key)
}

func (s *Server) deleteFeatureTester(w http.ResponseWriter, r *http.Request) {
	key, id, ok := s.testerOf(w, r)
	if !ok {
		return
	}
	removed, err := s.Features.RemoveTester(r.Context(), key, id)
	if err != nil {
		s.featuresFailed(w, r, "remove tester", err)
		return
	}
	if removed {
		s.Log.Info("feature tester removed", "feature", key, "by", currentUser(r).ID, "user", id)
	}
	s.writeFeature(w, r, key)
}
