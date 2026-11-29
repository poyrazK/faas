package edgerules

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
)

const cacheWakeImpactWindow = 24 * time.Hour

// CacheWakeRefillPauseImpact compares settled, equal windows for the saved
// hostname and rule. The pause hour is excluded from both windows.
func CacheWakeRefillPauseImpact(ctx context.Context, client *promql.Client, appID, ruleID string, plan api.CacheDeployPlan, ruleUpdated, now time.Time) *api.CacheWakeRefillImpact {
	out := &api.CacheWakeRefillImpact{State: "baseline_unavailable"}
	control := plan.WakeRefillControls[ruleID]
	version, err := time.Parse(time.RFC3339Nano, plan.Version)
	if err != nil || control.ChangedAt.IsZero() || plan.WakeRefillEnabledAt.IsZero() || !plan.RefillAfterWake || !control.Paused {
		return out
	}
	beforeEnd := control.ChangedAt.UTC().Truncate(time.Hour)
	beforeStart := beforeEnd.Add(-cacheWakeImpactWindow)
	if version.After(beforeStart) || ruleUpdated.After(beforeStart) || plan.WakeRefillEnabledAt.After(beforeStart) ||
		control.EnabledSince != nil && control.EnabledSince.After(beforeStart) {
		return out
	}
	afterStart := beforeEnd.Add(time.Hour)
	afterEnd := afterStart.Add(cacheWakeImpactWindow)
	if now.Before(afterEnd.Add(2 * time.Minute)) {
		out.State = "collecting"
		return out
	}
	out.State = "unavailable"
	app, appErr := uuid.Parse(appID)
	rule, ruleErr := uuid.Parse(ruleID)
	if client == nil || appErr != nil || ruleErr != nil {
		return out
	}
	bothUUIDs := func(id uuid.UUID) string {
		canonical := id.String()
		return canonical + "|" + strings.ReplaceAll(canonical, "-", "")
	}
	series := fmt.Sprintf(`gateway_response_cache_cutover_total{app=~%q,host=%q,rule=~%q,outcome=~"eligible|wake|wake_refill_origin"}`,
		bothUUIDs(app), plan.Host, bothUUIDs(rule))
	// Include events observed in the first scrape of a series born inside
	// the window. Existing series still use reset-aware counter increases.
	query := fmt.Sprintf(`sum by (outcome) ((max_over_time(%[1]s[24h]) unless count_over_time(%[1]s[5m] offset 24h)) or increase(%[1]s[24h]))`, series)
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	before, err := client.QueryVectorStrictAt(bounded, query, beforeEnd)
	if err != nil {
		return out
	}
	after, err := client.QueryVectorStrictAt(bounded, query, afterEnd)
	if err != nil {
		return out
	}
	out.Before = cacheWakeRefillWindow(before, beforeStart, beforeEnd)
	out.After = cacheWakeRefillWindow(after, afterStart, afterEnd)
	if out.Before == nil || out.After == nil {
		return &api.CacheWakeRefillImpact{State: "unavailable"}
	}
	if min(out.Before.EligibleGETs, out.After.EligibleGETs) < 20 {
		out.State = "low_traffic"
		return out
	}
	out.State = "ready"
	return out
}

func cacheWakeRefillWindow(samples []promql.VectorSample, from, until time.Time) *api.CacheWakeRefillWindow {
	values := make(map[string]int64, 3)
	for _, sample := range samples {
		outcome := sample.Labels["outcome"]
		if outcome != "eligible" && outcome != "wake" && outcome != "wake_refill_origin" {
			continue
		}
		if _, duplicate := values[outcome]; duplicate || math.IsNaN(sample.Value) || sample.Value < 0 || sample.Value >= math.MaxInt64 {
			return nil
		}
		values[outcome] = int64(math.Round(sample.Value))
	}
	if len(values) != 3 || values["wake"] > values["eligible"] {
		return nil
	}
	return &api.CacheWakeRefillWindow{
		From: from, Until: until, EligibleGETs: values["eligible"], Wakes: values["wake"], ExtraOriginGETs: values["wake_refill_origin"],
	}
}
