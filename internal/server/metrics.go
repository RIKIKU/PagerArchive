package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/authentik"
	"github.com/RIKIKU/PagerArchive/internal/backup"
	"github.com/RIKIKU/PagerArchive/internal/features"
	"github.com/RIKIKU/PagerArchive/internal/ingest"
	"github.com/RIKIKU/PagerArchive/internal/integrations"
	"github.com/RIKIKU/PagerArchive/internal/neardup"
	"github.com/RIKIKU/PagerArchive/internal/notify"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/telemetry"
)

// LockCounter counts accounts locked by the guessing protection (R44a).
type LockCounter interface {
	Locked(ctx context.Context) (int, error)
}

// AuthentikEventCounter is a LockCounter that also counts Authentik's recent
// sign-ins, failed sign-ins and errors (R89b).
type AuthentikEventCounter interface {
	Events(ctx context.Context) ([]authentik.AuthentikEvent, error)
}

// pageCounts counts posted pages by outcome since the API started (R52).
type pageCounts struct {
	mu sync.Mutex
	n  map[string]uint64
}

func (c *pageCounts) add(outcome string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[string]uint64{}
	}
	c.n[outcome]++
}

func (c *pageCounts) get(outcome string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[outcome]
}

// dedupCounts counts duplicate copies and each client's copies since the
// API started (R19, R19a). Labels are kinds, reasons and client IDs, which
// are few (an admin adds each client).
type dedupCounts struct {
	mu       sync.Mutex
	kind     map[ingest.Dedup]uint64
	kept     map[neardup.Kept]uint64
	shape    map[neardup.Shape]uint64
	swapped  uint64
	copies   map[string]uint64 // each client's copies recorded: new messages and duplicates
	variants map[string]uint64 // each client's copies kept with their own text
}

func (c *dedupCounts) note(client string, r ingest.Result) {
	if r.Outcome != ingest.Stored && r.Outcome != ingest.Duplicate {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kind == nil {
		c.kind, c.kept, c.shape = map[ingest.Dedup]uint64{}, map[neardup.Kept]uint64{}, map[neardup.Shape]uint64{}
		c.copies, c.variants = map[string]uint64{}, map[string]uint64{}
	}
	c.copies[client]++
	if r.Dedup != "" {
		c.kind[r.Dedup]++
	}
	if r.Dedup == ingest.Near {
		c.kept[r.Kept]++
		c.shape[r.Shape]++
	}
	if r.Swapped {
		c.swapped++
	}
	if r.Variant {
		c.variants[client]++
	}
	for _, v := range r.Variants {
		c.variants[v]++
	}
}

// write adds the dedup families to m, for every client in clients.
func (c *dedupCounts) write(m *exposition, clients []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m.family("pagerarchive_dedup_total", "counter", "Copies of pages merged into a message since the API started: the same text (exact, R19) or nearly (near, R19a).")
	for _, k := range []ingest.Dedup{ingest.Exact, ingest.Near} {
		m.sample("pagerarchive_dedup_total", labels{"kind", string(k)}, float64(c.kind[k]))
	}
	m.family("pagerarchive_dedup_near_total", "counter", "Near duplicates since the API started, by the copy their message kept: the first stored, the one that parses, or the longer of a truncated pair (R19a).")
	for _, k := range neardup.Kepts {
		m.sample("pagerarchive_dedup_near_total", labels{"kept", string(k)}, float64(c.kept[k]))
	}
	m.family("pagerarchive_dedup_near_shape_total", "counter", "Near duplicates since the API started, by how the copies differed (R19a).")
	for _, s := range neardup.Shapes {
		m.sample("pagerarchive_dedup_near_shape_total", labels{"shape", string(s)}, float64(c.shape[s]))
	}
	m.family("pagerarchive_dedup_near_swapped_total", "counter", "Near duplicates since the API started whose text replaced their message's, a better copy coming in after the first (R19a).")
	m.sample("pagerarchive_dedup_near_swapped_total", nil, float64(c.swapped))
	m.family("pagerarchive_client_receptions_total", "counter", "Copies of pages each client sent that were recorded, new messages and duplicates, since the API started.")
	for _, id := range clients {
		m.sample("pagerarchive_client_receptions_total", labels{"client", id}, float64(c.copies[id]))
	}
	m.family("pagerarchive_client_variants_total", "counter", "Copies each client sent that were kept with their own text, near duplicates differing from their message's, since the API started (R19a).")
	for _, id := range clients {
		m.sample("pagerarchive_client_variants_total", labels{"client", id}, float64(c.variants[id]))
	}
}

// backupStatus is the nightly backups' state now (R86a).
func (s *Server) backupStatus() backup.Status {
	return backup.Current(s.BackupStatusFile, s.BackupRequestFile, s.Now(), s.Started)
}

// Back up now's refusals (R86a).
const (
	CodeBackupQueued    = "backup_queued"
	CodeBackupRunning   = "backup_running"
	CodeBackupOff       = "backup_off"
	CodeBackupNoService = "backup_no_service"
)

// getBackup is GET /api/v1/admin/backup. With no status file set, the backups
// aren't part of this deployment's stack, and the state says so.
func (s *Server) getBackup(w http.ResponseWriter, r *http.Request) {
	if s.BackupStatusFile == "" {
		writeJSON(w, http.StatusOK, backup.Status{State: "off", Run: backup.RunOff})
		return
	}
	writeJSON(w, http.StatusOK, s.backupStatus())
}

// postBackup is POST /api/v1/admin/backup, Back up now (R86a): it asks the
// backup service for the same backup and check as the nightly one, which it
// starts within a minute. 202 with the state, which then says queued; one at a
// time, so a request while one is queued or running is refused (409).
func (s *Server) postBackup(w http.ResponseWriter, r *http.Request) {
	if s.BackupStatusFile == "" || s.BackupRequestFile == "" {
		writeJSON(w, http.StatusConflict, Problem{Code: CodeBackupOff,
			Error: "This server's backups can't be started from here: it has no backup service, or its compose.yaml is from before Back up now."})
		return
	}
	st, err := backup.Request(s.BackupStatusFile, s.BackupRequestFile, s.Now(), s.Started)
	at := func(t *time.Time) string {
		if t == nil {
			return "a moment ago"
		}
		if s.Location != nil {
			return t.In(s.Location).Format("15:04")
		}
		return t.UTC().Format("15:04 UTC")
	}
	switch {
	case errors.Is(err, backup.ErrRunning):
		writeJSON(w, http.StatusConflict, Problem{Code: CodeBackupRunning,
			Error: fmt.Sprintf("A backup is running, since %s. Wait for its result, then ask again.", at(st.RunningSince))})
	case errors.Is(err, backup.ErrQueued):
		writeJSON(w, http.StatusConflict, Problem{Code: CodeBackupQueued,
			Error: fmt.Sprintf("A backup was asked for at %s, and starts within a minute. Wait for its result, then ask again.", at(st.RequestedAt))})
	case err != nil:
		s.Log.Error("backup request", "error", err.Error())
		writeJSON(w, http.StatusServiceUnavailable, Problem{Code: CodeBackupNoService,
			Error: "The backup service hasn't started, so it can't be asked for a backup. Is the backup container running? docker compose ps backup"})
	default:
		s.Log.Info("backup asked for", "user", currentUser(r).ID)
		writeJSON(w, http.StatusAccepted, st)
	}
}

// metrics is the Prometheus endpoint for external monitoring (R52, A32).
// It's off unless METRICS_TOKEN is set, needs that token as a bearer
// token, and never has page text, alias, integration or user names in it.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	if s.MetricsToken == "" {
		problem(w, http.StatusNotFound, "metrics are off: set METRICS_TOKEN")
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(s.MetricsToken)) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
		problem(w, http.StatusUnauthorized, "metrics need the bearer token")
		return
	}
	ctx := r.Context()
	var b strings.Builder
	// OpenMetrics when the scraper asks for it (Alloy and Prometheus do):
	// the same samples, plus exemplars linking request durations to traces.
	om := strings.Contains(r.Header.Get("Accept"), "application/openmetrics-text")
	m := &exposition{w: &b, om: om}

	m.family("pagerarchive_build_info", "gauge", "The running version.")
	m.sample("pagerarchive_build_info", labels{"version", s.Version}, 1)

	clients, err := s.Store.ListClients(ctx)
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("metrics: clients", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "metrics failed")
		return
	}
	now := s.Now()
	m.family("pagerarchive_client_last_seen_timestamp_seconds", "gauge", "When each receiving client last sent a page of any kind (R39).")
	for _, c := range clients {
		if c.RevokedAt == nil && c.LastSeenAt != nil {
			m.sample("pagerarchive_client_last_seen_timestamp_seconds", labels{"client", c.ID}, float64(c.LastSeenAt.Unix()))
		}
	}
	m.family("pagerarchive_client_receiving", "gauge", "1 if the client sent a page in the last 30 minutes, 0 if it's not receiving (R39).")
	for _, c := range clients {
		if c.RevokedAt == nil {
			m.sample("pagerarchive_client_receiving", labels{"client", c.ID}, b2f(receiving(c, now)))
		}
	}
	m.family("pagerarchive_client_clock_ahead", "gauge", "1 if the client's last page was refused because its clock is ahead.")
	for _, c := range clients {
		if c.RevokedAt == nil {
			m.sample("pagerarchive_client_clock_ahead", labels{"client", c.ID}, b2f(c.ClockAheadSince != nil))
		}
	}

	s.clientVersionMetrics(m, clients, now)

	m.family("pagerarchive_pages_received_total", "counter", "Pages posted by clients since the API started, by outcome.")
	for _, o := range []string{"stored", "duplicate", "ignored", "not_stored", "clock_ahead"} {
		m.sample("pagerarchive_pages_received_total", labels{"outcome", o}, float64(s.pages.get(o)))
	}
	var active []string
	for _, c := range clients {
		if c.RevokedAt == nil {
			active = append(active, c.ID)
		}
	}
	s.dedup.write(m, active)
	s.noiseMetrics(r, m, active)

	// R52: counted in the background (FlagCounts), never by a scrape; left
	// out until the first count has worked.
	if s.Flagged != nil {
		if flags, at, ok := s.Flagged.Last(); ok {
			m.family("pagerarchive_messages_flagged", "gauge", "Stored messages with each admin flag now.")
			m.sample("pagerarchive_messages_flagged", labels{"flag", "parse_failed"}, float64(flags.ParseFailed))
			m.sample("pagerarchive_messages_flagged", labels{"flag", "address_unsplit"}, float64(flags.AddressUnsplit))
			m.sample("pagerarchive_messages_flagged", labels{"flag", "location_mismatch"}, float64(flags.LocationMismatch))
			m.family("pagerarchive_messages_flagged_counted_timestamp_seconds", "gauge", "When pagerarchive_messages_flagged was last counted, in the background, every minute (R52).")
			m.sample("pagerarchive_messages_flagged_counted_timestamp_seconds", nil, float64(at.UnixMilli())/1000)
		}
	}

	m.family("pagerarchive_integration_deliveries_total", "counter", "Integration deliveries since the API started, by destination kind and result.")
	var counts map[[2]string]uint64
	if s.Integrations != nil {
		counts = s.Integrations.Stats.Counts()
	}
	for _, k := range integrations.Kinds {
		for _, res := range []string{"delivered", "failed", "too_old", "cancelled"} {
			m.sample("pagerarchive_integration_deliveries_total", labels{"kind", string(k), "result", res}, float64(counts[[2]string{string(k), res}]))
		}
	}
	byStatus, err := s.Store.CountIntegrationsByStatus(ctx)
	if err != nil {
		if s.abandoned(w, r, err) {
			return
		}
		s.Log.Error("metrics: integrations", "error", store.SafeError(err))
		problem(w, http.StatusInternalServerError, "metrics failed")
		return
	}
	n := map[string]int64{}
	for _, r := range byStatus {
		n[r.Status] = r.N
	}
	m.family("pagerarchive_integrations", "gauge", "Integrations by status.")
	m.sample("pagerarchive_integrations", labels{"status", "active"}, float64(n["active"]))
	m.sample("pagerarchive_integrations", labels{"status", "paused"}, float64(n["paused"]))

	if s.Notifications != nil {
		// R93g: counts only, and never whose.
		m.family("pagerarchive_notifications_total", "counter", "Notifications to phones and browsers since the API started, by result.")
		for _, res := range notify.Results {
			m.sample("pagerarchive_notifications_total", labels{"result", res}, float64(s.Notifications.Stats.Count(res)))
		}
		devices, err := s.Store.CountNotificationDevices(ctx, string(s.Features.Access(ctx, features.Notifications)))
		if err != nil {
			if s.abandoned(w, r, err) {
				return
			}
			s.Log.Error("metrics: notifications", "error", store.SafeError(err))
			problem(w, http.StatusInternalServerError, "metrics failed")
			return
		}
		m.family("pagerarchive_notification_devices", "gauge", "Phones and browsers with notifications turned on.")
		m.sample("pagerarchive_notification_devices", nil, float64(devices))
	}

	if s.Locks != nil {
		if locked, err := s.Locks.Locked(ctx); err != nil {
			s.Log.Warn("metrics: locked accounts unavailable", "error", store.SafeError(err))
		} else {
			m.family("pagerarchive_accounts_locked", "gauge", "Accounts locked now by the guessing protection (R44a).")
			m.sample("pagerarchive_accounts_locked", nil, float64(locked))
		}
		// R89b: Authentik's sign-ins, failed sign-ins and errors, counted in
		// its database as the locks are: Authentik's own metrics have none.
		if ev, ok := s.Locks.(AuthentikEventCounter); ok {
			if rows, err := ev.Events(ctx); err != nil {
				s.Log.Warn("metrics: Authentik's events unavailable", "error", store.SafeError(err))
			} else if len(rows) > 0 {
				m.family("pagerarchive_authentik_events_5m", "gauge", "Authentik's events of each kind in the last 5 minutes: sign-ins, failed sign-ins by the stage they failed at, and errors (R89b).")
				for _, r := range rows {
					m.sample("pagerarchive_authentik_events_5m", labels{"action", r.Action, "reason", r.Reason}, float64(r.N))
				}
			}
		}
	}

	if s.Nightly != nil {
		if last, err := s.Nightly.LastResult(ctx); err == nil && last != nil {
			m.family("pagerarchive_nightly_last_run_timestamp_seconds", "gauge", "When the nightly retention and redaction run last ran.")
			m.sample("pagerarchive_nightly_last_run_timestamp_seconds", nil, float64(last.At.Unix()))
			m.family("pagerarchive_nightly_last_run_success", "gauge", "1 if the last nightly run succeeded.")
			m.sample("pagerarchive_nightly_last_run_success", nil, b2f(last.OK))
			m.family("pagerarchive_nightly_last_run_deleted", "gauge", "Messages the last nightly run deleted (R45).")
			m.sample("pagerarchive_nightly_last_run_deleted", nil, float64(last.Deleted))
			m.family("pagerarchive_nightly_last_run_redacted", "gauge", "Messages the last nightly run redacted again (P1).")
			m.sample("pagerarchive_nightly_last_run_redacted", nil, float64(last.Redacted))
		}
	}

	if s.BackupStatusFile != "" {
		b := s.backupStatus()
		if b.LastGoodAt != nil {
			m.family("pagerarchive_backup_last_good_timestamp_seconds", "gauge", "When the last good backup was made: dumped, restored and compared (R86a).")
			m.sample("pagerarchive_backup_last_good_timestamp_seconds", nil, float64(b.LastGoodAt.Unix()))
			// R86d: how the nightly backup grows with the archive.
			m.family("pagerarchive_backup_last_good_bytes", "gauge", "The last good backup's size: both dumps, in bytes (R86d).")
			m.sample("pagerarchive_backup_last_good_bytes", nil, float64(b.LastGoodBytes))
			m.family("pagerarchive_backup_last_good_dump_seconds", "gauge", "How long the last good backup's dumps took (R86d).")
			m.sample("pagerarchive_backup_last_good_dump_seconds", nil, float64(b.LastGoodDumpSeconds))
			m.family("pagerarchive_backup_last_good_check_seconds", "gauge", "How long the last good backup's check took: restoring and comparing both dumps (R86d).")
			m.sample("pagerarchive_backup_last_good_check_seconds", nil, float64(b.LastGoodCheckSeconds))
		}
		m.family("pagerarchive_backup_failing", "gauge", "1 if the last backup failed, or the last good one is more than 36 hours old (R86a).")
		m.sample("pagerarchive_backup_failing", nil, b2f(b.Failing()))
	}
	if s.Extensions != nil {
		if pending, ok := s.Extensions.Last(); ok {
			m.family("pagerarchive_db_extension_update_pending", "gauge", "1 if the database image provides a newer version of the extension than the database has registered: run ALTER EXTENSION ... UPDATE as the superuser (R84c). Checked at start and every hour.")
			for _, name := range slices.Sorted(maps.Keys(pending)) {
				m.sample("pagerarchive_db_extension_update_pending", labels{"extension", name}, b2f(pending[name]))
			}
		}
	}
	s.autoUpgradeMetrics(m)
	s.reparseMetrics(m)
	s.redactionMetrics(m)
	s.dontStoreMetrics(m)
	s.liveChannelsMetrics(m)

	s.loadMetrics(m)

	if om {
		b.WriteString("# EOF\n")
		w.Header().Set("Content-Type", "application/openmetrics-text; version=1.0.0; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	}
	_, _ = io.WriteString(w, b.String())
}

// loadMetrics are requests and load (R72): requests by route and status,
// with their durations; the database pool; open live-update connections;
// and the Go runtime's memory and CPU. Labels are route patterns and status
// codes only, so their number stays bounded, and nothing names a user.
func (s *Server) loadMetrics(m *exposition) {
	series := s.Requests.Snapshot()
	m.family("pagerarchive_http_requests_total", "counter", "API requests since the API started, by route pattern and status.")
	for _, r := range series {
		m.sample("pagerarchive_http_requests_total", labels{"route", r.Route, "status", strconv.Itoa(r.Status)}, float64(r.Count))
	}
	m.family("pagerarchive_http_request_duration_seconds", "histogram", "How long API requests took, by route pattern and status. A live-update stream counts until it's set up.")
	for _, r := range series {
		l := labels{"route", r.Route, "status", strconv.Itoa(r.Status)}
		for i, le := range telemetry.Buckets {
			m.bucket("pagerarchive_http_request_duration_seconds", l, strconv.FormatFloat(le, 'f', -1, 64), r.Buckets[i], r.Exemplars[i])
		}
		m.bucket("pagerarchive_http_request_duration_seconds", l, "+Inf", r.Buckets[len(telemetry.Buckets)], r.Exemplars[len(telemetry.Buckets)])
		m.sample("pagerarchive_http_request_duration_seconds_sum", l, r.Sum)
		m.sample("pagerarchive_http_request_duration_seconds_count", l, float64(r.Count))
	}
	// R73a: requests the browser or client gave up on, answered 499.
	abandoned := s.Requests.Abandoned()
	m.family("pagerarchive_http_requests_abandoned_total", "counter", "API requests abandoned since the API started (the client went away before the answer), by route pattern.")
	for _, route := range slices.Sorted(maps.Keys(abandoned)) {
		m.sample("pagerarchive_http_requests_abandoned_total", labels{"route", route}, float64(abandoned[route]))
	}

	if s.Store != nil && s.Store.Pool != nil {
		st := s.Store.Pool.Stat()
		m.family("pagerarchive_db_pool_connections", "gauge", "Database connections in the API's pool, by state.")
		m.sample("pagerarchive_db_pool_connections", labels{"state", "in_use"}, float64(st.AcquiredConns()))
		m.sample("pagerarchive_db_pool_connections", labels{"state", "idle"}, float64(st.IdleConns()))
		m.sample("pagerarchive_db_pool_connections", labels{"state", "constructing"}, float64(st.ConstructingConns()))
		m.family("pagerarchive_db_pool_max_connections", "gauge", "The most connections the pool will open.")
		m.sample("pagerarchive_db_pool_max_connections", nil, float64(st.MaxConns()))
		m.family("pagerarchive_db_pool_acquires_total", "counter", "Connections taken from the pool since the API started.")
		m.sample("pagerarchive_db_pool_acquires_total", nil, float64(st.AcquireCount()))
		m.family("pagerarchive_db_pool_waited_acquires_total", "counter", "Connections taken that had to wait for one to be free or opened.")
		m.sample("pagerarchive_db_pool_waited_acquires_total", nil, float64(st.EmptyAcquireCount()))
		m.family("pagerarchive_db_pool_acquire_seconds_total", "counter", "Time spent taking connections from the pool.")
		m.sample("pagerarchive_db_pool_acquire_seconds_total", nil, st.AcquireDuration().Seconds())
	}

	if s.Hub != nil {
		m.family("pagerarchive_live_connections", "gauge", "Open live-update connections: browsers' lists and PowerShell watches (R32, R63b).")
		m.sample("pagerarchive_live_connections", nil, float64(s.Hub.Len()))
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	m.family("go_goroutines", "gauge", "Goroutines that exist now.")
	m.sample("go_goroutines", nil, float64(runtime.NumGoroutine()))
	m.family("go_memstats_heap_alloc_bytes", "gauge", "Bytes of allocated heap objects.")
	m.sample("go_memstats_heap_alloc_bytes", nil, float64(mem.HeapAlloc))
	m.family("go_memstats_heap_inuse_bytes", "gauge", "Bytes in in-use heap spans.")
	m.sample("go_memstats_heap_inuse_bytes", nil, float64(mem.HeapInuse))
	m.family("go_memstats_stack_inuse_bytes", "gauge", "Bytes in stack spans.")
	m.sample("go_memstats_stack_inuse_bytes", nil, float64(mem.StackInuse))
	m.family("go_memstats_sys_bytes", "gauge", "Bytes of memory the Go runtime has from the operating system.")
	m.sample("go_memstats_sys_bytes", nil, float64(mem.Sys))
	m.family("go_gc_cycles_total", "counter", "Completed garbage collection cycles.")
	m.sample("go_gc_cycles_total", nil, float64(mem.NumGC))
	m.family("go_gc_pause_seconds_total", "counter", "Time the program was paused for garbage collection.")
	m.sample("go_gc_pause_seconds_total", nil, float64(mem.PauseTotalNs)/1e9)
	if p, ok := readProcess(); ok {
		m.family("process_cpu_seconds_total", "counter", "User and system CPU time the API has used.")
		m.sample("process_cpu_seconds_total", nil, p.cpuSeconds)
		m.family("process_resident_memory_bytes", "gauge", "Resident memory of the API process.")
		m.sample("process_resident_memory_bytes", nil, float64(p.residentBytes))
	}
	m.family("process_start_time_seconds", "gauge", "When the API started, as a Unix time.")
	m.sample("process_start_time_seconds", nil, float64(started.UnixNano())/1e9)
}

var started = time.Now()

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// labels are name, value pairs.
type labels []string

// exposition writes the Prometheus text format, or OpenMetrics (om).
type exposition struct {
	w  io.Writer
	om bool
}

func (e *exposition) family(name, typ, help string) {
	if e.om && typ == "counter" {
		// OpenMetrics names a counter's family without _total; its samples
		// keep it, so the series are the same in Prometheus.
		name = strings.TrimSuffix(name, "_total")
	}
	fmt.Fprintf(e.w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func formatLabels(l labels) string {
	var parts []string
	for i := 0; i+1 < len(l); i += 2 {
		parts = append(parts, fmt.Sprintf(`%s="%s"`, l[i], labelEscaper.Replace(l[i+1])))
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func formatValue(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64) // no exponents: timestamps keep every digit
}

func (e *exposition) sample(name string, l labels, v float64) {
	if len(l) > 0 {
		fmt.Fprintf(e.w, "%s{%s} %s\n", name, formatLabels(l), formatValue(v))
	} else {
		fmt.Fprintf(e.w, "%s %s\n", name, formatValue(v))
	}
}

// bucket writes a histogram bucket, with its exemplar in OpenMetrics: the
// trace of the latest sampled request that fell in it.
func (e *exposition) bucket(name string, l labels, le string, n uint64, ex telemetry.Exemplar) {
	fmt.Fprintf(e.w, "%s_bucket{%s} %d", name, formatLabels(append(append(labels{}, l...), "le", le)), n)
	if e.om && ex.TraceID != "" {
		fmt.Fprintf(e.w, ` # {trace_id="%s"} %s %.3f`, ex.TraceID, formatValue(ex.Value), float64(ex.At.UnixMilli())/1000)
	}
	fmt.Fprintln(e.w)
}

// reparseMetrics are the re-parse's progress (R23b) and state (R23c):
// whether one is running, its state as a number, how many messages this run
// has to do and has done (the last run's while idle; a paused or stopped
// run's while it's held), and a counter of every run's, for the rate. Counts
// only, with no labels: never a capcode pattern or a reason.
func (s *Server) reparseMetrics(m *exposition) {
	if s.Reparse == nil {
		return
	}
	p := s.Reparse.Snapshot()
	m.family("pagerarchive_reparse_running", "gauge", "1 while stored messages are being re-parsed (R23a, R23b).")
	m.sample("pagerarchive_reparse_running", nil, b2f(p.Running))
	m.family("pagerarchive_reparse_state", "gauge", "The re-parse's state (R23c): 0 idle, 1 running, 2 paused, 3 stopped.")
	m.sample("pagerarchive_reparse_state", nil, float64(p.State.Code()))
	m.family("pagerarchive_reparse_run_messages", "gauge", "Messages this re-parse has to do, counted when it started; the last one's while none runs (R23b).")
	m.sample("pagerarchive_reparse_run_messages", nil, float64(p.Total))
	m.family("pagerarchive_reparse_run_messages_done", "gauge", "Messages this re-parse has done so far; the last one's while none runs (R23b).")
	m.sample("pagerarchive_reparse_run_messages_done", nil, float64(p.Done))
	if !p.Started.IsZero() {
		m.family("pagerarchive_reparse_run_started_timestamp_seconds", "gauge", "When this re-parse, or the last one, started (R23b).")
		m.sample("pagerarchive_reparse_run_started_timestamp_seconds", nil, float64(p.Started.Unix()))
	}
	m.family("pagerarchive_reparse_messages_total", "counter", "Messages re-parsed since the API started (R23b).")
	m.sample("pagerarchive_reparse_messages_total", nil, float64(p.Count))
}

// redactionMetrics are retroactive redaction's progress and state (R45a,
// R91), as the re-parse's are: whether a run is running, its state as a
// number, how many pages this run has to check and has checked (the last
// run's while idle; a paused or stopped run's while it's held), and a
// counter of every run's, for the rate. Counts only, with no labels.
func (s *Server) redactionMetrics(m *exposition) {
	if s.Redaction == nil {
		return
	}
	p := s.Redaction.Progress.Snapshot()
	m.family("pagerarchive_redaction_running", "gauge", "1 while stored messages are being checked against changed redaction rules (P1, R45a).")
	m.sample("pagerarchive_redaction_running", nil, b2f(p.Running))
	m.family("pagerarchive_redaction_state", "gauge", "Retroactive redaction's state (R45a): 0 idle, 1 running, 2 paused, 3 stopped.")
	m.sample("pagerarchive_redaction_state", nil, float64(p.State.Code()))
	m.family("pagerarchive_redaction_run_messages", "gauge", "Messages this retroactive redaction run has to check, counted when it started; the last one's while none runs (R45a).")
	m.sample("pagerarchive_redaction_run_messages", nil, float64(p.Total))
	m.family("pagerarchive_redaction_run_messages_done", "gauge", "Messages this retroactive redaction run has checked so far; the last one's while none runs (R45a).")
	m.sample("pagerarchive_redaction_run_messages_done", nil, float64(p.Done))
	if !p.Started.IsZero() {
		m.family("pagerarchive_redaction_run_started_timestamp_seconds", "gauge", "When this retroactive redaction run, or the last one, started (R45a).")
		m.sample("pagerarchive_redaction_run_started_timestamp_seconds", nil, float64(p.Started.Unix()))
	}
	m.family("pagerarchive_redaction_messages_total", "counter", "Messages checked by retroactive redaction since the API started (R45a).")
	m.sample("pagerarchive_redaction_messages_total", nil, float64(p.Count))
}
