package edgerules

import (
	"math"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
)

// adr: 20261202210153 amendment 3 — counts land on the rules they name by
// action, rounded; unknown rules, unknown actions, NaN and non-positive
// values are dropped.
func TestApplyWAFEmergencyMatches(t *testing.T) {
	sample := func(rule, action string, v float64) promql.VectorSample {
		return promql.VectorSample{Labels: map[string]string{"rule": rule, "action": action}, Value: v}
	}
	for _, tc := range []struct {
		name              string
		samples           []promql.VectorSample
		observed, blocked int64
	}{
		{"none", nil, 0, 0},
		{"both", []promql.VectorSample{sample("GM-0001", "observed", 2.4), sample("GM-0001", "blocked", 9.5)}, 2, 10},
		{"other rule", []promql.VectorSample{sample("GM-0002", "blocked", 5)}, 0, 0},
		{"bad values", []promql.VectorSample{sample("GM-0001", "blocked", math.NaN()), sample("GM-0001", "observed", -1), sample("GM-0001", "skipped", 4)}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := []api.EdgeWAFEmergencyAppRule{{ID: "GM-0001"}}
			applyWAFEmergencyMatches(rules, tc.samples)
			if rules[0].Observed != tc.observed || rules[0].Blocked != tc.blocked {
				t.Fatalf("got %d/%d, want %d/%d", rules[0].Observed, rules[0].Blocked, tc.observed, tc.blocked)
			}
		})
	}
}

// adr: 20261202210153 amendment 3 — the WAF review's rule filter takes an
// emergency rule's GM id, any case, as its event rule id; other non-UUIDs
// are still refused.
func TestWAFReviewQueryEmergencyRule(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		rule, want string
		ok         bool
	}{
		{"GM-0001", api.EdgeWAFEmergencyRuleUUID("GM-0001"), true},
		{"gm-0042", api.EdgeWAFEmergencyRuleUUID("GM-0042"), true},
		{"", "", true},
		{"GM-1", "", false},
		{"rule-1", "", false},
	} {
		q, prob := wafReviewQuery(api.PlanPro, "app-1", tc.rule, "24h", now)
		if (prob == nil) != tc.ok || tc.ok && q.RuleID != tc.want {
			t.Errorf("%q: rule %q, problem %v", tc.rule, q.RuleID, prob)
		}
	}
}
