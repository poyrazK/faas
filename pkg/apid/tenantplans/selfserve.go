package tenantplans

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

// Tenants change their own plan (ADR-20261219084814). The owner ranks the
// plans tenants may pick; a tenant on a ranked plan, or on none, moves up
// at once through the owner's assignment path and down at the next UTC
// month, when an apid worker applies the pending change.

// selfServe is a tenant's plan situation.
type selfServe struct {
	tenant  state.PlatformTenant
	current *state.PlatformTenantPlan
	pending *state.PlatformTenantPlanChange
	// offered are the ranked plans in the tenant's currency, smallest first.
	offered   []state.PlatformTenantPlan
	canChange bool
}

func (s *Service) selfServeStores() (state.PlatformTenantPlanStore, state.PlatformTenantPlanChangeStore, bool) {
	plans, ok := s.Host.Store().(state.PlatformTenantPlanStore)
	if !ok {
		return nil, nil, false
	}
	changes, ok := s.Host.Store().(state.PlatformTenantPlanChangeStore)
	return plans, changes, ok
}

// loadSelfServe reads the tenant's current plan (its latest assignment),
// pending change and offered plans.
func (s *Service) loadSelfServe(ctx context.Context, accountID string, tenant state.PlatformTenant) (selfServe, error) {
	plans, changes, ok := s.selfServeStores()
	if !ok {
		return selfServe{}, errors.New("tenant plans are unavailable")
	}
	all, err := plans.ListPlatformTenantPlans(ctx, accountID)
	if err != nil {
		return selfServe{}, err
	}
	assignments, err := plans.ListPlatformTenantPlanAssignments(ctx, accountID, tenant.ID)
	if err != nil {
		return selfServe{}, err
	}
	out := selfServe{tenant: tenant}
	if len(assignments) > 0 {
		for i := range all {
			if all[i].ID == assignments[0].PlanID {
				out.current = &all[i]
			}
		}
	}
	pending, err := changes.PendingPlatformTenantPlanChange(ctx, accountID, tenant.ID)
	switch {
	case err == nil:
		out.pending = &pending
	case !errors.Is(err, state.ErrNotFound):
		return selfServe{}, err
	}
	currency, err := s.tenantCurrency(ctx, accountID, tenant.ID, out.current)
	if err != nil {
		return selfServe{}, err
	}
	for _, p := range all {
		if p.SelfServeRank != nil && (currency == "" || p.Currency == currency) {
			out.offered = append(out.offered, p)
		}
	}
	sort.Slice(out.offered, func(i, j int) bool { return *out.offered[i].SelfServeRank < *out.offered[j].SelfServeRank })
	out.canChange = out.current == nil || out.current.SelfServeRank != nil
	return out, nil
}

// tenantCurrency is the current plan's currency, else its latest rate
// card's, else "" (any).
func (s *Service) tenantCurrency(ctx context.Context, accountID, tenantID string, current *state.PlatformTenantPlan) (string, error) {
	if current != nil {
		return current.Currency, nil
	}
	cards, ok := s.Host.Store().(state.PlatformTenantRateCardStore)
	if !ok {
		return "", nil
	}
	list, err := cards.ListPlatformTenantRateCards(ctx, accountID, tenantID)
	if err != nil {
		return "", err
	}
	var latest *state.PlatformTenantRateCard
	for i := range list {
		if latest == nil || list[i].EffectiveFrom.After(latest.EffectiveFrom) {
			latest = &list[i]
		}
	}
	if latest == nil {
		return "", nil
	}
	return latest.Currency, nil
}

// upgradeAvailable reports whether the tenant may move to a bigger plan
// that includes features.
func (v selfServe) upgradeAvailable(features []string) bool {
	return v.canChange && slices.ContainsFunc(v.offered, func(p state.PlatformTenantPlan) bool {
		return (v.current == nil || *p.SelfServeRank > *v.current.SelfServeRank) && planIncludes(p, features)
	})
}

// planIncludes reports whether a plan includes every feature; one without a
// list includes all.
func planIncludes(p state.PlatformTenantPlan, features []string) bool {
	return p.Features == nil || !slices.ContainsFunc(features, func(key string) bool { return !slices.Contains(p.Features, key) })
}

// UpgradeAvailable reports whether a refusal of the tenant should carry an
// upgrade link (ADR-20261219084814 §5): API monetization is released for
// the account, which may sell to tenants, and the tenant can move to a
// bigger plan that includes features. An unknown account or tenant is false.
func (s *Service) UpgradeAvailable(ctx context.Context, accountID, tenantID string, features []string) (bool, error) {
	if !s.Host.Released(accountID) {
		return false, nil
	}
	acct, err := s.Host.AccountByID(ctx, accountID)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil || !acct.Plan.APIProductsAllowed() {
		return false, err
	}
	tenant, err := s.tenant(ctx, accountID, tenantID)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	view, err := s.loadSelfServe(ctx, accountID, tenant)
	if err != nil {
		return false, err
	}
	return view.upgradeAvailable(features), nil
}

func (s *Service) tenant(ctx context.Context, accountID, tenantID string) (state.PlatformTenant, error) {
	tenants, ok := s.Host.Store().(state.PlatformTenantStore)
	if !ok {
		return state.PlatformTenant{}, errors.New("platform tenants are unavailable")
	}
	return tenants.GetPlatformTenant(ctx, accountID, tenantID)
}

// featureNames maps the account's feature keys to their display names.
func (s *Service) featureNames(ctx context.Context, accountID string) (map[string]string, error) {
	features, ok := s.Host.Store().(state.PlatformTenantFeatureStore)
	if !ok {
		return nil, nil
	}
	catalog, err := features.ListPlatformTenantFeatures(ctx, accountID)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(catalog))
	for _, f := range catalog {
		names[f.Key] = f.Name
	}
	return names, nil
}

// selfPlanFeatures names a plan's features; nil stays nil, which means the
// plan includes everything.
func selfPlanFeatures(keys []string, names map[string]string) []api.PlatformTenantSelfPlanFeature {
	if keys == nil {
		return nil
	}
	out := make([]api.PlatformTenantSelfPlanFeature, 0, len(keys))
	for _, key := range keys {
		// A feature added since the names were read shows its key.
		out = append(out, api.PlatformTenantSelfPlanFeature{Key: key, Name: cmp.Or(names[key], key)})
	}
	return out
}

func selfPlan(p state.PlatformTenantPlan, names map[string]string) api.PlatformTenantSelfPlan {
	full := planResponse(p)
	return api.PlatformTenantSelfPlan{ID: p.ID, Name: p.Name, SelfServeRank: p.SelfServeRank, Currency: full.Currency, Unit: full.Unit,
		PriceMillicentsPerUnit: full.PriceMillicentsPerUnit, IncludedUnitsPerMonth: full.IncludedUnitsPerMonth, Tiers: full.Tiers,
		TierMode: full.TierMode, BaseFeeMillicentsPerMonth: full.BaseFeeMillicentsPerMonth, MinimumMillicentsPerMonth: full.MinimumMillicentsPerMonth,
		ProrateMonthlyFees: full.ProrateMonthlyFees, RequestBudget: full.RequestBudget,
		AICustomerDailyTokenLimit: full.AICustomerDailyTokenLimit, AICustomerDailyCostLimitMillicents: full.AICustomerDailyCostLimitMillicents,
		Features: selfPlanFeatures(p.Features, names)}
}

func (v selfServe) response(names map[string]string) api.PlatformTenantSelfPlanResponse {
	planName := v.planNamer()
	out := api.PlatformTenantSelfPlanResponse{CanChange: v.canChange, Offered: []api.PlatformTenantSelfPlan{}}
	if v.current != nil {
		current := selfPlan(*v.current, names)
		out.Current = &current
	}
	if v.pending != nil {
		out.PendingChange = &api.PlatformTenantSelfPlanChange{PlanID: v.pending.PlanID, PlanName: planName(v.pending.PlanID),
			Kind: v.pending.Kind, EffectiveFrom: v.pending.EffectiveAt}
	}
	if v.canChange {
		for _, p := range v.offered {
			out.Offered = append(out.Offered, selfPlan(p, names))
		}
	}
	return out
}

// planNamer names plans of the view for responses.
func (v selfServe) planNamer() func(string) string {
	return func(id string) string {
		for _, p := range v.offered {
			if p.ID == id {
				return p.Name
			}
		}
		if v.current != nil && v.current.ID == id {
			return v.current.Name
		}
		return ""
	}
}

func unavailable(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodePlatformTenantPlanChangeUnavailable, "Plan change unavailable", detail)
}

// nextMonth is when a downgrade made at now takes effect: the next UTC
// month, when statement periods start.
func nextMonth(now time.Time) time.Time {
	return billing.MonthStart(now.UTC()).AddDate(0, 1, 0)
}

// changePlan moves the tenant to planID (ADR-20261219084814 §2).
func (s *Service) changePlan(ctx context.Context, acct state.Account, tenant state.PlatformTenant, planID, via string,
	now time.Time) (api.PlatformTenantSelfPlanChange, *api.Problem) {
	plans, changes, ok := s.selfServeStores()
	if !ok {
		return api.PlatformTenantSelfPlanChange{}, api.ErrInternal("tenant plans are unavailable")
	}
	view, err := s.loadSelfServe(ctx, acct.ID, tenant)
	if err != nil {
		return api.PlatformTenantSelfPlanChange{}, api.ErrInternal("could not load the tenant's plan")
	}
	if !view.canChange {
		return api.PlatformTenantSelfPlanChange{}, unavailable("this plan was set by the provider; ask them to change it")
	}
	var target *state.PlatformTenantPlan
	for i := range view.offered {
		if view.offered[i].ID == planID {
			target = &view.offered[i]
		}
	}
	if target == nil {
		return api.PlatformTenantSelfPlanChange{}, unavailable("that plan is not offered; list the plans you can pick first")
	}
	used, err := changes.CountPlatformTenantPlanChangesSince(ctx, acct.ID, tenant.ID, now.UTC().Truncate(24*time.Hour))
	if err != nil {
		return api.PlatformTenantSelfPlanChange{}, api.ErrInternal("could not count today's plan changes")
	}
	if used >= api.PlatformTenantSelfServePlanChangesPerDay {
		return api.PlatformTenantSelfPlanChange{}, api.NewProblem(http.StatusTooManyRequests, api.CodePlatformTenantPlanChangeLimit,
			"Too many plan changes", fmt.Sprintf("a customer changes its plan at most %d times per UTC day; try again tomorrow",
				api.PlatformTenantSelfServePlanChangesPerDay)).
			WithLimit(int64(api.PlatformTenantSelfServePlanChangesPerDay), int64(used))
	}
	change := state.PlatformTenantPlanChange{AccountID: acct.ID, TenantID: tenant.ID, PlanID: target.ID, Via: via, EffectiveAt: now.UTC()}
	switch {
	case view.current != nil && view.current.ID == target.ID:
		change.Kind = state.PlatformTenantPlanChangeCancel
	case view.current == nil || *target.SelfServeRank > *view.current.SelfServeRank:
		change.Kind = state.PlatformTenantPlanChangeUpgrade
		assignment, problem := s.assign(ctx, acct, tenant, *target, plans, state.PlatformTenantPlanSourceSelfServe)
		if problem != nil {
			return api.PlatformTenantSelfPlanChange{}, problem
		}
		change.EffectiveAt = assignment.EffectiveFrom
	default:
		change.Kind, change.EffectiveAt = state.PlatformTenantPlanChangeDowngrade, nextMonth(now)
	}
	if _, err := changes.RecordPlatformTenantPlanChange(ctx, change); err != nil {
		return api.PlatformTenantSelfPlanChange{}, api.ErrInternal("could not record the plan change")
	}
	s.Host.Audit(ctx, "platform_tenant.plan_changed_by_tenant", acct.ID, map[string]any{"tenant_id": tenant.ID,
		"plan_id": target.ID, "kind": change.Kind, "via": via, "effective_from": change.EffectiveAt})
	return api.PlatformTenantSelfPlanChange{PlanID: target.ID, PlanName: target.Name, Kind: change.Kind, EffectiveFrom: change.EffectiveAt}, nil
}

// selfTenant resolves the tenant a tenant token names; on false it has
// written the problem.
func (s *Service) selfTenant(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool) {
	tenantID, ok := httpkit.PlatformTenantSelfID(w, r)
	if !ok || !s.Host.TenantsAllowed(w, acct) {
		return state.PlatformTenant{}, false
	}
	tenant, err := s.tenant(r.Context(), acct.ID, tenantID)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such platform tenant"))
		return state.PlatformTenant{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not load platform tenant"))
		return state.PlatformTenant{}, false
	}
	return tenant, true
}

// SelfPlan answers GET /v1/platform-tenant-self/plan.
func (s *Service) SelfPlan(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tenant, ok := s.selfTenant(w, r, acct)
	if !ok {
		return
	}
	s.writeSelfPlan(w, r, acct, tenant)
}

// writeSelfPlan answers a tenant's plan read, from its own token or an
// upgrade link.
func (s *Service) writeSelfPlan(w http.ResponseWriter, r *http.Request, acct state.Account, tenant state.PlatformTenant) {
	view, err := s.loadSelfServe(r.Context(), acct.ID, tenant)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not load the tenant's plan"))
		return
	}
	names, err := s.featureNames(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not load the plans' features"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, view.response(names))
}

// SelfChangePlan answers POST /v1/platform-tenant-self/plan-changes.
func (s *Service) SelfChangePlan(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tenant, ok := s.selfTenant(w, r, acct)
	if !ok {
		return
	}
	var req api.PlatformTenantSelfPlanChangeRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil || req.PlanID == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", "send {\"plan_id\": \"…\"}"))
		return
	}
	out, problem := s.changePlan(r.Context(), acct, tenant, req.PlanID, state.PlatformTenantPlanChangeViaAPI, time.Now())
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PlanChangeLease is how long a worker holds a due change before another
// replica may retry it.
const PlanChangeLease = 5 * time.Minute

// ApplyDuePlanChanges applies tenants' downgrades that fell due
// (ADR-20261219084814 §2), at most max of them. A change whose plan is no
// longer offered is cancelled; one that fails stays pending and is retried
// after its lease.
func (s *Service) ApplyDuePlanChanges(ctx context.Context, now time.Time, max int, log *slog.Logger) int {
	plans, changes, ok := s.selfServeStores()
	if !ok {
		return 0
	}
	applied := 0
	for range max {
		change, err := changes.ClaimDuePlatformTenantPlanChange(ctx, now, PlanChangeLease)
		if err != nil {
			if !errors.Is(err, state.ErrNotFound) && log != nil {
				log.WarnContext(ctx, "claim due tenant plan change", "err", err)
			}
			return applied
		}
		status, err := s.applyDue(ctx, plans, change)
		if err != nil {
			if log != nil {
				log.WarnContext(ctx, "apply tenant plan change", "err", err, "change_id", change.ID, "tenant_id", change.TenantID)
			}
			continue
		}
		if err := changes.ResolvePlatformTenantPlanChange(ctx, change.ID, status); err != nil && log != nil {
			log.WarnContext(ctx, "resolve tenant plan change", "err", err, "change_id", change.ID)
		}
		if status == state.PlatformTenantPlanChangeApplied {
			applied++
		}
	}
	return applied
}

func (s *Service) applyDue(ctx context.Context, plans state.PlatformTenantPlanStore, change state.PlatformTenantPlanChange) (string, error) {
	acct, err := s.Host.AccountByID(ctx, change.AccountID)
	if err != nil {
		return "", err
	}
	tenant, err := s.tenant(ctx, change.AccountID, change.TenantID)
	if errors.Is(err, state.ErrNotFound) {
		return state.PlatformTenantPlanChangeCancelled, nil
	}
	if err != nil {
		return "", err
	}
	plan, err := plans.GetPlatformTenantPlan(ctx, change.AccountID, change.PlanID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && plan.SelfServeRank == nil) {
		s.Host.Audit(ctx, "platform_tenant.plan_change_cancelled", acct.ID, map[string]any{"tenant_id": tenant.ID,
			"plan_id": change.PlanID, "reason": "plan no longer offered"})
		return state.PlatformTenantPlanChangeCancelled, nil
	}
	if err != nil {
		return "", err
	}
	if _, problem := s.assign(ctx, acct, tenant, plan, plans, state.PlatformTenantPlanSourceScheduled); problem != nil {
		return "", fmt.Errorf("assign plan: %s", problem.Detail)
	}
	return state.PlatformTenantPlanChangeApplied, nil
}
