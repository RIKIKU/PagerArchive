package monitortest

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const rulesFile = "../../deploy/monitoring/grafana/provisioning/alerting/rules.yaml"

// decodingRule is "Radio not decoding" as rules.yaml has it.
type decodingRule struct {
	UID  string `yaml:"uid"`
	For  string `yaml:"for"`
	Data []struct {
		RefID string `yaml:"refId"`
		Model struct {
			Expr       string `yaml:"expr"`
			Expression string `yaml:"expression"`
			Conditions []struct {
				Evaluator struct {
					Type   string    `yaml:"type"`
					Params []float64 `yaml:"params"`
				} `yaml:"evaluator"`
				UnloadEvaluator struct {
					Type   string    `yaml:"type"`
					Params []float64 `yaml:"params"`
				} `yaml:"unloadEvaluator"`
			} `yaml:"conditions"`
		} `yaml:"model"`
	} `yaml:"data"`
}

func shippedDecodingRule(t *testing.T) decodingRule {
	t.Helper()
	b, err := os.ReadFile(rulesFile)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Groups []struct {
			Rules []decodingRule `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	for _, g := range f.Groups {
		for _, r := range g.Rules {
			if r.UID == "pa-radio-not-decoding" {
				return r
			}
		}
	}
	t.Fatal("no pa-radio-not-decoding in rules.yaml")
	return decodingRule{}
}

func (r decodingRule) query(t *testing.T, ref string) string {
	t.Helper()
	for _, d := range r.Data {
		if d.RefID == ref {
			return d.Model.Expr + d.Model.Expression
		}
	}
	t.Fatalf("\"Radio not decoding\" has no %s", ref)
	return ""
}

// A242, the shipped rule (owner, 2027-01-01): "Radio not decoding" waits 30
// minutes under its lines before it fires, and its lines are a quarter of
// the usual and a third of the busiest receiver, firing under both and
// clearing over twice either. The stack checks run a copy that waits 2
// minutes (scripts/monitoring-checks.sh); this holds the file itself.
func TestA242ShippedRuleWaitsHalfAnHour(t *testing.T) {
	r := shippedDecodingRule(t)
	if r.For != "30m" {
		t.Errorf("\"Radio not decoding\" waits %q before it fires, want 30m", r.For)
	}
	score := r.query(t, "score")
	if want := "(($decoded / $usual) * 4 + $peer * 3 + abs(($decoded / $usual) * 4 - $peer * 3)) / 2"; score != want {
		t.Errorf("\"Radio not decoding\"'s score is %q, want %q (a quarter of the usual, a third of the busiest, the larger of the two)", score, want)
	}
	for _, d := range r.Data {
		if d.RefID != "down" {
			continue
		}
		c := d.Model.Conditions[0]
		if c.Evaluator.Type != "lt" || !slices.Equal(c.Evaluator.Params, []float64{1}) || c.UnloadEvaluator.Type != "gt" || !slices.Equal(c.UnloadEvaluator.Params, []float64{2}) {
			t.Errorf("\"Radio not decoding\" fires %s %v and clears %s %v, want lt [1] and gt [2]", c.Evaluator.Type, c.Evaluator.Params, c.UnloadEvaluator.Type, c.UnloadEvaluator.Params)
		}
	}
	if peer := r.query(t, "peer"); !strings.Contains(peer, "> 1)") {
		t.Errorf("\"Radio not decoding\"'s peer has no test for a second receiver: %s", peer)
	}
	if !t.Failed() {
		t.Logf("A242: the shipped rule waits %s, fires under 1 and clears over 2 on %s", r.For, r.query(t, "score"))
	}
}

// decodeWait is how long the stack's "Radio not decoding" waits under its
// lines before it fires, as Grafana has it.
func (s *stack) decodeWait(t *testing.T) time.Duration {
	t.Helper()
	var r struct {
		For string `json:"for"`
	}
	s.grafanaGet(t, "/api/v1/provisioning/alert-rules/pa-radio-not-decoding", &r)
	d, err := time.ParseDuration(r.For)
	if err != nil || d <= 0 {
		t.Fatalf("\"Radio not decoding\"'s wait in Grafana: %q", r.For)
	}
	return d
}

// ruleState is the state Grafana has for a rule's alert for one client
// (Pending, Alerting, Normal, or "" with no alert), and its summary.
func (s *stack) ruleState(t *testing.T, rule, client string) (state, summary string) {
	t.Helper()
	var out struct {
		Data struct {
			Groups []struct {
				Rules []struct {
					Name   string `json:"name"`
					Alerts []struct {
						Labels      map[string]string `json:"labels"`
						Annotations map[string]string `json:"annotations"`
						State       string            `json:"state"`
					} `json:"alerts"`
				} `json:"rules"`
			} `json:"groups"`
		} `json:"data"`
	}
	s.grafanaGet(t, "/api/prometheus/grafana/api/v1/rules", &out)
	for _, g := range out.Data.Groups {
		for _, r := range g.Rules {
			if r.Name != rule {
				continue
			}
			for _, a := range r.Alerts {
				if a.Labels["client"] == client {
					// "Alerting (NoData)" and the like: the first word.
					st, _, _ := strings.Cut(a.State, " ")
					return st, a.Annotations["summary"]
				}
			}
		}
	}
	return "", ""
}

// The receivers giving audio, as the rule counts them, and what each
// decoded in the last 30 minutes.
const receiversGivingAudio = `sum by (instance) (increase(pagerarchive_client_pages_decoded_total[30m])) and on (instance) (sum by (instance) (rate(pagerarchive_client_radio_audio_bytes_total[5m])) > 40000)`

// seed writes two days' history at this time of day and the 45 minutes up
// to t0 for each client, as A119 does.
func seed(t *testing.T, prom string, t0 time.Time, clients ...*fakeRadio) {
	t.Helper()
	for _, cl := range clients {
		all := map[string][][2]float64{}
		for _, back := range []time.Duration{48 * time.Hour, 24 * time.Hour, 0} {
			from, until := t0.Add(-back-45*time.Minute), t0.Add(-back+30*time.Minute-fakeStep)
			if back == 0 {
				until = t0
			}
			cl.mu.Lock()
			cl.last = time.Time{}
			cl.mu.Unlock()
			for k, v := range cl.samples(from, until) {
				all[k] = append(all[k], v...)
			}
		}
		if err := remoteWrite(prom, cl.id, all); err != nil {
			t.Fatal(err)
		}
	}
}

// feeder writes a sample every 15 s for the clients it's feeding, as they
// would report.
type feeder struct {
	mu sync.Mutex
	on []*fakeRadio
}

func (f *feeder) add(cl ...*fakeRadio) {
	f.mu.Lock()
	f.on = append(f.on, cl...)
	f.mu.Unlock()
}

func (f *feeder) remove(cl *fakeRadio) {
	f.mu.Lock()
	f.on = slices.DeleteFunc(f.on, func(c *fakeRadio) bool { return c == cl })
	f.mu.Unlock()
}

func (f *feeder) run(t *testing.T, prom string) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(fakeStep)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case now := <-tick.C:
				f.mu.Lock()
				on := slices.Clone(f.on)
				f.mu.Unlock()
				for _, cl := range on {
					if err := remoteWrite(prom, cl.id, cl.samples(now, now)); err != nil {
						t.Error(err)
					}
				}
			}
		}
	}()
	return func() { close(done); wg.Wait() }
}

// A242. Not told when the network is quiet (owner, 2027-01-01): made-up
// receivers on one network, each with two days' history at this time of
// day, written into Prometheus as A119's are. "Radio not decoding" fires
// for a client under a quarter of its usual only if it's also under a
// third of what the busiest other receiver giving audio decoded in the same
// 30 minutes, and only after the rule's wait under both:
//
//   - one receiver alone (no other giving audio) whose decoding collapsed:
//     it fires, on the usual alone, no sooner than the wait;
//   - two receivers whose decoding fell together, to 18 pages in 30
//     minutes against a usual of 180 each: a quiet network, so it doesn't
//     fire for either;
//   - then one of them decodes as usual again and the other doesn't: it
//     fires for that one, no sooner than the wait after the first came
//     back, and its summary says what the busiest other receiver decoded;
//     not for the one decoding.
//
// The rule waits 30 minutes before it fires; the checks' copy of the stack
// waits 2 (scripts/monitoring-checks.sh), read here from Grafana.
func TestA242NotToldWhenTheNetworkIsQuiet(t *testing.T) {
	s := newGrafanaOnly(t)
	prom := os.Getenv("PA_MON_PROMETHEUS_URL")
	if prom == "" {
		t.Fatal("PA_MON_PROMETHEUS_URL is needed: run scripts/monitoring-checks.sh")
	}
	hook := listen(t)
	wait := s.decodeWait(t)
	const usual = 6.0 // pages a minute: 180 in 30 minutes

	run := time.Now().Format("150405")
	alone, p, q := "net-alone-"+run, "net-p-"+run, "net-q-"+run
	mine := []string{alone, p, q}
	start := time.Now()

	// Nobody else's receiver giving audio, or this test's would be compared
	// with it. Another check's clients leave within 5 minutes of their last
	// sample.
	others := func() []string {
		var out []string
		for id := range s.values(t, receiversGivingAudio, "instance") {
			if !slices.Contains(mine, id) {
				out = append(out, id)
			}
		}
		return out
	}
	if !waitFor(7*time.Minute, func() bool { return len(others()) == 0 }) {
		t.Fatalf("other receivers still give audio after 7 minutes: %v", others())
	}

	var f feeder
	defer f.run(t, prom)()

	// 1. One receiver alone: its decoding collapsed to 5 % of its usual 30
	// minutes ago. Today's behaviour: it fires on its usual.
	t0 := time.Now().Truncate(fakeStep)
	var mu sync.Mutex
	aloneAudio := true
	a := &fakeRadio{id: alone, plan: func(at time.Time) (float64, bool) {
		mu.Lock()
		defer mu.Unlock()
		if at.Before(t0.Add(-30 * time.Minute)) {
			return usual, true
		}
		return 0.3, aloneAudio
	}}
	seed(t, prom, t0, a)
	f.add(a)
	t.Logf("A242: %s alone, its decoding at 5 %% of its usual since %s", alone, t0.Add(-30*time.Minute).Format("15:04:05"))
	at, ok := time.Time{}, false
	if !waitFor(wait+3*time.Minute, func() bool { at, ok = hook.find(t0, "Radio not decoding", "firing", alone); return ok }) {
		t.Errorf("no \"Radio not decoding\" for %s, the only receiver, within %v of its decoding having collapsed", alone, wait+3*time.Minute)
	} else if since := at.Sub(t0); since < wait {
		t.Errorf("\"Radio not decoding\" fired for %s %v after it was first seen under the line: before the rule's %v", alone, since.Round(time.Second), wait)
	} else {
		_, summary := s.ruleState(t, "Radio not decoding", alone)
		t.Logf("A242: alone, it fired %v after it was first seen under the line: %q", since.Round(time.Second), summary)
		if strings.Contains(summary, "other receiver") {
			t.Errorf("the summary for %s, the only receiver, names another receiver: %q", alone, summary)
		}
	}
	// Its radio stops giving audio, and then it stops reporting: no longer a
	// receiver to compare with.
	mu.Lock()
	aloneAudio = false
	mu.Unlock()
	if !waitFor(3*time.Minute, func() bool { _, in := s.values(t, receiversGivingAudio, "instance")[alone]; return !in }) {
		t.Fatalf("%s still counts as giving audio 3 minutes after its audio stopped", alone)
	}
	f.remove(a)

	// 2. Two receivers whose decoding fell together, 30 minutes ago, to 18
	// pages in 30 minutes each against a usual of 180: a quiet network.
	t1 := time.Now().Truncate(fakeStep)
	pBack := false
	mk := func(id string, back *bool) *fakeRadio {
		return &fakeRadio{id: id, plan: func(at time.Time) (float64, bool) {
			mu.Lock()
			defer mu.Unlock()
			if at.Before(t1.Add(-30*time.Minute)) || (back != nil && *back) {
				return usual, true
			}
			return 0.6, true
		}}
	}
	pr, qr := mk(p, &pBack), mk(q, nil)
	seed(t, prom, t1, pr, qr)
	f.add(pr, qr)
	t.Logf("A242: %s and %s, both down to 18 pages in 30 minutes since %s", p, q, t1.Add(-30*time.Minute).Format("15:04:05"))
	time.Sleep(wait + 90*time.Second)
	got := s.values(t, receiversGivingAudio, "instance")
	quiet := true
	for _, id := range []string{p, q} {
		if at, ok := hook.find(t1, "Radio not decoding", "firing", id); ok {
			quiet = false
			t.Errorf("\"Radio not decoding\" fired for %s %v after both receivers fell quiet together: the network is quiet", id, at.Sub(t1).Round(time.Second))
		}
		if st, _ := s.ruleState(t, "Radio not decoding", id); st == "Pending" || st == "Alerting" {
			quiet = false
			t.Errorf("\"Radio not decoding\" is %s for %s, with both receivers quiet together", st, id)
		}
	}
	if quiet {
		t.Logf("A242: %v after both fell quiet, nothing for either: last 30 minutes %s %.0f, %s %.0f (usual 180, a quarter 45)",
			time.Since(t1).Round(time.Second), p, got[p], q, got[q])
	}

	// 3. P decodes as usual again (its half hour's worth comes back); Q
	// doesn't: Q is now under a third of P.
	t2 := time.Now()
	mu.Lock()
	pBack = true
	mu.Unlock()
	pr.add(162)
	qAt, qFired := time.Time{}, false
	if !waitFor(wait+3*time.Minute, func() bool { qAt, qFired = hook.find(t2, "Radio not decoding", "firing", q); return qFired }) {
		t.Errorf("no \"Radio not decoding\" for %s within %v of %s decoding as usual again while it stayed down", q, wait+3*time.Minute, p)
	} else if since := qAt.Sub(t2); since < wait {
		t.Errorf("\"Radio not decoding\" fired for %s %v after %s came back: before the rule's %v", q, since.Round(time.Second), p, wait)
	} else {
		_, summary := s.ruleState(t, "Radio not decoding", q)
		t.Logf("A242: %s fired %v after %s came back: %q", q, since.Round(time.Second), p, summary)
		if !strings.Contains(summary, "the busiest other receiver decoded") {
			t.Errorf("the summary for %s doesn't say what the other receiver decoded: %q", q, summary)
		}
	}
	if at, ok := hook.find(start, "Radio not decoding", "firing", p); ok {
		t.Errorf("\"Radio not decoding\" fired for %s at %s, which was decoding as the network did", p, at.Format("15:04:05"))
	}

	// Q comes back too: it clears, so nothing is left firing.
	back := time.Now()
	qr.add(150)
	if !waitFor(3*time.Minute, func() bool { _, ok := hook.find(back, "Radio not decoding", "resolved", q); return ok }) {
		t.Errorf("\"Radio not decoding\" for %s didn't resolve within 3 minutes of its decoding coming back", q)
	}
	for _, n := range hook.alerts(start, "firing") {
		if n.name == "Radio not decoding" && n.client != alone && n.client != q {
			t.Errorf("\"Radio not decoding\" fired for %s", n.client)
		}
	}
}

// A243. The rule against a made-up week like the one that made the owner
// ignore it (2027-01-01): two receivers on one network, 8.5 days of
// made-up history written into Prometheus a minute at a time, busy by day
// and quiet at night, and in its last 6 days 4 spells when the network
// itself went quiet (both receivers), 10 short dips on one receiver (25 to
// 40 minutes hearing nothing) and 5 real faults (one receiver hearing
// under a tenth of the pages for 90 to 150 minutes). The rule's own
// queries, from rules.yaml, run over those 6 days at 1-minute steps, and
// its thresholds, recovery line and wait are played over them, for the
// rule before 2027-01-01 (the usual alone, 5 minutes) and now: before, it
// fires for the quiet spells and the dips too; now, for the 5 faults only.
func TestA243TheRuleAgainstAMadeUpWeek(t *testing.T) {
	newGrafanaOnly(t)
	prom := os.Getenv("PA_MON_PROMETHEUS_URL")
	if prom == "" {
		t.Fatal("PA_MON_PROMETHEUS_URL is needed: run scripts/monitoring-checks.sh")
	}
	rule := shippedDecodingRule(t)
	run := time.Now().Format("150405")
	ids := []string{"rep-a-" + run, "rep-b-" + run}

	// The week. Minute 0 is s0, the start of a made-up day (not a wall-clock
	// midnight); days are busy from their minute 420 to 1320 ("07:00 to
	// 22:00") (1.8 pages a minute on the network, 54 in half an hour) and
	// quiet at night (0.5, under the rule's floor). It ends 90 minutes ago,
	// so it's out of the way of the live checks' receivers.
	end := time.Now().Add(-90 * time.Minute).Truncate(time.Minute)
	s0 := end.Add(-(8*24*60 + 630) * time.Minute)
	evalFrom := s0.Add((2*24*60 + 720) * time.Minute)
	type event struct {
		kind        string // quiet (both), dip, fault
		rx          int    // the receiver, for a dip or fault
		day, at, mi int    // day (0 is evalFrom's), minute of day, minutes long
	}
	events := []event{
		{"quiet", -1, 0, 800, 60}, {"quiet", -1, 1, 600, 70}, {"quiet", -1, 3, 1000, 55}, {"quiet", -1, 5, 700, 65},
		{"dip", 0, 1, 900, 30}, {"dip", 1, 1, 1150, 35}, {"dip", 0, 2, 500, 28}, {"dip", 1, 2, 800, 32}, {"dip", 0, 2, 1100, 38},
		{"dip", 1, 3, 600, 30}, {"dip", 0, 3, 1200, 33}, {"dip", 1, 4, 520, 36}, {"dip", 0, 4, 1000, 30}, {"dip", 1, 5, 1000, 40},
		{"fault", 1, 0, 950, 120}, {"fault", 0, 1, 1200, 90}, {"fault", 0, 3, 800, 150}, {"fault", 1, 5, 450, 100}, {"fault", 0, 6, 480, 100},
	}
	from := func(e event) time.Time { return s0.Add(time.Duration((2+e.day)*24*60+e.at) * time.Minute) }
	in := func(e event, at time.Time) bool {
		return !at.Before(from(e)) && at.Before(from(e).Add(time.Duration(e.mi)*time.Minute))
	}

	rng := rand.New(rand.NewPCG(2027, 1))
	poisson := func(l float64) int {
		n, p, lim := 0, 1.0, math.Exp(-l)
		for {
			p *= rng.Float64()
			if p <= lim {
				return n
			}
			n++
		}
	}
	series := []map[string][][2]float64{{}, {}}
	decoded, audio := [2]float64{}, [2]float64{}
	for at := s0; !at.After(end); at = at.Add(time.Minute) {
		mod := int(at.Sub(s0).Minutes()) % (24 * 60)
		rate := 0.5
		if mod >= 420 && mod < 1320 {
			rate = 1.8
		}
		hear := [2]float64{0.95, 0.95}
		for _, e := range events {
			if !in(e, at) {
				continue
			}
			switch e.kind {
			case "quiet":
				rate *= 0.1
			case "dip":
				hear[e.rx] = 0
			case "fault":
				hear[e.rx] = 0.08
			}
		}
		n := poisson(rate)
		for rx := range 2 {
			for range n {
				if rng.Float64() < hear[rx] {
					decoded[rx]++
				}
			}
			audio[rx] += 44100 * 60
			ms := float64(at.UnixMilli())
			series[rx]["pagerarchive_client_pages_decoded_total"] = append(series[rx]["pagerarchive_client_pages_decoded_total"], [2]float64{ms, decoded[rx]})
			series[rx]["pagerarchive_client_radio_audio_bytes_total"] = append(series[rx]["pagerarchive_client_radio_audio_bytes_total"], [2]float64{ms, audio[rx]})
		}
	}
	for rx, id := range ids {
		if err := remoteWrite(prom, id, series[rx]); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("A243: wrote %s to %s, a minute at a time, for %s and %s", s0.Format("01-02 15:04"), end.Format("01-02 15:04"), ids[0], ids[1])

	// The rule's queries, on these two receivers only.
	only := `{instance=~"rep-[ab]-` + run + `"}[`
	scope := func(q string) string {
		q = strings.ReplaceAll(q, "pagerarchive_client_pages_decoded_total[", "pagerarchive_client_pages_decoded_total"+only)
		return strings.ReplaceAll(q, "pagerarchive_client_radio_audio_bytes_total[", "pagerarchive_client_radio_audio_bytes_total"+only)
	}
	vals := map[string]map[string]map[int64]float64{}
	for _, ref := range []string{"decoded", "usual", "peer"} {
		vals[ref] = queryRange(t, prom, scope(rule.query(t, ref)), evalFrom, end, time.Minute)
	}

	type firing struct {
		client string
		at     time.Time
	}
	// play is the rule's state each minute: under the line for wait, it
	// fires; it clears over the recovery line, or with no numbers.
	play := func(wait time.Duration, value func(c string, ts int64) (float64, bool), fire, clear float64) []firing {
		var out []firing
		for _, c := range ids {
			var since time.Time
			firingNow := false
			for at := evalFrom; !at.After(end); at = at.Add(time.Minute) {
				v, ok := value(c, at.Unix())
				switch {
				case !ok:
					since, firingNow = time.Time{}, false
				case firingNow:
					if v > clear {
						since, firingNow = time.Time{}, false
					}
				case v < fire:
					if since.IsZero() {
						since = at
					}
					if at.Sub(since) >= wait {
						firingNow = true
						out = append(out, firing{c, at})
					}
				default:
					since = time.Time{}
				}
			}
		}
		return out
	}
	get := func(ref, c string, ts int64) (float64, bool) {
		v, ok := vals[ref][c][ts]
		return v, ok && !math.IsNaN(v)
	}
	before := play(5*time.Minute, func(c string, ts int64) (float64, bool) {
		d, ok1 := get("decoded", c, ts)
		u, ok2 := get("usual", c, ts)
		return d / u, ok1 && ok2
	}, 0.25, 0.5)
	wait, err := time.ParseDuration(rule.For)
	if err != nil {
		t.Fatal(err)
	}
	now := play(wait, func(c string, ts int64) (float64, bool) {
		d, ok1 := get("decoded", c, ts)
		u, ok2 := get("usual", c, ts)
		p, ok3 := get("peer", c, ts)
		return max(d/u*4, p*3), ok1 && ok2 && ok3
	}, 1, 2)

	// What each firing was: the event it fell in or within 30 minutes after.
	kind := func(f firing) string {
		for _, e := range events {
			if (e.rx == -1 || ids[e.rx] == f.client) && !f.at.Before(from(e)) && f.at.Before(from(e).Add(time.Duration(e.mi+30)*time.Minute)) {
				return e.kind
			}
		}
		return "nothing"
	}
	count := func(fs []firing) map[string]int {
		m := map[string]int{}
		for _, f := range fs {
			m[kind(f)]++
		}
		return m
	}
	b, n := count(before), count(now)
	t.Logf("A243: over the 6 days (%s to %s), before 2027-01-01 (the usual alone, 5 minutes): %d firings (quiet network %d, short dips %d, faults %d, nothing %d)",
		evalFrom.Format("01-02 15:04"), end.Format("01-02 15:04"), len(before), b["quiet"], b["dip"], b["fault"], b["nothing"])
	t.Logf("A243: now (and a third of the busiest receiver, %v): %d firings (quiet network %d, short dips %d, faults %d, nothing %d)",
		wait, len(now), n["quiet"], n["dip"], n["fault"], n["nothing"])
	if n["fault"] != 5 || len(now) != 5 {
		t.Errorf("now: %d firings, %d of them faults: want the 5 faults only", len(now), n["fault"])
	}
	if b["quiet"] == 0 || b["dip"] == 0 {
		t.Errorf("before: no firing for the quiet spells (%d) or the dips (%d): the made-up week isn't shaped like the one it stands for", b["quiet"], b["dip"])
	}
}

// queryRange runs a range query and returns each series' values by its
// client label and the second of each step.
func queryRange(t *testing.T, prom, q string, from, to time.Time, step time.Duration) map[string]map[int64]float64 {
	t.Helper()
	v := url.Values{"query": {q}, "start": {strconv.FormatInt(from.Unix(), 10)}, "end": {strconv.FormatInt(to.Unix(), 10)}, "step": {strconv.Itoa(int(step.Seconds()))}, "timeout": {"5m"}}
	c := http.Client{Timeout: 6 * time.Minute}
	resp, err := c.Get(prom + "/api/v1/query_range?" + v.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("query_range: %d %s", resp.StatusCode, body)
	}
	var out struct {
		Data struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Values [][2]any          `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	m := map[string]map[int64]float64{}
	for _, r := range out.Data.Result {
		c := r.Metric["client"]
		m[c] = map[int64]float64{}
		for _, p := range r.Values {
			ts, _ := p[0].(float64)
			s, _ := p[1].(string)
			f, err := strconv.ParseFloat(s, 64)
			if err != nil {
				t.Fatal(fmt.Errorf("query_range: %q: %w", s, err))
			}
			m[c][int64(ts)] = f
		}
	}
	return m
}

// newGrafanaOnly is newStack for the checks that need only the stack's
// Grafana and Prometheus, not PagerArchive's database.
func newGrafanaOnly(t *testing.T) *stack {
	t.Helper()
	s := &stack{grafana: os.Getenv("PA_MON_GRAFANA_URL"), grafanaPassword: os.Getenv("PA_MON_GRAFANA_PASSWORD")}
	if s.grafana == "" {
		if os.Getenv("PA_MON_REQUIRE") == "1" {
			t.Fatal("PA_MON_GRAFANA_URL is not set")
		}
		t.Skip("PA_MON_GRAFANA_URL is not set: run scripts/monitoring-checks.sh")
	}
	return s
}
