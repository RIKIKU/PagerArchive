package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/RIKIKU/PagerArchive/internal/notify"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// Notifications on people's phones and browsers (R93-R93g, ADR 0069). Each
// person has one list, reads and changes only their own, and turns on only
// the browser they're signed in on.

// notifyFailed answers a request that failed: a refusal in its own words,
// anything else as a failure, logged.
func (s *Server) notifyFailed(w http.ResponseWriter, r *http.Request, what string, err error) {
	var refusal *notify.Refusal
	if errors.As(err, &refusal) {
		writeJSON(w, refusal.Status, Problem{Error: refusal.Msg, Code: refusal.Code})
		return
	}
	if s.abandoned(w, r, err) {
		return
	}
	s.Log.Error("notifications failed", "step", what, "error", store.SafeError(err))
	problem(w, http.StatusInternalServerError, "notifications failed")
}

// browserSession is the hash of the browser session a request came with;
// nil for a bearer token, which has none.
func browserSession(r *http.Request) []byte {
	if _, ok := tokenExpiry(r); ok {
		return nil
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	return store.HashKey(c.Value)
}

func (s *Server) getNotifications(w http.ResponseWriter, r *http.Request) {
	l, err := s.Notifications.List(r.Context(), currentUser(r).ID, browserSession(r))
	if err != nil {
		s.notifyFailed(w, r, "list", err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) searchNotifications(w http.ResponseWriter, r *http.Request) {
	out, err := s.Notifications.Search(r.Context(), currentUser(r).ID, r.URL.Query().Get("q"))
	if err != nil {
		s.notifyFailed(w, r, "search", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// NotificationEntry is a new entry's ID.
type NotificationEntry struct {
	ID int64 `json:"id"`
}

func (s *Server) addNotification(w http.ResponseWriter, r *http.Request) {
	var req notify.Add
	if !decodeIntegration(w, r, &req) {
		return
	}
	id, err := s.Notifications.AddEntry(r.Context(), currentUser(r).ID, req)
	if err != nil {
		s.notifyFailed(w, r, "add", err)
		return
	}
	writeJSON(w, http.StatusCreated, NotificationEntry{ID: id})
}

// notificationPause is an entry's switch.
type notificationPause struct {
	Paused bool `json:"paused"`
}

func (s *Server) pauseNotification(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req notificationPause
	if !decodeIntegration(w, r, &req) {
		return
	}
	n, err := s.Store.PauseNotificationEntry(r.Context(), db.PauseNotificationEntryParams{Paused: req.Paused, ID: id, UserID: currentUser(r).ID})
	s.changedOne(w, r, "pause", n, err)
}

func (s *Server) removeNotification(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	n, err := s.Store.RemoveNotificationEntry(r.Context(), db.RemoveNotificationEntryParams{ID: id, UserID: currentUser(r).ID})
	s.changedOne(w, r, "remove", n, err)
}

func (s *Server) changedOne(w http.ResponseWriter, r *http.Request, what string, n int64, err error) {
	switch {
	case err != nil:
		s.notifyFailed(w, r, what, err)
	case n == 0:
		problem(w, http.StatusNotFound, "That isn't on your list any more.")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

type largeEventNotifications struct {
	On bool `json:"on"`
}

func (s *Server) putLargeEventNotifications(w http.ResponseWriter, r *http.Request) {
	var req largeEventNotifications
	if !decodeIntegration(w, r, &req) {
		return
	}
	if err := s.Store.SetLargeEventNotifications(r.Context(), db.SetLargeEventNotificationsParams{UserID: currentUser(r).ID, LargeEvents: req.On}); err != nil {
		s.notifyFailed(w, r, "large events", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) putNotificationDevice(w http.ResponseWriter, r *http.Request) {
	session := browserSession(r)
	if session == nil {
		problem(w, http.StatusBadRequest, "Only a browser that's signed in can be turned on.")
		return
	}
	var req notify.TurnOn
	if !decodeIntegration(w, r, &req) {
		return
	}
	if err := s.Notifications.TurnOnDevice(r.Context(), currentUser(r).ID, session, req); err != nil {
		s.notifyFailed(w, r, "turn on", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteNotificationDevice(w http.ResponseWriter, r *http.Request) {
	if session := browserSession(r); session != nil {
		if _, err := s.Store.DeleteNotificationDeviceOf(r.Context(), session); err != nil {
			s.notifyFailed(w, r, "turn off", err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// clearNotificationRemovals is "OK" on the notice that entries went with
// their alias (R93b).
func (s *Server) clearNotificationRemovals(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.ClearNotificationRemovals(r.Context(), currentUser(r).ID); err != nil {
		s.notifyFailed(w, r, "clear removals", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// NotificationSettings are the admins' settings for notifications (R93c).
type NotificationSettings struct {
	DelayMinutes int `json:"delay_minutes"`
}

func (s *Server) getNotificationSettings(w http.ResponseWriter, r *http.Request) {
	n, err := notify.Delay(r.Context(), s.Store.Queries)
	if err != nil {
		s.notifyFailed(w, r, "settings", err)
		return
	}
	writeJSON(w, http.StatusOK, NotificationSettings{DelayMinutes: n})
}

func (s *Server) putNotificationSettings(w http.ResponseWriter, r *http.Request) {
	var req NotificationSettings
	if !decodeIntegration(w, r, &req) {
		return
	}
	if err := notify.SetDelay(r.Context(), s.Store.Queries, req.DelayMinutes); err != nil {
		if errors.Is(err, notify.ErrDelay) {
			problem(w, http.StatusUnprocessableEntity, fmt.Sprintf("The delay must be a whole number of minutes from %d to %d.", notify.MinDelay, notify.MaxDelay))
			return
		}
		s.notifyFailed(w, r, "settings", err)
		return
	}
	s.Log.Info("notification delay changed", "by", currentUser(r).ID, "minutes", req.DelayMinutes)
	writeJSON(w, http.StatusOK, req)
}

// EventAreaNames names the areas a large event's pages are in, for its
// notification (R93d): those of the profile's first layer that has any, with
// the layer's label before each ("District Example 1").
func (s *Server) EventAreaNames(ctx context.Context, id int64) ([]string, error) {
	refs, err := s.eventAreas(ctx, []int64{id})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range refs[id] {
		if a.Layer != refs[id][0].Layer {
			break
		}
		for _, l := range s.shownAreas() {
			if l.ID == a.Layer {
				out = append(out, l.Label+" "+a.Name)
			}
		}
	}
	return out, nil
}

// replaceSession is a new sign-in in a browser that had a session: as the
// same person, a device they turned on stays on; as somebody else, it's
// turned off, so they don't get the last person's notifications (R93f).
func (s *Server) replaceSession(r *http.Request, token string) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" || c.Value == token {
		return
	}
	old := store.HashKey(c.Value)
	err = s.Store.MoveNotificationDevice(r.Context(), db.MoveNotificationDeviceParams{OldHash: old, NewHash: store.HashKey(token)})
	if err == nil {
		_, err = s.Store.DeleteNotificationDeviceOf(r.Context(), old)
	}
	if err != nil {
		s.Log.Error("sign-in: this browser's notifications", "error", store.SafeError(err))
	}
}
