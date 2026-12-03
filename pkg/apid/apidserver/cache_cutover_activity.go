package apidserver

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) cacheCutoverActivity(ctx context.Context, p state.ResponseCachePublication, now time.Time) *api.CacheCutoverActivity {
	if p.CutoverAt.IsZero() || p.TargetDeploymentID == "" {
		return nil
	}
	if s.promqlClient == nil {
		return &api.CacheCutoverActivity{State: "unavailable"}
	}
	until := p.CutoverAt.Add(time.Minute)
	// Give scraping and ingestion time to settle before evaluating at the
	// fixed end of the first minute. Reads later still use that same window.
	if now.Before(until.Add(30 * time.Second)) {
		return &api.CacheCutoverActivity{State: "collecting"}
	}
	series := cacheCutoverMetricSelector("gateway_response_cache_cutover_total", p)
	// A new series starts at zero. Include its first scrape so an early
	// wake survives a scrape even when its counter never increments again.
	// Previously scraped series use reset-aware increases over this minute.
	query := fmt.Sprintf(`sum by (outcome) ((max_over_time(%[1]s[1m]) unless count_over_time(%[1]s[5m] offset 1m)) or increase(%[1]s[1m]))`, series)
	ctx, cancel := context.WithTimeout(ctx, 650*time.Millisecond)
	defer cancel()
	rows, err := s.promqlClient.QueryVectorStrictAt(ctx, query, until)
	if err != nil {
		return &api.CacheCutoverActivity{State: "unavailable"}
	}
	return summarizeCacheCutoverActivity(rows)
}

func cacheCutoverMetricSelector(metric string, p state.ResponseCachePublication) string {
	routes := p.Routes()
	rules := make([]string, 0, len(routes))
	for _, route := range routes {
		rules = append(rules, regexp.QuoteMeta(route.RuleID))
	}
	label := func(value string) string { return strings.ToLower(strings.ReplaceAll(value, "-", "")) }
	// Deployments and app IDs can use either UUID rendering at gateway
	// boundaries. The filters match only both spellings of these same IDs.
	uuidPattern := func(value string) string {
		compact := label(value)
		if len(compact) != 32 {
			return regexp.QuoteMeta(value)
		}
		return compact[:8] + "-?" + compact[8:12] + "-?" + compact[12:16] + "-?" + compact[16:20] + "-?" + compact[20:]
	}
	return fmt.Sprintf(`%s{app=~%q,deployment=~%q,host=%q,rule=~%q}`,
		metric, uuidPattern(p.AppID), uuidPattern(p.TargetDeploymentID), p.Host, strings.Join(rules, "|"))
}

func summarizeCacheCutoverActivity(rows []promql.VectorSample) *api.CacheCutoverActivity {
	out := &api.CacheCutoverActivity{State: "unavailable"}
	counts := make(map[string]int64, 3)
	for _, row := range rows {
		outcome := row.Labels["outcome"]
		if outcome != "eligible" && outcome != "hit" && outcome != "wake" {
			continue
		}
		if _, exists := counts[outcome]; exists || math.IsNaN(row.Value) || row.Value < 0 || row.Value >= math.MaxInt64 {
			return out
		}
		counts[outcome] = int64(math.Round(row.Value))
	}
	eligible, hit, wake := counts["eligible"], counts["hit"], counts["wake"]
	if len(counts) != 3 || eligible < 1 || hit > eligible || wake > eligible {
		return out
	}
	return &api.CacheCutoverActivity{State: "estimated", EligibleGETs: eligible, FreshHits: hit, AppWakes: wake}
}
