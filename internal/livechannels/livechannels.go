// Package livechannels asks the radio beside PagerArchive (RADIOARCHIVE_URL,
// SPEC.md R92) which channels it has live, so a page's Listen link carries
// only those (R92g, ADR 0057). It asks in the background, at start and every
// couple of minutes, keeps the last good list, and fails open: before any
// good answer there's no list, and the browser links every channel.
package livechannels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Path is where the radio answers (agreed with RadioArchive, its #217).
const Path = "/api/v1/fireground/available"

// The client's defaults (R92g).
const (
	// DefaultEvery is how often it asks, unless the answer's max-age is shorter.
	DefaultEvery = 2 * time.Minute
	// DefaultFloor is the shortest max-age it follows.
	DefaultFloor = 5 * time.Second
	// DefaultRetry is how soon it asks again after a failure, at most.
	DefaultRetry = 30 * time.Second
	// DefaultTimeout is how long one ask may take.
	DefaultTimeout = 5 * time.Second
	// MaxBody is the largest answer that can be good.
	MaxBody = 64 << 10
	// MaxChannels is the most channels a good answer lists.
	MaxChannels = 10_000
)

// Reasons a failure is counted under (pagerarchive_live_channels_fetch_failures_total).
const (
	ReasonUnreachable = "unreachable"
	ReasonStatus      = "status"
	ReasonInvalid     = "invalid"
)

// Reasons are every reason, for /metrics.
var Reasons = []string{ReasonUnreachable, ReasonStatus, ReasonInvalid}

// Client asks one radio. Its zero settings are the defaults; URL is required.
type Client struct {
	// URL is the radio's base URL, without a trailing slash: RADIOARCHIVE_INTERNAL_URL, else RADIOARCHIVE_URL.
	URL string
	// HTTP makes the requests; nil uses one of its own. Redirects are never followed.
	HTTP *http.Client
	Log  *slog.Logger
	Now  func() time.Time

	Every, Floor, Retry, Timeout time.Duration

	mu       sync.Mutex
	started  time.Time
	list     []int64
	asOf     time.Time
	okAt     time.Time
	have     bool
	failing  bool
	failures map[string]uint64
}

// Snapshot is what the client knows now.
type Snapshot struct {
	// Known: there's been a good answer. Channels and AsOf are its; OKAt when it came.
	Known    bool
	Channels []int64
	AsOf     time.Time
	OKAt     time.Time
	// Since is when the client started asking.
	Since    time.Time
	Failures map[string]uint64
}

// failure is an ask that didn't give a good answer.
type failure struct {
	reason string
	err    error
}

func (f *failure) Error() string { return f.reason + ": " + f.err.Error() }

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func (c *Client) client() *http.Client {
	h := c.HTTP
	if h == nil {
		h = &http.Client{}
	}
	cp := *h
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

func (c *Client) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.New(slog.DiscardHandler)
}

// Run asks at once, then again as Fetch says, until ctx ends.
func (c *Client) Run(ctx context.Context) {
	c.mu.Lock()
	if c.started.IsZero() {
		c.started = c.now()
	}
	c.mu.Unlock()
	for {
		next := c.Fetch(ctx)
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// Fetch asks once, keeps a good answer, counts a failure, and says how
// long to wait before asking again.
func (c *Client) Fetch(ctx context.Context) time.Duration {
	every := or(c.Every, DefaultEvery)
	c.mu.Lock()
	if c.started.IsZero() {
		c.started = c.now()
	}
	c.mu.Unlock()
	list, asOf, maxAge, err := c.ask(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		if ctx.Err() != nil {
			return every
		}
		var f *failure
		if !errors.As(err, &f) {
			f = &failure{reason: ReasonUnreachable, err: err}
		}
		if c.failures == nil {
			c.failures = map[string]uint64{}
		}
		c.failures[f.reason]++
		if !c.failing {
			c.failing = true
			c.log().Warn("the radio's live channels couldn't be read; Listen links keep the last good list (or every channel, before one)", "reason", f.reason, "error", f.err.Error(), "url", c.URL+Path)
		}
		return min(every, or(c.Retry, DefaultRetry))
	}
	if c.failing {
		c.failing = false
		c.log().Info("the radio's live channels are read again", "channels", len(list))
	}
	c.list, c.asOf, c.okAt, c.have = list, asOf, c.now(), true
	if maxAge > 0 && maxAge < every {
		return max(maxAge, or(c.Floor, DefaultFloor))
	}
	return every
}

// Last is what the client knows now. It never waits on an ask.
func (c *Client) Last() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Snapshot{Known: c.have, AsOf: c.asOf, OKAt: c.okAt, Since: c.started, Failures: map[string]uint64{}}
	if c.have {
		s.Channels = append([]int64{}, c.list...)
	}
	for k, v := range c.failures {
		s.Failures[k] = v
	}
	return s
}

func (c *Client) ask(ctx context.Context) ([]int64, time.Time, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, or(c.Timeout, DefaultTimeout))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+Path, nil)
	if err != nil {
		return nil, time.Time{}, 0, &failure{ReasonUnreachable, err}
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.client().Do(req)
	if err != nil {
		return nil, time.Time{}, 0, &failure{ReasonUnreachable, err}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, MaxBody))
		return nil, time.Time{}, 0, &failure{ReasonStatus, fmt.Errorf("answered %d", res.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxBody+1))
	if err != nil {
		return nil, time.Time{}, 0, &failure{ReasonUnreachable, err}
	}
	if len(body) > MaxBody {
		return nil, time.Time{}, 0, &failure{ReasonInvalid, fmt.Errorf("the answer is over %d bytes", MaxBody)}
	}
	list, asOf, err := Parse(body)
	if err != nil {
		return nil, time.Time{}, 0, &failure{ReasonInvalid, err}
	}
	return list, asOf, maxAge(res.Header.Get("Cache-Control")), nil
}

var digits = regexp.MustCompile(`^[0-9]{1,9}$`)

// Parse reads a good answer strictly (R92g): a JSON object whose channels
// is an array of at most MaxChannels whole numbers from 0 to 999,999,999 in
// plain digits, and whose as_of is an RFC 3339 time. Other members are
// ignored; a number listed twice is kept once, the first time.
func Parse(body []byte) ([]int64, time.Time, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil || raw == nil {
		return nil, time.Time{}, errors.New("the answer isn't a JSON object")
	}
	var asOf string
	if err := json.Unmarshal(raw["as_of"], &asOf); err != nil || raw["as_of"] == nil {
		return nil, time.Time{}, errors.New("as_of isn't a string")
	}
	at, err := time.Parse(time.RFC3339, asOf)
	if err != nil {
		return nil, time.Time{}, errors.New("as_of isn't an RFC 3339 time")
	}
	var nums []json.RawMessage
	if raw["channels"] == nil || string(raw["channels"]) == "null" {
		return nil, time.Time{}, errors.New("channels is missing")
	}
	if err := json.Unmarshal(raw["channels"], &nums); err != nil {
		return nil, time.Time{}, errors.New("channels isn't an array")
	}
	if len(nums) > MaxChannels {
		return nil, time.Time{}, fmt.Errorf("channels lists more than %d", MaxChannels)
	}
	seen := make(map[int64]bool, len(nums))
	out := make([]int64, 0, len(nums))
	for _, n := range nums {
		s := strings.TrimSpace(string(n))
		if !digits.MatchString(s) {
			return nil, time.Time{}, fmt.Errorf("a channel isn't a whole number from 0 to 999999999: %.20s", s)
		}
		v, _ := strconv.ParseInt(s, 10, 64)
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out, at, nil
}

// maxAge is Cache-Control's max-age, or 0.
func maxAge(cc string) time.Duration {
	for _, part := range strings.Split(cc, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "max-age") {
			n, err := strconv.Atoi(strings.Trim(strings.TrimSpace(v), `"`))
			if err == nil && n > 0 {
				return time.Duration(n) * time.Second
			}
		}
	}
	return 0
}
