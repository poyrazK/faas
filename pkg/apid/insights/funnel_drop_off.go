package insights

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

type FunnelDropOffStore interface {
	Store
	AnalyticsFirstCustomerEventsAfter(context.Context, string, []state.AnalyticsAccountEventAnchor, time.Time) (map[string]state.AnalyticsFollowingEvent, error)
}

type FunnelDropOffRequest struct {
	Funnel      api.InsightFunnelRequest `json:"funnel"`
	Step        int                      `json:"step"`
	AccountsFor *string                  `json:"accounts_for,omitempty"`
	After       string                   `json:"after,omitempty"`
}

type FunnelDropOffPath struct {
	Event    string `json:"event"`
	Accounts int64  `json:"accounts"`
}

type FunnelDropOffResult struct {
	From        time.Time           `json:"from"`
	Until       time.Time           `json:"until"`
	Total       int                 `json:"total"`
	OpenWindows int                 `json:"open_windows"`
	Truncated   bool                `json:"truncated"`
	Paths       []FunnelDropOffPath `json:"paths"`
	AccountPage *FunnelAccountsPage `json:"account_page,omitempty"`
	members     []string
}

// FunnelDropOff uses the report's end as the observation cutoff for both
// conversion deadlines and subsequent events. The account drill-down uses
// the same groups and retains the funnel's account ID order.
func FunnelDropOff(ctx context.Context, store FunnelDropOffStore, environmentID string, req FunnelDropOffRequest, r Range) (FunnelDropOffResult, error) {
	return funnelDropOff(ctx, store, environmentID, req, r, false)
}

// FunnelDropOffCohortMembers captures the complete account population for a
// single path using the same grouping and observation cutoff as the drawer.
func FunnelDropOffCohortMembers(ctx context.Context, store FunnelDropOffStore, environmentID string, source api.InsightDropOffCohortSource, r Range, maxMembers int) ([]string, error) {
	if source.Event == nil {
		return nil, invalid("event must identify a drop-off path")
	}
	if maxMembers <= 0 {
		return nil, invalid("the plan does not support saved account cohorts")
	}
	out, err := funnelDropOff(ctx, store, environmentID, FunnelDropOffRequest{
		Funnel: source.Funnel, Step: source.Step, AccountsFor: source.Event,
	}, r, true)
	if err != nil {
		return nil, err
	}
	switch {
	case out.Truncated:
		return nil, invalid("shorten the funnel range before saving a cohort from partial results")
	case len(out.members) == 0:
		return nil, invalid("no accounts match this drop-off path")
	case len(out.members) > maxMembers:
		return nil, invalid("the plan allows at most %d accounts per saved cohort", maxMembers)
	}
	return out.members, nil
}

func funnelDropOff(ctx context.Context, store FunnelDropOffStore, environmentID string, req FunnelDropOffRequest, r Range, capture bool) (FunnelDropOffResult, error) {
	after, err := validateFunnelDropOff(req)
	if err != nil {
		return FunnelDropOffResult{}, err
	}
	query := FunnelQuery{EnvironmentID: environmentID, Request: req.Funnel, Range: r}
	run, err := runFunnel(ctx, store, query, true)
	if err != nil {
		return FunnelDropOffResult{}, err
	}
	if capture && run.report.Truncated {
		return FunnelDropOffResult{From: run.report.From, Until: run.report.Until, Truncated: true}, nil
	}
	sample, err := readFunnelDropOff(ctx, store, query, run, req.Step, r.Until)
	if err != nil {
		return FunnelDropOffResult{}, err
	}
	weight := make(map[string]int64)
	sample.weighEvents(weight)
	return sample.result(req, topValues(weight), after, capture), nil
}

func validateFunnelDropOff(req FunnelDropOffRequest) (string, error) {
	if req.Funnel.Unit != "" && req.Funnel.Unit != "customer" {
		return "", invalid("drop-off paths require customer units")
	}
	if req.Funnel.ComparisonCohort != "" {
		return "", invalid("select one cohort for drop-off paths")
	}
	if req.Step < 1 || req.Step >= len(req.Funnel.Steps) {
		return "", invalid("step must have a following funnel step")
	}
	if req.AccountsFor == nil && req.After != "" {
		return "", invalid("after requires accounts_for")
	}
	if req.AccountsFor != nil && *req.AccountsFor != "" && *req.AccountsFor != api.InsightsOther && !flags.ValidEventName(*req.AccountsFor) {
		return "", invalid("accounts_for must be a drop-off path")
	}
	return accountCursor(req.After)
}

type funnelDropOffSample struct {
	run             funnelRun
	observedThrough time.Time
	dropped         []*funnelUnit
	events          map[string]state.AnalyticsFollowingEvent
	openWindows     int
}

func readFunnelDropOff(ctx context.Context, store FunnelDropOffStore, query FunnelQuery, run funnelRun, step int, observedThrough time.Time) (funnelDropOffSample, error) {
	sample := funnelDropOffSample{run: run, observedThrough: observedThrough}
	anchors := make([]state.AnalyticsAccountEventAnchor, 0)
	for _, u := range run.traced {
		if len(u.matches) < step || u.matches[step-1].After(observedThrough) ||
			(len(u.matches) > step && !u.matches[step].After(observedThrough)) {
			continue
		}
		if u.first.Add(run.window).After(observedThrough) {
			sample.openWindows++
			continue
		}
		sample.dropped = append(sample.dropped, u)
		anchors = append(anchors, state.AnalyticsAccountEventAnchor{CustomerID: u.ref.CustomerID, After: u.matches[step-1]})
	}
	events, err := store.AnalyticsFirstCustomerEventsAfter(ctx, query.EnvironmentID, anchors, observedThrough)
	if err != nil {
		return funnelDropOffSample{}, err
	}
	if query.fullConversionWindow {
		// If the first event is past the account's own deadline, it had no
		// following event in its conversion window.
		for _, account := range sample.dropped {
			id := account.ref.CustomerID
			if event, ok := events[id]; ok && event.At.After(account.first.Add(run.window)) {
				delete(events, id)
			}
		}
	}
	sample.events = events
	return sample, nil
}

func (sample funnelDropOffSample) weighEvents(weight map[string]int64) {
	for _, event := range sample.events {
		weight[event.Name]++
	}
}

func (sample funnelDropOffSample) result(req FunnelDropOffRequest, top map[string]string, after string, capture bool) FunnelDropOffResult {
	run := sample.run
	out := FunnelDropOffResult{
		From: run.report.From, Until: run.report.Until, Truncated: run.report.Truncated,
		Total: len(sample.dropped), OpenWindows: sample.openWindows,
	}
	pathCounts := make(map[string]int64)
	if req.AccountsFor != nil && !capture {
		out.AccountPage = &FunnelAccountsPage{
			From: out.From, Until: out.Until, AsOf: sample.observedThrough,
			Truncated: out.Truncated, Accounts: make([]FunnelAccount, 0, analyticsAccountsPageSize),
		}
	}
	var groups map[string]string
	if req.Funnel.By != "" {
		groups = topValues(run.counts[0])
	}
	for _, u := range sample.dropped {
		event := sample.events[u.ref.CustomerID]
		path := event.Name
		if top != nil {
			path = top[event.Name]
		}
		pathCounts[path]++
		if capture && path == *req.AccountsFor {
			out.members = append(out.members, u.ref.CustomerID)
		}
		if out.AccountPage == nil || path != *req.AccountsFor {
			continue
		}
		page := out.AccountPage
		page.Total++
		if u.ref.CustomerID <= after {
			continue
		}
		if len(page.Accounts) == analyticsAccountsPageSize {
			page.NextCursor = page.Accounts[len(page.Accounts)-1].CustomerID
			continue
		}
		page.Accounts = append(page.Accounts, sample.followingAccount(u, req.Funnel, groups[u.breakdown]))
	}
	out.Paths = make([]FunnelDropOffPath, 0, len(pathCounts))
	for event, count := range pathCounts {
		out.Paths = append(out.Paths, FunnelDropOffPath{Event: event, Accounts: count})
	}
	slices.SortFunc(out.Paths, func(a, b FunnelDropOffPath) int {
		if a.Accounts != b.Accounts {
			if a.Accounts > b.Accounts {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Event, b.Event)
	})
	return out
}

func (sample funnelDropOffSample) followingAccount(unit *funnelUnit, funnel api.InsightFunnelRequest, breakdown string) FunnelAccount {
	account := funnelAccount(unit, funnel, sample.run.window, breakdown)
	if event, ok := sample.events[unit.ref.CustomerID]; ok {
		account.NextEvent = &FunnelFollowingEvent{Event: event.Name, At: event.At}
	}
	return account
}
