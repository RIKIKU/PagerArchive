// Package client reads decoder output, buffers pages in memory and posts
// them to the server (SPEC.md R12–R15). Page text is never written to a file
// or logged; it goes to stdout only when PrintPages is on (R13a), and never
// into telemetry (R73).
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/RIKIKU/PagerArchive/internal/decoder"
	"github.com/RIKIKU/PagerArchive/internal/telemetry"
)

// Page is one page waiting to be posted. Its JSON is the server's
// PageRequest.
type Page struct {
	ClientID   string    `json:"client_id"`
	Capcode    string    `json:"capcode"`
	Text       string    `json:"text"`
	ReceivedAt time.Time `json:"received_at"`
	Function   int       `json:"function"`
	Baud       int       `json:"baud"`

	trace *pageTrace // nil for a page that isn't traced
}

// pageTrace is a page's trace, from the decoded line to the server's
// answer (R71): the root "page" span, and its "buffer" span while it waits.
type pageTrace struct {
	ctx      context.Context
	root     trace.Span
	buffer   trace.Span
	attempts int
}

// end ends the page's trace with how it ended.
func (t *pageTrace) end(outcome string, errKind string) {
	if t == nil {
		return
	}
	t.buffer.End()
	t.root.SetAttributes(attribute.String("pagerarchive.ingest.outcome", outcome))
	if errKind != "" {
		t.root.SetAttributes(attribute.String("error.type", errKind))
		t.root.SetStatus(codes.Error, "")
	}
	t.root.End()
}

// Buffer is a bounded in-memory FIFO. When full it drops the oldest page
// (section 14). It is never written to disk (R15).
type Buffer struct {
	mu      sync.Mutex
	items   []Page
	max     int
	dropped int
	ready   chan struct{}
	// Metrics counts dropped pages; nil counts nothing.
	Metrics *Metrics
}

// NewBuffer returns a buffer holding at most max pages.
func NewBuffer(max int) *Buffer {
	return &Buffer{max: max, ready: make(chan struct{}, 1)}
}

// Push adds a page, dropping the oldest if the buffer is full.
func (b *Buffer) Push(p Page) (dropped bool) {
	b.mu.Lock()
	if len(b.items) >= b.max {
		b.items[0].trace.end("dropped", "buffer_full")
		b.items = b.items[1:]
		b.dropped++
		dropped = true
	}
	b.items = append(b.items, p)
	b.mu.Unlock()
	if dropped {
		b.Metrics.dropped("buffer_full")
	}
	select {
	case b.ready <- struct{}{}:
	default:
	}
	return dropped
}

// Peek returns the oldest page without removing it.
func (b *Buffer) Peek() (Page, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.items) == 0 {
		return Page{}, false
	}
	return b.items[0], true
}

// Pop removes the oldest page if it is still p (it may have been dropped
// while being posted).
func (b *Buffer) Pop(p Page) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.items) > 0 && b.items[0] == p {
		b.items = b.items[1:]
	}
}

// Len is the number of buffered pages.
func (b *Buffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.items)
}

// Ready is signalled when a page is pushed.
func (b *Buffer) Ready() <-chan struct{} { return b.ready }

// Reader turns decoder lines into buffered pages.
type Reader struct {
	ClientID   string
	Adapter    decoder.Adapter
	Buffer     *Buffer
	Now        func() time.Time
	PrintPages bool
	Stdout     io.Writer
	Log        *slog.Logger
	// Tracer starts each page's trace (R71) and Metrics counts lines and
	// pages (R74); nil does neither.
	Tracer  trace.Tracer
	Metrics *Metrics
}

// Run reads lines until r ends. Lines that aren't pages are dropped silently.
func (rd *Reader) Run(r io.Reader) error {
	tracer := telemetry.Or(rd.Tracer)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	for sc.Scan() {
		now := rd.Now().UTC() // receive time: as soon as the line arrives
		rd.Metrics.lineRead()
		rec, ok := rd.Adapter.Decode(sc.Text())
		if !ok {
			continue
		}
		// The page's trace starts when its line arrived (R71).
		ctx, root := tracer.Start(context.Background(), "page", trace.WithNewRoot(), trace.WithTimestamp(now))
		_, decode := tracer.Start(ctx, "decode", trace.WithTimestamp(now))
		decode.End()
		rd.Metrics.decoded(now)
		if rd.PrintPages {
			// The console only (R13a): never a log line, so never exported.
			fmt.Fprintf(rd.Stdout, "%s %s %s\n", now.Format(time.RFC3339), rec.Capcode, rec.Text)
		}
		_, buffer := tracer.Start(ctx, "buffer")
		if rd.Buffer.Push(Page{
			ClientID:   rd.ClientID,
			Capcode:    rec.Capcode,
			Text:       rec.Text,
			ReceivedAt: now,
			Function:   rec.Function,
			Baud:       rec.Baud,
			trace:      &pageTrace{ctx: ctx, root: root, buffer: buffer},
		}) {
			rd.Log.WarnContext(ctx, "buffer full: dropped the oldest page")
		}
	}
	return sc.Err()
}

// ErrClockAhead means the server rejected a page because its receive time
// is more than 60 s ahead of the server's clock.
var ErrClockAhead = errors.New("receive time ahead of the server's clock")

// RecheckAfter is how many failed posts in a row make the client check
// SERVER_URL again before its next post (R15a).
const RecheckAfter = 5

// result is what one post came to (R15, R15a, ADR 0065).
type result int

const (
	accepted    result = iota // PagerArchive took it (stored, duplicate or ignored)
	rejected                  // PagerArchive refused the page itself: dropped
	clockAhead                // PagerArchive refused its receive time: dropped
	retry                     // unreachable, or "not now", or a refused key: kept
	wrongServer               // an answer PagerArchive never gives: kept, and SERVER_URL checked again
)

// Sender posts buffered pages in order, retrying with backoff.
type Sender struct {
	URL        string // server base URL
	Key        string
	HTTP       *http.Client
	Buffer     *Buffer
	Log        *slog.Logger
	MinBackoff time.Duration
	MaxBackoff time.Duration
	// Tracer traces each attempt, and its trace context goes with the post
	// (W3C traceparent) so the server continues the page's trace (R71);
	// Metrics counts sends (R74). nil does neither.
	Tracer  trace.Tracer
	Metrics *Metrics
	// Version is sent with every post as the User-Agent,
	// pagerarchive-client/<version>, so the server knows which version each
	// client runs (R14c). "" sends Go's own.
	Version string

	needCheck bool // check SERVER_URL before the next post (R15a)
	wasWrong  bool // the last check found something that isn't PagerArchive
	warnedOld bool // Older has been warned of
	failures  int  // failed posts in a row
}

// Run posts pages until ctx ends. It checks SERVER_URL first (R15a), and
// again after an answer PagerArchive never gives or RecheckAfter failed
// posts in a row; while SERVER_URL isn't PagerArchive it posts nothing,
// keeps the pages and says so, loudly, until it is.
func (s *Sender) Run(ctx context.Context) {
	backoff := s.MinBackoff
	wait := func(idle bool) bool {
		var ready <-chan struct{}
		if idle {
			ready = s.Buffer.Ready()
		}
		select {
		case <-ctx.Done():
			return false
		case <-ready:
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, s.MaxBackoff)
		return true
	}
	s.needCheck = true
	for {
		if s.needCheck {
			switch s.check(ctx, backoff) {
			case NotPagerArchive:
				if !wait(false) {
					return
				}
				continue
			case Unreachable:
				// Nothing to send: keep checking, so a wrong SERVER_URL shows
				// before the first page. With pages, their posts say it.
				if s.Buffer.Len() == 0 {
					if !wait(true) {
						return
					}
					continue
				}
			default:
				// The wait is kept: only a page taken starts it again at
				// MinBackoff, so a server that passes the check and still answers
				// posts wrongly is retried ever less often, up to MaxBackoff.
				s.needCheck = false
			}
		}
		p, ok := s.Buffer.Peek()
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-s.Buffer.Ready():
				continue
			}
		}
		outcome, res, status, err := s.post(ctx, p)
		switch res {
		case accepted:
			s.Buffer.Pop(p)
			p.trace.end(outcome, "")
			s.Metrics.sent()
			s.failures = 0
			backoff = s.MinBackoff
			continue
		case clockAhead:
			// Dropped like any rejected page; the warning says how to fix it.
			s.Log.WarnContext(p.ctx(), "page rejected by server, dropped: this client's clock is more than 60 s ahead of the server's; check NTP")
			s.Buffer.Pop(p)
			p.trace.end("refused", "clock_ahead")
			s.Metrics.dropped("clock_ahead")
			s.failures = 0
			continue
		case rejected:
			// PagerArchive will never accept it; don't block the queue.
			s.Log.ErrorContext(p.ctx(), "page rejected by server, dropped", "error", err.Error())
			s.Buffer.Pop(p)
			p.trace.end("refused", "rejected")
			s.Metrics.dropped("rejected")
			s.failures = 0
			continue
		case wrongServer:
			// Not PagerArchive's answer: the page is kept (ADR 0065). The
			// connection may be to the wrong container, so the next post
			// dials afresh, after the check.
			s.Log.ErrorContext(p.ctx(), "SERVER_URL answered the page's post as PagerArchive never does, so it may not be PagerArchive: the page is kept and sent again; a short Docker name such as api can reach another stack's container on a shared network (docs/client.md, \"Reaching the server\")",
				"server_url", redacted(s.URL), "error", err.Error(), "buffered", s.Buffer.Len(), "retry_in", backoff.String())
			s.needCheck = true
			s.failures = 0
			s.HTTP.CloseIdleConnections()
		default:
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				s.Log.WarnContext(p.ctx(), "server refused this client's key or ID, will retry: check CLIENT_ID and the key", "error", err.Error(), "buffered", s.Buffer.Len(), "retry_in", backoff.String())
			} else {
				s.Log.WarnContext(p.ctx(), "server unreachable, will retry", "error", err.Error(), "buffered", s.Buffer.Len(), "retry_in", backoff.String())
			}
			if s.failures++; s.failures >= RecheckAfter {
				s.needCheck = true
				s.failures = 0
			}
		}
		if !wait(false) {
			return
		}
	}
}

// check runs CheckServer and logs what it found: an error each time
// SERVER_URL isn't PagerArchive, and once when it is again.
func (s *Sender) check(ctx context.Context, retryIn time.Duration) Verdict {
	v, got := CheckServer(ctx, s.HTTP, s.URL, s.Version)
	server := redacted(s.URL)
	switch v {
	case NotPagerArchive:
		s.Metrics.failed()
		s.HTTP.CloseIdleConnections()
		s.wasWrong = true
		s.Log.Error("SERVER_URL isn't a PagerArchive server: its /healthz didn't say so. No page is sent until it does; they wait in memory (BUFFER_SIZE). A short Docker name such as api can reach another stack's container on a shared network: use the server's own name, such as pagerarchive-api (docs/client.md, \"Reaching the server\")",
			"server_url", server, "got", got, "buffered", s.Buffer.Len(), "check_again_in", retryIn.String())
	case Unreachable:
		if s.Buffer.Len() == 0 {
			s.Log.Warn("server unreachable, will check again", "server_url", server, "error", got, "retry_in", retryIn.String())
		}
	case Older:
		if !s.warnedOld {
			s.warnedOld = true
			s.Log.Warn("couldn't confirm SERVER_URL is PagerArchive: its /healthz answers as a server older than this client does; upgrade the server (a client is never newer than its server, R14b)", "server_url", server)
		}
		s.wasWrong = false
	case Confirmed:
		if s.wasWrong {
			s.Log.Info("SERVER_URL is a PagerArchive server again: sending the pages kept", "server_url", server, "buffered", s.Buffer.Len())
		}
		s.wasWrong = false
	}
	return v
}

func (p Page) ctx() context.Context {
	if p.trace == nil {
		return context.Background()
	}
	return p.trace.ctx
}

// post sends one page, as one "send" span of its trace, and says what it
// came to. Errors never contain page text.
func (s *Sender) post(ctx context.Context, p Page) (outcome string, res result, status int, err error) {
	start := time.Now()
	attempt := 1
	if p.trace != nil {
		p.trace.attempts++
		attempt = p.trace.attempts
		ctx = trace.ContextWithSpanContext(ctx, trace.SpanContextFromContext(p.trace.ctx))
	}
	if attempt > 1 {
		s.Metrics.retried()
	}
	ctx, span := telemetry.Or(s.Tracer).Start(ctx, "send", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.Int("pagerarchive.send.attempt", attempt), attribute.String("http.request.method", http.MethodPost)))
	defer span.End()
	status, outcome, res, err = s.postOnce(ctx, p)
	if status != 0 {
		span.SetAttributes(attribute.Int("http.response.status_code", status))
	}
	if err != nil {
		kind := "unreachable"
		if status != 0 {
			kind = fmt.Sprintf("HTTP %d", status)
		}
		span.SetAttributes(attribute.String("error.type", kind))
		span.SetStatus(codes.Error, "")
		s.Metrics.failed()
		return "", res, status, err
	}
	if p.trace != nil {
		// Waiting in the buffer lasted until the post that worked began:
		// the time the server was unreachable shows as buffering (R15, A62).
		p.trace.buffer.End(trace.WithTimestamp(start))
	}
	return outcome, accepted, status, nil
}

// postOnce makes the request. ctx carries the attempt's span, whose
// context is sent as traceparent. A page leaves the buffer only on an
// answer PagerArchive gives (R15a, ADR 0065): accepted with an outcome, or
// a 400 or 422 with its error body. Anything else keeps it.
func (s *Sender) postOnce(ctx context.Context, p Page) (status int, outcome string, res result, err error) {
	body, err := json.Marshal(p)
	if err != nil {
		return 0, "", rejected, fmt.Errorf("encode page")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.URL, "/")+"/api/v1/pages", bytes.NewReader(body))
	if err != nil {
		return 0, "", wrongServer, fmt.Errorf("build request: invalid server URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.Key)
	if s.Version != "" {
		req.Header.Set("User-Agent", "pagerarchive-client/"+s.Version)
	}
	telemetry.TraceContext.Inject(ctx, propagation.HeaderCarrier(req.Header))
	resp, err := s.HTTP.Do(req)
	if err != nil {
		// A *url.Error names the URL and cause, never the request body.
		return 0, "", retry, fmt.Errorf("post: %w", err)
	}
	defer resp.Body.Close()
	// PagerArchive's answers: {"outcome": ...} for a page taken, and
	// {"error": ..., "code": ...} for one refused.
	var answer struct {
		Code    string `json:"code"`
		Outcome string `json:"outcome"`
		Error   string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&answer)
	status = resp.StatusCode
	switch {
	case status == http.StatusUnprocessableEntity && answer.Code == "clock_ahead":
		return status, "", clockAhead, ErrClockAhead
	case status >= 200 && status < 300 && answer.Outcome != "":
		return status, answer.Outcome, accepted, nil
	case status == http.StatusRequestTimeout, status == http.StatusTooManyRequests, status >= 500:
		return status, "", retry, fmt.Errorf("server returned %d", status)
	case (status == http.StatusUnauthorized || status == http.StatusForbidden) && answer.Error != "":
		// 401: a key being rotated shouldn't lose pages; 403: a CLIENT_ID
		// that doesn't match the key is a setting to fix, not a bad page.
		return status, "", retry, fmt.Errorf("server returned %d", status)
	case (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) && answer.Error != "":
		return status, "", rejected, fmt.Errorf("server returned %d: %s", status, answer.Error)
	case status >= 200 && status < 300:
		return status, "", wrongServer, fmt.Errorf("server returned %d without an outcome", status)
	default:
		return status, "", wrongServer, fmt.Errorf("server returned %d", status)
	}
}

// PlainHTTP reports whether serverURL sends the client's key unencrypted
// across a network: an http:// URL whose host isn't this machine (localhost,
// 127.0.0.0/8 or ::1). The client warns of it at start-up (R14a).
func PlainHTTP(serverURL string) bool {
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return false
	}
	return true
}

// WarnPlainHTTP logs R14a's warning once, at start-up, when serverURL is
// PlainHTTP and the owner hasn't said the network is their own (allow,
// ALLOW_PLAIN_HTTP=true).
func WarnPlainHTTP(log *slog.Logger, serverURL string, allow bool) {
	if allow || !PlainHTTP(serverURL) {
		return
	}
	log.Warn("SERVER_URL is plain http://, so this client's key and pages cross the network unencrypted, and anyone on the way can read the key and post pages as this receiver. Use the server's https:// URL; if the network between them is your own or a VPN, ALLOW_PLAIN_HTTP=true says so and stops this warning (docs/client.md, \"Reaching the server\")")
}
