package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/accounts"
	"github.com/RIKIKU/PagerArchive/internal/catalog"
	"github.com/RIKIKU/PagerArchive/internal/geocode"
	"github.com/RIKIKU/PagerArchive/internal/ingest"
	"github.com/RIKIKU/PagerArchive/internal/live"
	"github.com/RIKIKU/PagerArchive/internal/pipeline"
	"github.com/RIKIKU/PagerArchive/internal/profile"
	"github.com/RIKIKU/PagerArchive/internal/search"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	pageSize    = 50
	maxPageSize = 200
	jobLimit    = 500
)

// isAdmin reports whether the request sees what admins see: an admin's, or a
// service account's, which reads as an admin does but changes nothing and
// is refused personal details (serviceGate, R62a).
func (s *Server) isAdmin(r *http.Request) bool {
	u := currentUser(r)
	return u.Role == accounts.RoleAdmin || accounts.IsServiceAccount(u)
}

func (s *Server) adminOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAdmin(r) {
			problem(w, http.StatusForbidden, "admins only")
			return
		}
		h(w, r)
	}
}

// Message is a message as the browser sees it.
type Message struct {
	ID          int64     `json:"id"`
	Capcode     string    `json:"capcode"`
	Text        string    `json:"text"`         // stored text, marker included
	DisplayText string    `json:"display_text"` // as a pager shows it: no marker (R31, A10)
	Priority    *string   `json:"priority"`
	Heartbeat   bool      `json:"heartbeat"`
	SentAt      time.Time `json:"sent_at"`
	AliasID     *int64    `json:"alias_id"` // for the alias view (R35d)
	Alias       *string   `json:"alias"`
	Agency      *string   `json:"agency"`
	Icon        *string   `json:"icon"` // its template's icon URL, or null (R66)
	Colour      *string   `json:"colour"`
	Ignored     bool      `json:"ignored"`
	Category    *string   `json:"category"` // report category of event_type (R38)
	// ProbablyNoise: heard by one receiver only while another was
	// receiving, matched no format, and its capcode has no other page
	// (R35h). Shown to everyone; nothing else treats the page differently.
	ProbablyNoise bool `json:"probably_noise"`

	Format      *string  `json:"format"`
	JobNumber   *string  `json:"job_number"`
	EventType   *string  `json:"event_type"`
	Description *string  `json:"description"`
	Address     *string  `json:"address"`
	Locality    *string  `json:"locality"`
	GridRef     *string  `json:"grid_ref"`
	CallSign    *string  `json:"call_sign"`
	Units       []string `json:"units"`
	CallSigns   []string `json:"call_signs"` // R8, ADR 0047: apart from units
	// FiregroundChannels are the fireground channels it names (R92a), in text
	// order; null for none.
	FiregroundChannels []int32           `json:"fireground_channels"`
	Extra              map[string]any    `json:"extra"`
	Labels             map[string]string `json:"labels"` // field -> display label (R9, P3)
	// FieldNames are what its agency profile calls its extra fields (R9),
	// for those it names: shown in place of the machine name.
	FieldNames map[string]string `json:"field_names,omitempty"`

	Location *Location `json:"location"` // null when not placed (R24-R25)
	// Areas are the areas the message is in, one of each layer at most, in
	// the profile's order (R88a, R88b): derived from where it's placed, not a
	// field (P3). Left out when it's in none: no location, in no area, or the
	// network profile names none.
	Areas []AreaRef `json:"areas,omitempty"`
	// Station is where a page that isn't placed (Location null) is shown on
	// the map, because its alias names that station (R35j, ADR 0061): matched
	// as the API answers, never stored. Left out otherwise.
	Station *StationRef `json:"station,omitempty"`

	Flags      *Flags      `json:"flags,omitempty"`      // admins only (R35c)
	Note       *string     `json:"note,omitempty"`       // its note in the album listed (R82f)
	Receptions []Reception `json:"receptions,omitempty"` // detail view only
}

// StationRef is the station a page is shown at on the map (R35j).
type StationRef struct {
	Name string  `json:"name"`
	Lon  float64 `json:"lon"`
	Lat  float64 `json:"lat"`
}

// Location is where a message is placed and from what: "address",
// "street" (no house number, or the number isn't in the dataset; shown as
// approximate, section 14) or "grid" (R25).
type Location struct {
	Lon         float64 `json:"lon"`
	Lat         float64 `json:"lat"`
	Source      string  `json:"source"`
	Approximate bool    `json:"approximate"`
}

// Flags are shown to admins only (R35c).
type Flags struct {
	ParseFailed      bool `json:"parse_failed"`
	AddressUnsplit   bool `json:"address_unsplit"`
	LocationMismatch bool `json:"location_mismatch"`
}

// Reception is one client's receive time. Client names may reveal where
// receivers are, so only admins see them (R39; ADR 0003). Text is the
// copy's own text when it was a near duplicate that differs from the
// message's (R19a): redacted as the message's is (P1), and shown to whoever
// sees the message.
type Reception struct {
	Client     string    `json:"client"`
	ReceivedAt time.Time `json:"received_at"`
	Text       *string   `json:"text,omitempty"`
}

func (s *Server) toMessage(m db.SearchMessagesRow, admin bool) Message {
	out := Message{
		ID: m.ID, Capcode: m.Capcode, Text: m.Text, DisplayText: m.Text, Priority: m.Priority,
		Heartbeat: m.Heartbeat, SentAt: m.SentAt.UTC(), AliasID: m.AliasID, Alias: m.AliasName, Agency: m.Agency,
		Icon: iconURL(m.IconSha256), Colour: m.Colour, Ignored: m.AliasIgnored, ProbablyNoise: m.ProbablyNoise,
		Format: m.Format, JobNumber: m.JobNumber, EventType: m.EventType, Description: m.Description,
		Address: m.Address, Locality: m.Locality, GridRef: m.GridRef, CallSign: m.CallSign,
		Units: m.Units, CallSigns: m.CallSigns, FiregroundChannels: m.FiregroundChannels, Extra: map[string]any{}, Labels: map[string]string{},
	}
	if m.Priority != nil {
		out.DisplayText = pipeline.Body(pipeline.Prepared{Text: m.Text, Priority: profile.Priority(*m.Priority)})
	}
	if m.EventType != nil {
		c := pipeline.Category(s.Ingest.Network, *m.EventType)
		out.Category = &c
	}
	_ = json.Unmarshal(m.Extra, &out.Extra)
	if m.AgencyProfile != nil {
		if a := s.Ingest.Agencies[*m.AgencyProfile]; a != nil {
			values := map[string]*string{"event_type": m.EventType, "call_sign": m.CallSign, "format": m.Format}
			for k, v := range out.Extra {
				if str, ok := v.(string); ok {
					values[k] = &str
				}
			}
			for field, table := range a.Labels {
				if v := values[field]; v != nil {
					if label, ok := table[*v]; ok {
						out.Labels[field] = label
					}
				}
			}
			for field, name := range a.FieldNames {
				if _, ok := out.Extra[field]; ok {
					if out.FieldNames == nil {
						out.FieldNames = map[string]string{}
					}
					out.FieldNames[field] = name
				}
			}
		}
	}
	if m.Lon != nil && m.Lat != nil && m.LocationSource != nil {
		out.Location = &Location{Lon: *m.Lon, Lat: *m.Lat, Source: *m.LocationSource, Approximate: *m.LocationSource == geocode.FromStreet}
	} else if m.AliasName != nil {
		if st, ok := s.Stations.Match(*m.AliasName); ok {
			out.Station = &StationRef{Name: st.Name, Lon: st.Lon, Lat: st.Lat}
		}
	}
	if admin {
		out.Flags = &Flags{ParseFailed: m.ParseFailed, AddressUnsplit: m.AddressUnsplit, LocationMismatch: m.LocationMismatch}
	}
	return out
}

// Meta tells the browser how to present data.
type Meta struct {
	Role           string   `json:"role"`
	AccountURL     string   `json:"account_url"`            // Authentik's page for name and password
	PasskeyURL     string   `json:"passkey_url,omitempty"`  // where Add a passkey goes: /auth/passkey (R44d)
	PasskeysURL    string   `json:"passkeys_url,omitempty"` // where passkeys are listed and removed
	Domains        []string `json:"allowed_email_domains"`  // where invitations may go (R41)
	TimeZone       string   `json:"time_zone"`
	Categories     []string `json:"categories"`
	Attribution    string   `json:"attribution"`     // the address dataset's (R24)
	MapTiles       bool     `json:"map_tiles"`       // a tile extract is configured (R35)
	MapAttribution string   `json:"map_attribution"` // the tiles' credit line
	// The days of the archive's first and last pages (YYYY-MM-DD, deployment
	// time zone), left out when it has none: the calendar's years with pages
	// (R33a's Dates).
	FirstPage string `json:"first_page,omitempty"`
	LastPage  string `json:"last_page,omitempty"`
	// Admins only: alias requests waiting for review (R55), for the count
	// on the Admin link.
	WaitingRequests *int64 `json:"waiting_requests,omitempty"`
	// The build's version as `pagerarchive version` reports it, such as
	// "1.9.0" or "1.9.1-dev+abc1234" (12.1): the foot of the menu (R77, R81).
	Version string `json:"version"`
	// The network profile's layers of areas that have some to show (R88), in
	// its order; left out when there are none.
	Areas []MetaAreas `json:"areas,omitempty"`
	// The network profile's stations (R35j), left out when it names none or
	// they didn't load: their credit, for the map's credits.
	Stations *MetaStations `json:"stations,omitempty"`
	// The radio beside it (R92), left out when it stands alone: the chips
	// linking to a page's fireground channels (R92a) and the app switcher.
	RadioArchiveURL string `json:"radioarchive_url,omitempty"`
	// RadioArchiveName is the name the app switcher shows (R77e), with
	// RadioArchiveURL only.
	RadioArchiveName string `json:"radioarchive_name,omitempty"`
}

func (s *Server) getMeta(w http.ResponseWriter, r *http.Request) {
	m := Meta{Role: currentUser(r).Role, AccountURL: s.AccountURL, PasskeyURL: s.passkeyLink(), PasskeysURL: s.PasskeysURL, Domains: s.Accounts.AllowedDomains, TimeZone: s.Location.String(), Attribution: s.Ingest.Network.Attribution,
		MapTiles: s.MapTiles != "", MapAttribution: s.MapAttribution, Version: s.Version, Areas: s.metaAreas(), Stations: s.metaStations(), RadioArchiveURL: s.RadioArchiveURL}
	if s.RadioArchiveURL != "" {
		m.RadioArchiveName = s.RadioArchiveName
	}
	for _, c := range s.Ingest.Network.Categories {
		m.Categories = append(m.Categories, c.Name)
	}
	m.Categories = append(m.Categories, "Other")
	if first, last, err := s.Store.PageSpan(r.Context()); err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("meta: page span", "error", store.SafeError(err))
	} else if first != nil && last != nil {
		m.FirstPage, m.LastPage = first.In(s.Location).Format(time.DateOnly), last.In(s.Location).Format(time.DateOnly)
	}
	if s.isAdmin(r) {
		n, err := s.Store.CountWaitingRequests(r.Context())
		if err != nil {
			if s.abandoned(w, r, err) {
				return
			}
			s.Log.Error("meta: waiting requests", "error", store.SafeError(err))
		} else {
			m.WaitingRequests = &n
		}
	}
	writeJSON(w, http.StatusOK, m)
}

// MessagePage is one page of the message list.
type MessagePage struct {
	Messages []Message `json:"messages"`
	Next     string    `json:"next,omitempty"` // cursor for the following page
	// Newer, after a jump (at) or a page of newer messages (after), is the
	// cursor for the messages newer than this page, if there may be any
	// (R81b, ADR 0026).
	Newer string `json:"newer,omitempty"`
}

// search runs a message search. ids, when not empty, keeps just those messages.
func (s *Server) search(ctx context.Context, f search.Filter, before *search.Cursor, limit int, ids []int64) ([]db.SearchMessagesRow, error) {
	p, err := f.Params(s.Ingest.Network, before, limit)
	if err != nil {
		return nil, err
	}
	if len(ids) > 0 {
		p.OnlyIds = ids
	}
	rows, err := s.Store.SearchMessages(ctx, p)
	if errors.Is(err, store.ErrSearchTooSlow) {
		return nil, err
	}
	if err != nil {
		return nil, store.SafeErr("search", err)
	}
	return rows, nil
}

// searchNewer is search for the messages after a position, the nearest first.
func (s *Server) searchNewer(ctx context.Context, f search.Filter, after search.Cursor, limit int) ([]db.SearchMessagesRow, error) {
	p, err := f.Params(s.Ingest.Network, nil, limit)
	if err != nil {
		return nil, err
	}
	p.AfterSent, p.AfterID = &after.SentAt, &after.ID
	rows, err := s.Store.SearchNewer(ctx, p)
	if errors.Is(err, store.ErrSearchTooSlow) {
		return nil, err
	}
	if err != nil {
		return nil, store.SafeErr("search", err)
	}
	return rows, nil
}

// messageFilter reads a message list's search from the address, with the
// album it's kept to, if any, which must be the signed-in user's (R82). ok is
// false when it answered the request.
func (s *Server) messageFilter(w http.ResponseWriter, r *http.Request) (search.Filter, bool) {
	f, err := search.Parse(r.URL.Query(), s.isAdmin(r), s.Location)
	if err == nil {
		_, err = f.Params(s.Ingest.Network, nil, 1)
	}
	if err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return f, false
	}
	album, ok := s.albumParam(w, r)
	f.Album = album
	if ok {
		f.Event, ok = s.eventParam(w, r)
	}
	return f, ok
}

// listMessages lists messages, newest first, a page at a time: from the
// newest, after a cursor (before), or from a time the scrubber jumped to (at:
// the messages sent before it). after gives the page of messages just newer
// than a cursor instead, newest first (R81b).
func (s *Server) listMessages(w http.ResponseWriter, r *http.Request) {
	admin := s.isAdmin(r)
	q := r.URL.Query()
	f, ok := s.messageFilter(w, r)
	if !ok {
		return
	}
	before, err := search.DecodeCursor(q.Get("before"))
	var after *search.Cursor
	if err == nil {
		after, err = search.DecodeCursor(q.Get("after"))
	}
	var at *time.Time
	if v := q.Get("at"); err == nil && v != "" {
		t, perr := time.Parse(time.RFC3339, v)
		if perr != nil {
			err = errors.New("at must be an RFC 3339 time")
		}
		at = &t
	}
	if err == nil && (before != nil && after != nil || at != nil && (before != nil || after != nil)) {
		err = errors.New("give one of before, after and at")
	}
	if err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	// The PowerShell module asks for as many as it needs (-First), and for
	// every message's receive times (R63a).
	limit := pageSize
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > maxPageSize {
			problem(w, http.StatusBadRequest, fmt.Sprintf("limit must be 1 to %d", maxPageSize))
			return
		}
	}
	if at != nil {
		// (sent_at, id) < (at, 0): every message sent before at.
		before = &search.Cursor{SentAt: at.UTC(), ID: 0}
	}
	page := MessagePage{Messages: []Message{}}
	var rows []db.SearchMessagesRow
	if after != nil {
		err = s.asUserSearch(r, searchWait, func() (err error) {
			rows, err = s.searchNewer(r.Context(), f, *after, limit+1)
			return err
		})
		if err == nil && len(rows) > limit {
			rows = rows[:limit]
			last := rows[limit-1]
			page.Newer = search.EncodeCursor(search.Cursor{SentAt: last.SentAt, ID: last.ID})
		}
		slices.Reverse(rows)
	} else {
		err = s.asUserSearch(r, searchWait, func() (err error) {
			rows, err = s.search(r.Context(), f, before, limit+1, nil)
			return err
		})
		if err == nil && len(rows) > limit {
			last := rows[limit-1]
			page.Next = search.EncodeCursor(search.Cursor{SentAt: last.SentAt, ID: last.ID})
			rows = rows[:limit]
		}
		if err == nil && at != nil {
			// Messages may have been sent since at, or at it.
			newer := *before
			if len(rows) > 0 {
				newer = search.Cursor{SentAt: rows[0].SentAt, ID: rows[0].ID}
			}
			page.Newer = search.EncodeCursor(newer)
		}
	}
	if err != nil {
		s.searchFailed(w, r, "list messages", err)
		return
	}
	for _, m := range rows {
		page.Messages = append(page.Messages, s.toMessage(m, admin))
	}
	if err := s.addAreas(r.Context(), page.Messages); err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("areas", "error", err.Error())
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	if f.Album != nil {
		if err := s.addNotes(r, *f.Album, page.Messages); err != nil {
			if s.abandoned(w, r, err) {
				return
			}
			s.Log.Error("album notes", "error", err.Error())
			problem(w, http.StatusInternalServerError, "lookup failed")
			return
		}
	}
	if q.Get("receptions") == "true" {
		if err := s.addReceptions(r.Context(), page.Messages, admin); err != nil {
			if s.abandoned(w, r, err) {
				return
			}
			s.Log.Error("receptions", "error", err.Error())
			problem(w, http.StatusInternalServerError, "lookup failed")
			return
		}
	}
	writeJSON(w, http.StatusOK, page)
}

// addReceptions adds each message's receive times, in one query, for the
// PowerShell module (R63a).
func (s *Server) addReceptions(ctx context.Context, msgs []Message, admin bool) error {
	if len(msgs) == 0 {
		return nil
	}
	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	recs, err := s.Store.ReceptionsForMessages(ctx, ids)
	if err != nil {
		return store.SafeErr("", err)
	}
	byMessage := map[int64][]db.MessageReceptionsRow{}
	for _, rc := range recs {
		byMessage[rc.MessageID] = append(byMessage[rc.MessageID], db.MessageReceptionsRow{ClientID: rc.ClientID, ClientName: rc.ClientName, ReceivedAt: rc.ReceivedAt, Text: rc.Text})
	}
	for i := range msgs {
		msgs[i].Receptions = receptions(byMessage[msgs[i].ID], admin)
	}
	return nil
}

// receptions labels receive times. Client names may reveal where receivers
// are, so users see "Receiver 1", "Receiver 2" (R39).
func receptions(recs []db.MessageReceptionsRow, admin bool) []Reception {
	out := []Reception{}
	names := map[string]string{}
	for _, rc := range recs {
		label := rc.ClientName
		// A copy from an import file isn't a receiver (R83b), whoever asks.
		if !admin && rc.ClientID != "" {
			if _, seen := names[rc.ClientID]; !seen {
				names[rc.ClientID] = fmt.Sprintf("Receiver %d", len(names)+1)
			}
			label = names[rc.ClientID]
		}
		out = append(out, Reception{Client: label, ReceivedAt: rc.ReceivedAt.UTC(), Text: rc.Text})
	}
	return out
}

func (s *Server) getMessage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		problem(w, http.StatusNotFound, "no such message")
		return
	}
	admin := s.isAdmin(r)
	// A detail view shows the message whatever the list's filters (ignored included).
	rows, err := s.search(r.Context(), search.Filter{Ignored: true}, nil, 1, []int64{id})
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("get message", "error", err.Error())
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	if len(rows) == 0 {
		problem(w, http.StatusNotFound, "no such message")
		return
	}
	msgs := []Message{s.toMessage(rows[0], admin)}
	if err := s.addAreas(r.Context(), msgs); err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("areas", "error", err.Error())
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	msg := msgs[0]
	recs, err := s.Store.MessageReceptions(r.Context(), id)
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("receptions", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	msg.Receptions = receptions(recs, admin)
	writeJSON(w, http.StatusOK, msg)
}

// MaxSheet is how many messages a print sheet holds, and so how many
// GET /api/v1/messages/by-id returns at once (R67, ADR 0012).
const MaxSheet = 100

// Messages is the reply to GET /api/v1/messages/by-id: the messages in the
// order asked, and the IDs of those that no longer exist.
type Messages struct {
	Messages []Message `json:"messages"`
	Missing  []int64   `json:"missing"`
}

// messagesByID returns messages by ID, for the print sheet (R67), with the
// detail view's rules: the list's text and redaction, ignored aliases'
// pages included (the alias view lists them), and flags for admins only.
func (s *Server) messagesByID(w http.ResponseWriter, r *http.Request) {
	var ids []int64
	seen := map[int64]bool{}
	for _, v := range r.URL.Query()["id"] {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id < 1 {
			problem(w, http.StatusBadRequest, "id must be a message ID")
			return
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > MaxSheet {
		problem(w, http.StatusBadRequest, fmt.Sprintf("give 1 to %d message IDs", MaxSheet))
		return
	}
	admin := s.isAdmin(r)
	rows, err := s.search(r.Context(), search.Filter{Ignored: true}, nil, len(ids), ids)
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("messages by id", "error", err.Error())
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	listed := make([]Message, len(rows))
	for i, m := range rows {
		listed[i] = s.toMessage(m, admin)
	}
	if err := s.addAreas(r.Context(), listed); err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("areas", "error", err.Error())
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	found := map[int64]Message{}
	for _, m := range listed {
		found[m.ID] = m
	}
	out := Messages{Messages: []Message{}, Missing: []int64{}}
	for _, id := range ids {
		if m, ok := found[id]; ok {
			out.Messages = append(out.Messages, m)
		} else {
			out.Missing = append(out.Missing, id)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// Job is every message with one job number (R34).
type Job struct {
	JobNumber string    `json:"job_number"`
	Messages  []Message `json:"messages"`
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	job := r.PathValue("job")
	admin := s.isAdmin(r)
	rows, err := s.search(r.Context(), search.Filter{Job: []string{job}, Ignored: true}, nil, jobLimit, nil)
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("job", "error", err.Error())
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	out := Job{JobNumber: job, Messages: []Message{}}
	for _, m := range rows {
		out.Messages = append(out.Messages, s.toMessage(m, admin))
	}
	if err := s.addAreas(r.Context(), out.Messages); err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("areas", "error", err.Error())
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// UnaliasedCapcode is a capcode with no alias (R33).
type UnaliasedCapcode struct {
	Capcode   string    `json:"capcode"`
	Messages  int64     `json:"messages"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

func (s *Server) unaliased(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.UnaliasedCapcodes(r.Context())
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("unaliased", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	out := []UnaliasedCapcode{}
	for _, c := range rows {
		out = append(out, UnaliasedCapcode{Capcode: c.Capcode, Messages: c.Messages, FirstSeen: c.FirstSeen.UTC(), LastSeen: c.LastSeen.UTC()})
	}
	writeJSON(w, http.StatusOK, out)
}

// SearchValues is what the search box suggests for alias:, agency: and
// callsign: (R33a): every value, in order. The other keys' values are fixed or
// come from meta.
type SearchValues struct {
	Alias    []string `json:"alias"`
	Agency   []string `json:"agency"`
	CallSign []string `json:"call_sign"`
}

// searchValues gives the search box every alias name, template agency and
// call sign (R33a). The browser asks once and matches what's typed
// itself, so suggestions cost no request per keystroke, however many
// aliases there are (ADR 0023).
func (s *Server) searchValues(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var out SearchValues
	var err error
	if out.Alias, err = s.Store.SearchAliasNames(ctx); err == nil {
		if out.Agency, err = s.Store.SearchAgencies(ctx); err == nil {
			out.CallSign, err = s.Store.SearchCallSigns(ctx)
		}
	}
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("search values", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	for _, l := range []*[]string{&out.Alias, &out.Agency, &out.CallSign} {
		if *l == nil {
			*l = []string{}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// ClientStatus is a receiving client's status (admins only, R39).
type ClientStatus struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	ClockAhead bool       `json:"clock_ahead"`
	LastSeen   *time.Time `json:"last_seen"`
	Receiving  bool       `json:"receiving"` // R39: a message of any kind in the last 30 minutes
}

func (s *Server) listClients(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.ListClients(r.Context())
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("clients", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	out := []ClientStatus{}
	now := s.Now()
	for _, c := range rows {
		if c.RevokedAt != nil {
			continue // a revoked client can't send, so it isn't monitored
		}
		out = append(out, ClientStatus{ID: c.ID, Name: c.Name, ClockAhead: c.ClockAheadSince != nil, LastSeen: c.LastSeenAt, Receiving: receiving(c, now)})
	}
	writeJSON(w, http.StatusOK, out)
}

// catchUpBatch is how many stored messages a catch-up reads at a time.
const catchUpBatch = 200

// stream sends new messages that match the viewer's filter as Server-Sent
// Events (R32). The browser reloads the list when it reconnects.
//
// For the PowerShell module's watch (ADR 0010): after_id first sends the
// matching messages stored after that one, oldest first; a ready event then
// says the stream is live and gives the next after_id; receptions=true adds
// receive times. The stream ends with a
// reconnect event when the hub drops it (the user's status or role changed,
// or it fell behind) and, for a bearer token, when the token expires, so a
// stream never outlives the checks a request would get (R60).
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(r)
	admin := s.isAdmin(r)
	q := r.URL.Query()
	f, err := search.Parse(q, admin, s.Location)
	if err == nil {
		_, err = f.Params(s.Ingest.Network, nil, 1)
	}
	var after *int64
	if v := q.Get("after_id"); err == nil && v != "" {
		id, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil || id < 0 {
			err = errors.New("after_id must be a message ID")
		}
		after = &id
	}
	if err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	album, ok := s.albumParam(w, r)
	if !ok {
		return
	}
	f.Album = album
	if f.Event, ok = s.eventParam(w, r); !ok {
		return
	}
	withReceptions := q.Get("receptions") == "true"
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store") // R40c: a person's stream
	w.Header().Set("X-Accel-Buffering", "no")   // nginx: don't buffer the stream
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 3000\n: connected\n\n")
	if err := rc.Flush(); err != nil {
		return
	}
	reconnect := func(reason string) {
		data, _ := json.Marshal(map[string]string{"reason": reason})
		fmt.Fprintf(w, "event: reconnect\ndata: %s\n\n", data)
		_ = rc.Flush()
	}
	event := "message" // what send calls the messages it sends
	send := func(rows []db.SearchMessagesRow) error {
		msgs := make([]Message, len(rows))
		for i, m := range rows {
			msgs[i] = s.toMessage(m, admin)
		}
		if err := s.addAreas(ctx, msgs); err != nil {
			return err
		}
		if withReceptions {
			if err := s.addReceptions(ctx, msgs, admin); err != nil {
				return err
			}
		}
		for _, m := range msgs {
			data, _ := json.Marshal(m)
			if event == "message" {
				fmt.Fprintf(w, "id: %d\nevent: message\ndata: %s\n\n", m.ID, data)
			} else {
				// No id: an update isn't a place in the stream to resume from.
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
			}
		}
		return nil
	}

	sub := s.Hub.Subscribe(u.ID)
	defer s.Hub.Unsubscribe(sub)
	// The sign-in was checked before subscribing, so a change of status or
	// role in between found no connection to close: look again. A change
	// after this finds the subscription (ADR 0010 §4).
	if now, err := s.Store.UserByID(ctx, u.ID); err != nil || now.Status != "active" || now.Role != u.Role {
		if err != nil {
			if s.noteAbandoned(r, err) {
				return
			}
			s.Log.Error("stream: user", "error", store.SafeError(err))
		}
		reconnect(live.Account)
		return
	}
	var expired <-chan time.Time
	if exp, ok := tokenExpiry(r); ok {
		t := time.NewTimer(exp.Sub(s.Now()))
		defer t.Stop()
		expired = t.C
	}

	// Where the stream starts: after after_id, catching up on what was stored
	// since, or after the newest message now. Either runs after subscribing,
	// so a page stored meanwhile is in the reads, announced afterwards, or
	// both; IDs are announced in the order they're stored (postPage), so the
	// hub's copy of any ID up to covered is skipped (ADR 0010 §3). A catch-up
	// event says how many messages the catch-up sends, before them; the
	// ready event tells the client covered, its next after_id.
	var covered int64
	count := 0
	if after == nil {
		if covered, err = s.Store.LastMessageID(ctx); err != nil {
			if s.noteAbandoned(r, err) {
				return
			}
			s.Log.Error("stream: last message", "error", store.SafeError(err))
			return
		}
	} else {
		// First the IDs that match, so the catch-up event can say how many
		// follow before they do (R63b), then the messages themselves.
		var matching []int64
		for covered = *after; ; {
			ids, err := s.Store.MessageIDsAfter(ctx, db.MessageIDsAfterParams{ID: covered, MaxRows: catchUpBatch})
			if err != nil {
				if s.noteAbandoned(r, err) {
					return
				}
				s.Log.Error("stream: catch-up", "error", store.SafeError(err))
				return
			}
			if len(ids) == 0 {
				break
			}
			rows, err := s.search(ctx, f, nil, len(ids), ids)
			if err != nil {
				if s.noteAbandoned(r, err) {
					return
				}
				s.Log.Error("stream: catch-up", "error", err.Error())
				return
			}
			for _, m := range rows {
				matching = append(matching, m.ID)
			}
			covered = ids[len(ids)-1]
			if len(ids) < catchUpBatch {
				break
			}
		}
		slices.Sort(matching)
		fmt.Fprintf(w, "event: catch-up\ndata: {\"count\":%d}\n\n", len(matching))
		for batch := range slices.Chunk(matching, catchUpBatch) {
			rows, err := s.search(ctx, f, nil, len(batch), batch)
			if err == nil {
				slices.SortFunc(rows, func(a, b db.SearchMessagesRow) int { return cmp.Compare(a.ID, b.ID) })
				err = send(rows)
			}
			if err != nil {
				if s.noteAbandoned(r, err) {
					return
				}
				s.Log.Error("stream: catch-up", "error", err.Error())
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
			count += len(rows)
		}
	}
	fmt.Fprintf(w, "event: ready\ndata: {\"caught_up\":%d,\"last_id\":%d}\n\n", count, covered)
	if err := rc.Flush(); err != nil {
		return
	}
	// The stream is set up: its span ends here, not hours later when it
	// closes; open streams are a gauge on /metrics (R72, ADR 0013 §6).
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int("pagerarchive.stream.caught_up", count))
	s.http.EndRequest(r, http.StatusOK)

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Dropped:
			reconnect(sub.Reason())
			return
		case <-expired:
			reconnect("expired")
			return
		case <-keepalive.C:
			fmt.Fprint(w, ": keepalive\n\n")
		case n := <-sub.C:
			if !n.Changed && n.ID <= covered {
				continue // before the stream started, or sent by the catch-up
			}
			rows, err := s.search(ctx, f, nil, 1, []int64{n.ID})
			switch {
			case err == nil && len(rows) > 0 && n.Changed:
				// R19a: a better copy's text replaced the message's. The
				// update event carries it as it is now, for the list to show
				// in its place, or add if it now matches.
				event = "update"
				err = send(rows)
				event = "message"
			case err == nil && len(rows) > 0:
				err = send(rows)
			case err == nil && n.Changed:
				// It no longer matches this viewer's filter: the list drops it.
				fmt.Fprintf(w, "event: remove\ndata: {\"id\":%d}\n\n", n.ID)
			}
			if err != nil {
				if s.noteAbandoned(r, err) {
					return
				}
				s.Log.Error("stream", "error", err.Error())
				return
			}
			if len(rows) == 0 && !n.Changed {
				continue // doesn't match this viewer's filter (A4)
			}
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}

// AliasView is an alias as the alias view shows it (R35e). History is for
// admins only, and left out for everyone else (owner, 2026-10-16).
// MyRequest is the signed-in user's waiting request for it, if any (R56).
type AliasView struct {
	ID         int64                  `json:"id"`
	Pattern    string                 `json:"pattern"` // capcode, or pattern with % and _
	Name       string                 `json:"name"`
	TemplateID *int64                 `json:"template_id"`
	Template   *string                `json:"template"`
	Agency     *string                `json:"agency"`
	Icon       *string                `json:"icon"` // URL, or null (R66)
	Colour     *string                `json:"colour"`
	Ignored    bool                   `json:"ignored"`
	History    []catalog.HistoryEntry `json:"history,omitempty"`
	MyRequest  *catalog.RequestView   `json:"my_request,omitempty"`
}

// aliasView reads an alias, with its history for admins.
func (s *Server) aliasView(r *http.Request, id int64, admin bool) (AliasView, bool, error) {
	a, err := s.Store.AliasView(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		return AliasView{}, false, nil
	}
	if err != nil {
		return AliasView{}, false, store.SafeErr("alias", err)
	}
	v := AliasView{ID: a.ID, Pattern: a.Pattern, Name: a.Name, TemplateID: a.TemplateID, Template: a.TemplateName,
		Agency: a.Agency, Icon: iconURL(a.IconSha256), Colour: a.Colour, Ignored: a.Ignored}
	if admin {
		if v.History, err = s.Catalog.History(r.Context(), &a.ID, a.Pattern); err != nil {
			return v, true, err
		}
		hidePeople(r, v.History)
	}
	return v, true, nil
}

func (s *Server) getAlias(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		problem(w, http.StatusNotFound, "no such alias")
		return
	}
	v, found, err := s.aliasView(r, id, s.isAdmin(r))
	if err == nil && found {
		uid := currentUser(r).ID
		var mine []catalog.RequestView
		mine, err = s.Catalog.Requests(r.Context(), catalog.RequestFilter{RequestedBy: &uid, AliasID: &id, Which: "waiting", Max: 1})
		if len(mine) > 0 {
			v.MyRequest = &mine[0]
		}
	}
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("alias", "error", err.Error())
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	if !found {
		problem(w, http.StatusNotFound, "no such alias")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// CapcodeView is a capcode as the alias view shows it when the capcode has
// no alias (R35e). AliasID is set instead when an alias now covers it.
// History holds deleted aliases' entries for this capcode, for admins only.
type CapcodeView struct {
	Capcode   string                 `json:"capcode"`
	AliasID   *int64                 `json:"alias_id"`
	Messages  int64                  `json:"messages"`
	FirstSeen *time.Time             `json:"first_seen"`
	LastSeen  *time.Time             `json:"last_seen"`
	History   []catalog.HistoryEntry `json:"history,omitempty"`
}

func (s *Server) getCapcode(w http.ResponseWriter, r *http.Request) {
	capcode, err := catalog.NormalisePattern(r.PathValue("capcode"))
	if err != nil || strings.ContainsAny(capcode, "%_") {
		problem(w, http.StatusNotFound, "no such capcode")
		return
	}
	out := CapcodeView{Capcode: capcode}
	cands, err := s.Store.AliasesMatching(r.Context(), capcode)
	if err == nil {
		c := make([]ingest.Candidate, len(cands))
		for i, a := range cands {
			c[i] = ingest.Candidate{ID: a.ID, Pattern: a.Pattern, AgencyProfile: a.AgencyProfile}
		}
		if best := ingest.BestAlias(c); best != nil {
			out.AliasID = &best.ID
		}
	}
	var rows []db.UnaliasedCapcodeRow
	if err == nil {
		rows, err = s.Store.UnaliasedCapcode(r.Context(), capcode)
	}
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("capcode", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	if s.isAdmin(r) {
		if out.History, err = s.Catalog.History(r.Context(), nil, capcode); err != nil {
			if s.abandoned(w, r, err) {
				return
			}
			s.Log.Error("capcode history", "error", err.Error())
			problem(w, http.StatusInternalServerError, "lookup failed")
			return
		}
		hidePeople(r, out.History)
	}
	if len(rows) > 0 {
		first, last := rows[0].FirstSeen.UTC(), rows[0].LastSeen.UTC()
		out.Messages, out.FirstSeen, out.LastSeen = rows[0].Messages, &first, &last
	} else if out.AliasID == nil && len(out.History) == 0 {
		problem(w, http.StatusNotFound, "no messages to this capcode")
		return
	}
	writeJSON(w, http.StatusOK, out)
}
