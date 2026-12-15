package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// AppName is what a PagerArchive server's /healthz says it is (R15a):
// {"status":"ok","app":"pagerarchive"}.
const AppName = "pagerarchive"

// Verdict is what the start-up check found at SERVER_URL (R15a, ADR 0065).
type Verdict int

const (
	// Confirmed: /healthz says it's PagerArchive.
	Confirmed Verdict = iota
	// Older: /healthz answers as PagerArchive's did before it said its
	// name ({"status":"ok"}, nothing more). Allowed, with a warning: a
	// client is never newer than its server (R14b), so this is a server
	// that should be upgraded first.
	Older
	// Unreachable: no answer, or one that says "not now" (5xx, 408, 429).
	// Nothing is known yet about what's there.
	Unreachable
	// NotPagerArchive: something answered, and it isn't PagerArchive.
	NotPagerArchive
)

// CheckServer asks serverURL's /healthz whether it's a PagerArchive server
// (R15a). It sends no key: an app that isn't PagerArchive never gets one
// from the check. got says what came back, for the log: a status, a
// content type and the start of the body (never page text: the check
// sends none).
func CheckServer(ctx context.Context, hc *http.Client, serverURL, version string) (v Verdict, got string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(serverURL, "/")+"/healthz", nil)
	if err != nil {
		return NotPagerArchive, "an invalid URL"
	}
	if version != "" {
		req.Header.Set("User-Agent", "pagerarchive-client/"+version)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Unreachable, err.Error()
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	got = describe(resp, body)
	switch {
	case resp.StatusCode >= 500, resp.StatusCode == http.StatusRequestTimeout, resp.StatusCode == http.StatusTooManyRequests:
		return Unreachable, got
	case resp.StatusCode != http.StatusOK:
		return NotPagerArchive, got
	}
	var health map[string]any
	if json.Unmarshal(body, &health) != nil {
		return NotPagerArchive, got
	}
	switch {
	case health["app"] == AppName:
		return Confirmed, got
	case health["status"] == "ok" && len(health) == 1:
		return Older, got
	}
	return NotPagerArchive, got
}

// describe is a response in a few words for a log line: its status, its
// content type and the start of its body, printable characters only.
func describe(resp *http.Response, body []byte) string {
	s := fmt.Sprintf("HTTP %d", resp.StatusCode)
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		s += " " + ct
	}
	text := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, string(body))
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > 100 {
		text = string(r[:100]) + "..."
	}
	if text != "" {
		s += ": " + text
	}
	return s
}

// redacted is serverURL for a log line, without a password in it.
func redacted(serverURL string) string {
	u, err := url.Parse(serverURL)
	if err != nil {
		return "(unparseable)"
	}
	return u.Redacted()
}
