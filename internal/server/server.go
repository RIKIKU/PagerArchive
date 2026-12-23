// Package server is the HTTP API. Handlers never log or echo page text (P1).
package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/RIKIKU/PagerArchive/internal/accounts"
	"github.com/RIKIKU/PagerArchive/internal/areas"
	"github.com/RIKIKU/PagerArchive/internal/catalog"
	"github.com/RIKIKU/PagerArchive/internal/decoder"
	"github.com/RIKIKU/PagerArchive/internal/dontstore"
	"github.com/RIKIKU/PagerArchive/internal/features"
	"github.com/RIKIKU/PagerArchive/internal/ingest"
	"github.com/RIKIKU/PagerArchive/internal/integrations"
	"github.com/RIKIKU/PagerArchive/internal/live"
	"github.com/RIKIKU/PagerArchive/internal/livechannels"
	"github.com/RIKIKU/PagerArchive/internal/nightly"
	"github.com/RIKIKU/PagerArchive/internal/noise"
	"github.com/RIKIKU/PagerArchive/internal/notify"
	"github.com/RIKIKU/PagerArchive/internal/redaction"
	"github.com/RIKIKU/PagerArchive/internal/reparse"
	"github.com/RIKIKU/PagerArchive/internal/reports"
	"github.com/RIKIKU/PagerArchive/internal/stations"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/telemetry"
)

// MaxFuture is how far ahead of the server's clock a receive time may be.
const MaxFuture = ingest.MaxFuture

// MaxTextBytes caps a page's text. POCSAG pages are far shorter.
const MaxTextBytes = ingest.MaxTextBytes

// Server serves the API.
type Server struct {
	Store    *store.Store
	Ingest   *ingest.Service
	Log      *slog.Logger
	Now      func() time.Time
	Hub      *live.Hub
	Location *time.Location // deployment time zone (R35a)
	// Accounts and OIDC sign users in (R40-R44). AppURL is the public URL.
	Accounts *accounts.Service
	// Catalog changes aliases (R53-R58).
	Catalog *catalog.Catalog
	// Reports counts jobs for M24's reports (R38a-R38i).
	Reports *reports.Service
	OIDC    *OIDC
	// PowerShell checks the PowerShell module's tokens (R60); nil refuses them.
	PowerShell *PowerShell
	// ServiceAccounts checks service accounts' tokens (R62a, ADR 0048): the
	// same checks, for its own Authentik client; nil refuses them.
	ServiceAccounts *PowerShell
	AppURL          *url.URL
	// AccountURL is where users change their name and password (Authentik).
	AccountURL string
	// PasskeySetupURL is Authentik's page for adding a passkey, which
	// returns to the Profile. Profile's Add a passkey reaches it through
	// /auth/passkey, which signs in first (R44d, ADR 0059). PasskeysURL is
	// where the user's passkeys are listed and removed.
	PasskeySetupURL string
	PasskeysURL     string
	// UI serves the browser app; nil serves none.
	UI http.Handler
	// Nightly is the retention and redaction job (R45).
	Nightly *nightly.Job
	// Reparse is how far the re-parse has got and its state (R23b, R23c),
	// for /metrics and the admin's status; nil shows none on /metrics.
	Reparse *reparse.Progress
	// Redaction is retroactive redaction (P1, R45a): its status and an
	// admin's controls, and its progress on /metrics; nil has none.
	Redaction *redaction.Worker
	// DontStore deletes the stored pages a "Don't store pages" template
	// covers (R96d): its status and an admin's controls, and its progress
	// on /metrics; nil has none.
	DontStore *dontstore.Worker
	// Noise is discarding probably noise and its quarantine (R35i); nil
	// leaves its routes 404 and its metrics out.
	Noise *noise.Discarder
	// BackupStatusFile is where the backup service says how it went ("" for a
	// stack without one), and Started when this API started (R86a).
	BackupStatusFile string
	Started          time.Time
	// BackupRequestFile is where the API asks for a backup now ("" where it
	// can't: Back up now, R86a).
	BackupRequestFile string
	// AutoUpgradeStatusFile is where the host's automatic upgrades say what
	// they last did (R84h; "" where they can't be on).
	AutoUpgradeStatusFile string
	// MapTiles is the PMTiles extract's path ("" for none) and MapAttribution
	// its credit line (R35).
	MapTiles, MapAttribution string
	// RadioArchiveURL is the radio beside it (R92), without a trailing slash;
	// "" when it stands alone, and nothing links to the radio.
	RadioArchiveURL string
	// LiveChannels asks the radio which channels it has live (R92g, ADR
	// 0057); nil standalone.
	LiveChannels *livechannels.Client
	// LookCookieDomain is the parent domain of the look cookie the apps
	// share (R92b, LOOK_COOKIE_DOMAIN); "" when there's none, and the look
	// is the account's alone.
	LookCookieDomain string
	// Areas are the network profile's layers of areas (R88), in its order;
	// none when it names none. A layer that didn't load has its Error.
	Areas []*areas.Layer
	// Stations matches aliases to the network profile's stations (R35j, ADR
	// 0061); nil when it names none or they didn't load.
	Stations *stations.Matcher
	// Integrations forwards new pages to users' systems (R47-R51c); nil
	// leaves them out.
	Integrations *integrations.Service
	// Notifications sends to people's phones and browsers (R93-R93i).
	Notifications *notify.Service
	// Features says who can see each feature being tried out (R94); nil: nobody.
	Features *features.Gate
	// MetricsToken guards /metrics ("" turns it off); Locks counts locked
	// accounts for it (nil leaves that metric out) (R52).
	MetricsToken string
	Locks        LockCounter
	Version      string
	// RadioArchiveName is the name the app switcher shows (R77e), when
	// RadioArchiveURL is set.
	RadioArchiveName string
	// Flagged has the flagged messages' counts for /metrics, counted in the
	// background (R52); nil leaves them out.
	Flagged *FlagCounts
	// Extensions has the database extensions' pending updates for /metrics,
	// checked at start and every hour (R84c); nil leaves them out.
	Extensions *ExtensionChecks
	// Tracer traces requests, ingest and live updates (R71, R72); nil
	// traces nothing. Requests counts them for /metrics.
	Tracer   trace.Tracer
	Requests *telemetry.RequestMetrics

	// SearchWait, for tests: how long a search waits for its turn at most
	// (R33c), if set.
	SearchWait time.Duration

	pages pageCounts
	dedup dedupCounts
	// searches shares out each user's searches (R33c).
	searches searchTurns
	// versions is each client's version as last stored (R14c).
	versions clientVersions
	http     *telemetry.HTTP
	// ingest stores one page at a time and announces it before the next, so
	// message IDs reach live connections in increasing order (ADR 0010 §3).
	ingest sync.Mutex
	// signOuts holds a signed-out browser's ID token for its hop to
	// Authentik (R40b).
	signOuts signOuts
}

// Handler returns the API's routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	// Spans are named by these patterns, and nothing else (R70).
	var patterns []string
	handle := func(pattern string, h http.Handler) {
		mux.Handle(pattern, h)
		patterns = append(patterns, pattern)
	}
	handle("POST /api/v1/pages", http.HandlerFunc(s.postPage))
	// R84p: a client host's automatic upgrades report, with the client's own key.
	handle("POST /api/v1/client/auto-upgrade", http.HandlerFunc(s.postClientAutoUpgrade))
	// Everything else under /api/v1 needs a signed-in user (A29).
	// A service account only reads, and not people's details (R62a).
	for pattern, h := range s.apiRoutes() {
		handle(pattern, s.signedIn(s.serviceGate(pattern, h)))
	}
	// Any other /api/v1 path: 401 without a session, 404 with one.
	handle("/api/", s.signedIn(noSuchRoute))
	handle("GET /auth/login", http.HandlerFunc(s.login))
	handle("GET /auth/passkey", http.HandlerFunc(s.passkey))
	handle("GET /auth/callback", http.HandlerFunc(s.callback))
	handle("POST /auth/logout", http.HandlerFunc(s.logout))
	handle("GET /auth/end-session", http.HandlerFunc(s.endSession))
	// R92d: Authentik's server posts here, with no browser.
	handle("POST /auth/backchannel-logout", http.HandlerFunc(s.backchannelLogout))
	handle("GET /auth/status", http.HandlerFunc(s.authStatus))
	handle("GET /auth/powershell", http.HandlerFunc(s.powershellSettings))
	handle("POST /auth/first-admin", http.HandlerFunc(s.firstAdmin))
	handle("GET /metrics", http.HandlerFunc(s.metrics))
	// R93i: a phone showed a reminder. No session: it mustn't renew one.
	handle("POST /api/v1/notifications/received", http.HandlerFunc(s.notificationReceived))
	// The app says its name, so a receiving client can tell it has reached
	// PagerArchive and not another app (R15a, ADR 0065). Nothing more: no
	// version, no state.
	handle("GET /healthz", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "app": "pagerarchive"})
	}))
	if s.UI != nil {
		handle("/", s.UI)
	}
	telemetry.AllowSpanNames(telemetry.RouteNames(patterns)...)
	if s.Requests == nil {
		s.Requests = &telemetry.RequestMetrics{}
	}
	// A client's page post starts its span once the key is checked, so only
	// a client's trace context is continued (R70).
	s.http = &telemetry.HTTP{Tracer: s.Tracer, Metrics: s.Requests, Deferred: func(r *http.Request) bool {
		return r.Method == http.MethodPost && r.URL.Path == "/api/v1/pages"
	}}
	// Browsers may only change things from this site; API clients (no
	// Origin or Sec-Fetch-Site header) are unaffected.
	return s.http.Handler(securityHeaders(http.NewCrossOriginProtection().Handler(mux)))
}

// noSuchRoute answers a signed-in request for an API path there isn't.
func noSuchRoute(w http.ResponseWriter, _ *http.Request) {
	problem(w, http.StatusNotFound, "not found")
}

// securityHeaders sets headers every response gets.
func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		h.ServeHTTP(w, r)
	})
}

// PageRequest is the body of POST /api/v1/pages.
type PageRequest struct {
	ClientID   string    `json:"client_id"`
	Capcode    string    `json:"capcode"`
	Text       string    `json:"text"`
	ReceivedAt time.Time `json:"received_at"`
	Function   int       `json:"function"`
	Baud       int       `json:"baud"`
}

// PageResponse is the reply to a stored, duplicate or ignored page.
type PageResponse struct {
	Outcome   ingest.Outcome `json:"outcome"`
	MessageID int64          `json:"message_id,omitempty"`
}

var capcodeRe = regexp.MustCompile(`^[0-9]{1,7}$`)

func (s *Server) postPage(w http.ResponseWriter, r *http.Request) {
	clientID, ok := s.authenticate(r.Context(), w, r)
	// The trace a request carries is continued only once its key says it's
	// a receiving client's; anything else starts its own (R70, R71).
	r = telemetry.ContinueRequest(s.Tracer, r, ok)
	ctx := r.Context()
	if !ok {
		return
	}
	// R14c: the version the client says it runs, stored when it changes.
	s.noteClientVersion(ctx, clientID, userAgentVersion(r.Header.Get("User-Agent")))
	// The ingest span: its outcome, and the stored message's ID (R71).
	ctx, span := telemetry.Or(s.Tracer).Start(ctx, "ingest", trace.WithAttributes(attribute.String("pagerarchive.client.id", clientID)))
	defer span.End()
	refused := func(kind string) {
		span.SetAttributes(attribute.String("pagerarchive.ingest.outcome", "refused"), attribute.String("error.type", kind))
	}
	var req PageRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		// Decoder errors can quote the body, so they're never echoed or logged.
		refused("invalid_json")
		problem(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	switch {
	case req.ClientID != "" && req.ClientID != clientID:
		refused("wrong_client")
		problem(w, http.StatusForbidden, "client_id doesn't match the API key")
		return
	case !capcodeRe.MatchString(req.Capcode):
		refused("invalid_capcode")
		problem(w, http.StatusUnprocessableEntity, "capcode must be 1 to 7 digits")
		return
	case req.Text == "" || len(req.Text) > MaxTextBytes || !utf8.ValidString(req.Text):
		refused("invalid_text")
		problem(w, http.StatusUnprocessableEntity, "text must be 1 to 4096 bytes of UTF-8")
		return
	case req.ReceivedAt.IsZero():
		refused("no_receive_time")
		problem(w, http.StatusUnprocessableEntity, "received_at is required")
		return
	case req.ReceivedAt.After(s.Now().Add(MaxFuture)):
		refused(CodeClockAhead)
		s.pages.add("clock_ahead")
		s.Log.WarnContext(ctx, "page rejected: client clock ahead", "client", clientID)
		if err := s.Store.MarkClockAhead(ctx, clientID); err != nil {
			if s.abandoned(w, r, err) {
				return
			}
			s.Log.ErrorContext(ctx, "mark clock ahead", "client", clientID, "error", store.SafeError(err))
		}
		writeJSON(w, http.StatusUnprocessableEntity, Problem{
			Error: "received_at is more than 60 s ahead of the server's clock",
			Code:  CodeClockAhead,
		})
		return
	}
	s.ingest.Lock()
	res, err := s.Ingest.Ingest(ctx, clientID, ingest.Page{
		Capcode:    decoder.PadCapcode(req.Capcode),
		Text:       req.Text,
		ReceivedAt: req.ReceivedAt.UTC(),
		Function:   req.Function,
		Baud:       req.Baud,
	})
	outcome, id := res.Outcome, res.MessageID
	if err == nil && (outcome == ingest.Stored || res.Swapped) && s.Hub != nil {
		// The live update: the open lists and watches it reached (R71). No
		// span per viewer, so no trace ties a user to a message (R70). A
		// message that took a better copy's text is shown again (R19a).
		_, span := telemetry.Or(s.Tracer).Start(ctx, "live.publish")
		if res.Swapped {
			span.SetAttributes(attribute.Int("pagerarchive.live.connections", s.Hub.PublishChange(id)))
		} else {
			span.SetAttributes(attribute.Int("pagerarchive.live.connections", s.Hub.Publish(id)))
		}
		span.End()
	}
	if err == nil && res.EventOpened && s.Hub != nil {
		// R77c: the side menu's dot, in every open browser.
		s.Hub.EventOpened()
	}
	s.ingest.Unlock()
	if err != nil {
		span.SetAttributes(attribute.String("error.type", "store_failed"))
		span.SetStatus(codes.Error, "")
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.ErrorContext(ctx, "ingest failed", "client", clientID, "error", err.Error())
		problem(w, http.StatusInternalServerError, "couldn't store the page")
		return
	}
	span.SetAttributes(attribute.String("pagerarchive.ingest.outcome", string(outcome)))
	if id != 0 {
		span.SetAttributes(attribute.Int64("pagerarchive.message.id", id))
	}
	if res.Dedup != "" {
		span.SetAttributes(attribute.String("pagerarchive.ingest.dedup", string(res.Dedup)))
	}
	if res.Dedup == ingest.Near {
		// Counts and codes only (P1): never either copy's text.
		s.Log.InfoContext(ctx, "page", "client", clientID, "outcome", string(outcome), "message_id", id,
			"dedup", string(res.Dedup), "kept", string(res.Kept), "shape", string(res.Shape), "swapped", res.Swapped, "late", res.Late)
	} else {
		s.Log.InfoContext(ctx, "page", "client", clientID, "outcome", string(outcome), "message_id", id)
	}
	s.pages.add(string(outcome))
	s.dedup.note(clientID, res)
	if outcome == ingest.Stored || res.Swapped {
		// Its deliveries were queued with it; send them now (R51a: within 5 s).
		s.Integrations.Wake()
		// And have the notifications queued with it wait out their delay.
		s.Notifications.Wake()
	}
	writeJSON(w, http.StatusOK, PageResponse{Outcome: outcome, MessageID: id})
}

func (s *Server) authenticate(ctx context.Context, w http.ResponseWriter, r *http.Request) (string, bool) {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || key == "" {
		problem(w, http.StatusUnauthorized, "missing API key")
		return "", false
	}
	id, err := s.Store.ActiveClientByKeyHash(ctx, store.HashKey(key))
	if errors.Is(err, pgx.ErrNoRows) {
		problem(w, http.StatusUnauthorized, "unknown or revoked API key")
		return "", false
	}
	if err != nil {
		if s.abandoned(w, r, err) {
			return "", false
		}
		s.Log.ErrorContext(ctx, "authenticate", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "couldn't check the API key")
		return "", false
	}
	return id, true
}

// Problem is the body of an error response. Code, when set, is stable for
// clients to act on.
type Problem struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// CodeClockAhead: the receive time is more than MaxFuture ahead of the
// server's clock (ADR 0002).
const CodeClockAhead = "clock_ahead"

// abandoned says whether err is only r being abandoned (R73a): the browser
// or client went away mid-request, so its context was cancelled and the
// work stopped. If so, that's logged at INFO with the route pattern (never
// the path or query, R70), r is answered and counted as 499
// (telemetry.Abandon), and the caller only returns. Any other error, our
// own time limits included, is the caller's to log as before.
func (s *Server) abandoned(w http.ResponseWriter, r *http.Request, err error) bool {
	if !s.noteAbandoned(r, err) {
		return false
	}
	problem(w, telemetry.StatusClientClosedRequest, "request abandoned")
	return true
}

// noteAbandoned is abandoned for a live-update stream, whose status was
// written when it started: it logs and counts, but writes nothing.
func (s *Server) noteAbandoned(r *http.Request, err error) bool {
	if !telemetry.Abandoned(r.Context(), err) {
		return false
	}
	telemetry.Abandon(r)
	s.Log.InfoContext(r.Context(), "request abandoned", "route", telemetry.Route(r))
	return true
}

func problem(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, Problem{Error: msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// apiRoutes are the routes under /api/v1 that need a signed-in user (A29).
func (s *Server) apiRoutes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /api/v1/meta":           s.getMeta,
		"GET /api/v1/messages":       s.listMessages,
		"GET /api/v1/messages/{id}":  s.getMessage,
		"GET /api/v1/messages/by-id": s.messagesByID,
		// The scrubber (R81b-R81d) and albums (R82-R82f), ADR 0026.
		"GET /api/v1/messages/counts":                     s.messageCounts,
		"GET /api/v1/messages/{id}/albums":                s.messageAlbums,
		"GET /api/v1/albums":                              s.listAlbums,
		"POST /api/v1/albums":                             s.createAlbum,
		"GET /api/v1/albums/{id}":                         s.getAlbum,
		"PATCH /api/v1/albums/{id}":                       s.updateAlbum,
		"DELETE /api/v1/albums/{id}":                      s.deleteAlbum,
		"PUT /api/v1/albums/{id}/messages/{message}":      s.addToAlbum,
		"DELETE /api/v1/albums/{id}/messages/{message}":   s.removeFromAlbum,
		"PUT /api/v1/albums/{id}/messages/{message}/note": s.setNote,
		// Large events (R87c, ADR 0027): every signed-in user's.
		"GET /api/v1/large-events":            s.listLargeEvents,
		"GET /api/v1/large-events/{id}":       s.getLargeEvent,
		"GET /api/v1/large-events/{id}/areas": s.getLargeEventAreas,
		"GET /api/v1/admin/large-events":      s.adminOnly(s.getLargeEventSettings),
		"PUT /api/v1/admin/large-events":      s.adminOnly(s.putLargeEventSettings),
		"GET /api/v1/jobs/{job}":              s.getJob,
		"GET /api/v1/jobs/{job}/areas":        s.getJobAreas,
		"GET /api/v1/capcodes/unaliased":      s.unaliased,
		"GET /api/v1/search/values":           s.searchValues,
		"GET /api/v1/capcodes/{capcode}":      s.getCapcode,
		"GET /api/v1/aliases/{id}":            s.getAlias,
		"GET /api/v1/map":                     s.mapMessages,
		"GET /api/v1/map/tiles.pmtiles":       s.mapTiles,
		"GET /api/v1/map/areas/{layer}":       s.mapAreas,
		"GET /api/v1/map/stations":            s.mapStations,
		"GET /api/v1/reports/capcode":         s.capcodeReport,
		"GET /api/v1/reports/options":         s.reportOptions,
		"GET /api/v1/reports/busiest":         s.busiestReport,
		"GET /api/v1/reports/localities":      s.localitiesReport,
		"GET /api/v1/reports/busy-times":      s.busyTimesReport,
		"GET /api/v1/reports/event-types":     s.eventTypesReport,
		"GET /api/v1/reports/job-size":        s.jobSizeReport,
		"GET /api/v1/reports/long-jobs":       s.longJobsReport,
		"GET /api/v1/reports/appliances":      s.appliancesReport,
		"GET /api/v1/reports/large-events":    s.largeEventsReport,
		"GET /api/v1/reports/jobs":            s.jobsReport,
		"GET /api/v1/admin/retention":         s.adminOnly(s.getRetention),
		"GET /api/v1/admin/areas":             s.adminOnly(s.adminAreas),
		"PUT /api/v1/admin/retention":         s.adminOnly(s.putRetention),
		"GET /api/v1/admin/backup":            s.adminOnly(s.getBackup),
		"POST /api/v1/admin/backup":           s.adminOnly(s.postBackup),
		"GET /api/v1/admin/auto-upgrade":      s.adminOnly(s.getAutoUpgrade),
		// The re-parse's state and an admin's controls (R23c, ADR 0043).
		"GET /api/v1/admin/reparse":           s.adminOnly(s.getReparse),
		"POST /api/v1/admin/reparse/pause":    s.adminOnly(s.pauseReparse),
		"POST /api/v1/admin/reparse/resume":   s.adminOnly(s.resumeReparse),
		"POST /api/v1/admin/reparse/stop":     s.adminOnly(s.stopReparse),
		"POST /api/v1/admin/reparse/start":    s.adminOnly(s.startReparse),
		"GET /api/v1/admin/redaction":         s.adminOnly(s.getRedaction),
		"POST /api/v1/admin/redaction/pause":  s.adminOnly(s.pauseRedaction),
		"POST /api/v1/admin/redaction/resume": s.adminOnly(s.resumeRedaction),
		"POST /api/v1/admin/redaction/stop":   s.adminOnly(s.stopRedaction),
		"POST /api/v1/admin/redaction/start":  s.adminOnly(s.startRedaction),
		// Discarding probably noise, and its quarantine (R35i, ADR 0056).
		"GET /api/v1/admin/noise":               s.adminOnly(s.getNoise),
		"PUT /api/v1/admin/noise":               s.adminOnly(s.putNoise),
		"POST /api/v1/admin/noise/{id}/restore": s.adminOnly(s.restoreNoise),
		"GET /api/v1/stream":                    s.stream,
		"GET /api/v1/me":                        s.getMe,
		// R92g: the radio's live channels, for those who see the Listen link.
		"GET /api/v1/radio/live-channels": s.getLiveChannels,
		"DELETE /api/v1/me":               s.deleteMe,
		"PATCH /api/v1/me":                s.patchMe,
		"POST /api/v1/me/release-seen":    s.releaseSeen,
		// R77c: the new-large-event dot.
		"GET /api/v1/me/new-large-event":           s.getNewLargeEvent,
		"GET /api/v1/me/new-large-event/stream":    s.newLargeEventStream,
		"POST /api/v1/me/large-events-seen":        s.largeEventsSeen,
		"GET /api/v1/invitations":                  s.myInvitations,
		"POST /api/v1/invitations":                 s.invite,
		"DELETE /api/v1/invitations/{id}":          s.cancelInvitation,
		"POST /api/v1/invitations/{id}/resend":     s.resendInvitation,
		"GET /api/v1/admin/clients":                s.adminOnly(s.listClients),
		"GET /api/v1/admin/users":                  s.adminOnly(s.listUsers),
		"GET /api/v1/admin/invitations":            s.adminOnly(s.allInvitations),
		"POST /api/v1/admin/users/{id}/deactivate": s.adminOnly(s.deactivate),
		"POST /api/v1/admin/users/{id}/reactivate": s.adminOnly(s.reactivate),
		"PUT /api/v1/admin/users/{id}/role":        s.adminOnly(s.setRole),
		// Invite trees (R42a-R42d, ADR 0008).
		"GET /api/v1/admin/users/{id}/deactivation-preview": s.adminOnly(s.deactivationPreview),
		"POST /api/v1/admin/users/{id}/deactivate-tree":     s.adminOnly(s.deactivateTree),
		"PUT /api/v1/admin/users/{id}/trusted":              s.adminOnly(s.setTrusted),
		"GET /api/v1/integrations/selection":                s.suggestSelection,
		"GET /api/v1/integrations/levels":                   s.integrationLevels,
		"GET /api/v1/integrations":                          s.listIntegrations,
		"POST /api/v1/integrations":                         s.createIntegration,
		"GET /api/v1/integrations/{id}":                     s.getIntegration,
		"PUT /api/v1/integrations/{id}":                     s.updateIntegration,
		"DELETE /api/v1/integrations/{id}":                  s.deleteIntegration,
		"POST /api/v1/integrations/{id}/test":               s.testIntegration,
		"POST /api/v1/integrations/{id}/pause":              s.pauseIntegration(false),
		"POST /api/v1/integrations/{id}/resume":             s.resumeIntegration(false),
		"GET /api/v1/integrations/{id}/deliveries":          s.integrationDeliveries,
		"GET /api/v1/admin/users/{id}":                      s.adminOnly(s.adminUser),
		"GET /api/v1/admin/users/{id}/invitations":          s.adminOnly(s.userInvitations),
		"POST /api/v1/admin/integrations/{id}/pause":        s.adminOnly(s.pauseIntegration(true)),
		"POST /api/v1/admin/integrations/{id}/resume":       s.adminOnly(s.resumeIntegration(true)),
		"GET /api/v1/admin/integration-hosts":               s.adminOnly(s.getAllowList),
		"PUT /api/v1/admin/integration-hosts":               s.adminOnly(s.putAllowList),
		// Notifications (R93-R93i, ADR 0069).
		"GET /api/v1/notifications":                 s.feature(features.Notifications, s.getNotifications),
		"GET /api/v1/notifications/search":          s.feature(features.Notifications, s.searchNotifications),
		"POST /api/v1/notifications/entries":        s.feature(features.Notifications, s.addNotification),
		"PATCH /api/v1/notifications/entries/{id}":  s.feature(features.Notifications, s.changeNotification),
		"DELETE /api/v1/notifications/entries/{id}": s.feature(features.Notifications, s.removeNotification),
		"PUT /api/v1/notifications/large-events":    s.feature(features.Notifications, s.putLargeEventNotifications),
		"PUT /api/v1/notifications/device":          s.feature(features.Notifications, s.putNotificationDevice),
		"DELETE /api/v1/notifications/device":       s.feature(features.Notifications, s.deleteNotificationDevice),
		"DELETE /api/v1/notifications/removed":      s.feature(features.Notifications, s.clearNotificationRemovals),
		"GET /api/v1/admin/notifications":           s.featureAdmin(features.Notifications, s.getNotificationSettings),
		"PUT /api/v1/admin/notifications":           s.featureAdmin(features.Notifications, s.putNotificationSettings),
		// Features being tried out (R94, ADR 0070).
		"GET /api/v1/admin/features":                       s.adminOnly(s.getFeatures),
		"PUT /api/v1/admin/features/{key}":                 s.adminOnly(s.putFeature),
		"PUT /api/v1/admin/features/{key}/testers/{id}":    s.adminOnly(s.putFeatureTester),
		"DELETE /api/v1/admin/features/{key}/testers/{id}": s.adminOnly(s.deleteFeatureTester),
		// Aliases in the browser (R53-R58, ADR 0007).
		"GET /api/v1/templates":                          s.listTemplates,
		"GET /api/v1/alias-requests":                     s.myRequests,
		"POST /api/v1/alias-requests":                    s.submitRequest,
		"PUT /api/v1/alias-requests/{id}":                s.editRequest,
		"POST /api/v1/alias-requests/{id}/withdraw":      s.withdrawRequest,
		"GET /api/v1/admin/alias-requests":               s.adminOnly(s.adminRequests),
		"POST /api/v1/admin/alias-requests/{id}/approve": s.adminOnly(s.approveRequest),
		"POST /api/v1/admin/alias-requests/{id}/reject":  s.adminOnly(s.rejectRequest),
		"GET /api/v1/admin/aliases":                      s.adminOnly(s.adminAliases),
		"POST /api/v1/admin/aliases":                     s.adminOnly(s.createAlias),
		"GET /api/v1/admin/aliases/export":               s.adminOnly(s.exportAliases),
		"GET /api/v1/admin/aliases/shared-names":         s.adminOnly(s.sharedNames),
		"GET /api/v1/admin/aliases/{id}":                 s.adminOnly(s.adminAlias),
		"PUT /api/v1/admin/aliases/{id}":                 s.adminOnly(s.editAlias),
		"DELETE /api/v1/admin/aliases/{id}":              s.adminOnly(s.deleteAlias),
		// For the PowerShell module (R63, ADR 0009 §8).
		"POST /api/v1/admin/aliases/import":   s.adminOnly(s.importAliases),
		"GET /api/v1/admin/templates":         s.adminOnly(s.adminTemplates),
		"POST /api/v1/admin/templates":        s.adminOnly(s.createTemplate),
		"PATCH /api/v1/admin/templates/{id}":  s.adminOnly(s.editTemplate),
		"DELETE /api/v1/admin/templates/{id}": s.adminOnly(s.deleteTemplate),
		// Template icons (R64-R66, ADR 0011).
		"PUT /api/v1/admin/templates/{id}/icon":       s.adminOnly(s.putTemplateIcon),
		"PUT /api/v1/admin/templates/{id}/dont-store": s.adminOnly(s.putTemplateDontStore),
		"GET /api/v1/admin/dont-store":                s.adminOnly(s.getDontStore),
		"POST /api/v1/admin/dont-store/pause":         s.adminOnly(s.pauseDontStore),
		"POST /api/v1/admin/dont-store/resume":        s.adminOnly(s.resumeDontStore),
		"POST /api/v1/admin/dont-store/stop":          s.adminOnly(s.stopDontStore),
		"POST /api/v1/admin/dont-store/start":         s.adminOnly(s.startDontStore),
		"DELETE /api/v1/admin/templates/{id}/icon":    s.adminOnly(s.deleteTemplateIcon),
		"GET /api/v1/admin/agency-profiles":           s.adminOnly(s.agencyProfiles),
		"GET /api/v1/icons/{file}":                    s.getIcon,
	}
}
