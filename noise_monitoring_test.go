package pagerarchive

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A168's file checks (SPEC.md R35i): the Clients dashboard shows each
// receiver's discarded pages, and "Noise burst from one receiver" alerts
// by client at more than 20 in an hour.
func TestA168NoiseDashboardAndAlert(t *testing.T) {
	b, err := os.ReadFile("deploy/monitoring/grafana/dashboards/clients.json")
	if err != nil {
		t.Fatal(err)
	}
	var dash struct {
		Panels []struct {
			Title   string `json:"title"`
			Targets []struct {
				Expr string `json:"expr"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(b, &dash); err != nil {
		t.Fatal(err)
	}
	panel := false
	for _, p := range dash.Panels {
		for _, tg := range p.Targets {
			if strings.Contains(tg.Expr, "pagerarchive_noise_discarded_total") && strings.Contains(tg.Expr, "by (client)") {
				panel = true
			}
		}
	}
	if !panel {
		t.Error("the Clients dashboard has no panel of pagerarchive_noise_discarded_total by client")
	}

	b, err = os.ReadFile("deploy/monitoring/grafana/provisioning/alerting/rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var rules struct {
		Groups []struct {
			Rules []struct {
				Title string `yaml:"title"`
				Data  []struct {
					Model struct {
						Expr       string `yaml:"expr"`
						Conditions []struct {
							Evaluator struct {
								Type   string    `yaml:"type"`
								Params []float64 `yaml:"params"`
							} `yaml:"evaluator"`
						} `yaml:"conditions"`
					} `yaml:"model"`
				} `yaml:"data"`
			} `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal(b, &rules); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range rules.Groups {
		for _, r := range g.Rules {
			if r.Title != "Noise burst from one receiver" {
				continue
			}
			found = true
			var expr string
			var gt []float64
			for _, d := range r.Data {
				if d.Model.Expr != "" {
					expr = d.Model.Expr
				}
				for _, c := range d.Model.Conditions {
					if c.Evaluator.Type == "gt" {
						gt = c.Evaluator.Params
					}
				}
			}
			if !strings.Contains(expr, "sum by (client)") || !strings.Contains(expr, "increase(pagerarchive_noise_discarded_total") || !strings.Contains(expr, "[1h]") {
				t.Errorf("its query: %q", expr)
			}
			if len(gt) != 1 || gt[0] != 20 {
				t.Errorf("its threshold: %v, want more than 20", gt)
			}
		}
	}
	if !found {
		t.Error(`no "Noise burst from one receiver" rule`)
	}
}
