package notify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// Timing (R93c, R93e).
const (
	// MaxAge: a page older than this when it's stored tells nobody (a
	// client's catch-up, a replay), as integrations have it (R51a).
	MaxAge = 5 * time.Minute
	// Late: nothing is sent this long after it was due (the API was down, or
	// a push service was).
	Late           = 15 * time.Minute
	attemptTimeout = 10 * time.Second
	// A reminder (R93i) is sent this long before the session ends, in the
	// daytime where the server is.
	remindBefore = 3 * 24 * time.Hour
	dayStarts    = 9
	dayEnds      = 20
	// keepTold is how long a job someone was told of is remembered.
	keepTold    = 30 * 24 * time.Hour
	maxParallel = 32
	idlePoll    = time.Minute
	batch       = 200
)

// Results, counted for the metrics (R93g).
const (
	resultSent      = "sent"      // the push service took it
	resultGone      = "gone"      // the push service no longer has the device, so it was turned off
	resultRefused   = "refused"   // any other answer that trying again won't change
	resultFailed    = "failed"    // no answer, so it isn't known whether it was taken
	resultTooLate   = "too_late"  // still not sent 15 minutes after it was due, or by the session's end for a reminder
	resultCancelled = "cancelled" // no longer wanted, or nobody to send it to
)

// Results lists them all.
var Results = []string{resultSent, resultGone, resultRefused, resultFailed, resultTooLate, resultCancelled}

// Stats counts notifications by result since the API started.
type Stats struct {
	mu sync.Mutex
	n  map[string]uint64
}

func (s *Stats) add(result string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.n == nil {
		s.n = map[string]uint64{}
	}
	s.n[result]++
}

// Count is how many had a result.
func (s *Stats) Count(result string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n[result]
}

func (s *Service) dueAt(ctx context.Context, q *db.Queries) (time.Time, error) {
	n, err := Delay(ctx, q)
	// From the server's own clock: a receiver's clock can't shorten it.
	return s.now().Add(time.Duration(n) * time.Minute), err
}

// Enqueue queues a newly stored page's notifications in its ingest
// transaction q, so a stored page and what's waiting for it commit together.
// Nothing is sent here, and nothing here waits for a push service.
func (s *Service) Enqueue(ctx context.Context, q *db.Queries, messageID int64) error {
	if !s.Enabled() {
		return nil
	}
	due, err := s.dueAt(ctx, q)
	if err != nil {
		return store.SafeErr("notification delay", err)
	}
	// Each entry's filter (R93j): a page it doesn't pass writes no row, so the
	// job's first page that does is the one told of.
	category, err := s.pageCategory(ctx, q, messageID)
	if err != nil {
		return err
	}
	if _, err := q.QueueJobNotifications(ctx, db.QueueJobNotificationsParams{DueAt: due, MessageID: messageID, After: s.now().Add(-MaxAge), Access: s.access(ctx), Category: category}); err != nil {
		return store.SafeErr("queue notifications", err)
	}
	return nil
}

// EnqueueEvent queues a large event's notifications when it opens, the only
// time it's called (events.Detector.Stored).
func (s *Service) EnqueueEvent(ctx context.Context, q *db.Queries, _, messageID int64, sentAt time.Time) error {
	if !s.Enabled() || !sentAt.After(s.now().Add(-MaxAge)) {
		return nil
	}
	due, err := s.dueAt(ctx, q)
	if err != nil {
		return store.SafeErr("notification delay", err)
	}
	if _, err := q.QueueLargeEventNotifications(ctx, db.QueueLargeEventNotificationsParams{MessageID: messageID, DueAt: due, Access: s.access(ctx)}); err != nil {
		return store.SafeErr("queue large event notifications", err)
	}
	return nil
}

func (s *Service) wakeChan() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wake == nil {
		s.wake = make(chan struct{}, 1)
	}
	return s.wake
}

// Wake has the worker look at what's due next, after a page was stored.
func (s *Service) Wake() {
	if s == nil {
		return
	}
	select {
	case s.wakeChan() <- struct{}{}:
	default:
	}
}

// Run sends what's due until ctx ends, then waits for what's being sent. The
// queue is in the database, so a restart during the delay loses nothing.
func (s *Service) Run(ctx context.Context) {
	if !s.Enabled() {
		return
	}
	defer s.inflight.Wait()
	wake := s.wakeChan()
	for {
		s.Process(ctx)
		wait := idlePoll
		if next, err := s.Store.NotificationDue(ctx); err == nil { // nothing waiting: NULL, an error
			wait = min(max(next.Sub(s.now()), 100*time.Millisecond), idlePoll)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// Drain does everything due now and waits for it (tests).
func (s *Service) Drain(ctx context.Context) {
	for range 100 {
		n := s.Process(ctx)
		s.inflight.Wait()
		if n == 0 {
			return
		}
	}
}

// Process settles the notifications due and starts their deliveries, without
// waiting for them. It returns how many it handled.
func (s *Service) Process(ctx context.Context) int {
	settled, err := s.settle(ctx)
	if err != nil {
		s.fail(ctx, "due", err)
		return 0
	}
	started, err := s.start(ctx)
	if err != nil {
		s.fail(ctx, "to send", err)
	}
	return settled + started
}

func (s *Service) fail(ctx context.Context, what string, err error) {
	if ctx.Err() == nil {
		s.Log.Error("notifications failed", "step", what, "error", store.SafeError(err))
	}
}

// daytime is t, or if that's at night, when the day next starts.
func (s *Service) daytime(t time.Time) time.Time {
	l := t.In(s.location())
	switch h := l.Hour(); {
	case h < dayStarts:
		return time.Date(l.Year(), l.Month(), l.Day(), dayStarts, 0, 0, 0, l.Location())
	case h >= dayEnds:
		return time.Date(l.Year(), l.Month(), l.Day()+1, dayStarts, 0, 0, 0, l.Location())
	}
	return t
}

// settle decides each notification that's due, oldest first: whether the
// person still wants it, and the devices it goes to. It also queues the
// reminders due (R93i).
func (s *Service) settle(ctx context.Context) (int, error) {
	n := 0
	var results []string
	access := s.access(ctx) // before the transaction: it reads on its own
	err := s.Store.InTx(ctx, func(q *db.Queries) error {
		if ok, err := q.TryLockNotifications(ctx); err != nil || !ok {
			return err
		}
		now := s.now()
		if _, err := q.ForgetInterruptedSends(ctx, now.Add(-2*attemptTimeout)); err != nil {
			return err
		}
		if _, err := q.ForgetOldNotifications(ctx, now.Add(-keepTold)); err != nil {
			return err
		}
		if err := s.requeueReminders(ctx, q, now); err != nil {
			return err
		}
		if s.daytime(now).Equal(now) {
			if _, err := q.QueueNotificationReminders(ctx, db.QueueNotificationRemindersParams{Now: now, EndingBy: now.Add(remindBefore), Access: access}); err != nil {
				return err
			}
		}
		due, err := q.DueNotifications(ctx, db.DueNotificationsParams{Now: now, MaxRows: batch})
		if err != nil {
			return err
		}
		n = len(due)
		for _, d := range due {
			status, result := "skipped", ""
			switch {
			case !now.Before(d.DueAt.Add(Late)):
				result = resultTooLate
			default:
				wanted, err := s.wanted(ctx, q, d)
				if err != nil {
					return err
				}
				if !wanted {
					result = resultCancelled
					break
				}
				sends, err := q.SendNotification(ctx, db.SendNotificationParams{MessageID: d.MessageID, UserID: d.UserID, Kind: d.Kind, At: now,
					SendBefore: d.DueAt.Add(Late), Access: access})
				if err != nil {
					return err
				}
				if status = "told"; sends == 0 {
					status, result = "skipped", resultCancelled
				}
			}
			if result != "" {
				results = append(results, result)
			}
			if err := q.SettleNotification(ctx, db.SettleNotificationParams{Status: status, MessageID: d.MessageID, UserID: d.UserID, Kind: d.Kind}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, r := range results {
		s.Stats.add(r)
	}
	return n, nil
}

func (s *Service) wanted(ctx context.Context, q *db.Queries, d db.DueNotificationsRow) (bool, error) {
	if d.Kind == kindEvent {
		return q.LargeEventNotifications(ctx, d.UserID)
	}
	// The filter as it is now (R93j): one changed during the delay counts.
	category, err := s.pageCategory(ctx, q, d.MessageID)
	if err != nil {
		return false, err
	}
	ok, err := q.StillWanted(ctx, db.StillWantedParams{UserID: d.UserID, MessageID: d.MessageID, Category: category})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return ok, err
}

// start claims as many deliveries as there's room for, and sends each on its
// own, so a slow push service holds up nobody else's.
func (s *Service) start(ctx context.Context) (int, error) {
	s.mu.Lock()
	room := maxParallel - s.slots
	s.mu.Unlock()
	if room <= 0 {
		return 0, nil // each that finishes wakes the worker
	}
	// Asked again just before they're sent, so closing them to someone stops
	// what's waiting for them too (R93h, R94).
	rows, err := s.Store.ClaimNotificationSends(ctx, db.ClaimNotificationSendsParams{Now: s.now(), MaxRows: int32(room), Access: s.access(ctx)})
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	s.slots += len(rows)
	s.mu.Unlock()
	for _, r := range rows {
		s.inflight.Go(func() {
			// One that has started is finished even as the server stops: cut
			// off, it wouldn't be known whether it was sent.
			s.sendOne(context.WithoutCancel(ctx), r)
			s.mu.Lock()
			s.slots--
			s.mu.Unlock()
			s.Wake()
		})
	}
	return len(rows), nil
}

func (s *Service) sendOne(ctx context.Context, r db.ClaimNotificationSendsRow) {
	now := s.now()
	until := s.sendUntil(r, now)
	result, code, retry := s.attempt(ctx, r, now, until)
	if retry > 0 {
		if r.Kind == kindReminder && r.Attempts > 3 {
			retry = max(retry, time.Hour) // it has days, not minutes
		}
		at := s.now().Add(retry)
		if at.Before(r.SendBefore) {
			if err := s.Store.RetryNotificationSend(ctx, db.RetryNotificationSendParams{At: at, ID: r.ID}); err != nil {
				s.fail(ctx, "retry", err)
			}
			return
		}
		result = resultTooLate
	}
	s.Stats.add(result)
	// The result and the status code only: never what it said or where to.
	s.Log.Info("notification", "kind", r.Kind, "result", result, "status", code, "attempts", r.Attempts)
	if result == resultGone {
		if err := s.Store.DeleteNotificationDevice(ctx, r.DeviceID); err != nil {
			s.fail(ctx, "turn off a gone device", err)
		}
		return // its deliveries went with it
	}
	if r.Kind == kindReminder && result == resultSent {
		// Kept until its phone says it showed it, or until the push service
		// stops keeping it, when it's sent again the next day (R93i).
		if err := s.Store.AwaitNotificationReceipt(ctx, db.AwaitNotificationReceiptParams{ID: r.ID, Until: until}); err != nil {
			s.fail(ctx, "await receipt", err)
		}
		return
	}
	if err := s.Store.FinishNotificationSend(ctx, r.ID); err != nil {
		s.fail(ctx, "finish", err)
	}
}

// sendUntil is when a delivery stops being worth making, and so how long the
// push service keeps it for a phone that's off (its TTL): until it's 15
// minutes late, or for a reminder, until 20:00 that day where the server is,
// or the session's end if that's sooner. A phone that's off until the night
// doesn't show a reminder then; it's sent again the next day (R93i).
func (s *Service) sendUntil(r db.ClaimNotificationSendsRow, now time.Time) time.Time {
	if r.Kind != kindReminder {
		return r.SendBefore
	}
	l := now.In(s.location())
	end := time.Date(l.Year(), l.Month(), l.Day(), dayEnds, 0, 0, 0, l.Location())
	if !end.After(now) || r.SendBefore.Before(end) {
		return r.SendBefore // at night it waits for the day (attempt)
	}
	return end
}

// requeueReminders sends again, the next day, the reminders the push service
// has stopped keeping without their phone saying it showed them: it was off
// all evening (R93i). One with no daytime left before its session ends goes.
func (s *Service) requeueReminders(ctx context.Context, q *db.Queries, now time.Time) error {
	at := s.daytime(now)
	gone, err := q.ForgetExpiredReminders(ctx, db.ForgetExpiredRemindersParams{Now: now, At: at})
	if err != nil {
		return err
	}
	for range gone {
		s.Stats.add(resultTooLate)
	}
	_, err = q.RequeueExpiredReminders(ctx, db.RequeueExpiredRemindersParams{Now: now, At: at})
	return err
}

// Received is a phone saying it showed a reminder, with the receipt it came
// with. It reports whether that was one the server is waiting on.
func (s *Service) Received(ctx context.Context, receipt string) (bool, error) {
	if s == nil || receipt == "" || len(receipt) > 64 {
		return false, nil
	}
	hash := sha256.Sum256([]byte(receipt))
	n, err := s.Store.NotificationReceived(ctx, hash[:])
	return n > 0, err
}

// backoff is the wait after n attempts.
func backoff(n int32) time.Duration {
	steps := []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second}
	if n >= 1 && int(n) <= len(steps) {
		return steps[n-1]
	}
	return time.Minute
}

// attempt makes one delivery, which the push service keeps until until.
// retry, if not 0, is how long to wait before the next.
func (s *Service) attempt(ctx context.Context, r db.ClaimNotificationSendsRow, now, until time.Time) (result string, code int, retry time.Duration) {
	if !r.Allowed {
		return resultCancelled, 0, 0
	}
	left := until.Sub(now)
	if left <= 0 {
		return resultTooLate, 0, 0
	}
	if r.Kind == kindReminder {
		// Night since it was queued, or since it was last tried.
		if day := s.daytime(now); day.After(now) {
			return resultFailed, 0, day.Sub(now)
		}
	}
	key := s.key(r.PushKeyID)
	plain, err := s.Box.Open(deviceAAD(r.Uid), r.Subscription)
	if key == nil || err != nil {
		return resultCancelled, 0, 0 // sealed with a key the server doesn't have now
	}
	var sub Subscription
	if json.Unmarshal(plain, &sub) != nil {
		return resultCancelled, 0, 0
	}
	u, err := sub.check(s.AnyPort)
	if err != nil {
		return resultCancelled, 0, 0
	}
	c, ok, err := s.content(ctx, r)
	if err != nil {
		s.fail(ctx, "read", err)
		return resultFailed, 0, backoff(r.Attempts)
	}
	if !ok {
		return resultCancelled, 0, 0
	}
	if r.Kind == kindReminder {
		// Its phone hands this back as it shows it (the service worker), so
		// the server knows it arrived. Only its hash is kept.
		c.Receipt = uid() + uid()
		hash := sha256.Sum256([]byte(c.Receipt))
		if err := s.Store.SetNotificationReceipt(ctx, db.SetNotificationReceiptParams{ID: r.ID, Receipt: hash[:]}); err != nil {
			s.fail(ctx, "receipt", err)
			return resultFailed, 0, backoff(r.Attempts)
		}
	}
	return s.push(ctx, key, sub, u, c, r, left)
}

// content is what a delivery says now; false when there's nothing to say any
// more.
func (s *Service) content(ctx context.Context, r db.ClaimNotificationSendsRow) (content, bool, error) {
	if r.MessageID == nil { // the table has it so for a reminder, and nothing else
		return s.reminderText(r.SendBefore), true, nil
	}
	if r.Kind == kindEvent {
		e, err := s.Store.NotificationEvent(ctx, *r.MessageID)
		if errors.Is(err, pgx.ErrNoRows) {
			return content{}, false, nil
		}
		if err != nil {
			return content{}, false, err
		}
		var areas []string
		if s.EventAreas != nil {
			if areas, err = s.EventAreas(ctx, e.ID); err != nil {
				return content{}, false, err
			}
		}
		return s.eventText(e, areas, *r.MessageID), true, nil
	}
	m, err := s.Store.NotificationPage(ctx, *r.MessageID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && m.AliasName == nil {
		return content{}, false, nil
	}
	if err != nil {
		return content{}, false, err
	}
	return s.jobText(m), true, nil
}

func (s *Service) httpClient() *http.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		tlsc := s.TLS
		if tlsc == nil {
			tlsc = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		s.client = &http.Client{
			Timeout: attemptTimeout,
			// No proxy from the environment, which would get round the guard,
			// and no redirects: a push service has no reason to send either.
			Transport: &http.Transport{Proxy: nil, DialContext: s.Guard.DialContext, TLSClientConfig: tlsc, ForceAttemptHTTP2: true,
				MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute, TLSHandshakeTimeout: attemptTimeout,
				ResponseHeaderTimeout: attemptTimeout, MaxResponseHeaderBytes: 16 << 10},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return s.client
}

// push makes the request (RFC 8030).
func (s *Service) push(ctx context.Context, key *pushKey, sub Subscription, u *url.URL, c content, r db.ClaimNotificationSendsRow, left time.Duration) (string, int, time.Duration) {
	plain, err := c.json()
	if err != nil {
		return resultRefused, 0, 0
	}
	body, err := encrypt(sub, plain)
	if err != nil {
		return resultRefused, 0, 0
	}
	contact := ""
	if s.AppURL != nil && s.AppURL.Scheme == "https" {
		contact = s.AppURL.Scheme + "://" + s.AppURL.Host
	}
	// The real clock: the push service checks it against its own.
	auth, err := key.authorization(u, contact, time.Now().Add(time.Hour))
	if err != nil {
		return resultRefused, 0, 0
	}
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	// Whether the whole request was sent before it failed.
	var wrote atomic.Bool
	traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(i httptrace.WroteRequestInfo) { wrote.Store(i.Err == nil) }})
	req, err := http.NewRequestWithContext(traced, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return resultRefused, 0, 0
	}
	req.GetBody = nil // never sent twice by the HTTP client itself
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(max(int(left.Seconds()), 1)))
	req.Header.Set("Urgency", "high")
	// Like the tag, for one still waiting at the push service; hashed with
	// the device, so it says nothing there.
	topic := sha256.Sum256([]byte(r.Uid + "\n" + c.Tag))
	req.Header.Set("Topic", b64.EncodeToString(topic[:])[:32])
	req.Header.Set("User-Agent", "PagerArchive")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		if wrote.Load() {
			return resultFailed, 0, 0 // it may have been taken: not sent twice
		}
		return resultFailed, 0, backoff(r.Attempts)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	_ = resp.Body.Close()
	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
		return resultSent, code, 0
	case code == http.StatusNotFound, code == http.StatusGone:
		return resultGone, code, 0
	case code == http.StatusTooManyRequests, code >= 500:
		wait := backoff(r.Attempts)
		if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 && n < 86400 {
			wait = max(wait, time.Duration(n)*time.Second)
		}
		return resultFailed, code, wait
	default:
		return resultRefused, code, 0
	}
}
