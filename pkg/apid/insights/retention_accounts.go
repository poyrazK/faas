package insights

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type RetentionAccountsRequest struct {
	Retention         api.InsightRetentionRequest `json:"retention"`
	AsOf              *time.Time                  `json:"as_of,omitempty"`
	Period            int                         `json:"period"`
	CohortStart       *time.Time                  `json:"cohort_start,omitempty"`
	Breakdown         *string                     `json:"breakdown,omitempty"`
	Outcome           string                      `json:"outcome"`
	After             string                      `json:"after,omitempty"`
	CohortRefreshedAt *time.Time                  `json:"cohort_refreshed_at,omitempty"`
}

type RetentionAccount struct {
	CustomerID  string     `json:"customer_id"`
	Name        string     `json:"name,omitempty"`
	ExternalRef string     `json:"external_ref,omitempty"`
	FirstAt     time.Time  `json:"first_at"`
	PeriodFrom  time.Time  `json:"period_from"`
	PeriodUntil time.Time  `json:"period_until"`
	ReturnAt    *time.Time `json:"return_at,omitempty"`
}

type RetentionAccountsPage struct {
	From       time.Time          `json:"from"`
	Until      time.Time          `json:"until"`
	Eligible   int                `json:"eligible"`
	Returned   int                `json:"returned"`
	Accounts   []RetentionAccount `json:"accounts"`
	NextCursor string             `json:"next_cursor,omitempty"`
	Truncated  bool               `json:"truncated"`
}

// RetentionAccounts lists the eligible accounts behind one report cell, in
// account ID order. The optional cohort or breakdown identifies the row;
// omitting both selects the overall row.
func RetentionAccounts(ctx context.Context, store Store, environmentID string, req RetentionAccountsRequest, r Range, now time.Time) (RetentionAccountsPage, error) {
	if req.AsOf != nil {
		if req.AsOf.Before(r.Until) || req.AsOf.After(now) {
			return RetentionAccountsPage{}, invalid("as_of must be between the report range end and now")
		}
		now = *req.AsOf
	}
	return RetentionAccountsForQuery(ctx, store, req, RetentionQuery{
		EnvironmentID: environmentID, Request: req.Retention, Range: r, Now: now,
	})
}

// RetentionAccountsForQuery uses the same attribution and observation cutoff as the report.
func RetentionAccountsForQuery(ctx context.Context, store Store, req RetentionAccountsRequest, query RetentionQuery) (RetentionAccountsPage, error) {
	if query.Request.ComparisonCohort != "" || (req.CohortRefreshedAt != nil && query.Request.Cohort == "") {
		return RetentionAccountsPage{}, invalid("select one live cohort for account drill-down")
	}
	query.cohortRefreshedAt = req.CohortRefreshedAt
	if query.Request.Unit != "" && query.Request.Unit != "customer" {
		return RetentionAccountsPage{}, invalid("account drill-down requires customer units")
	}
	periods := query.Request.Periods
	if periods == 0 {
		periods = DefaultRetentionPeriods
	}
	if req.Period < 1 || req.Period > min(periods, api.AnalyticsRetentionMaxPeriods) {
		return RetentionAccountsPage{}, invalid("period must exist in the retention report")
	}
	if req.Outcome != "returned" && req.Outcome != "missed" {
		return RetentionAccountsPage{}, invalid("outcome is returned or missed")
	}
	if req.CohortStart != nil && req.Breakdown != nil {
		return RetentionAccountsPage{}, invalid("select either a cohort or a breakdown")
	}
	if req.CohortStart != nil && !periodStart(*req.CohortStart, query.Request.Period == "week").Equal(*req.CohortStart) {
		return RetentionAccountsPage{}, invalid("cohort_start must be a UTC cohort boundary")
	}
	if req.Breakdown != nil && query.Request.By == "" {
		return RetentionAccountsPage{}, invalid("a breakdown row requires report grouping")
	}
	after, err := accountCursor(req.After)
	if err != nil {
		return RetentionAccountsPage{}, err
	}

	run, err := prepareRetention(ctx, store, query)
	if err != nil {
		return RetentionAccountsPage{}, err
	}
	eligible := make([]state.AnalyticsCohortUnit, 0, len(run.units))
	steps := make([]state.AnalyticsStep, 0, len(run.units))
	for _, u := range run.units {
		if (req.CohortStart != nil && !u.Cohort.Equal(*req.CohortStart)) ||
			(req.Breakdown != nil && u.Breakdown != *req.Breakdown) ||
			!run.periodEnded(u.Cohort, req.Period, query.Now) {
			continue
		}
		eligible = append(eligible, u)
		steps = append(steps, run.returnStep(u, req.Period))
	}
	returns, err := store.AnalyticsNextSteps(ctx, run.returnMatch, run.report.Unit, steps)
	if err != nil {
		return RetentionAccountsPage{}, err
	}
	if err := run.checkCohorts(ctx, store); err != nil {
		return RetentionAccountsPage{}, err
	}
	out := RetentionAccountsPage{
		From: query.Range.From, Until: query.Range.Until, Truncated: run.report.Truncated,
		Eligible: len(eligible), Returned: len(returns), Accounts: make([]RetentionAccount, 0, analyticsAccountsPageSize),
	}
	for _, u := range eligible {
		at, returned := returns[u.Unit.Key()]
		if returned != (req.Outcome == "returned") || u.Unit.CustomerID <= after {
			continue
		}
		if len(out.Accounts) == analyticsAccountsPageSize {
			out.NextCursor = out.Accounts[len(out.Accounts)-1].CustomerID
			break
		}
		from, until := run.periodWindow(u.Cohort, req.Period)
		row := RetentionAccount{CustomerID: u.Unit.CustomerID, FirstAt: u.FirstAt, PeriodFrom: from, PeriodUntil: until}
		if returned {
			row.ReturnAt = &at
		}
		out.Accounts = append(out.Accounts, row)
	}
	return out, nil
}

func (run retentionRun) returnStep(u state.AnalyticsCohortUnit, checkpoint int) state.AnalyticsStep {
	from, until := run.periodWindow(u.Cohort, checkpoint)
	// The return period is [from, until). AnalyticsNextSteps takes
	// (after, deadline], so shift both boundaries by one tick.
	return state.AnalyticsStep{Unit: u.Unit, After: from.Add(-time.Nanosecond), Deadline: until.Add(-time.Nanosecond)}
}
