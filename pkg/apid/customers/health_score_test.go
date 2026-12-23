package customers_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
)

func TestScoreHealth(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	in2d := now.Add(48 * time.Hour)
	in5d := now.Add(5 * 24 * time.Hour)
	for _, tc := range []struct {
		name                    string
		in                      customers.HealthInputs
		ownerScore, tenantScore int
		ownerBand, tenantBand   string
		ownerCodes, tenantCodes []string
	}{
		{name: "no data is unknown", in: customers.HealthInputs{},
			ownerScore: 100, tenantScore: 100, ownerBand: api.CustomerHealthUnknown, tenantBand: api.CustomerHealthUnknown},
		{name: "steady usage is healthy", in: customers.HealthInputs{RequestsLast: 1000, RequestsPrior: 1000},
			ownerScore: 100, tenantScore: 100, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy},
		{name: "growth is healthy", in: customers.HealthInputs{RequestsLast: 2000, RequestsPrior: 1000},
			ownerScore: 100, tenantScore: 100, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy},
		{name: "a new customer has no usage signal", in: customers.HealthInputs{RequestsLast: 10},
			ownerScore: 100, tenantScore: 100, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy},
		{name: "usage down 24% costs nothing", in: customers.HealthInputs{RequestsLast: 760, RequestsPrior: 1000},
			ownerScore: 100, tenantScore: 100, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy},
		{name: "usage down 25%", in: customers.HealthInputs{RequestsLast: 750, RequestsPrior: 1000},
			ownerScore: 85, tenantScore: 85, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy,
			ownerCodes: []string{"usage_down"}, tenantCodes: []string{"usage_down"}},
		{name: "usage down 50% is still healthy at 70", in: customers.HealthInputs{RequestsLast: 500, RequestsPrior: 1000},
			ownerScore: 70, tenantScore: 70, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy,
			ownerCodes: []string{"usage_down"}, tenantCodes: []string{"usage_down"}},
		{name: "usage stopped", in: customers.HealthInputs{RequestsPrior: 1000},
			ownerScore: 60, tenantScore: 60, ownerBand: api.CustomerHealthAtRisk, tenantBand: api.CustomerHealthAtRisk,
			ownerCodes: []string{"usage_down"}, tenantCodes: []string{"usage_down"}},
		{name: "issues cap at 15", in: customers.HealthInputs{RequestsLast: 100, RequestsPrior: 100, OpenIssues: 7},
			ownerScore: 85, tenantScore: 85, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy,
			ownerCodes: []string{"open_issues"}, tenantCodes: []string{"open_issues"}},
		{name: "negative margin is the owner's only", in: customers.HealthInputs{RequestsLast: 100, RequestsPrior: 100, NegativeMargin: true, WorseApps: 1},
			ownerScore: 65, tenantScore: 80, ownerBand: api.CustomerHealthAtRisk, tenantBand: api.CustomerHealthHealthy,
			ownerCodes: []string{"errors_worse", "negative_margin"}, tenantCodes: []string{"errors_worse"}},
		{name: "everything at once is critical and floors at zero",
			in:         customers.HealthInputs{RequestsPrior: 1000, WorseApps: 2, OpenIssues: 3, LimitRefusals: 4, NegativeMargin: true, OverdueStatements: 1, TrialEndsAt: &in2d},
			ownerScore: 0, tenantScore: 0, ownerBand: api.CustomerHealthCritical, tenantBand: api.CustomerHealthCritical,
			ownerCodes:  []string{"usage_down", "invoice_overdue", "errors_worse", "open_issues", "negative_margin"},
			tenantCodes: []string{"usage_down", "invoice_overdue", "errors_worse", "open_issues", "limits_hit"}},
		{name: "overdue alone counts without requests", in: customers.HealthInputs{OverdueStatements: 2},
			ownerScore: 75, tenantScore: 75, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy,
			ownerCodes: []string{"invoice_overdue"}, tenantCodes: []string{"invoice_overdue"}},
		{name: "trial ending in 2 days", in: customers.HealthInputs{RequestsLast: 5, RequestsPrior: 5, TrialEndsAt: &in2d},
			ownerScore: 90, tenantScore: 90, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy,
			ownerCodes: []string{"trial_ending"}, tenantCodes: []string{"trial_ending"}},
		{name: "trial with a plan after it", in: customers.HealthInputs{RequestsLast: 5, RequestsPrior: 5, TrialEndsAt: &in2d, PlanAfterTrial: true},
			ownerScore: 100, tenantScore: 100, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy},
		{name: "trial ending in 5 days costs nothing yet", in: customers.HealthInputs{RequestsLast: 5, RequestsPrior: 5, TrialEndsAt: &in5d},
			ownerScore: 100, tenantScore: 100, ownerBand: api.CustomerHealthHealthy, tenantBand: api.CustomerHealthHealthy},
		{name: "suspended is critical", in: customers.HealthInputs{RequestsLast: 1000, RequestsPrior: 1000, Suspended: true},
			ownerScore: 0, tenantScore: 0, ownerBand: api.CustomerHealthCritical, tenantBand: api.CustomerHealthCritical,
			ownerCodes: []string{"suspended"}, tenantCodes: []string{"suspended"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			owner, tenant := customers.ScoreHealth(tc.in, now)
			check := func(view string, h api.CustomerHealth, score int, band string, codes []string) {
				t.Helper()
				if h.Score != score || h.Band != band {
					t.Errorf("%s = %d %s, want %d %s (%+v)", view, h.Score, h.Band, score, band, h.Reasons)
				}
				got := make([]string, 0, len(h.Reasons))
				for _, r := range h.Reasons {
					got = append(got, r.Code)
				}
				if len(got) != len(codes) {
					t.Fatalf("%s reasons = %v, want %v", view, got, codes)
				}
				for i := range codes {
					if got[i] != codes[i] {
						t.Errorf("%s reasons = %v, want %v", view, got, codes)
					}
				}
			}
			check("owner", owner, tc.ownerScore, tc.ownerBand, tc.ownerCodes)
			check("tenant", tenant, tc.tenantScore, tc.tenantBand, tc.tenantCodes)
			for _, r := range tenant.Reasons {
				if r.Private {
					t.Errorf("tenant view shows private reason %s", r.Code)
				}
			}
		})
	}
}

func TestCustomerHealthBand(t *testing.T) {
	for score, want := range map[int]string{100: "healthy", 70: "healthy", 69: "at_risk", 40: "at_risk", 39: "critical", 0: "critical"} {
		if got := api.CustomerHealthBand(score); got != want {
			t.Errorf("band(%d) = %s, want %s", score, got, want)
		}
	}
}
