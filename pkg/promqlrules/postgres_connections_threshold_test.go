// What this pins: FaasPostgresConnectionsHigh warns above the fleet's planned
// steady state, not at it.
//
// postgres_capacity sizes PostgreSQL's ordinary-client ceiling at 4/3 of the
// steady pool budget, so a fleet whose pools are all full sits at 75% by
// design. The warning used to start at that same 75% and fired whenever the
// pools filled under ordinary load (production-us, 2026-12-09: 137 of 185
// slots, every session idle, 494 minutes over the line in a week). The
// operator health report copies both thresholds from pkg/api/limits.go, so
// they must keep matching the rules.

package promqlrules_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"gopkg.in/yaml.v3"
)

const postgresConnectionRatio = "max(faas_postgres_client_connections) / clamp_min(max(faas_postgres_ordinary_connection_capacity), 1) > "

func TestPostgresConnectionWarningSitsAbovePlannedSteadyState(t *testing.T) {
	root := filepath.Join("..", "..")
	plan, err := os.ReadFile(filepath.Join(root, "deploy/ansible/roles/postgres_capacity/tasks/plan.yml"))
	if err != nil {
		t.Fatalf("read capacity plan: %v", err)
	}
	// ceil(steady * 4 / 3): full pools are 3/4 of the ordinary ceiling.
	if !strings.Contains(string(plan), "(postgres_capacity_steady_pool_budget | int) * 4) + 2) // 3)") {
		t.Fatal("postgres_capacity no longer sizes the ceiling at 4/3 of the steady budget; re-derive the warning threshold from the new design point")
	}
	const steadyShare = 0.75

	warn := connectionThreshold(t, root, "FaasPostgresConnectionsHigh")
	critical := connectionThreshold(t, root, "FaasPostgresConnectionsCritical")
	if warn <= steadyShare {
		t.Errorf("FaasPostgresConnectionsHigh warns at %.2f, at or below the planned steady state %.2f: it fires whenever pools fill", warn, steadyShare)
	}
	if critical <= warn {
		t.Errorf("FaasPostgresConnectionsCritical (%.2f) must page above the warning (%.2f)", critical, warn)
	}
	if got := float64(api.ObsCPConnectionsWarnPercent) / 100; got != warn {
		t.Errorf("ObsCPConnectionsWarnPercent = %d, rule warns at %.2f", api.ObsCPConnectionsWarnPercent, warn)
	}
	if got := float64(api.ObsCPConnectionsCriticalPercent) / 100; got != critical {
		t.Errorf("ObsCPConnectionsCriticalPercent = %d, rule pages at %.2f", api.ObsCPConnectionsCriticalPercent, critical)
	}
}

func connectionThreshold(t *testing.T, root, alert string) float64 {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "deploy/ansible/roles/prometheus/files/faas.rules.yml"))
	if err != nil {
		t.Fatalf("read rules: %v", err)
	}
	var doc struct {
		Groups []struct {
			Rules []struct {
				Alert string `yaml:"alert"`
				Expr  string `yaml:"expr"`
			} `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse rules: %v", err)
	}
	for _, g := range doc.Groups {
		for _, r := range g.Rules {
			if r.Alert != alert {
				continue
			}
			expr := strings.TrimSpace(r.Expr)
			value, ok := strings.CutPrefix(expr, postgresConnectionRatio)
			if !ok {
				t.Fatalf("%s expr %q is not the ordinary-connection ratio", alert, expr)
			}
			threshold, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil {
				t.Fatalf("%s threshold %q: %v", alert, value, err)
			}
			return threshold
		}
	}
	t.Fatalf("%s not found in faas.rules.yml", alert)
	return 0
}
