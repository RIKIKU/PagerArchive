package notify

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/RIKIKU/PagerArchive/internal/pipeline"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// Each entry's filter by event category (R93j, ADR 0069's addition of
// 2026-12-22). An entry keeps the categories unticked, so one with none
// sends everything, and a category the network profile adds later is ticked
// for every entry without anything written.

// Categories are the network profile's event categories (R5), in its order:
// the ticks an entry's filter offers. "Other" isn't one: a page in no
// category always passes.
func (s *Service) Categories() []string {
	out := []string{}
	if s == nil || s.Network == nil {
		return out
	}
	for _, c := range s.Network.Categories {
		if !slices.Contains(out, c.Name) {
			out = append(out, c.Name)
		}
	}
	return out
}

// pageCategory is the category a filter is asked about for a page: its
// event type's, as integrations and reports have it (pipeline.Category), or
// nil when it has no event type or one in no category, which every filter
// passes (R93j).
func (s *Service) pageCategory(ctx context.Context, q *db.Queries, messageID int64) (*string, error) {
	t, err := q.NotificationEventType(ctx, messageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, store.SafeErr("event type", err)
	}
	return Category(s.Categories(), s.category, t), nil
}

func (s *Service) category(code string) string {
	if s.Network == nil {
		return "Other"
	}
	return pipeline.Category(s.Network, code)
}

// Category is what an entry's filter is asked about, for a page with event
// type t: nil (every filter passes) when there's no type, or when its
// category isn't one of the profile's.
func Category(categories []string, of func(string) string, t *string) *string {
	if t == nil || *t == "" {
		return nil
	}
	c := of(*t)
	if !slices.Contains(categories, c) {
		return nil
	}
	return &c
}

// validOff checks the unticked categories asked for: each one of the
// profile's, each once, in the profile's order.
func (s *Service) validOff(off []string) ([]string, error) {
	known := s.Categories()
	for _, c := range off {
		if !slices.Contains(known, c) {
			return nil, refuse(http.StatusUnprocessableEntity, "bad_category", "There's no event type called "+quote(c)+". Reload the page and try again.")
		}
	}
	out := []string{}
	for _, c := range known {
		if slices.Contains(off, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

func quote(s string) string {
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	return "“" + s + "”"
}

// stillOff is the stored unticked categories that are still the profile's:
// one it has dropped or renamed counts for nothing.
func (s *Service) stillOff(off []string) []string {
	out := []string{}
	for _, c := range s.Categories() {
		if slices.Contains(off, c) {
			out = append(out, c)
		}
	}
	return out
}

// Filter is an entry's filter, as the page sends it.
type Filter struct {
	CategoriesOff []string `json:"categories_off"`
}

// SetFilter changes one of a person's entries' filters. It reports whether
// the entry is theirs.
func (s *Service) SetFilter(ctx context.Context, userID, entryID int64, f Filter) (bool, error) {
	off, err := s.validOff(f.CategoriesOff)
	if err != nil {
		return false, err
	}
	n, err := s.Store.FilterNotificationEntry(ctx, db.FilterNotificationEntryParams{CategoriesOff: off, ID: entryID, UserID: userID})
	if err != nil {
		return false, store.SafeErr("filter entry", err)
	}
	return n > 0, nil
}
