package customers

import (
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Inputs is everything one report reads. Build is pure over it.
type Inputs struct {
	Tenant      state.PlatformTenant
	Consumers   []api.APIConsumerResponse
	Surfaces    []api.PlatformTenantSurfaceResponse
	Plan        *api.Customer360Plan
	PlanHistory []state.PlatformTenantPlanAssignment
	Statements  []state.PlatformTenantStatement
	Usage       []state.Customer360AppUsage
	// Users counts each app's end users; UserActivity is the selected
	// user's (UserHash) use of each app.
	Users        []state.Customer360AppUsers
	UserHash     string
	UserActivity []state.Customer360UserApp
	// AppTraffic is each app's totals from every caller in the period.
	AppTraffic map[string]state.Customer360AppTraffic
	Flags      []api.Customer360Flag
	// AppCostMillicents is each app's Gregale cost in the period, in
	// CostCurrency, and AppPlanFeeMillicents the plan fee part of it.
	AppCostMillicents    map[string]int64
	AppPlanFeeMillicents map[string]int64
	CostCurrency         string
	// AI is the customer's AI gateway usage per integration and app
	// (ADR-20261212122309).
	AI []state.Customer360AIUsage
	// Agents is the customer's finished hosted agent runs per agent
	// (ADR-20261222164500).
	Agents      []state.Customer360AgentRuns
	Issues      []state.Customer360Issue
	Deployments []state.Deployment
	// Activity and SLOEpisodes are slice 1c's timeline sources.
	Activity    []state.Customer360Activity
	SLOEpisodes []state.Customer360SLOEpisode
	AppNames    map[string]string
	// HealthScore is set when the health capability is on.
	HealthScore *api.Customer360HealthScore
	// UpgradeSignal is set when the upgrade-signals capability is on.
	UpgradeSignal *api.CustomerUpgradeSignal
	// Outreach is set when the customer-outreach capability is on.
	Outreach        *api.Customer360Outreach
	Start, End, Now time.Time
	Unavailable     []string
}

// Build assembles the report.
func Build(in Inputs) api.Customer360Response {
	out := api.Customer360Response{
		Customer: api.PlatformTenantResponse{ID: in.Tenant.ID, ExternalRef: in.Tenant.ExternalRef, Name: in.Tenant.Name,
			Status: in.Tenant.Status, CreatedAt: in.Tenant.CreatedAt, UpdatedAt: in.Tenant.UpdatedAt},
		PeriodStart: in.Start, PeriodEnd: in.End, AsOf: in.Now,
		Identity: api.Customer360Identity{Consumers: nonNil(in.Consumers), Surfaces: nonNil(in.Surfaces), Plan: in.Plan},
		Billing:  billing(in.Statements),
		Issues:   []api.Customer360Issue{},
		Flags:    nonNil(in.Flags),
	}
	out.Usage, out.Cost = usageAndCost(in)
	out.AI = aiSpend(in)
	out.Cost.ComputeCostMillicents = out.Cost.CostMillicents
	out.Cost.AICostMillicents = out.AI.CostMillicents
	if out.Cost.Currency == out.AI.Currency {
		out.Cost.CostMillicents += out.AI.CostMillicents
	}
	if out.Agents = agentRuns(in); out.Agents != nil {
		out.Cost.AgentAICostMillicents = out.Agents.AICostMillicents
		out.Cost.AgentComputeCostMillicents = out.Agents.ComputeCostMillicents
		if out.Cost.Currency == out.Agents.Currency {
			out.Cost.CostMillicents += out.Agents.AICostMillicents + out.Agents.ComputeCostMillicents
		}
	}
	if out.Billing.Currency != "" && out.Billing.Currency == out.Cost.Currency {
		margin := out.Billing.RevenueMillicents - out.Cost.CostMillicents
		out.Cost.MarginMillicents = &margin
	}
	for _, issue := range in.Issues {
		out.Issues = append(out.Issues, api.Customer360Issue{ID: issue.ID, AppID: issue.AppID, AppName: in.AppNames[issue.AppID],
			Environment: issue.Environment, Title: issue.Title, State: issue.State, FirstSeenAt: issue.FirstSeenAt,
			ResolvedAt: issue.ResolvedAt, Events: issue.Events, LastEventAt: issue.LastEventAt, Linked: issue.Linked})
	}
	out.Timeline = timeline(in)
	if in.UserHash != "" && !slices.Contains(in.Unavailable, PartUsers) {
		out.User = user(in)
	}
	out.HealthScore, out.UpgradeSignal, out.Outreach = in.HealthScore, in.UpgradeSignal, in.Outreach
	out.Unavailable = slices.Compact(slices.Sorted(slices.Values(in.Unavailable)))
	return out
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// billing keeps the latest revision of each statement period and sums the
// statements in the first currency seen (a tenant uses one currency).
func billing(statements []state.PlatformTenantStatement) api.Customer360Billing {
	latest := map[string]state.PlatformTenantStatement{}
	for _, s := range statements {
		if s.Status == state.PlatformTenantStatementSuperseded {
			continue
		}
		key := s.PeriodStart.UTC().Format(time.RFC3339) + "/" + s.PeriodEnd.UTC().Format(time.RFC3339)
		if cur, ok := latest[key]; !ok || s.Revision > cur.Revision {
			latest[key] = s
		}
	}
	out := api.Customer360Billing{Statements: []api.Customer360Statement{}}
	for _, s := range latest {
		out.Statements = append(out.Statements, api.Customer360Statement{ID: s.ID, PeriodStart: s.PeriodStart, PeriodEnd: s.PeriodEnd,
			Revision: s.Revision, Status: string(s.Status), Currency: s.Currency, AmountMillicents: s.AmountMillicents})
	}
	slices.SortFunc(out.Statements, func(a, b api.Customer360Statement) int {
		if c := a.PeriodStart.Compare(b.PeriodStart); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, s := range out.Statements {
		if out.Currency == "" {
			out.Currency = s.Currency
		}
		if s.Currency == out.Currency {
			out.RevenueMillicents += s.AmountMillicents
		}
	}
	return out
}

// user is the selected end user's activity, most recent app first.
func user(in Inputs) *api.Customer360User {
	out := &api.Customer360User{Apps: []api.Customer360UserApp{}}
	for _, a := range in.UserActivity {
		out.Apps = append(out.Apps, api.Customer360UserApp{AppID: a.AppID, AppName: in.AppNames[a.AppID],
			Requests: a.Requests, Errors: a.Errors, LastSeenAt: a.LastSeen})
		out.Requests += a.Requests
		out.Errors += a.Errors
		if out.LastSeenAt == nil || a.LastSeen.After(*out.LastSeenAt) {
			seen := a.LastSeen
			out.LastSeenAt = &seen
		}
	}
	slices.SortStableFunc(out.Apps, func(a, b api.Customer360UserApp) int {
		if c := b.LastSeenAt.Compare(a.LastSeenAt); c != 0 {
			return c
		}
		return strings.Compare(a.AppID, b.AppID)
	})
	return out
}

// aiSpend sums the customer's AI gateway usage; its cost is USD.
func aiSpend(in Inputs) api.Customer360AI {
	out := api.Customer360AI{Currency: api.BillingCurrency, Usage: []api.Customer360AIUsage{}}
	for _, u := range in.AI {
		tokens := u.InputTokens + u.OutputTokens
		out.Usage = append(out.Usage, api.Customer360AIUsage{IntegrationID: u.IntegrationID, IntegrationName: u.IntegrationName,
			AppID: u.AppID, AppName: in.AppNames[u.AppID], Requests: u.Requests, ErrorRequests: u.ErrorRequests,
			InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CachedInputTokens: u.CachedInputTokens,
			CacheWriteTokens: u.CacheWriteTokens, Tokens: tokens, CostMillicents: u.CostMillicents})
		out.Requests += u.Requests
		out.ErrorRequests += u.ErrorRequests
		out.InputTokens += u.InputTokens
		out.OutputTokens += u.OutputTokens
		out.CachedInputTokens += u.CachedInputTokens
		out.CacheWriteTokens += u.CacheWriteTokens
		out.Tokens += tokens
		out.CostMillicents += u.CostMillicents
	}
	return out
}

// agentRuns sums the customer's hosted agent runs, or is nil without any.
func agentRuns(in Inputs) *api.Customer360Agents {
	if len(in.Agents) == 0 {
		return nil
	}
	out := &api.Customer360Agents{Currency: api.BillingCurrency, Usage: make([]api.Customer360AgentUsage, 0, len(in.Agents))}
	var computeMBMS int64
	for _, a := range in.Agents {
		failed := a.Runs - a.Succeeded - a.Cancelled
		out.Usage = append(out.Usage, api.Customer360AgentUsage{AgentID: a.AgentID, AgentName: a.AgentName, Runs: a.Runs,
			Succeeded: a.Succeeded, Failed: failed, Cancelled: a.Cancelled, ModelCalls: a.ModelCalls,
			AICostMillicents: a.AICostMillicents, UnsuccessfulAICostMillicents: a.UnsuccessfulAICostMillicents,
			RevenueMillicents: a.ChargedMillicents, ComputeMBMS: a.BillableMBMS,
			ComputeCostMillicents: api.AgentRunComputeCostMillicents(a.BillableMBMS)})
		out.Runs += a.Runs
		out.Succeeded += a.Succeeded
		out.Failed += failed
		out.Cancelled += a.Cancelled
		out.AICostMillicents += a.AICostMillicents
		out.RevenueMillicents += a.ChargedMillicents
		computeMBMS += a.BillableMBMS
	}
	// Priced as one sum, so the report and the ranked list agree.
	out.ComputeCostMillicents = api.AgentRunComputeCostMillicents(computeMBMS)
	return out
}

func usageAndCost(in Inputs) (api.Customer360Usage, api.Customer360Cost) {
	usage := api.Customer360Usage{Apps: []api.Customer360AppUsage{}}
	cost := api.Customer360Cost{Method: api.Customer360CostMethod, Currency: in.CostCurrency}
	users := map[string]state.Customer360AppUsers{}
	for _, u := range in.Users {
		users[u.AppID] = u
	}
	for _, u := range in.Usage {
		traffic := in.AppTraffic[u.AppID]
		share := CostShare(in.AppCostMillicents[u.AppID], u.ComputeMS, traffic.RequestTimeMS)
		if u.ComputeMS > 0 && traffic.RequestTimeMS <= 0 && in.AppCostMillicents[u.AppID] > 0 {
			cost.UnsharedApps = append(cost.UnsharedApps, u.AppID)
		}
		usage.Apps = append(usage.Apps, api.Customer360AppUsage{AppID: u.AppID, AppName: in.AppNames[u.AppID], Requests: u.Requests,
			Errors: u.Errors, ComputeMS: u.ComputeMS, ResponseBytes: u.ResponseBytes, CostMillicents: share,
			Users: users[u.AppID].Users, AffectedUsers: users[u.AppID].AffectedUsers, Health: Health(u, traffic)})
		usage.Requests += u.Requests
		usage.Errors += u.Errors
		usage.ComputeMS += u.ComputeMS
		usage.ResponseBytes += u.ResponseBytes
		cost.CostMillicents += share
		cost.PlanFeeMillicents += CostShare(in.AppPlanFeeMillicents[u.AppID], u.ComputeMS, traffic.RequestTimeMS)
	}
	return usage, cost
}

// Health compares a customer's use of an app with the app's traffic from
// every caller. Rates are integer basis points; the verdict needs
// api.Customer360HealthMinRequests requests on both sides.
func Health(u state.Customer360AppUsage, app state.Customer360AppTraffic) api.Customer360AppHealth {
	h := api.Customer360AppHealth{Verdict: api.Customer360HealthUnknown, AppRequests: app.Requests,
		ErrorRateBasisPoints: basisPoints(u.Errors, u.Requests), AppErrorRateBasisPoints: basisPoints(app.Errors, app.Requests)}
	if u.Requests > 0 {
		h.AvgComputeMS = u.ComputeMS / u.Requests
	}
	if app.Requests > 0 {
		h.AppAvgRequestMS = app.RequestTimeMS / app.Requests
	}
	if u.Requests < api.Customer360HealthMinRequests || app.Requests < api.Customer360HealthMinRequests {
		return h
	}
	h.Verdict = api.Customer360HealthOK
	if h.ErrorRateBasisPoints >= api.Customer360WorseMinErrorBasisPoints &&
		h.ErrorRateBasisPoints >= api.Customer360WorseErrorRatio*h.AppErrorRateBasisPoints {
		h.Verdict = api.Customer360HealthWorse
	}
	return h
}

func basisPoints(part, whole int64) int64 {
	if whole <= 0 || part <= 0 {
		return 0
	}
	if part >= whole {
		return 10_000
	}
	v := new(big.Int).Mul(big.NewInt(part), big.NewInt(10_000))
	return v.Quo(v, big.NewInt(whole)).Int64()
}

// CostShare is the customer's part of an app's cost: the app cost times the
// customer's compute time over the app's total request time, rounded down
// and capped at the whole app cost. With no request time recorded for the
// app the share is zero: there is nothing to divide by.
func CostShare(appCostMillicents, customerMS, appTotalMS int64) int64 {
	if appCostMillicents <= 0 || customerMS <= 0 || appTotalMS <= 0 {
		return 0
	}
	if customerMS >= appTotalMS {
		return appCostMillicents
	}
	v := new(big.Int).Mul(big.NewInt(appCostMillicents), big.NewInt(customerMS))
	return v.Quo(v, big.NewInt(appTotalMS)).Int64()
}

func timeline(in Inputs) []api.Customer360TimelineEntry {
	out := []api.Customer360TimelineEntry{}
	inPeriod := func(t time.Time) bool { return !t.Before(in.Start) && t.Before(in.End) }
	for _, issue := range in.Issues {
		if inPeriod(issue.FirstSeenAt) {
			out = append(out, api.Customer360TimelineEntry{At: issue.FirstSeenAt, Kind: api.Customer360TimelineIssueSeen,
				Summary: issue.Title, AppID: issue.AppID, Ref: issue.ID})
		}
		if issue.ResolvedAt != nil && inPeriod(*issue.ResolvedAt) {
			out = append(out, api.Customer360TimelineEntry{At: *issue.ResolvedAt, Kind: api.Customer360TimelineIssueResolved,
				Summary: issue.Title, AppID: issue.AppID, Ref: issue.ID})
		}
	}
	for _, d := range in.Deployments {
		if inPeriod(d.CreatedAt) {
			out = append(out, api.Customer360TimelineEntry{At: d.CreatedAt, Kind: api.Customer360TimelineDeployment,
				Summary: fmt.Sprintf("%s deployment %s", appLabel(in.AppNames, d.AppID), d.Status), AppID: d.AppID, Ref: d.ID})
		}
	}
	for _, a := range in.PlanHistory {
		if inPeriod(a.EffectiveFrom) {
			out = append(out, api.Customer360TimelineEntry{At: a.EffectiveFrom, Kind: api.Customer360TimelinePlan,
				Summary: "plan " + a.PlanID + " takes effect", Ref: a.PlanID})
		}
	}
	for _, s := range in.Statements {
		if s.FinalizedAt != nil && inPeriod(*s.FinalizedAt) {
			out = append(out, api.Customer360TimelineEntry{At: *s.FinalizedAt, Kind: api.Customer360TimelineStatement,
				Summary: fmt.Sprintf("statement revision %d finalized", s.Revision), Ref: s.ID})
		}
	}
	for _, a := range in.Activity {
		if inPeriod(a.At) {
			out = append(out, api.Customer360TimelineEntry{At: a.At, Kind: a.Kind, Summary: activitySummary(in.AppNames, a), AppID: a.AppID, Ref: a.ID})
		}
	}
	for _, e := range in.SLOEpisodes {
		label := appLabel(in.AppNames, e.AppID) + " SLO burn"
		if e.RuleName != "" {
			label += " (" + e.RuleName + ")"
		}
		if inPeriod(e.OpenedAt) {
			out = append(out, api.Customer360TimelineEntry{At: e.OpenedAt, Kind: api.Customer360TimelineSLOBurnStarted,
				Summary: label + " started", AppID: e.AppID, Ref: e.ID})
		}
		if e.ResolvedAt != nil && inPeriod(*e.ResolvedAt) {
			out = append(out, api.Customer360TimelineEntry{At: *e.ResolvedAt, Kind: api.Customer360TimelineSLOBurnEnded,
				Summary: label + " ended", AppID: e.AppID, Ref: e.ID})
		}
	}
	slices.SortStableFunc(out, func(a, b api.Customer360TimelineEntry) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(a.Ref, b.Ref)
	})
	if len(out) > api.Customer360MaxTimeline {
		out = out[:api.Customer360MaxTimeline]
	}
	return out
}

// activitySummary words an audit record: its kind without the family
// prefix, with the app, plan or status it names.
func activitySummary(names map[string]string, a state.Customer360Activity) string {
	what := a.Kind
	for _, prefix := range []string{"platform_tenant.", "product.customer."} {
		if rest, ok := strings.CutPrefix(a.Kind, prefix); ok {
			what = strings.ReplaceAll(rest, "_", " ")
			if prefix == "product.customer." {
				what = "Product Control: " + what
			}
		}
	}
	if a.AppID != "" {
		what = appLabel(names, a.AppID) + " " + what
	}
	if a.Plan != "" {
		what += ", plan " + a.Plan
	}
	if a.Status != "" {
		what += ", status " + a.Status
	}
	return what
}

func appLabel(names map[string]string, id string) string {
	if name := names[id]; name != "" {
		return name
	}
	return "app " + id
}
