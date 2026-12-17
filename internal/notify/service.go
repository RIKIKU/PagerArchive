package notify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/RIKIKU/PagerArchive/internal/accounts"
	"github.com/RIKIKU/PagerArchive/internal/decoder"
	"github.com/RIKIKU/PagerArchive/internal/ingest"
	"github.com/RIKIKU/PagerArchive/internal/integrations"
	"github.com/RIKIKU/PagerArchive/internal/profile"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// The delay between a page and its notification (R93c), in minutes. Admins
// set it; it's never 0, so nobody can take this for an alerting service.
const (
	DefaultDelay = 1
	MinDelay     = 1
	MaxDelay     = 60
	delayKey     = "notification_delay_minutes"
)

// Limits (R93f).
const (
	MaxEntries      = 200 // aliases and capcodes on one person's list
	MaxDevices      = 10  // devices one person has turned on; the oldest goes
	maxTurnOns      = 20  // turning a device on, for one person, in an hour
	searchResults   = 20
	perDayWindow    = 7 * 24 * time.Hour
	BusyPerDay      = 20 // from here the page warns before adding
	maxSearchLength = 80
)

// Who notifications are for (R93h). Admins set it. Anything else stored, or
// nothing, is AudienceAdmins.
const (
	AudienceAdmins   = "admins"
	AudienceEveryone = "everyone"
	audienceKey      = "notification_audience"
)

// Service keeps each person's list and devices, and sends (R93-R93i).
type Service struct {
	Store    *store.Store
	Network  *profile.Network
	Agencies map[string]*profile.Agency
	// Box seals the server's private key and each device's push address and
	// keys (INTEGRATION_SECRETS_KEY); nil turns notifications off.
	Box *integrations.Box
	// Guard refuses addresses that aren't public. Admins' allowed hosts are
	// for integrations, and don't apply: a push service is always public.
	Guard    *integrations.Guard
	AppURL   *url.URL
	Location *time.Location
	Log      *slog.Logger
	Now      func() time.Time
	// EventAreas names the areas a large event's pages are in, for its
	// title; nil names none.
	EventAreas func(ctx context.Context, eventID int64) ([]string, error)
	// TLS and AnyPort are for tests, whose push service is their own.
	TLS     *tls.Config
	AnyPort bool

	Stats Stats

	mu       sync.Mutex
	keys     map[int64]*pushKey
	current  *pushKey
	wake     chan struct{}
	turnOns  map[int64][]time.Time
	client   *http.Client
	inflight sync.WaitGroup
	slots    int
}

func (s *Service) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

// Enabled reports whether the server can send: it has a key pair.
func (s *Service) Enabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current != nil
}

func (s *Service) key(id int64) *pushKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keys[id]
}

func uid() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return b64.EncodeToString(b)
}

func keyAAD(uid string) string    { return "push-key:" + uid }
func deviceAAD(uid string) string { return "push-device:" + uid }

// Start reads the server's key pairs, makes one if this secrets key has
// none, and after a change of INTEGRATION_SECRETS_KEY seals everything again
// with the new one. A pair sealed with a key the server doesn't have is left
// as it is, so putting that key back puts its devices back (R93e).
func (s *Service) Start(ctx context.Context) error {
	if s == nil || s.Box == nil {
		return nil
	}
	keys := map[int64]*pushKey{}
	var current *pushKey
	err := s.Store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockPushKeys(ctx); err != nil {
			return store.SafeErr("lock push keys", err)
		}
		rows, err := q.PushKeys(ctx)
		if err != nil {
			return store.SafeErr("push keys", err)
		}
		for _, r := range rows {
			plain, err := s.Box.Open(keyAAD(r.Uid), r.PrivateKey)
			if err != nil {
				s.Log.Warn("a push key was saved with another INTEGRATION_SECRETS_KEY: the devices turned on with it get nothing until that key is back or they're turned on again", "push_key", r.ID)
				continue
			}
			k, err := parseKey(r.ID, plain)
			if err != nil {
				return fmt.Errorf("push key %d can't be read", r.ID)
			}
			keys[k.id] = k
			if current == nil {
				current = k
			}
			if s.Box.Stale(r.PrivateKey) {
				sealed, err := s.Box.Seal(keyAAD(r.Uid), plain)
				if err != nil {
					return err
				}
				if err := q.SealPushKey(ctx, db.SealPushKeyParams{ID: r.ID, PrivateKey: sealed}); err != nil {
					return store.SafeErr("seal push key", err)
				}
			}
		}
		if current == nil {
			private, public, err := newKey()
			if err != nil {
				return err
			}
			id := uid()
			sealed, err := s.Box.Seal(keyAAD(id), private)
			if err != nil {
				return err
			}
			r, err := q.InsertPushKey(ctx, db.InsertPushKeyParams{Uid: id, PublicKey: public, PrivateKey: sealed})
			if err != nil {
				return store.SafeErr("save push key", err)
			}
			if current, err = parseKey(r.ID, private); err != nil {
				return err
			}
			keys[current.id] = current
			s.Log.Info("a key pair for notifications was made", "push_key", r.ID)
		}
		subs, err := q.NotificationSubscriptions(ctx)
		if err != nil {
			return store.SafeErr("notification devices", err)
		}
		for _, d := range subs {
			if !s.Box.Stale(d.Subscription) {
				continue
			}
			plain, err := s.Box.Open(deviceAAD(d.Uid), d.Subscription)
			if err != nil {
				continue
			}
			sealed, err := s.Box.Seal(deviceAAD(d.Uid), plain)
			if err != nil {
				return err
			}
			if err := q.SealNotificationDevice(ctx, db.SealNotificationDeviceParams{ID: d.ID, Subscription: sealed}); err != nil {
				return store.SafeErr("seal notification device", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.keys, s.current = keys, current
	s.mu.Unlock()
	return nil
}

// Delay is the delay now (R93c).
func Delay(ctx context.Context, q *db.Queries) (int, error) {
	v, err := q.GetSetting(ctx, delayKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultDelay, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < MinDelay || n > MaxDelay {
		return DefaultDelay, nil
	}
	return n, nil
}

// Audience is who notifications are for now (R93h).
func Audience(ctx context.Context, q *db.Queries) (string, error) {
	v, err := q.GetSetting(ctx, audienceKey)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if v == AudienceEveryone {
		return AudienceEveryone, nil
	}
	return AudienceAdmins, nil
}

// Everyone reports whether notifications are for everyone, not only admins.
func Everyone(ctx context.Context, q *db.Queries) (bool, error) {
	a, err := Audience(ctx, q)
	return a == AudienceEveryone, err
}

// IsFor reports whether notifications are for u now (R93h): an admin, or
// anyone once an admin has opened them to everyone. For anybody else the app
// has no notifications.
func (s *Service) IsFor(ctx context.Context, u db.User) (bool, error) {
	if s == nil {
		return false, nil
	}
	if u.Role == accounts.RoleAdmin {
		return true, nil
	}
	return Everyone(ctx, s.Store.Queries)
}

// Settings are the admins' (R93c, R93h).
type Settings struct {
	DelayMinutes int    `json:"delay_minutes"`
	Audience     string `json:"audience"`
}

// Settings a change can't have.
var (
	ErrDelay    = fmt.Errorf("the delay must be a whole number of minutes from %d to %d", MinDelay, MaxDelay)
	ErrAudience = fmt.Errorf("notifications are for %q or %q", AudienceAdmins, AudienceEveryone)
)

// ReadSettings reads them.
func ReadSettings(ctx context.Context, q *db.Queries) (Settings, error) {
	var out Settings
	var err error
	if out.DelayMinutes, err = Delay(ctx, q); err != nil {
		return out, err
	}
	out.Audience, err = Audience(ctx, q)
	return out, err
}

// SetSettings changes them both: the delay for pages stored from now on, who
// they're for at once, what's waiting included.
func (s *Service) SetSettings(ctx context.Context, set Settings) error {
	if set.DelayMinutes < MinDelay || set.DelayMinutes > MaxDelay {
		return ErrDelay
	}
	if set.Audience != AudienceAdmins && set.Audience != AudienceEveryone {
		return ErrAudience
	}
	return s.Store.InTx(ctx, func(q *db.Queries) error {
		if err := q.SetSetting(ctx, db.SetSettingParams{Key: delayKey, Value: strconv.Itoa(set.DelayMinutes)}); err != nil {
			return err
		}
		return q.SetSetting(ctx, db.SetSettingParams{Key: audienceKey, Value: set.Audience})
	})
}

// Refusal is a change refused for a reason the person can act on.
type Refusal struct {
	Status int
	Code   string
	Msg    string
}

func (e *Refusal) Error() string { return e.Msg }

func refuse(status int, code, msg string) error {
	return &Refusal{Status: status, Code: code, Msg: msg}
}

var errOff = refuse(http.StatusConflict, "notifications_off", "Notifications are off on this server until its operator sets INTEGRATION_SECRETS_KEY.")

// Entry is one thing on a person's list: an alias, or a capcode that only a
// range alias covers.
type Entry struct {
	ID      int64  `json:"id"`
	AliasID *int64 `json:"alias_id"`
	// Name is the alias's, or the capcode itself.
	Name    string  `json:"name"`
	Capcode string  `json:"capcode"`
	Agency  *string `json:"agency"`
	// Range is the range alias that covers a capcode on its own.
	Range  string  `json:"range,omitempty"`
	PerDay float64 `json:"per_day"`
	Paused bool    `json:"paused"`
}

// Device is this session's phone or browser. Endpoint is the SHA-256 of the
// push address it was turned on with, so the browser can tell whether that's
// still its own.
type Device struct {
	On       bool   `json:"on"`
	Endpoint string `json:"endpoint,omitempty"`
}

// List is a person's Notifications page (R93a).
type List struct {
	Enabled      bool     `json:"enabled"`
	PublicKey    string   `json:"public_key,omitempty"`
	DelayMinutes int      `json:"delay_minutes"`
	Device       Device   `json:"device"`
	LargeEvents  bool     `json:"large_events"`
	EventsWeek   int64    `json:"large_events_last_week"`
	Entries      []Entry  `json:"entries"`
	PerDay       float64  `json:"per_day"` // the whole list, each job once, with large events if they're on
	Removed      []string `json:"removed"` // entries that went with their alias
}

func perDay(jobs int64) float64 { return float64(jobs) / (perDayWindow.Hours() / 24) }

// List reads a person's page. session is the browser's session hash; nil for
// a request that has none.
func (s *Service) List(ctx context.Context, userID int64, session []byte) (List, error) {
	out := List{Enabled: s.Enabled(), Entries: []Entry{}, Removed: []string{}}
	q := s.Store.Queries
	fail := func(what string, err error) (List, error) { return List{}, store.SafeErr("notifications: "+what, err) }
	var err error
	if out.DelayMinutes, err = Delay(ctx, q); err != nil {
		return fail("delay", err)
	}
	if out.Enabled {
		s.mu.Lock()
		out.PublicKey = b64.EncodeToString(s.current.pub)
		current := s.current.id
		s.mu.Unlock()
		if session != nil {
			d, err := q.NotificationDeviceOf(ctx, session)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fail("device", err)
			}
			// One turned on with a key pair since replaced can't be sent to,
			// so it's shown as off.
			if err == nil && d.PushKeyID == current {
				out.Device = Device{On: true, Endpoint: b64.EncodeToString(d.EndpointHash)}
			}
		}
	}
	since := s.now().Add(-perDayWindow)
	if out.LargeEvents, err = q.LargeEventNotifications(ctx, userID); err != nil {
		return fail("settings", err)
	}
	if out.EventsWeek, err = q.LargeEventsSince(ctx, since); err != nil {
		return fail("large events", err)
	}
	if out.Entries, err = s.entries(ctx, q, userID, since); err != nil {
		return List{}, err
	}
	jobs, err := q.JobsOfNotificationList(ctx, db.JobsOfNotificationListParams{UserID: userID, Since: since})
	if err != nil {
		return fail("jobs", err)
	}
	if out.LargeEvents {
		jobs += out.EventsWeek
	}
	out.PerDay = perDay(jobs)
	removed, err := q.NotificationRemovals(ctx, userID)
	if err != nil {
		return fail("removals", err)
	}
	out.Removed = append(out.Removed, removed...)
	return out, nil
}

func (s *Service) entries(ctx context.Context, q *db.Queries, userID int64, since time.Time) ([]Entry, error) {
	rows, err := q.NotificationEntries(ctx, userID)
	if err != nil {
		return nil, store.SafeErr("notification entries", err)
	}
	out := make([]Entry, 0, len(rows))
	var aliases []int64
	var capcodes []string
	for _, r := range rows {
		e := Entry{ID: r.ID, AliasID: r.AliasID, Agency: r.Agency, Paused: r.Paused}
		if r.AliasID != nil {
			e.Name, e.Capcode = deref(r.Name), deref(r.Pattern)
			aliases = append(aliases, *r.AliasID)
		} else {
			e.Name, e.Capcode = deref(r.Capcode), deref(r.Capcode)
			capcodes = append(capcodes, e.Capcode)
		}
		out = append(out, e)
	}
	covered, err := s.covering(ctx, q, capcodes)
	if err != nil {
		return nil, err
	}
	byAlias, byCapcode, err := s.jobs(ctx, q, aliases, capcodes, since)
	if err != nil {
		return nil, err
	}
	for i := range out {
		e := &out[i]
		if e.AliasID != nil {
			e.PerDay = byAlias[*e.AliasID]
			continue
		}
		e.PerDay = byCapcode[e.Capcode]
		if c, ok := covered[e.Capcode]; ok {
			e.Range, e.Agency = c.Name, c.Agency
		}
	}
	return out, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// covering is the alias each capcode's pages show (R27a), if any covers it.
func (s *Service) covering(ctx context.Context, q *db.Queries, capcodes []string) (map[string]db.NotificationCapcodeAliasesRow, error) {
	out := map[string]db.NotificationCapcodeAliasesRow{}
	if len(capcodes) == 0 {
		return out, nil
	}
	rows, err := q.NotificationCapcodeAliases(ctx, capcodes)
	if err != nil {
		return nil, store.SafeErr("aliases of capcodes", err)
	}
	cands, byID := map[string][]ingest.Candidate{}, map[int64]db.NotificationCapcodeAliasesRow{}
	for _, r := range rows {
		cands[r.Capcode] = append(cands[r.Capcode], ingest.Candidate{ID: r.ID, Pattern: r.Pattern})
		byID[r.ID] = r
	}
	for c, cs := range cands {
		out[c] = byID[ingest.BestAlias(cs).ID]
	}
	return out, nil
}

// jobs is about how many notifications a day each alias and capcode would
// have sent last week.
func (s *Service) jobs(ctx context.Context, q *db.Queries, aliases []int64, capcodes []string, since time.Time) (map[int64]float64, map[string]float64, error) {
	byAlias, byCapcode := map[int64]float64{}, map[string]float64{}
	if len(aliases) > 0 {
		rows, err := q.JobsOfAliases(ctx, db.JobsOfAliasesParams{AliasIds: aliases, Since: since})
		if err != nil {
			return nil, nil, store.SafeErr("jobs of aliases", err)
		}
		for _, r := range rows {
			byAlias[r.AliasID] = perDay(r.Jobs)
		}
	}
	if len(capcodes) > 0 {
		rows, err := q.JobsOfCapcodes(ctx, db.JobsOfCapcodesParams{Capcodes: capcodes, Since: since})
		if err != nil {
			return nil, nil, store.SafeErr("jobs of capcodes", err)
		}
		for _, r := range rows {
			byCapcode[r.Capcode] = perDay(r.Jobs)
		}
	}
	return byAlias, byCapcode, nil
}

// Found is one thing the Add box offers.
type Found struct {
	AliasID *int64  `json:"alias_id"`
	Name    string  `json:"name"`
	Capcode string  `json:"capcode"`
	Agency  *string `json:"agency"`
	Range   string  `json:"range,omitempty"`
	PerDay  float64 `json:"per_day"`
	EntryID *int64  `json:"entry_id"` // already on the list
}

// SearchResult is what the Add box finds (R93b).
type SearchResult struct {
	Results []Found `json:"results"`
	Total   int64   `json:"total"`
	// NoAlias is a capcode typed whole that no alias covers: it can't be
	// added, but an alias can be asked for (R54).
	NoAlias string `json:"no_alias,omitempty"`
}

var digitsRe = regexp.MustCompile(`^[0-9]{1,7}$`)

// Search finds what can be added by capcode, name or agency: aliases of one
// capcode, or the capcode typed when only a range alias covers it. It never
// offers a range (R93b).
func (s *Service) Search(ctx context.Context, userID int64, text string) (SearchResult, error) {
	out := SearchResult{Results: []Found{}}
	text = strings.TrimSpace(text)
	if text == "" || len(text) > maxSearchLength || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return out, nil
	}
	q := s.Store.Queries
	capcode := ""
	if digitsRe.MatchString(text) {
		capcode = decoder.PadCapcode(text)
	}
	rows, err := q.FindNotificationAliases(ctx, db.FindNotificationAliasesParams{Q: text, Capcode: capcode, MaxRows: searchResults})
	if err != nil {
		return out, store.SafeErr("find aliases", err)
	}
	var ids []int64
	var capcodes []string
	exact := false
	for _, r := range rows {
		id := r.ID
		ids = append(ids, id)
		out.Total = r.Total
		exact = exact || r.Pattern == capcode
		out.Results = append(out.Results, Found{AliasID: &id, Name: r.Name, Capcode: r.Pattern, Agency: r.Agency})
	}
	// A whole capcode with no alias of its own. A few digits are more likely
	// the start of one, unless they find nothing.
	if capcode != "" && !exact && (len(text) == 7 || len(rows) == 0) {
		covered, err := s.covering(ctx, q, []string{capcode})
		if err != nil {
			return out, err
		}
		if c, ok := covered[capcode]; ok {
			capcodes = []string{capcode}
			out.Total++
			out.Results = append([]Found{{Name: capcode, Capcode: capcode, Agency: c.Agency, Range: c.Name}}, out.Results...)
		} else {
			out.NoAlias = capcode
		}
	}
	byAlias, byCapcode, err := s.jobs(ctx, q, ids, capcodes, s.now().Add(-perDayWindow))
	if err != nil {
		return out, err
	}
	mine, err := q.NotificationEntries(ctx, userID)
	if err != nil {
		return out, store.SafeErr("notification entries", err)
	}
	for i := range out.Results {
		f := &out.Results[i]
		if f.AliasID != nil {
			f.PerDay = byAlias[*f.AliasID]
		} else {
			f.PerDay = byCapcode[f.Capcode]
		}
		for _, m := range mine {
			if f.AliasID != nil && m.AliasID != nil && *f.AliasID == *m.AliasID || f.AliasID == nil && m.Capcode != nil && *m.Capcode == f.Capcode {
				id := m.ID
				f.EntryID = &id
			}
		}
	}
	return out, nil
}

// Add is what's put on a list: an alias, or a capcode.
type Add struct {
	AliasID *int64 `json:"alias_id"`
	Capcode string `json:"capcode"`
	Paused  bool   `json:"paused"` // Undo puts a paused entry back paused
}

// AddEntry adds an alias or capcode to a person's list, for all their
// devices, and returns its ID. One that's there already is left as it is.
func (s *Service) AddEntry(ctx context.Context, userID int64, a Add) (int64, error) {
	if (a.AliasID == nil) == (a.Capcode == "") {
		return 0, refuse(http.StatusUnprocessableEntity, "bad_entry", "Choose an alias or a capcode.")
	}
	var id int64
	err := s.Store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockNotificationUser(ctx, userID); err != nil {
			return store.SafeErr("lock list", err)
		}
		alias := a.AliasID
		capcode := ""
		if alias != nil {
			r, err := q.NotificationAlias(ctx, *alias)
			if errors.Is(err, pgx.ErrNoRows) {
				return refuse(http.StatusUnprocessableEntity, "no_alias", "That alias doesn't exist any more.")
			}
			if err != nil {
				return store.SafeErr("alias", err)
			}
			if strings.ContainsAny(r.Pattern, "%_") {
				return refuse(http.StatusUnprocessableEntity, "range", "A whole range can't be added. Add the capcodes you need from it.")
			}
		} else {
			if !digitsRe.MatchString(a.Capcode) {
				return refuse(http.StatusUnprocessableEntity, "bad_capcode", "A capcode is 1 to 7 digits.")
			}
			capcode = decoder.PadCapcode(a.Capcode)
			covered, err := s.covering(ctx, q, []string{capcode})
			if err != nil {
				return err
			}
			c, ok := covered[capcode]
			if !ok {
				return refuse(http.StatusUnprocessableEntity, "no_alias", capcode+" has no alias. It can be added once it has one.")
			}
			if c.Pattern == capcode {
				alias = &c.ID
			}
		}
		var err error
		if alias != nil {
			id, err = q.AddNotificationAlias(ctx, db.AddNotificationAliasParams{UserID: userID, AliasID: *alias, Paused: a.Paused})
		} else {
			id, err = q.AddNotificationCapcode(ctx, db.AddNotificationCapcodeParams{UserID: userID, Capcode: capcode, Paused: a.Paused})
		}
		if err != nil {
			return store.SafeErr("add to list", err)
		}
		n, err := q.CountNotificationEntries(ctx, userID)
		if err != nil {
			return store.SafeErr("count list", err)
		}
		if n > MaxEntries {
			return refuse(http.StatusUnprocessableEntity, "too_many", fmt.Sprintf("A list holds at most %d. Remove one first.", MaxEntries))
		}
		return nil
	})
	return id, err
}

// turnOnAllowed counts a person's turn-ons in the last hour.
func (s *Service) turnOnAllowed(userID int64) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnOns == nil {
		s.turnOns = map[int64][]time.Time{}
	}
	var recent []time.Time
	for _, t := range s.turnOns[userID] {
		if now.Sub(t) < time.Hour {
			recent = append(recent, t)
		}
	}
	if len(recent) >= maxTurnOns {
		s.turnOns[userID] = recent
		return false
	}
	s.turnOns[userID] = append(recent, now)
	return true
}

// TurnOn is a browser's subscription, made with PublicKey.
type TurnOn struct {
	PublicKey    string       `json:"public_key"`
	Subscription Subscription `json:"subscription"`
}

// TurnOnDevice turns on the phone or browser of a session (R93a): it gets
// the person's notifications until it's turned off or the session ends.
func (s *Service) TurnOnDevice(ctx context.Context, userID int64, session []byte, t TurnOn) error {
	if !s.Enabled() {
		return errOff
	}
	s.mu.Lock()
	key := s.current
	s.mu.Unlock()
	if t.PublicKey != b64.EncodeToString(key.pub) {
		return refuse(http.StatusConflict, "other_key", "The server's key changed meanwhile. Reload the page and try again.")
	}
	if !s.turnOnAllowed(userID) {
		return refuse(http.StatusTooManyRequests, "too_many", "That's too many times in an hour. Try again later.")
	}
	u, err := t.Subscription.check(s.AnyPort)
	if err == nil {
		_, err = s.Guard.Resolve(ctx, u.Hostname())
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return refuse(http.StatusUnprocessableEntity, "bad_subscription", "This browser's push service can't be used from this server.")
	}
	plain, err := json.Marshal(t.Subscription)
	if err != nil {
		return err
	}
	id := uid()
	sealed, err := s.Box.Seal(deviceAAD(id), plain)
	if err != nil {
		return err
	}
	hash := sha256.Sum256([]byte(t.Subscription.Endpoint))
	return s.Store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockNotificationUser(ctx, userID); err != nil {
			return store.SafeErr("lock devices", err)
		}
		if err := q.ReleaseNotificationEndpoint(ctx, db.ReleaseNotificationEndpointParams{EndpointHash: hash[:], SessionHash: session}); err != nil {
			return store.SafeErr("release push address", err)
		}
		n, err := q.InsertNotificationDevice(ctx, db.InsertNotificationDeviceParams{Uid: id, PushKeyID: key.id, EndpointHash: hash[:],
			Subscription: sealed, SessionHash: session, UserID: userID})
		if err != nil {
			return store.SafeErr("save device", err)
		}
		if n == 0 {
			return refuse(http.StatusUnauthorized, "signed_out", "You've signed out.")
		}
		if err := q.TrimNotificationDevices(ctx, db.TrimNotificationDevicesParams{UserID: userID, Keep: MaxDevices}); err != nil {
			return store.SafeErr("trim devices", err)
		}
		return nil
	})
}
