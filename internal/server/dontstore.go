package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/RIKIKU/PagerArchive/internal/dontstore"
	"github.com/RIKIKU/PagerArchive/internal/longjob"
	"github.com/RIKIKU/PagerArchive/internal/store"
)

// A template's "Don't store pages" (R96, ADR 0072): an admin's setting, and
// the deletion of the stored pages it covers, a long job (R91). Admins only;
// logged with the admin's ID, as other admin changes are. Counts only:
// never a page, its text or a capcode.

// ConfirmDelete is a change that would delete stored pages, refused until
// the admin confirms it (409, code confirm_delete_pages): Pages is how many.
type ConfirmDelete struct {
	Problem
	Pages int64 `json:"pages"`
}

// confirmDelete answers err with 409 and the count if it's a
// dontstore.ConfirmError, and says whether it did.
func confirmDelete(w http.ResponseWriter, err error) bool {
	var ce *dontstore.ConfirmError
	if !errors.As(err, &ce) {
		return false
	}
	msg := fmt.Sprintf("This deletes %d stored %s. Confirm to go ahead.", ce.Pages, plural(ce.Pages, "page", "pages"))
	writeJSON(w, http.StatusConflict, ConfirmDelete{Problem: Problem{Error: msg, Code: dontstore.CodeConfirm}, Pages: ce.Pages})
	return true
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// DontStoreChange turns a template's "Don't store pages" on or off. Turning
// it on needs Confirm, after the admin has seen the count the refusal gives.
type DontStoreChange struct {
	DontStore bool `json:"dont_store"`
	Confirm   bool `json:"confirm"`
}

// putTemplateDontStore is PUT /api/v1/admin/templates/{id}/dont-store (R96c).
func (s *Server) putTemplateDontStore(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in DontStoreChange
	if !decodeBody(w, r, &in) {
		return
	}
	by := currentUser(r).ID
	res, err := s.Catalog.SetTemplateDontStore(r.Context(), id, in.DontStore, in.Confirm, &by)
	if err != nil {
		s.catalogError(w, r, "template dont store", err)
		return
	}
	if res.Changed {
		s.Log.Info("template dont store changed", "template", id, "by", by, "ok", in.DontStore, "count", res.Pages)
		s.DontStore.Wake()
	}
	writeJSON(w, http.StatusOK, res)
}

// getDontStore is GET /api/v1/admin/dont-store (R96d): the deletion's state,
// how far it has got, its rate and time left while it runs.
func (s *Server) getDontStore(w http.ResponseWriter, r *http.Request) {
	if s.DontStore == nil {
		problem(w, http.StatusNotFound, "not found")
		return
	}
	st, err := s.DontStore.GetStatus(r.Context())
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.ErrorContext(r.Context(), "dont store status", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// POST /api/v1/admin/dont-store/{pause,resume,stop,start} (R96d).

func (s *Server) pauseDontStore(w http.ResponseWriter, r *http.Request) {
	s.dontStoreAction(w, r, "pause", func(ctx context.Context) (dontstore.Status, error) { return s.DontStore.Pause(ctx) },
		func(ctx context.Context, args ...any) { s.Log.InfoContext(ctx, "dont store deletion paused", args...) })
}

func (s *Server) resumeDontStore(w http.ResponseWriter, r *http.Request) {
	s.dontStoreAction(w, r, "resume", func(ctx context.Context) (dontstore.Status, error) { return s.DontStore.Resume(ctx) },
		func(ctx context.Context, args ...any) { s.Log.InfoContext(ctx, "dont store deletion resumed", args...) })
}

func (s *Server) stopDontStore(w http.ResponseWriter, r *http.Request) {
	s.dontStoreAction(w, r, "stop", func(ctx context.Context) (dontstore.Status, error) { return s.DontStore.Stop(ctx) },
		func(ctx context.Context, args ...any) { s.Log.InfoContext(ctx, "dont store deletion stopped", args...) })
}

func (s *Server) startDontStore(w http.ResponseWriter, r *http.Request) {
	by := currentUser(r).ID
	s.dontStoreAction(w, r, "start", func(ctx context.Context) (dontstore.Status, error) { return s.DontStore.StartAgain(ctx, &by) },
		func(ctx context.Context, args ...any) {
			s.Log.InfoContext(ctx, "dont store deletion started again", args...)
		})
}

// dontStoreAction does one: 200 with the status, or 409 with a code when
// the state doesn't allow it.
func (s *Server) dontStoreAction(w http.ResponseWriter, r *http.Request, op string,
	fn func(context.Context) (dontstore.Status, error), logged func(context.Context, ...any)) {
	if s.DontStore == nil {
		problem(w, http.StatusNotFound, "not found")
		return
	}
	st, err := fn(r.Context())
	var refusal *longjob.Refusal
	switch {
	case errors.As(err, &refusal):
		writeJSON(w, http.StatusConflict, Problem{Code: refusal.Code, Error: refusal.Message})
	case err != nil:
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.ErrorContext(r.Context(), "dont store deletion change", "op", op, "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "something went wrong; nothing was changed")
	default:
		logged(r.Context(), "by", currentUser(r).ID, "state", string(st.State), "done", st.Done, "total", st.Total)
		writeJSON(w, http.StatusOK, st)
	}
}

// ApproveOptions is an approval's optional body: confirm_delete, when the
// alias it adds or moves lands on a template whose pages aren't stored and
// the admin has seen how many stored pages that deletes (R96e).
type ApproveOptions struct {
	ConfirmDelete bool `json:"confirm_delete"`
}

// approveOptions reads an approval's optional body; an empty one is none.
func approveOptions(w http.ResponseWriter, r *http.Request) (ApproveOptions, bool) {
	var in ApproveOptions
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		problem(w, http.StatusBadRequest, "invalid JSON body")
		return in, false
	}
	return in, true
}

// dontStoreMetrics are the deletion's progress and state (R96d, R91), as
// retroactive redaction's are. Counts only, with no labels.
func (s *Server) dontStoreMetrics(m *exposition) {
	if s.DontStore == nil {
		return
	}
	p := s.DontStore.Progress.Snapshot()
	m.family("pagerarchive_dont_store_running", "gauge", "1 while stored pages a \"Don't store pages\" template covers are being deleted (R96d).")
	m.sample("pagerarchive_dont_store_running", nil, b2f(p.Running))
	m.family("pagerarchive_dont_store_state", "gauge", "The deletion's state (R96d): 0 idle, 1 running, 2 paused, 3 stopped.")
	m.sample("pagerarchive_dont_store_state", nil, float64(p.State.Code()))
	m.family("pagerarchive_dont_store_run_messages", "gauge", "Pages this deletion has to delete, counted when it started; the last one's while none runs (R96d).")
	m.sample("pagerarchive_dont_store_run_messages", nil, float64(p.Total))
	m.family("pagerarchive_dont_store_run_messages_done", "gauge", "Pages this deletion has deleted so far; the last one's while none runs (R96d).")
	m.sample("pagerarchive_dont_store_run_messages_done", nil, float64(p.Done))
	if !p.Started.IsZero() {
		m.family("pagerarchive_dont_store_run_started_timestamp_seconds", "gauge", "When this deletion, or the last one, started (R96d).")
		m.sample("pagerarchive_dont_store_run_started_timestamp_seconds", nil, float64(p.Started.Unix()))
	}
	m.family("pagerarchive_dont_store_messages_total", "counter", "Pages deleted by the deletion since the API started (R96d).")
	m.sample("pagerarchive_dont_store_messages_total", nil, float64(p.Count))
}
