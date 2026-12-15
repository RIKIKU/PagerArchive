package server

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/store"
)

const (
	// userSearches is how many searches one user's requests run at once (R33c,
	// ADR 0067). A page sends at most two together, its list and its
	// scrubber's counts.
	userSearches = 4
	// searchWait is how long a search over that waits for its turn before
	// it's refused.
	searchWait = 20 * time.Second
)

// The codes of a search that was stopped or refused (R33c).
const (
	CodeSearchTooSlow   = "search_too_slow"
	CodeTooManySearches = "too_many_searches"
)

// errTooManySearches: a user's other searches were still running after a
// search's wait for its turn.
var errTooManySearches = errors.New("too many searches at once")

// searchTurns shares out each user's searches. Only users with a search
// running or waiting are in it.
type searchTurns struct {
	mu    sync.Mutex
	users map[int64]*userTurns
}

type userTurns struct {
	running chan struct{}
	asked   int // searches running or waiting
}

// run runs fn as one of a user's searches, most of them at once. With that
// many running it waits for one to finish, for up to wait.
func (t *searchTurns) run(ctx context.Context, user int64, most int, wait time.Duration, fn func() error) error {
	t.mu.Lock()
	u := t.users[user]
	if u == nil {
		if t.users == nil {
			t.users = map[int64]*userTurns{}
		}
		u = &userTurns{running: make(chan struct{}, most)}
		t.users[user] = u
	}
	u.asked++
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if u.asked--; u.asked == 0 {
			delete(t.users, user)
		}
	}()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case u.running <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return errTooManySearches
	}
	defer func() { <-u.running }()
	return fn()
}

// asUserSearch runs a search as one of the signed-in user's, waiting for its
// turn for up to wait. However small the database pool, one user's searches
// leave a connection for everything else.
func (s *Server) asUserSearch(r *http.Request, wait time.Duration, fn func() error) error {
	if s.SearchWait > 0 {
		wait = min(wait, s.SearchWait)
	}
	most := max(1, min(userSearches, int(s.Store.Pool.Config().MaxConns)-1))
	return s.searches.run(r.Context(), currentUser(r).ID, most, wait, fn)
}

// searchFailed answers a search that failed. One stopped at its limit is a 422
// and one over the user's number a 429: neither is an answer that browsers,
// proxies or clients ask again for by themselves, as they may for a 408, 502,
// 503 or 504. Neither the log nor the answer holds the search (R70).
func (s *Server) searchFailed(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case s.abandoned(w, r, err):
	case errors.Is(err, store.ErrSearchTooSlow):
		s.Log.Warn("search stopped", "search", what, "reason", CodeSearchTooSlow)
		writeJSON(w, http.StatusUnprocessableEntity, Problem{Code: CodeSearchTooSlow,
			Error: "This search took too long, so it was stopped. Choose a shorter range of dates or a less common word, or try again."})
	case errors.Is(err, errTooManySearches):
		s.Log.Warn("search refused", "search", what, "reason", CodeTooManySearches)
		writeJSON(w, http.StatusTooManyRequests, Problem{Code: CodeTooManySearches,
			Error: "You already have several searches running. Wait for one to finish, then try again."})
	default:
		s.Log.Error("search failed", "search", what, "error", err.Error())
		problem(w, http.StatusInternalServerError, "search failed")
	}
}
