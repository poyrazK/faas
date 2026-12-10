package edgerules

// ADR-20261202210153 amendment 3: an app's WAF emergency rule list carries
// each rule's matches on the app's requests. Gateways count every match in
// gateway_waf_emergency_matches_total{app,rule,action}; edge_rule_hit_counts
// cannot hold them, since its key has no app and one emergency rule spans
// every app. The sampled events behind the counts are the app's WAF review
// (`gregale edge rule waf review --rule GM-NNNN`).

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
)

// wafEmergencyMatchesBudget bounds the metrics read, so a slow metrics store
// costs the list its counts, not the list.
const wafEmergencyMatchesBudget = 3 * time.Second

// addWAFEmergencyMatches fills view's per-rule counts over window (a key
// of edgeRuleStatsWindows) ending at now.
func (s *Service) addWAFEmergencyMatches(ctx context.Context, view *api.EdgeWAFEmergencyAppResponse, window string, now time.Time) {
	view.Window = window
	client := s.Host.PromQL()
	if client == nil {
		view.Matches = api.EdgeWAFEmergencyMatchesNotConfigured
		return
	}
	ctx, cancel := context.WithTimeout(ctx, wafEmergencyMatchesBudget)
	defer cancel()
	// view.AppID comes from the app loader, never from the request.
	// CounterIncrease: an app's first match of a rule starts a new series.
	series := fmt.Sprintf(`gateway_waf_emergency_matches_total{app=%q}`, view.AppID)
	query := fmt.Sprintf(`sum by (rule, action) (%s)`, promql.CounterIncrease(series, window))
	samples, err := client.QueryVectorStrictAt(ctx, query, now)
	if err != nil {
		s.Host.Logger().Warn("edge waf emergency: read matches", "app_id", view.AppID, "err", err)
		view.Matches = api.EdgeWAFEmergencyMatchesUnavailable
		return
	}
	view.Matches = api.EdgeWAFEmergencyMatchesObserved
	applyWAFEmergencyMatches(view.Rules, samples)
}

// applyWAFEmergencyMatches adds samples' counts to the rules they name;
// samples for rules no longer listed are dropped.
func applyWAFEmergencyMatches(rules []api.EdgeWAFEmergencyAppRule, samples []promql.VectorSample) {
	at := make(map[string]int, len(rules))
	for i, r := range rules {
		at[r.ID] = i
	}
	for _, sm := range samples {
		i, ok := at[sm.Labels["rule"]]
		if !ok || math.IsNaN(sm.Value) || sm.Value <= 0 {
			continue
		}
		n := int64(math.Round(sm.Value))
		switch sm.Labels["action"] {
		case "observed":
			rules[i].Observed += n
		case "blocked":
			rules[i].Blocked += n
		}
	}
}
