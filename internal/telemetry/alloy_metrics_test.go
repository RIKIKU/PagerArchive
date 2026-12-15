package telemetry_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A193 (R76b): the example stack's Alloy keeps exactly the metrics the client
// pushes, by the names Prometheus gives them, and puts them under the client's
// job. A metric added to the client and not to config.alloy would be dropped.
func TestA193AlloyKeepsTheClientsMetrics(t *testing.T) {
	read := func(path ...string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, path...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	// counter("name", "unit", ...) or m.Int64ObservableGauge("name", metric.WithUnit("unit"), ...).
	source := read("internal", "client", "metrics.go")
	re := regexp.MustCompile(`(\w+)\("(pagerarchive\.client\.[\w.]+)",\s*(?:metric\.WithUnit\()?(?:"([^"]*)")?`)
	var sent []string
	for _, m := range re.FindAllStringSubmatch(source, -1) {
		name := strings.ReplaceAll(m[2], ".", "_")
		switch unit := m[3]; {
		case unit == "s":
			name += "_seconds"
		case unit == "By":
			name += "_bytes"
		case unit != "" && !strings.HasPrefix(unit, "{"):
			t.Fatalf("%s has the unit %q: teach this test its Prometheus suffix", m[2], unit)
		}
		if strings.HasSuffix(strings.ToLower(m[1]), "counter") {
			name += "_total"
		}
		sent = append(sent, name)
	}
	if n := strings.Count(source, `"pagerarchive.client.`); len(sent) != n || n == 0 {
		t.Fatalf("read %d of the %d metrics in metrics.go", len(sent), n)
	}

	rule := regexp.MustCompile(`(?s)prometheus\.relabel "clients" \{.*?regex\s+= "(pagerarchive_client_)\(([^)]*)\)"\s+action\s+= "keep".*?target_label = "job"\s+replacement\s+= "pagerarchive-client"`).
		FindStringSubmatch(read("deploy", "monitoring", "alloy", "config.alloy"))
	if rule == nil {
		t.Fatal(`config.alloy's prometheus.relabel "clients" doesn't keep a list of names and then set the job`)
	}
	var kept []string
	for _, name := range strings.Split(rule[2], "|") {
		kept = append(kept, rule[1]+name)
	}
	missing, extra := diff(sent, kept)
	if len(missing) > 0 {
		t.Errorf("config.alloy drops %q, which the client sends", missing)
	}
	if len(extra) > 0 {
		t.Errorf("config.alloy keeps %q, which the client doesn't send", extra)
	}
	t.Logf("A193: config.alloy keeps the client's %d metrics and no other pushed name", len(sent))
}
