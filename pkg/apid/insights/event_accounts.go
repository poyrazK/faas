package insights

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func EventAccountsRange(req api.InsightEventAccountsRequest, now time.Time, retentionDays int) (Range, error) {
	if req.From.IsZero() || req.Until.IsZero() || req.Until.Sub(req.From) > api.InsightEventAccountsMaxRange {
		return Range{}, invalid("select a chart period of up to seven days")
	}
	r, err := ResolveRange(&req.From, &req.Until, now, retentionDays, 0)
	if err != nil {
		return Range{}, err
	}
	if !r.From.Equal(req.From) || !r.Until.Equal(req.Until) {
		return Range{}, invalid("the selected period is outside available event history. Refresh the trend and choose a period within the retained range")
	}
	return r, nil
}

func EventAccounts(ctx context.Context, store Store, environmentID string, req api.InsightEventAccountsRequest, r Range) (api.InsightEventAccountsPage, error) {
	if err := validStep(api.InsightStepRequest{Event: req.Event, Where: req.Where}); err != nil {
		return api.InsightEventAccountsPage{}, err
	}
	after, err := accountCursor(req.After)
	if err != nil {
		return api.InsightEventAccountsPage{}, err
	}
	if req.Cohort == "" && req.CohortRefreshedAt != nil {
		return api.InsightEventAccountsPage{}, invalid("a cohort refresh time requires a cohort key")
	}
	cohort, err := liveAnalyticsCohort(ctx, store, environmentID, req.Cohort)
	if err != nil {
		return api.InsightEventAccountsPage{}, err
	}
	match := state.AnalyticsMatch{
		EnvironmentID: environmentID, Name: req.Event, From: r.From, Until: r.Until, Properties: req.Where,
	}
	if cohort != nil {
		if req.CohortRefreshedAt != nil && !cohort.RefreshedAt.Equal(*req.CohortRefreshedAt) {
			return api.InsightEventAccountsPage{}, ErrTrendCohortChanged
		}
		match.LiveCohortID = cohort.ID
	}
	accounts, ok := store.(state.AnalyticsEventAccountsStore)
	if !ok {
		return api.InsightEventAccountsPage{}, errors.New("analytics event accounts unavailable")
	}
	result, err := accounts.AnalyticsEventAccountsPage(ctx, match, after, analyticsAccountsPageSize+1)
	if err != nil {
		return api.InsightEventAccountsPage{}, err
	}

	out := api.InsightEventAccountsPage{From: r.From, Until: r.Until, Total: result.TotalAccounts, Events: result.Events,
		Accounts: make([]api.InsightEventAccount, 0, min(len(result.Accounts), analyticsAccountsPageSize))}
	for _, row := range result.Accounts[:min(len(result.Accounts), analyticsAccountsPageSize)] {
		out.Accounts = append(out.Accounts, api.InsightEventAccount{
			CustomerID: row.CustomerID, Events: row.Events, FirstAt: row.FirstAt, LastAt: row.LastAt,
		})
	}
	if len(result.Accounts) > analyticsAccountsPageSize {
		out.NextCursor = out.Accounts[len(out.Accounts)-1].CustomerID
	}
	return out, checkLiveAnalyticsCohort(ctx, store, cohort)
}
