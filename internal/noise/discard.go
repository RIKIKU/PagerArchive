package noise

// Discarding probably noise, with a quarantine (SPEC.md R35i, ADR 0056).
// While an admin has it on (off by default), each marked page is decided
// once, 10 minutes after its sent time; a page discarded is moved out of
// messages into discarded_pages, so it leaves every view at once, and is
// removed for good 7 days later unless an admin restores it. Logs carry
// page IDs and client IDs only, never a page's text or capcode (P1-P3).

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/RIKIKU/PagerArchive/internal/events"
	"github.com/RIKIKU/PagerArchive/internal/ingest"
	"github.com/RIKIKU/PagerArchive/internal/pipeline"
	"github.com/RIKIKU/PagerArchive/internal/profile"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

const (
	// settingKey holds the setting (Setting, as JSON); absent is off.
	settingKey = "noise_discard"
	// placeKey holds how far the walk has decided (place, as JSON).
	placeKey = "noise_discard_place"
)

// Hold is how long after its sent time a marked page is decided: far past
// R19's 10-second dedup window, and once leg (b)'s 10 minutes around it
// have passed, so its mark has settled.
const Hold = Window

// Keep is how long a discarded page stays in quarantine.
const Keep = 7 * 24 * time.Hour

// MinListening is how many other receivers must have been listening.
const MinListening = 2

// batch is how many marked pages, or expired quarantined ones, one step reads.
const batch = 500

// Why a marked page is kept rather than discarded, as codes.
const (
	KeepOff        = "off"           // discarding is off
	KeepNotSettled = "not_settled"   // (1) less than Hold since its sent time
	KeepNotMarked  = "not_marked"    // (1) no longer probably noise
	KeepListening  = "few_listening" // (2) fewer than two other receivers listening
	KeepUsed       = "used"          // (3) an integration, a large event or an album has it
	KeepRestored   = "restored"      // (4) an admin restored it before
	KeepBefore     = "before"        // (5) sent before discarding was turned on
)

// Facts are what the decision reads about one page.
type Facts struct {
	SentAt time.Time
	Marked bool
	// Clients is how many clients have a copy; Listening the other clients
	// with a copy of some page within Window either side of its sent time.
	Clients   int
	Listening []string
	Delivered bool // an integration was told, or is to be (any delivery)
	InEvent   bool
	InAlbum   bool
	Kept      bool // an admin restored it
}

// Setting is the admin's setting: whether discarding is on, since when,
// and whether pages badged before then are discarded too.
type Setting struct {
	Discard bool      `json:"discard"`
	Since   time.Time `json:"since"`
	Earlier bool      `json:"earlier"`
}

// From is the earliest sent time discarded under s: Since, or none with Earlier.
func (s Setting) From() time.Time {
	if s.Earlier {
		return time.Time{}
	}
	return s.Since
}

// Decide is R35i's rule: whether a page with facts f is discarded at now
// under setting s, and if not, why (a Keep code).
func Decide(f Facts, s Setting, now time.Time) (bool, string) {
	switch {
	case !s.Discard:
		return false, KeepOff
	case now.Sub(f.SentAt) < Hold:
		return false, KeepNotSettled
	case !f.Marked || f.Clients != 1:
		return false, KeepNotMarked
	case f.Kept:
		return false, KeepRestored
	case f.Delivered || f.InEvent || f.InAlbum:
		return false, KeepUsed
	case f.SentAt.Before(s.From()):
		return false, KeepBefore
	case len(f.Listening) < MinListening:
		return false, KeepListening
	}
	return true, ""
}

// place is how far the walk has got: the last page decided, by sent time and ID.
type place struct {
	At time.Time `json:"at"`
	ID int64     `json:"id"`
}

// Reparser re-parses one page in a transaction (reparse.Worker).
type Reparser interface {
	Candidates(ctx context.Context) ([]ingest.Candidate, error)
	ReparseInTx(ctx context.Context, q *db.Queries, cands []ingest.Candidate, m db.MessagesToReparseRow, aff *events.Affected) error
	RebuildEvents(ctx context.Context, aff *events.Affected) error
}

// Discarder does the decisions, the quarantine's removals and restores.
type Discarder struct {
	Store   *store.Store
	Network *profile.Network // redaction rules, applied again on restore (P1)
	Log     *slog.Logger
	Now     func() time.Time
	// Changed tells the live views a page left or came back (live.Hub's
	// PublishChange); nil tells nothing.
	Changed func(id int64) int
	// Reparse parses a restored page again when the redaction rules changed
	// its text in quarantine (ADR 0064): the re-parse worker. nil parses
	// nothing.
	Reparse Reparser

	mu     sync.Mutex // one RunOnce at a time
	cmu    sync.Mutex
	counts map[string]uint64 // pages discarded since the start, by client
}

func (d *Discarder) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// Counts is the pages discarded since the API started, by client (R52).
func (d *Discarder) Counts() map[string]uint64 {
	d.cmu.Lock()
	defer d.cmu.Unlock()
	out := make(map[string]uint64, len(d.counts))
	for k, v := range d.counts {
		out[k] = v
	}
	return out
}

func (d *Discarder) count(client string) {
	d.cmu.Lock()
	defer d.cmu.Unlock()
	if d.counts == nil {
		d.counts = map[string]uint64{}
	}
	d.counts[client]++
}

// GetSetting is the setting now: off unless an admin turned it on.
func (d *Discarder) GetSetting(ctx context.Context) (Setting, error) {
	return getSetting(ctx, d.Store.Queries)
}

func getSetting(ctx context.Context, q *db.Queries) (Setting, error) {
	v, err := q.GetSetting(ctx, settingKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return Setting{}, nil
	}
	if err != nil {
		return Setting{}, err
	}
	var s Setting
	if err := json.Unmarshal([]byte(v), &s); err != nil {
		return Setting{}, nil // unreadable: off
	}
	return s, nil
}

// SetDiscard turns discarding on or off. Turning it on starts the walk at
// now, or at the beginning with earlier; turning it on while it's on, or
// off while it's off, changes nothing.
func (d *Discarder) SetDiscard(ctx context.Context, on, earlier bool) (Setting, error) {
	var out Setting
	err := d.Store.InTx(ctx, func(q *db.Queries) error {
		cur, err := getSetting(ctx, q)
		if err != nil {
			return err
		}
		if cur.Discard == on && (!on || cur.Earlier || !earlier) {
			out = cur
			return nil
		}
		s := Setting{Discard: on}
		if on {
			s.Since, s.Earlier = d.now().UTC(), earlier
			p := place{At: s.Since}
			if earlier {
				p = place{}
			}
			b, _ := json.Marshal(p)
			if err := q.SetSetting(ctx, db.SetSettingParams{Key: placeKey, Value: string(b)}); err != nil {
				return err
			}
		}
		b, _ := json.Marshal(s)
		out = s
		return q.SetSetting(ctx, db.SetSettingParams{Key: settingKey, Value: string(b)})
	})
	return out, err
}

// Run decides and removes every interval until ctx ends.
func (d *Discarder) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if _, _, err := d.RunOnce(ctx); err != nil && ctx.Err() == nil {
			d.Log.Error("discarding probably noise", "error", store.SafeError(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunOnce decides the marked pages settled since the walk's place, while
// discarding is on, then removes the quarantine's pages past their 7 days.
func (d *Discarder) RunOnce(ctx context.Context) (discarded, removed int64, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, err := d.GetSetting(ctx)
	if err != nil {
		return 0, 0, err
	}
	if s.Discard {
		if discarded, err = d.decide(ctx, s); err != nil {
			return discarded, 0, err
		}
	}
	removed, err = d.removeExpired(ctx)
	return discarded, removed, err
}

func (d *Discarder) getPlace(ctx context.Context) (place, error) {
	v, err := d.Store.GetSetting(ctx, placeKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return place{}, nil
	}
	if err != nil {
		return place{}, err
	}
	var p place
	_ = json.Unmarshal([]byte(v), &p)
	return p, nil
}

func (d *Discarder) decide(ctx context.Context, s Setting) (int64, error) {
	p, err := d.getPlace(ctx)
	if err != nil {
		return 0, err
	}
	now := d.now()
	var n int64
	for {
		rows, err := d.Store.NoiseCandidates(ctx, db.NoiseCandidatesParams{FromAt: p.At, FromID: p.ID, Settled: now.Add(-Hold), Batch: batch})
		if err != nil {
			return n, err
		}
		for _, r := range rows {
			f := Facts{SentAt: r.SentAt, Marked: r.ProbablyNoise, Clients: int(r.Clients), Listening: r.Listening,
				Delivered: r.Delivered, InEvent: r.InEvent, InAlbum: r.InAlbum, Kept: r.Kept}
			if ok, _ := Decide(f, s, now); ok {
				gone, err := d.discard(ctx, r, now)
				if err != nil {
					return n, err
				}
				if gone {
					n++
				}
			}
			p = place{At: r.SentAt, ID: r.ID}
		}
		if len(rows) > 0 {
			b, _ := json.Marshal(p)
			if err := d.Store.SetSetting(ctx, db.SetSettingParams{Key: placeKey, Value: string(b)}); err != nil {
				return n, err
			}
		}
		if len(rows) < batch {
			return n, nil
		}
	}
}

// discard moves one page into the quarantine, under its capcode's lock.
func (d *Discarder) discard(ctx context.Context, r db.NoiseCandidatesRow, now time.Time) (bool, error) {
	var gone int64
	err := d.Store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockCapcode(ctx, r.Capcode); err != nil {
			return err
		}
		var err error
		gone, err = q.DiscardPage(ctx, db.DiscardPageParams{ID: r.ID, Listening: r.Listening, DiscardedAt: now, RemoveAfter: now.Add(Keep)})
		return err
	})
	if err != nil || gone == 0 {
		return false, err
	}
	d.count(r.ClientID)
	d.Log.Info("page discarded as probably noise", "message", r.ID, "client", r.ClientID, "listening", len(r.Listening))
	if d.Changed != nil {
		d.Changed(r.ID)
	}
	return true, nil
}

func (d *Discarder) removeExpired(ctx context.Context) (int64, error) {
	var n int64
	for {
		k, err := d.Store.RemoveExpiredDiscarded(ctx, db.RemoveExpiredDiscardedParams{Now: d.now(), Batch: batch})
		n += k
		if err != nil {
			return n, err
		}
		if k < batch {
			break
		}
	}
	if n > 0 {
		d.Log.Info("discarded pages removed for good after 7 days", "count", n)
	}
	return n, nil
}

// Restore puts a quarantined page back exactly as it was (with the
// redaction rules in use applied, P1), marks it never to be discarded
// again, and tells the live views. ok is false when it isn't in quarantine.
//
// A page whose text the rules changed while it was in quarantine, or
// change now, comes back without what was parsed from its old text, and is
// parsed and placed again from the text it has, in the same transaction
// (P1, ADR 0064): its parsed fields (a job number from the network's
// pattern, fireground channels) could hold what the rules now remove, and
// retroactive redaction re-parses only pages whose text it changes, which
// a restored page's no longer is. The large events around it are then
// rebuilt if the re-parse says so (R87f).
func (d *Discarder) Restore(ctx context.Context, id int64, by int64) (ok bool, err error) {
	var cands []ingest.Candidate
	if d.Reparse != nil {
		if cands, err = d.Reparse.Candidates(ctx); err != nil {
			return false, err
		}
	}
	var aff events.Affected
	err = d.Store.InTx(ctx, func(q *db.Queries) error {
		rows, err := q.DiscardedOneForRedaction(ctx, id)
		if err != nil || len(rows) == 0 {
			return err
		}
		r := rows[0]
		changed, err := redactRow(ctx, q, d.Network, r.MessageID, r.Capcode, r.Text, r.Receptions)
		if err != nil {
			return err
		}
		if ok, err = q.RestoreDiscarded(ctx, id); err != nil || !ok {
			return err
		}
		if (changed || (r.FieldsDropped != nil && *r.FieldsDropped)) && d.Reparse != nil {
			ms, err := q.MessagesByIDs(ctx, []int64{id})
			if err != nil {
				return err
			}
			if len(ms) == 1 {
				if err := d.Reparse.ReparseInTx(ctx, q, cands, db.MessagesToReparseRow(ms[0]), &aff); err != nil {
					return err
				}
			}
		}
		var kb *int64
		if by != 0 {
			kb = &by
		}
		return q.KeepNoise(ctx, db.KeepNoiseParams{ID: id, KeptAt: d.now(), KeptBy: kb})
	})
	if err != nil || !ok {
		return false, err
	}
	if aff.Len() > 0 {
		// The page is restored whatever this does: the next re-parse's
		// rebuild puts the events right.
		if err := d.Reparse.RebuildEvents(ctx, &aff); err != nil {
			d.Log.Error("rebuild large events after a restore", "message", id, "error", store.SafeError(err))
		}
	}
	if d.Changed != nil {
		d.Changed(id)
	}
	return true, nil
}

// RedactQuarantine applies the network's redaction rules to the
// quarantine's texts (P1, R45a), in q's transaction: retroactive
// redaction does it before the rules count as applied. It returns how
// many pages' text changed.
func RedactQuarantine(ctx context.Context, q *db.Queries, n *profile.Network) (int, error) {
	rows, err := q.DiscardedForRedaction(ctx)
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, r := range rows {
		if pipeline.Redact(n, r.Text) != r.Text {
			changed++
		}
		if _, err := redactRow(ctx, q, n, r.MessageID, r.Capcode, r.Text, r.Receptions); err != nil {
			return changed, err
		}
	}
	return changed, nil
}

// redactRow writes one quarantined page's redacted texts, if the rules
// change any: its own (and dedup hash) and its copies' own (R19a), a copy
// whose text is then the page's keeping none. changed says its own text
// changed: RedactDiscarded then drops what was parsed from the old one.
func redactRow(ctx context.Context, q *db.Queries, n *profile.Network, id int64, capcode, text string, receptions []byte) (changed bool, err error) {
	if n == nil {
		return false, nil
	}
	newText := pipeline.Redact(n, text)
	var recs []map[string]any
	if err := json.Unmarshal(receptions, &recs); err != nil {
		return false, err
	}
	recChanged := false
	for _, rec := range recs {
		t, ok := rec["text"].(string)
		if !ok {
			continue
		}
		nt := pipeline.Redact(n, t)
		if nt == newText {
			rec["text"] = nil
			recChanged = true
		} else if nt != t {
			rec["text"] = nt
			recChanged = true
		}
	}
	if newText == text && !recChanged {
		return false, nil
	}
	b, err := json.Marshal(recs)
	if err != nil {
		return false, err
	}
	key := pipeline.DedupKey(pipeline.Prepared{Capcode: capcode, Text: newText})
	return newText != text, q.RedactDiscarded(ctx, db.RedactDiscardedParams{ID: id, Text: newText, DedupKey: key, Receptions: b})
}

// Quarantined is one page in quarantine, as Administration lists it.
type Quarantined struct {
	ID          int64     `json:"id"`
	ClientID    string    `json:"client_id"`
	ClientName  string    `json:"client_name"`
	Capcode     string    `json:"capcode"`
	Text        string    `json:"text"`
	SentAt      time.Time `json:"sent_at"`
	Listening   []Client  `json:"listening"`
	DiscardedAt time.Time `json:"discarded_at"`
	RemoveAfter time.Time `json:"remove_after"`
	// Why is the reason, in words.
	Why string `json:"why"`
}

// Client is a receiver, by ID and name.
type Client struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// List is the quarantine, newest first, at most max pages, and how many it holds.
func (d *Discarder) List(ctx context.Context, max int) ([]Quarantined, int64, error) {
	rows, err := d.Store.ListDiscarded(ctx, int32(max))
	if err != nil {
		return nil, 0, err
	}
	total, err := d.Store.CountDiscarded(ctx)
	if err != nil {
		return nil, 0, err
	}
	clients, err := d.Store.ListClients(ctx)
	if err != nil {
		return nil, 0, err
	}
	names := make(map[string]string, len(clients))
	for _, c := range clients {
		names[c.ID] = c.Name
	}
	out := make([]Quarantined, 0, len(rows))
	for _, r := range rows {
		l := make([]Client, 0, len(r.Listening))
		for _, id := range r.Listening {
			name := names[id]
			if name == "" {
				name = id
			}
			l = append(l, Client{ID: id, Name: name})
		}
		sort.Slice(l, func(i, j int) bool { return l[i].Name < l[j].Name })
		out = append(out, Quarantined{ID: r.MessageID, ClientID: r.ClientID, ClientName: r.ClientName, Capcode: r.Capcode,
			Text: r.Text, SentAt: r.SentAt, Listening: l, DiscardedAt: r.DiscardedAt, RemoveAfter: r.RemoveAfter,
			Why: Why(r.ClientName, l)})
	}
	return out, total, nil
}

// Why is the reason a page was discarded, in words.
func Why(heardBy string, listening []Client) string {
	names := make([]string, len(listening))
	for i, c := range listening {
		names[i] = c.Name
	}
	return "Heard only by " + heardBy + " while " + andList(names) + " were listening; matched no format; nothing else to its capcode was really heard"
}

func andList(s []string) string {
	switch len(s) {
	case 0:
		return "no other receivers"
	case 1:
		return s[0]
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}
