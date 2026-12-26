package customers

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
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
	PartHealth      = "health"
	PartFlags       = "flags"
	// PartUsers: end-user counts and the selected user (slice 3).
	PartUsers = "users"
	// PartActivity: platform_tenant.* and product.customer.* records on the
	// timeline; PartSLO: SLO burn episodes (slice 1c).
	PartActivity = "activity"
	PartSLO      = "slo"
	// PartHealthScore: the health score (ADR-20261220191127).
	PartHealthScore = "health_score"
	// PartUpgradeSignal: refusals and the plan that would help
	// (ADR-20261223121500).
	PartUpgradeSignal = "upgrade_signal"
	// PartAI: AI gateway spend (ADR-20261212122309).
	PartAI = "ai"
	// PartAgents: hosted agent runs (ADR-20261222164500).
	PartAgents = "agents"
	// PartFlagsTruncated: the account has more flag decisions than one
	// overview reads (api.Customer360MaxFlags).
	PartFlagsTruncated = "flags_truncated"
)

type gather struct {
	s    *Service
	ctx  context.Context
	r    *http.Request
	acct state.Account
	in   *Inputs
	// flagAttrs are the attributes flag decisions use: the tenant plan.
	flagAttrs map[string]string
}

// flags evaluates every enabled flag of every project environment for the
// customer and its tenant plan (ADR-20261217171317 §3): no subject and no
// other request attributes, so a decision that could differ by request is
// marked conditional.
func (g *gather) flags() {
	if !g.s.Host.FlagsEnabled(g.r, g.acct) {
		return
	}
	g.flagAttrs = map[string]string{}
	if reader, ok := g.s.Host.Store().(state.FlagCustomerReader); ok {
		plan, err := reader.FlagTenantPlanForCustomer(g.ctx, g.in.Tenant.ID)
		if err != nil {
			g.missing(PartFlags, err)
			return
		}
		g.flagAttrs[flags.AttributeTenantPlan] = cmp.Or(plan, flags.TenantPlanNone)
	}
	store, ok := g.s.Host.Store().(state.FeatureFlagStore)
	if !ok {
		g.missing(PartFlags, nil)
		return
	}
	projects, err := g.s.Host.Store().ListProjectsForAccount(g.ctx, g.acct.ID)
	if err != nil {
		g.missing(PartFlags, err)
		return
	}
	for _, p := range projects {
		envs, err := g.s.Host.Store().ListProjectEnvironments(g.ctx, g.acct.ID, p.ID)
		if err != nil {
			g.missing(PartFlags, err)
			return
		}
		for _, env := range envs {
			v, err := store.GetFeatureFlags(g.ctx, state.FeatureFlagScope{AccountID: g.acct.ID, ProjectID: p.ID, EnvironmentID: env.ID}, 0)
			if errors.Is(err, state.ErrNotFound) {
				continue
			}
			if err != nil {
				g.missing(PartFlags, err)
				return
			}
			if !g.addFlags(p.Slug, env.Slug, v.Bundle) {
				g.in.Unavailable = append(g.in.Unavailable, PartFlagsTruncated)
				return
			}
		}
	}
}

// addFlags reports false once the overview holds api.Customer360MaxFlags.
func (g *gather) addFlags(project, environment string, b flags.Bundle) bool {
	c := flags.EvaluationContext{Customer: g.in.Tenant.ID, Attributes: g.flagAttrs}
	for _, f := range b.Flags {
		if !f.Enabled {
			continue
		}
		if len(g.in.Flags) >= api.Customer360MaxFlags {
			return false
		}
		var d flags.Decision
		if f.Type == "variant" {
			d = flags.EvaluateVariantWithContext(b, f.Key, c, "")
		} else {
			d = flags.EvaluateWithContext(b, f.Key, c, false)
		}
		typ := f.Type
		if typ == "" {
			typ = "boolean"
		}
		g.in.Flags = append(g.in.Flags, api.Customer360Flag{Project: project, Environment: environment, Key: f.Key, Type: typ,
			Value: d.Value, Reason: d.Reason, RuleID: d.RuleID, Experiment: f.Type == "variant" && len(f.Variants) > 1,
			Conditional: flagConditional(f, d.RuleID, g.flagAttrs)})
	}
	return true
}

// flagConditional reports whether a rule up to and including the deciding
// one (every rule when none matched) depends on something the overview does
// not know: a subject, or an attribute other than those supplied.
func flagConditional(f flags.Flag, ruleID string, supplied map[string]string) bool {
	for _, r := range f.Rules {
		if len(r.Subjects) > 0 || r.RolloutUnit == "subject" {
			return true
		}
		for _, c := range r.Attributes {
			if _, ok := supplied[c.Attribute]; !ok {
				return true
			}
		}
		if r.ID == ruleID {
			return false
		}
	}
	return false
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
	if g.in.AppTraffic, err = store.Customer360AppTraffic(g.ctx, g.acct.ID, apps, g.in.Start, g.in.End); err != nil {
		g.missing(PartCost, err)
		g.missing(PartHealth, err)
		return
	}
	costs, err := g.s.Host.AppCosts(g.ctx, g.acct, g.in.Start, g.in.End)
	if err != nil {
		g.missing(PartCost, err)
		return
	}
	g.in.AppCostMillicents, g.in.AppPlanFeeMillicents, g.in.CostCurrency = costs.Millicents, costs.PlanFeeMillicents, costs.Currency
}

// ai reads the customer's AI gateway spend. A store without AI reads
// leaves the part empty, as on a platform without the AI gateway.
func (g *gather) ai() {
	store, ok := g.s.Host.Store().(state.Customer360AIStore)
	if !ok {
		return
	}
	usage, err := store.Customer360TenantAIUsage(g.ctx, g.acct.ID, g.in.Tenant.ID, g.in.Start, g.in.End)
	if err != nil {
		g.missing(PartAI, err)
		return
	}
	g.in.AI = usage
	apps := make([]string, 0, len(usage))
	for _, u := range usage {
		if u.AppID != "" {
			apps = append(apps, u.AppID)
		}
	}
	g.names(apps)
}

// agents reads the customer's finished hosted agent runs. A store without
// agent reads leaves the part out.
func (g *gather) agents() {
	store, ok := g.s.Host.Store().(state.Customer360AgentStore)
	if !ok {
		return
	}
	runs, err := store.Customer360TenantAgentRuns(g.ctx, g.acct.ID, g.in.Tenant.ID, g.in.Start, g.in.End)
	if err != nil {
		g.missing(PartAgents, err)
		return
	}
	g.in.Agents = runs
}

// users counts each app's end users and reads the selected user, if any.
func (g *gather) users() {
	store, ok := g.s.Host.Store().(state.Customer360UserStore)
	if !ok {
		g.missing(PartUsers, nil)
		return
	}
	users, err := store.Customer360TenantUsers(g.ctx, g.acct.ID, g.in.Tenant.ID, g.in.Start, g.in.End)
	if err != nil {
		g.missing(PartUsers, err)
		return
	}
	g.in.Users = users
	if g.in.UserHash == "" {
		return
	}
	activity, err := store.Customer360UserActivity(g.ctx, g.acct.ID, g.in.Tenant.ID, g.in.UserHash, g.in.Start, g.in.End)
	if err != nil {
		g.missing(PartUsers, err)
		return
	}
	g.in.UserActivity = activity
	apps := make([]string, 0, len(activity))
	for _, a := range activity {
		apps = append(apps, a.AppID)
	}
	g.names(apps)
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
	issues, err := store.Customer360Issues(g.ctx, g.acct.ID, g.in.Tenant.ID, ids, g.in.Start, g.in.End, api.Customer360MaxIssues)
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

// activity puts the customer's platform_tenant.* and product.customer.*
// audit records, and the SLO burn episodes of the apps it used, on the
// timeline (slice 1c).
func (g *gather) activity() {
	store, ok := g.s.Host.Store().(state.Customer360Store)
	if !ok {
		g.missing(PartActivity, nil)
		return
	}
	records, err := store.Customer360Activity(g.ctx, g.acct.ID, g.in.Tenant.ID, g.in.Start, g.in.End, api.Customer360MaxActivity)
	if err != nil {
		g.missing(PartActivity, err)
	} else {
		g.in.Activity = records
		apps := make([]string, 0, len(records))
		for _, r := range records {
			if r.AppID != "" {
				apps = append(apps, r.AppID)
			}
		}
		g.names(apps)
	}
	apps := make([]string, 0, len(g.in.Usage))
	for _, u := range g.in.Usage {
		apps = append(apps, u.AppID)
	}
	episodes, err := store.Customer360SLOEpisodes(g.ctx, g.acct.ID, apps, g.in.Start, g.in.End, api.Customer360MaxSLOEpisodes)
	if err != nil {
		g.missing(PartSLO, err)
		return
	}
	g.in.SLOEpisodes = episodes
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

// healthScore reads the customer's stored health score and trend when the
// capability is on (ADR-20261220191127 §4). A customer without a score yet
// is unknown.
func (g *gather) healthScore() {
	store, ok := g.s.Host.Store().(state.PlatformTenantHealthStore)
	if !ok || !g.s.Host.HealthEnabled(g.r, g.acct) {
		return
	}
	out := &api.Customer360HealthScore{CustomerHealth: api.CustomerHealth{Score: api.CustomerHealthMax,
		Band: api.CustomerHealthUnknown, Reasons: []api.CustomerHealthReason{}}, Trend: []api.CustomerHealthPoint{}}
	h, err := store.PlatformTenantHealth(g.ctx, g.acct.ID, g.in.Tenant.ID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		g.in.HealthScore = out
		return
	case err != nil:
		g.missing(PartHealthScore, err)
		return
	}
	days, err := store.PlatformTenantHealthDays(g.ctx, g.acct.ID, g.in.Tenant.ID, g.in.Now.AddDate(0, 0, -api.CustomerHealthHistoryDays))
	if err != nil {
		g.missing(PartHealthScore, err)
		return
	}
	out.CustomerHealth = h.Owner
	out.Reasons = nonNil(out.Reasons)
	computed := h.ComputedAt
	out.ComputedAt = &computed
	for _, d := range days {
		out.Trend = append(out.Trend, api.CustomerHealthPoint{Day: d.Day.Format("2006-01-02"), Score: d.Score, Band: d.Band})
	}
	g.in.HealthScore = out
}
