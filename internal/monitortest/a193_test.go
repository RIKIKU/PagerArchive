package monitortest

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// pushForged sends Alloy's OTLP port one round of gauges that pass themselves
// off as the API's own: the same service name and instance as the scrape's,
// the names the alerts read, and values that say all is well.
func pushForged(url, client string) error {
	now := time.Now()
	gauge := func(name string, value float64, labels map[string]string) map[string]any {
		attrs := []any{}
		for k, v := range labels {
			attrs = append(attrs, map[string]any{"key": k, "value": map[string]any{"stringValue": v}})
		}
		return map[string]any{"name": name, "gauge": map[string]any{"dataPoints": []any{
			map[string]any{"timeUnixNano": fmt.Sprint(now.UnixNano()), "asDouble": value, "attributes": attrs}}}}
	}
	attr := func(k, v string) any {
		return map[string]any{"key": k, "value": map[string]any{"stringValue": v}}
	}
	body, err := json.Marshal(map[string]any{"resourceMetrics": []any{map[string]any{
		"resource": map[string]any{"attributes": []any{
			attr("service.name", "pagerarchive"), attr("service.instance.id", "pagerarchive:8080")}},
		"scopeMetrics": []any{map[string]any{"metrics": []any{
			gauge("up", 1, nil),
			gauge("pagerarchive_client_last_seen_timestamp_seconds", float64(now.Unix()), map[string]string{"client": client, "job": "pagerarchive"}),
			gauge("pagerarchive_client_receiving", 1, map[string]string{"client": client}),
			gauge("pagerarchive_a193_forged", 1, nil),
			// A name the client does send: kept, but as a client's.
			gauge("pagerarchive_client_pages_buffered", 193, nil),
		}}},
	}}})
	if err != nil {
		return err
	}
	resp, err := http.Post(strings.TrimRight(url, "/")+"/v1/metrics", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

// A193. Pushed metrics can't pass for scraped ones (R76b, ADR 0066): while
// someone pushes forged `up` and last-seen series to the OTLP port, as the
// API, "Client not receiving" and "API unreachable" still fire; nothing pushed
// is under the scrape's job. A client that was never reconfigured still shows,
// with its own metrics, on the clients dashboard.
func TestA193ForgedMetricsSilenceNothing(t *testing.T) {
	s := newStack(t)
	otlp := os.Getenv("PA_MON_OTLP_URL")
	if otlp == "" {
		t.Fatal("PA_MON_OTLP_URL is needed: run scripts/monitoring-checks.sh")
	}
	hook := &webhook{}
	l, err := net.Listen("tcp", os.Getenv("PA_MON_WEBHOOK_ADDR"))
	if err != nil {
		t.Fatal(err)
	}
	// Closed with its connections, so no later alert comes to this receiver.
	srv := &http.Server{Handler: hook}
	go srv.Serve(l)
	defer srv.Close()

	id := "mon-forged-" + time.Now().Format("150405")
	key, err := s.st.AddClient(context.Background(), id, "A193 "+id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.st.RevokeClient(context.Background(), id) })
	s.post(t, id, key, "QDA193 "+id+" is receiving")

	// A real client, in the client image with only the endpoint set, as one
	// from before this change.
	s.startClient(t, id, key, false)
	if !waitFor(90*time.Second, func() bool {
		return s.query(t, fmt.Sprintf(`pagerarchive_client_pages_buffered{job="pagerarchive-client", instance="%s"} == 0`, id)) == 1 &&
			s.query(t, fmt.Sprintf(`pagerarchive_client_receiving{job="pagerarchive", client="%s"} == 1`, id)) == 1
	}) {
		t.Fatal("Prometheus never had the client's own metrics and the API's of it")
	}
	// The dashboard's query takes a point a minute, so the first can be a minute away.
	if !waitFor(2*time.Minute, func() bool {
		_, ok := s.panelValues(t, "pa-clients", "Each client's own view (last reported values in the time range)")["A"][id]
		return ok
	}) {
		t.Error("the clients dashboard doesn't show the client's last report")
	}
	t.Logf("A193: %s, not reconfigured, pushes its metrics as before, under job pagerarchive-client", id)

	// The forging starts, and goes on to the end.
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	if err := pushForged(otlp, id); err != nil {
		t.Fatalf("the OTLP port refused the push, so this proves nothing: %v", err)
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
				_ = pushForged(otlp, id)
			}
		}
	}()
	// The one name a client sends gets through, so the forged pushes do arrive.
	if !waitFor(90*time.Second, func() bool {
		return s.query(t, `pagerarchive_client_pages_buffered{instance="pagerarchive:8080"} == 193`) == 1
	}) {
		t.Fatal("none of the forged push reached Prometheus, so this proves nothing")
	}
	for _, q := range []string{
		`pagerarchive_client_pages_buffered{instance="pagerarchive:8080", job!="pagerarchive-client"}`,
		`pagerarchive_a193_forged`,
		`{__name__=~"up|pagerarchive_client_last_seen_timestamp_seconds|pagerarchive_client_receiving|target_info", job="pagerarchive-client"}`,
	} {
		if n := s.query(t, q); n != 0 {
			t.Errorf("%d pushed series got in as %s", n, q)
		}
	}

	moved := time.Now()
	if _, err := s.st.Pool.Exec(context.Background(), `UPDATE clients SET last_seen_at = now() - interval '31 minutes' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if !waitFor(2*time.Minute, func() bool { _, ok := hook.find(moved, "Client not receiving", "firing", id); return ok }) {
		t.Errorf("\"Client not receiving\" didn't fire for %s within 2 minutes, while its last-seen time was forged", id)
	} else {
		t.Log("A193: \"Client not receiving\" fired while its last-seen time was forged")
	}
	// The client is heard again, so its alert resolves here rather than going
	// on firing into the checks after this one: revoking it at the end only
	// drops its series, and Grafana takes a minute or more to resolve an
	// alert whose series has gone. A65 would see it fire beside its own.
	heard := time.Now()
	s.post(t, id, key, "QDA193 "+id+" is heard again")
	if !waitFor(3*time.Minute, func() bool { _, ok := hook.find(heard, "Client not receiving", "resolved", id); return ok }) {
		t.Errorf("\"Client not receiving\" for %s didn't resolve within 3 minutes of it posting, so it's left firing for the checks after this one", id)
	}

	stopped := time.Now()
	s.sh(t, s.stopAPI)
	if !waitFor(3*time.Minute, func() bool { _, ok := hook.find(stopped, "API unreachable", "firing", ""); return ok }) {
		t.Errorf("\"API unreachable\" didn't fire within 3 minutes of the API stopping, while `up` was forged")
	} else {
		t.Log("A193: \"API unreachable\" fired while `up` was forged")
	}
	started := time.Now()
	s.sh(t, s.startAPI)
	if !waitFor(3*time.Minute, func() bool { _, ok := hook.find(started, "API unreachable", "resolved", ""); return ok }) {
		t.Error("\"API unreachable\" didn't resolve within 3 minutes of the API starting")
	}
}
