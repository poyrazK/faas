package insights

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

func validFunnelCohorts(req api.InsightFunnelRequest) error {
	if req.ComparisonCohort != "" {
		if err := validLiveCohortPair(req.Cohort, req.ComparisonCohort); err != nil {
			return err
		}
	}
	if req.Cohort != "" {
		if !flags.ValidKey(req.Cohort) {
			return invalid("choose a valid cohort key")
		}
		if req.By != "" || (req.Unit != "" && req.Unit != state.AnalyticsUnitCustomer) {
			return invalid("cohort funnels use account units without a breakdown")
		}
	}
	return nil
}

type funnelEntrants struct {
	entries             []state.AnalyticsEntry
	primary, comparison *state.AnalyticsCohort
	primaryIDs          map[string]bool
	comparisonIDs       map[string]bool
	truncated           bool
	comparisonTruncated bool
}

func loadFunnelEntrants(ctx context.Context, store Store, q FunnelQuery, match state.AnalyticsMatch, unit string) (funnelEntrants, error) {
	const maxRows = api.AnalyticsQueryMaxUnits + 1
	if q.Request.Cohort == "" {
		entries, err := store.AnalyticsEntries(ctx, match, unit, maxRows)
		return funnelEntrants{entries: entries[:min(len(entries), api.AnalyticsQueryMaxUnits)], truncated: len(entries) > api.AnalyticsQueryMaxUnits}, err
	}
	primary, err := liveAnalyticsCohort(ctx, store, q.EnvironmentID, q.Request.Cohort)
	if q.cohortRefreshedAt != nil && (errors.Is(err, ErrInvalid) || err == nil && !primary.RefreshedAt.Equal(*q.cohortRefreshedAt)) {
		return funnelEntrants{}, ErrTrendCohortChanged
	}
	if err != nil {
		return funnelEntrants{}, err
	}
	comparison, err := liveAnalyticsCohort(ctx, store, q.EnvironmentID, q.Request.ComparisonCohort)
	if err != nil {
		return funnelEntrants{}, err
	}
	cohortStore, ok := store.(state.AnalyticsLiveCohortEntryStore)
	if !ok {
		return funnelEntrants{}, errors.New("analytics cohort entries unavailable")
	}
	ids := []string{primary.ID}
	if comparison != nil {
		ids = append(ids, comparison.ID)
	}
	grouped, err := cohortStore.AnalyticsEntriesFromLiveCohorts(ctx, match, ids, maxRows)
	if err != nil {
		return funnelEntrants{}, err
	}
	first := grouped[primary.ID]
	result := funnelEntrants{
		primary: primary, comparison: comparison, truncated: primary.Truncated || len(first) > api.AnalyticsQueryMaxUnits,
		entries: first[:min(len(first), api.AnalyticsQueryMaxUnits)],
	}
	if comparison == nil {
		return result, nil
	}
	second := grouped[comparison.ID]
	result.comparisonTruncated = comparison.Truncated || len(second) > api.AnalyticsQueryMaxUnits
	result.primaryIDs = make(map[string]bool, len(result.entries))
	result.comparisonIDs = make(map[string]bool, len(second))
	for _, entry := range result.entries {
		result.primaryIDs[entry.Unit.CustomerID] = true
	}
	// Advance accounts common to both cohorts once, from the same entry event.
	for _, entry := range second[:min(len(second), api.AnalyticsQueryMaxUnits)] {
		result.comparisonIDs[entry.Unit.CustomerID] = true
		if !result.primaryIDs[entry.Unit.CustomerID] {
			result.entries = append(result.entries, entry)
		}
	}
	return result, nil
}
