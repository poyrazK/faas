package customers

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

var sorts = []string{api.Customer360SortImpact, api.Customer360SortCost, api.Customer360SortMargin,
	api.Customer360SortRevenue, api.Customer360SortRequests}

// RankInputs is everything one ranking reads. Rank is pure over it.
type RankInputs struct {
	Tenants           []state.PlatformTenant
	Usage             []state.Customer360TenantAppUsage
	AppTraffic        map[string]state.Customer360AppTraffic
	AppCostMillicents map[string]int64
	CostCurrency      string
	// AI is each tenant's AI gateway tokens and USD cost
	// (ADR-20261212122309).
	AI map[string]state.Customer360AITotals
	// Agents is each tenant's finished hosted agent runs and their USD
	// model spend (ADR-20261222164500).
	Agents  map[string]state.Customer360AgentTotals
	Revenue []state.Customer360TenantRevenue
	Issues  map[string]state.Customer360IssueCount
	// Health is each scored tenant's stored health, read when HealthOn
	// (ADR-20261220191127 §4).
	Health   map[string]state.PlatformTenantHealth
	HealthOn bool
	// Upgrades is each refused tenant's summary, read when UpgradeOn
	// (ADR-20261223121500 §5).
	Upgrades  map[string]api.CustomerUpgradeSummary
	UpgradeOn bool
	Sort      string
	Limit     int
}

// Rank orders the customers by Sort, most first, and keeps Limit of them.
// impact ranks open issues, then issues, then errors; margin ranks the
// lowest margin first, and customers with no margin last.
func Rank(in RankInputs) []api.Customer360ListEntry {
	byTenant := map[string]*api.Customer360ListEntry{}
	out := make([]api.Customer360ListEntry, 0, len(in.Tenants))
	for _, t := range in.Tenants {
		out = append(out, api.Customer360ListEntry{Customer: api.PlatformTenantResponse{ID: t.ID, ExternalRef: t.ExternalRef,
			Name: t.Name, Status: t.Status, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}, CostCurrency: in.CostCurrency})
	}
	for i := range out {
		byTenant[out[i].Customer.ID] = &out[i]
		c := in.Issues[out[i].Customer.ID]
		out[i].Issues, out[i].OpenIssues = c.Issues, c.OpenIssues
		if h, ok := in.Health[out[i].Customer.ID]; ok && h.Owner.Band != api.CustomerHealthUnknown {
			out[i].Health = &api.CustomerHealthSummary{Score: h.Owner.Score, Band: h.Owner.Band}
		}
		if u, ok := in.Upgrades[out[i].Customer.ID]; ok {
			out[i].UpgradeSignal = &u
		}
	}
	for _, u := range in.Usage {
		e := byTenant[u.TenantID]
		if e == nil {
			continue
		}
		e.Requests += u.Requests
		e.Errors += u.Errors
		e.ComputeMS += u.ComputeMS
		e.CostMillicents += CostShare(in.AppCostMillicents[u.AppID], u.ComputeMS, in.AppTraffic[u.AppID].RequestTimeMS)
	}
	for id, totals := range in.AI {
		e := byTenant[id]
		if e == nil {
			continue
		}
		e.AITokens, e.AICostMillicents = totals.Tokens, totals.CostMillicents
		if e.CostCurrency == api.BillingCurrency {
			e.CostMillicents += totals.CostMillicents
		}
	}
	for id, totals := range in.Agents {
		e := byTenant[id]
		if e == nil {
			continue
		}
		e.AgentRuns, e.AgentAICostMillicents = totals.Runs, totals.AICostMillicents
		e.AgentComputeCostMillicents = api.AgentRunComputeCostMillicents(totals.BillableMBMS)
		if e.CostCurrency == api.BillingCurrency {
			e.CostMillicents += totals.AICostMillicents + e.AgentComputeCostMillicents
		}
	}
	for _, r := range in.Revenue {
		e := byTenant[r.TenantID]
		// A tenant bills in one currency; the first one read wins.
		if e == nil || (e.RevenueCurrency != "" && e.RevenueCurrency != r.Currency) {
			continue
		}
		e.RevenueCurrency = r.Currency
		e.RevenueMillicents += r.AmountMillicents
	}
	for i := range out {
		if e := &out[i]; e.RevenueCurrency != "" && e.RevenueCurrency == e.CostCurrency {
			margin := e.RevenueMillicents - e.CostMillicents
			e.MarginMillicents = &margin
		}
	}
	slices.SortStableFunc(out, func(a, b api.Customer360ListEntry) int {
		if c := compareBy(in.Sort, a, b); c != 0 {
			return c
		}
		if c := strings.Compare(a.Customer.Name, b.Customer.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Customer.ID, b.Customer.ID)
	})
	if in.Limit > 0 && len(out) > in.Limit {
		out = out[:in.Limit]
	}
	return out
}

func compareBy(sort string, a, b api.Customer360ListEntry) int {
	switch sort {
	case api.Customer360SortCost:
		return cmp.Compare(b.CostMillicents, a.CostMillicents)
	case api.Customer360SortRevenue:
		return cmp.Compare(b.RevenueMillicents, a.RevenueMillicents)
	case api.Customer360SortRequests:
		return cmp.Compare(b.Requests, a.Requests)
	case api.Customer360SortUpgrade:
		return compareUpgrade(a.UpgradeSignal, b.UpgradeSignal)
	case api.Customer360SortHealth:
		switch {
		case a.Health == nil && b.Health == nil:
			return 0
		case a.Health == nil:
			return 1
		case b.Health == nil:
			return -1
		}
		return cmp.Compare(a.Health.Score, b.Health.Score)
	case api.Customer360SortMargin:
		switch {
		case a.MarginMillicents == nil && b.MarginMillicents == nil:
			return 0
		case a.MarginMillicents == nil:
			return 1
		case b.MarginMillicents == nil:
			return -1
		}
		return cmp.Compare(*a.MarginMillicents, *b.MarginMillicents)
	default:
		return cmp.Or(cmp.Compare(b.OpenIssues, a.OpenIssues), cmp.Compare(b.Issues, a.Issues), cmp.Compare(b.Errors, a.Errors))
	}
}

// List serves GET /v1/account/customers?month=&sort=&limit=.
func (s *Service) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.Host.TenantsAllowed(w, acct) {
		return
	}
	now := s.now()
	start, end, problem := period(r.URL.RawQuery, now, "sort", "limit")
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	in, problem := rankQuery(r.URL.Query())
	if problem == nil {
		in.HealthOn = s.Host.HealthEnabled(r, acct)
		in.UpgradeOn = s.Host.UpgradeSignalsEnabled(r, acct)
		if in.Sort == api.Customer360SortHealth && !in.HealthOn || in.Sort == api.Customer360SortUpgrade && !in.UpgradeOn {
			problem = api.ErrValidation("sort must be one of " + strings.Join(sorts, ", "))
		}
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	out, ok := s.Ranking(r.Context(), acct, start, end, now, in)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("could not list customers"))
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Ranking ranks the account's customers for the period [start, end) as of
// now. It is false when the customers cannot be listed; a part it could not
// read is named in Unavailable.
func (s *Service) Ranking(ctx context.Context, acct state.Account, start, end, now time.Time, in RankInputs) (api.Customer360ListResponse, bool) {
	out := api.Customer360ListResponse{PeriodStart: start, PeriodEnd: end, AsOf: now, Sort: in.Sort, CostMethod: api.Customer360CostMethod}
	l := lister{s: s, ctx: ctx, acct: acct, in: &in, out: &out, start: start, end: end}
	if !l.tenants() {
		return out, false
	}
	l.usage()
	l.ai()
	l.agents()
	l.revenue()
	l.issues()
	l.health()
	l.upgrades()
	out.Customers = Rank(in)
	out.Unavailable = slices.Compact(slices.Sorted(slices.Values(out.Unavailable)))
	return out, true
}

func rankQuery(q url.Values) (RankInputs, *api.Problem) {
	in := RankInputs{Sort: cmp.Or(q.Get("sort"), api.Customer360SortImpact), Limit: api.Customer360ListDefault}
	if !slices.Contains(sorts, in.Sort) && in.Sort != api.Customer360SortHealth && in.Sort != api.Customer360SortUpgrade {
		return in, api.ErrValidation("sort must be one of " + strings.Join(sorts, ", "))
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.Customer360ListMax {
			return in, api.ErrValidation("limit must be 1.." + strconv.Itoa(api.Customer360ListMax))
		}
		in.Limit = n
	}
	return in, nil
}

type lister struct {
	s          *Service
	ctx        context.Context
	acct       state.Account
	in         *RankInputs
	out        *api.Customer360ListResponse
	start, end time.Time
}

func (l *lister) missing(part string, err error) {
	l.out.Unavailable = append(l.out.Unavailable, part)
	l.s.Host.Log().WarnContext(l.ctx, "customer 360 list part unavailable", "part", part, "err", err)
}

// tenants reads at most api.Customer360MaxListed tenants.
func (l *lister) tenants() bool {
	store, ok := l.s.Host.Store().(state.PlatformTenantStore)
	if !ok {
		return false
	}
	const page = 100
	for offset := 0; ; offset += page {
		rows, err := store.ListPlatformTenants(l.ctx, l.acct.ID, page, offset)
		if err != nil {
			l.s.Host.Log().ErrorContext(l.ctx, "customer 360 list tenants", "err", err)
			return false
		}
		l.in.Tenants = append(l.in.Tenants, rows...)
		if len(l.in.Tenants) > api.Customer360MaxListed {
			l.in.Tenants, l.out.Truncated = l.in.Tenants[:api.Customer360MaxListed], true
			return true
		}
		if len(rows) < page {
			return true
		}
	}
}

func (l *lister) usage() {
	store, ok := l.s.Host.Store().(state.Customer360Store)
	if !ok {
		l.missing(PartUsage, nil)
		l.missing(PartCost, nil)
		return
	}
	usage, err := store.Customer360AccountUsage(l.ctx, l.acct.ID, l.start, l.end)
	if err != nil {
		l.missing(PartUsage, err)
		l.missing(PartCost, err)
		return
	}
	l.in.Usage = usage
	apps := []string{}
	for _, u := range usage {
		if !slices.Contains(apps, u.AppID) {
			apps = append(apps, u.AppID)
		}
	}
	if l.in.AppTraffic, err = store.Customer360AppTraffic(l.ctx, l.acct.ID, apps, l.start, l.end); err != nil {
		l.missing(PartCost, err)
		return
	}
	costs, err := l.s.Host.AppCosts(l.ctx, l.acct, l.start, l.end)
	if err != nil {
		l.missing(PartCost, err)
		return
	}
	l.in.AppCostMillicents, l.in.CostCurrency = costs.Millicents, costs.Currency
}

// ai reads every tenant's AI gateway spend; a store without AI reads
// leaves it out.
func (l *lister) ai() {
	store, ok := l.s.Host.Store().(state.Customer360AIStore)
	if !ok {
		return
	}
	totals, err := store.Customer360AccountAIUsage(l.ctx, l.acct.ID, l.start, l.end)
	if err != nil {
		l.missing(PartAI, err)
		return
	}
	l.in.AI = totals
}

// agents reads every tenant's finished hosted agent runs; a store without
// agent reads leaves them out.
func (l *lister) agents() {
	store, ok := l.s.Host.Store().(state.Customer360AgentStore)
	if !ok {
		return
	}
	totals, err := store.Customer360AccountAgentRuns(l.ctx, l.acct.ID, l.start, l.end)
	if err != nil {
		l.missing(PartAgents, err)
		return
	}
	l.in.Agents = totals
}

func (l *lister) revenue() {
	store, ok := l.s.Host.Store().(state.Customer360Store)
	if !ok {
		l.missing(PartBilling, nil)
		return
	}
	revenue, err := store.Customer360AccountRevenue(l.ctx, l.acct.ID, l.start, l.start.AddDate(0, 1, 0))
	if err != nil {
		l.missing(PartBilling, err)
		return
	}
	l.in.Revenue = revenue
}

func (l *lister) issues() {
	store, ok := l.s.Host.Store().(state.Customer360Store)
	if !ok {
		l.missing(PartIssues, nil)
		return
	}
	apps, err := l.s.Host.Store().ListApps(l.ctx, l.acct.ID)
	if err != nil {
		l.missing(PartIssues, err)
		return
	}
	ids := make([]string, 0, len(apps))
	for _, a := range apps {
		ids = append(ids, a.ID)
	}
	if l.in.Issues, err = store.Customer360AccountIssueCounts(l.ctx, l.acct.ID, ids, l.start, l.end); err != nil {
		l.missing(PartIssues, err)
	}
}

// health reads every stored score of the account when the capability is on.
func (l *lister) health() {
	store, ok := l.s.Host.Store().(state.PlatformTenantHealthStore)
	if !ok || !l.in.HealthOn {
		return
	}
	health, err := store.AccountPlatformTenantHealth(l.ctx, l.acct.ID)
	if err != nil {
		l.missing(PartHealthScore, err)
		return
	}
	l.in.Health = health
}
