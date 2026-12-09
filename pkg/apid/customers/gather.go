package customers

import (
	"context"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Parts a report can lack; each read that fails names its part instead of
// failing the whole report.
const (
	PartIdentity    = "identity"
	PartPlan        = "plan"
	PartBilling     = "billing"
	PartUsage       = "usage"
	PartCost        = "cost"
	PartIssues      = "issues"
	PartDeployments = "deployments"
)

type gather struct {
	s    *Service
	ctx  context.Context
	acct state.Account
	in   *Inputs
}

func (g *gather) missing(part string, err error) {
	g.in.Unavailable = append(g.in.Unavailable, part)
	g.s.Host.Log().WarnContext(g.ctx, "customer 360 part unavailable", "part", part, "tenant_id", g.in.Tenant.ID, "err", err)
}

func (g *gather) identity() {
	store, ok := g.s.Host.Store().(state.PlatformTenantStore)
	if !ok {
		g.missing(PartIdentity, nil)
		return
	}
	consumers, err := store.ListPlatformTenantConsumers(g.ctx, g.acct.ID, g.in.Tenant.ID)
	if err != nil {
		g.missing(PartIdentity, err)
		return
	}
	surfaces, err := store.ListPlatformTenantSurfaces(g.ctx, g.acct.ID, g.in.Tenant.ID)
	if err != nil {
		g.missing(PartIdentity, err)
		return
	}
	for _, c := range consumers {
		g.in.Consumers = append(g.in.Consumers, g.s.Host.ConsumerResponse(c))
	}
	for _, s := range surfaces {
		g.in.Surfaces = append(g.in.Surfaces, api.PlatformTenantSurfaceResponse{ID: s.ID, AppID: s.AppID, Name: s.Name,
			Status: string(s.Status), ManagedByPlatformTenant: s.PlatformTenantManaged})
	}
	g.plan()
}

func (g *gather) plan() {
	store, ok := g.s.Host.Store().(state.PlatformTenantPlanStore)
	if !ok {
		return
	}
	history, err := store.ListPlatformTenantPlanAssignments(g.ctx, g.acct.ID, g.in.Tenant.ID)
	if err != nil {
		g.missing(PartPlan, err)
		return
	}
	g.in.PlanHistory = history
	// Assignments are newest first; the current one took effect by now.
	for _, a := range history {
		if a.EffectiveFrom.After(g.in.Now) {
			continue
		}
		current := &api.Customer360Plan{PlanID: a.PlanID, EffectiveFrom: a.EffectiveFrom}
		if p, err := store.GetPlatformTenantPlan(g.ctx, g.acct.ID, a.PlanID); err == nil {
			current.Name = p.Name
		}
		g.in.Plan = current
		return
	}
}

func (g *gather) billing() {
	store, ok := g.s.Host.Store().(state.PlatformTenantStatementStore)
	if !ok {
		g.missing(PartBilling, nil)
		return
	}
	// Statements cover whole UTC months.
	statements, err := store.ListPlatformTenantStatementHeaders(g.ctx, g.acct.ID, g.in.Tenant.ID, g.in.Start, g.in.Start.AddDate(0, 1, 0))
	if err != nil {
		g.missing(PartBilling, err)
		return
	}
	g.in.Statements = statements
}

func (g *gather) usage() {
	store, ok := g.s.Host.Store().(state.Customer360Store)
	if !ok {
		g.missing(PartUsage, nil)
		g.missing(PartCost, nil)
		return
	}
	usage, err := store.Customer360TenantUsage(g.ctx, g.acct.ID, g.in.Tenant.ID, g.in.Start, g.in.End)
	if err != nil {
		g.missing(PartUsage, err)
		g.missing(PartCost, err)
		return
	}
	g.in.Usage = usage
	apps := make([]string, 0, len(usage))
	for _, u := range usage {
		apps = append(apps, u.AppID)
	}
	g.names(apps)
	if g.in.AppRequestTimeMS, err = store.Customer360AppRequestTime(g.ctx, g.acct.ID, apps, g.in.Start, g.in.End); err != nil {
		g.missing(PartCost, err)
		return
	}
	if g.in.AppCostMillicents, g.in.CostCurrency, err = g.s.Host.AppCosts(g.ctx, g.acct, g.in.Start, g.in.End); err != nil {
		g.missing(PartCost, err)
	}
}

// issues looks across every app of the account: an issue can reach the
// customer through an app it reached without billable usage.
func (g *gather) issues() {
	store, ok := g.s.Host.Store().(state.Customer360Store)
	if !ok {
		g.missing(PartIssues, nil)
		return
	}
	apps, err := g.s.Host.Store().ListApps(g.ctx, g.acct.ID)
	if err != nil {
		g.missing(PartIssues, err)
		return
	}
	ids := make([]string, 0, len(apps))
	for _, a := range apps {
		ids = append(ids, a.ID)
		if g.in.AppNames[a.ID] == "" {
			g.in.AppNames[a.ID] = a.Slug
		}
	}
	issues, err := store.Customer360Issues(g.ctx, g.acct.ID, g.in.Tenant.ID, ids, g.in.Start, api.Customer360MaxIssues)
	if err != nil {
		g.missing(PartIssues, err)
		return
	}
	g.in.Issues = issues
}

// deployments puts recent deployments of the apps the customer used on the
// timeline.
func (g *gather) deployments() {
	for _, u := range g.in.Usage {
		deps, err := g.s.Host.Store().ListDeploymentsForApp(g.ctx, u.AppID, api.Customer360MaxDeployments, 0)
		if err != nil {
			g.missing(PartDeployments, err)
			return
		}
		g.in.Deployments = append(g.in.Deployments, deps...)
	}
	slices.SortFunc(g.in.Deployments, func(a, b state.Deployment) int { return b.CreatedAt.Compare(a.CreatedAt) })
	if len(g.in.Deployments) > api.Customer360MaxDeployments {
		g.in.Deployments = g.in.Deployments[:api.Customer360MaxDeployments]
	}
}

func (g *gather) names(apps []string) {
	for _, id := range apps {
		if g.in.AppNames[id] != "" {
			continue
		}
		if a, err := g.s.Host.Store().AppByID(g.ctx, id); err == nil && a.AccountID == g.acct.ID {
			g.in.AppNames[id] = a.Slug
		}
	}
}
