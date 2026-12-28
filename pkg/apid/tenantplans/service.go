// Package tenantplans serves platform tenant plans (ADR-1307): reusable
// bundles of tenant card terms and a request budget. Assigning a plan
// creates the tenant's rate card from the next minute and sets its budget.
// Like the other apid domains (ADR-982), it reaches apid only through Host;
// apidserver keeps the route table.
package tenantplans

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

// Host is what tenant plans need from apid.
type Host interface {
	Store() state.Store
	// TenantsAllowed reports whether the account may use platform tenants;
	// on false it has written the problem.
	TenantsAllowed(w http.ResponseWriter, acct state.Account) bool
	// TenantByPath resolves the {id} tenant; on false it has written the
	// problem.
	TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool)
	// LoadApp resolves an app of the account by slug; on false it has
	// written the problem.
	LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool)
	// Actor names who made the request, "api:<key id>" or
	// "dashboard:<account>", and adds the audit fields that say so.
	Actor(r *http.Request, accountID string, fields map[string]any) string
	// CreateTenantRateCard validates, stores and audits a tenant card.
	CreateTenantRateCard(ctx context.Context, acct state.Account, tenantID string, req api.CreatePlatformTenantRateCardRequest) (state.PlatformTenantRateCard, *api.Problem)
	// SetTenantRequestBudget sets a tenant's request budget (ADR-240).
	SetTenantRequestBudget(ctx context.Context, acct state.Account, tenantID string, perMinute, perDay int64) error
	Audit(ctx context.Context, event, accountID string, fields map[string]any)
	// FlagsNamingTenantPlan lists enabled flags whose rules name the plan
	// (ADR-20261217171317 §1); ok is false when it cannot say.
	FlagsNamingTenantPlan(ctx context.Context, accountID, plan string) (flags []string, ok bool)
	// IsSignupPlan reports whether strangers who sign up on the account's
	// public agent page start on the plan (ADR-20261227203000).
	IsSignupPlan(ctx context.Context, accountID, planID string) (bool, error)
	// Released reports whether API monetization is released for the
	// account (ADR-20261018090210); upgrade links need it.
	Released(accountID string) bool
	// AccountByID loads an account for work outside a request: the
	// scheduled plan change worker and upgrade links.
	AccountByID(ctx context.Context, accountID string) (state.Account, error)
	// PublicOrigin is the https origin the hosted plan page is served from.
	PublicOrigin() string
	// ClientIP is the request's client address behind the trusted proxy.
	ClientIP(r *http.Request) string
}

// Service serves tenant plans.
type Service struct {
	Host Host
	// UpgradeKey signs tenant upgrade links (ADR-20261219084814 §4);
	// without it none is minted.
	UpgradeKey []byte
	limiter    pageLimiter
}

func (s *Service) store(w http.ResponseWriter, acct state.Account) (state.PlatformTenantPlanStore, bool) {
	if !s.Host.TenantsAllowed(w, acct) {
		return nil, false
	}
	store, ok := s.Host.Store().(state.PlatformTenantPlanStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("platform tenant plans are unavailable"))
	}
	return store, ok
}

func planResponse(p state.PlatformTenantPlan) api.PlatformTenantPlanResponse {
	out := api.PlatformTenantPlanResponse{ID: p.ID, Name: p.Name, Currency: p.Currency, PriceMillicentsPerUnit: p.PriceMillicentsPerUnit,
		IncludedUnitsPerMonth: p.IncludedUnitsPerMonth, RouteWeights: p.RouteWeights, Unit: p.Unit, TierMode: p.TierMode,
		BaseFeeMillicentsPerMonth: p.BaseFeeMillicentsPerMonth, MinimumMillicentsPerMonth: p.MinimumMillicentsPerMonth,
		ProrateMonthlyFees: p.ProrateMonthlyFees, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		AICustomerDailyTokenLimit: p.AICustomerDailyTokenLimit, AICustomerDailyCostLimitMillicents: p.AICustomerDailyCostLimitMillicents,
		AIMarkupBasisPoints: p.AIMarkupBasisPoints, SelfServeRank: p.SelfServeRank, Features: p.Features}
	if out.Unit == "" {
		out.Unit = state.PlatformTenantRateCardUnitRequest
	}
	if out.TierMode == "" {
		out.TierMode = state.RateCardTierModeGraduated
	}
	for _, tier := range p.Tiers {
		out.Tiers = append(out.Tiers, api.APIConsumerRateCardTier{UpTo: tier.UpTo, PriceMillicentsPerUnit: tier.PriceMillicentsPerUnit})
	}
	if p.MaxRequestsPerMinute != nil {
		out.RequestBudget = &api.PlatformTenantPlanBudget{MaxRequestsPerMinute: *p.MaxRequestsPerMinute, MaxRequestsPerDay: *p.MaxRequestsPerDay}
	}
	return out
}

func validation(detail string) *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid tenant plan", detail)
}

// planFromRequest checks a plan body like a tenant rate card.
func planFromRequest(req api.PlatformTenantPlanRequest, accountID string) (state.PlatformTenantPlan, *api.Problem) {
	p := state.PlatformTenantPlan{AccountID: accountID, Name: strings.TrimSpace(req.Name),
		Currency: strings.ToUpper(strings.TrimSpace(req.Currency)), PriceMillicentsPerUnit: req.PriceMillicentsPerUnit,
		IncludedUnitsPerMonth: req.IncludedUnitsPerMonth, RouteWeights: req.RouteWeights, Unit: req.Unit, TierMode: req.TierMode,
		BaseFeeMillicentsPerMonth: req.BaseFeeMillicentsPerMonth, MinimumMillicentsPerMonth: req.MinimumMillicentsPerMonth,
		ProrateMonthlyFees: req.ProrateMonthlyFees, AICustomerDailyTokenLimit: req.AICustomerDailyTokenLimit,
		AICustomerDailyCostLimitMillicents: req.AICustomerDailyCostLimitMillicents, AIMarkupBasisPoints: req.AIMarkupBasisPoints,
		SelfServeRank: req.SelfServeRank, Features: req.Features}
	for _, tier := range req.Tiers {
		p.Tiers = append(p.Tiers, state.APIConsumerRateCardTier{UpTo: tier.UpTo, PriceMillicentsPerUnit: tier.PriceMillicentsPerUnit})
	}
	if b := req.RequestBudget; b != nil {
		if b.MaxRequestsPerMinute < 0 || b.MaxRequestsPerMinute > api.MaxPlatformTenantRequestsPerMinute ||
			b.MaxRequestsPerDay < 0 || b.MaxRequestsPerDay > api.MaxPlatformTenantRequestsPerDay {
			return p, validation("request_budget ceilings must be non-negative and within the supported safety bounds")
		}
		perMinute, perDay := b.MaxRequestsPerMinute, b.MaxRequestsPerDay
		p.MaxRequestsPerMinute, p.MaxRequestsPerDay = &perMinute, &perDay
	}
	if err := state.ValidatePlatformTenantPlan(p); err != nil {
		return p, validation(strings.TrimPrefix(err.Error(), state.ErrInvalidArgument.Error()+": "))
	}
	return p, nil
}

func storeProblem(err error) *api.Problem {
	switch {
	case errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Plan name taken", "another tenant plan already uses this name")
	case errors.Is(err, state.ErrPlatformTenantPlanRankTaken):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Self-serve rank taken",
			"another tenant plan already has this self_serve_rank; ranks order the plans tenants may pick, so each is used once")
	case errors.Is(err, state.ErrPlatformTenantPlanLimit):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Too many tenant plans",
			fmt.Sprintf("an account keeps at most %d tenant plans", api.PlatformTenantPlansMax)).
			WithLimit(int64(api.PlatformTenantPlansMax), int64(api.PlatformTenantPlansMax))
	case errors.Is(err, state.ErrPlatformTenantFeatureUnknown):
		return unknownFeatureProblem(err)
	case errors.Is(err, state.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such tenant plan")
	case errors.Is(err, state.ErrInvalidArgument):
		return validation(err.Error())
	}
	return api.ErrInternal("could not store the tenant plan")
}

// CreatePlan creates a tenant plan.
func (s *Service) CreatePlan(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.store(w, acct)
	if !ok {
		return
	}
	var req api.PlatformTenantPlanRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	plan, problem := planFromRequest(req, acct.ID)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	created, err := store.CreatePlatformTenantPlan(r.Context(), plan)
	if err != nil {
		api.WriteProblem(w, storeProblem(err))
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant_plan.created", acct.ID, map[string]any{"plan_id": created.ID, "name": created.Name, "features": created.Features})
	httpkit.WriteJSON(w, http.StatusCreated, planResponse(created))
}

func (s *Service) ListPlans(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.store(w, acct)
	if !ok {
		return
	}
	plans, err := store.ListPlatformTenantPlans(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list tenant plans"))
		return
	}
	out := api.PlatformTenantPlanListResponse{Plans: make([]api.PlatformTenantPlanResponse, 0, len(plans))}
	for _, p := range plans {
		out.Plans = append(out.Plans, planResponse(p))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) GetPlan(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.store(w, acct)
	if !ok {
		return
	}
	plan, err := store.GetPlatformTenantPlan(r.Context(), acct.ID, r.PathValue("plan_id"))
	if err != nil {
		api.WriteProblem(w, storeProblem(err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, planResponse(plan))
}

// UpdatePlan replaces a plan's name and terms. Tenants already on it keep
// their cards until the plan is assigned again.
func (s *Service) UpdatePlan(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.store(w, acct)
	if !ok {
		return
	}
	req, present, err := decodePlanUpdate(r)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	plan, problem := planFromRequest(req, acct.ID)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	plan.ID = r.PathValue("plan_id")
	if problem := keepAbsentTerms(r.Context(), store, &plan, present); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.renameAllowed(r.Context(), store, acct.ID, plan); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.feeAllowed(r.Context(), acct.ID, plan); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	updated, err := store.UpdatePlatformTenantPlan(r.Context(), plan)
	if err != nil {
		api.WriteProblem(w, storeProblem(err))
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant_plan.updated", acct.ID, map[string]any{"plan_id": updated.ID, "name": updated.Name, "features": updated.Features})
	httpkit.WriteJSON(w, http.StatusOK, planResponse(updated))
}

// planKeptKeys are the plan's AI terms (ADR-20261218203421), its
// self-serve rank (ADR-20261219084814) and its features (ADR-20261221215854). A PUT that leaves one out keeps the
// stored value, so a client from before them does not clear them on a
// read-modify-write; an explicit null clears it.
var planKeptKeys = []string{"ai_customer_daily_token_limit", "ai_customer_daily_cost_limit_millicents", "ai_markup_basis_points",
	"self_serve_rank", "features"}

// decodePlanUpdate decodes a plan body and reports which top-level keys it
// carries.
func decodePlanUpdate(r *http.Request) (api.PlatformTenantPlanRequest, map[string]bool, error) {
	var raw json.RawMessage
	var req api.PlatformTenantPlanRequest
	if err := httpkit.DecodeJSON(r, &raw); err != nil {
		return req, nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, nil, err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return req, nil, err
	}
	present := make(map[string]bool, len(keys))
	for k := range keys {
		present[k] = true
	}
	return req, present, nil
}

// keepAbsentTerms copies the stored plan's kept terms the body left out
// and checks the plan again with them.
func keepAbsentTerms(ctx context.Context, store state.PlatformTenantPlanStore, plan *state.PlatformTenantPlan, present map[string]bool) *api.Problem {
	missing := false
	for _, k := range planKeptKeys {
		missing = missing || !present[k]
	}
	if !missing {
		return nil
	}
	prior, err := store.GetPlatformTenantPlan(ctx, plan.AccountID, plan.ID)
	if errors.Is(err, state.ErrNotFound) {
		return nil // the update reports a missing plan itself
	}
	if err != nil {
		return storeProblem(err)
	}
	if !present[planKeptKeys[0]] {
		plan.AICustomerDailyTokenLimit = prior.AICustomerDailyTokenLimit
	}
	if !present[planKeptKeys[1]] {
		plan.AICustomerDailyCostLimitMillicents = prior.AICustomerDailyCostLimitMillicents
	}
	if !present[planKeptKeys[2]] {
		plan.AIMarkupBasisPoints = prior.AIMarkupBasisPoints
	}
	if !present[planKeptKeys[3]] {
		plan.SelfServeRank = prior.SelfServeRank
	}
	if !present[planKeptKeys[4]] {
		plan.Features = prior.Features
	}
	if err := state.ValidatePlatformTenantPlan(*plan); err != nil {
		return validation(strings.TrimPrefix(err.Error(), state.ErrInvalidArgument.Error()+": "))
	}
	return nil
}

// renameAllowed refuses renaming a plan while a flag rule targets
// it by name: the rule would silently stop matching (ADR-20261217171317 §1).
func (s *Service) renameAllowed(ctx context.Context, store state.PlatformTenantPlanStore, accountID string, plan state.PlatformTenantPlan) *api.Problem {
	prior, err := store.GetPlatformTenantPlan(ctx, accountID, plan.ID)
	if errors.Is(err, state.ErrNotFound) {
		return nil // the update reports a missing plan itself
	}
	if err != nil {
		return api.ErrInternal("could not read the plan")
	}
	if prior.Name == plan.Name {
		return nil
	}
	named, ok := s.Host.FlagsNamingTenantPlan(ctx, accountID, prior.Name)
	if !ok {
		return api.ErrInternal("could not check flags that target this plan")
	}
	if len(named) == 0 {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Plan targeted by flags",
		fmt.Sprintf("flag rules target tenant plan %q by name (%s); change those rules before renaming it", prior.Name, strings.Join(named, ", ")))
}

func hasMonthlyFee(plan state.PlatformTenantPlan) bool {
	return plan.BaseFeeMillicentsPerMonth != 0 || plan.MinimumMillicentsPerMonth != 0
}

// feeAllowed refuses a monthly fee on the plan strangers sign up to: they have
// saved no card, and no sign-up would work any more.
func (s *Service) feeAllowed(ctx context.Context, accountID string, plan state.PlatformTenantPlan) *api.Problem {
	if !hasMonthlyFee(plan) {
		return nil
	}
	signup, err := s.Host.IsSignupPlan(ctx, accountID, plan.ID)
	if err != nil {
		return api.ErrInternal("could not check whether the plan is your agent page's sign-up plan")
	}
	if !signup {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeAgentSignupPlan, "Plan is for sign-ups",
		fmt.Sprintf("customers who sign up on your agent page start on plan %q and have saved no card, so it cannot get a monthly base fee or minimum; choose another sign-up plan first", plan.Name))
}

// AssignPlan creates the tenant's rate card from the plan, effective the
// next minute, stops the tenant's other priced units at that minute, sets
// the plan's request budget, and records the assignment.
func (s *Service) AssignPlan(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.store(w, acct)
	if !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	var req api.AssignPlatformTenantPlanRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	plan, err := store.GetPlatformTenantPlan(r.Context(), acct.ID, req.PlanID)
	if err != nil {
		api.WriteProblem(w, storeProblem(err))
		return
	}
	assignment, problem := s.assign(r.Context(), acct, tenant, plan, store, state.PlatformTenantPlanSourceOwner)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// The owner's assignment wins over a tenant's pending downgrade
	// (ADR-20261219084814 §2).
	if changes, ok := s.Host.Store().(state.PlatformTenantPlanChangeStore); ok {
		if err := changes.CancelPendingPlatformTenantPlanChange(r.Context(), acct.ID, tenant.ID); err != nil {
			api.WriteProblem(w, api.ErrInternal("plan assigned, but the tenant's pending plan change could not be cancelled; assign the plan again"))
			return
		}
	}
	httpkit.WriteJSON(w, http.StatusCreated, assignmentResponse(assignment, plan.Name))
}

// planStart is when an assigned plan's card starts: the next minute, or the
// minute after the tenant's latest card of another unit when that is later,
// so the free cards stopOtherUnits adds never share a minute with one. A
// card of the same unit already starting at that minute (a tenant upgrading
// twice within a minute, ADR-20261219084814) moves it a minute on, so the
// second assignment supersedes the first instead of colliding with it.
func (s *Service) planStart(ctx context.Context, acct state.Account, tenantID, unit string) (time.Time, *api.Problem) {
	start := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	cards, problem := s.tenantCards(ctx, acct, tenantID)
	if problem != nil {
		return start, problem
	}
	for moved := true; moved; {
		moved = false
		for _, card := range cards {
			same := billing.StreamUnit(card.Unit) == billing.StreamUnit(unit)
			if (!same && !card.EffectiveFrom.Before(start)) || (same && card.EffectiveFrom.Equal(start)) {
				start, moved = card.EffectiveFrom.Add(time.Minute), true
			}
		}
	}
	return start, nil
}

func (s *Service) tenantCards(ctx context.Context, acct state.Account, tenantID string) ([]state.PlatformTenantRateCard, *api.Problem) {
	store, ok := s.Host.Store().(state.PlatformTenantRateCardStore)
	if !ok {
		return nil, api.ErrInternal("platform tenant pricing is unavailable")
	}
	cards, err := store.ListPlatformTenantRateCards(ctx, acct.ID, tenantID)
	if err != nil {
		return nil, api.ErrInternal("could not load platform tenant rate cards")
	}
	return cards, nil
}

// stopOtherUnits stops the tenant's other priced units when a plan's card
// starts: a plan is the tenant's whole price, and each unit is its own
// price history (ADR-1319), so a free card of each other unit starts at the
// same minute.
func (s *Service) stopOtherUnits(ctx context.Context, acct state.Account, tenantID string, card state.PlatformTenantRateCard) *api.Problem {
	cards, problem := s.tenantCards(ctx, acct, tenantID)
	if problem != nil {
		return problem
	}
	units, streams := billing.TenantUnitStreams(cards)
	for _, unit := range units {
		if unit == billing.StreamUnit(card.Unit) {
			continue
		}
		var current *state.PlatformTenantRateCard
		for i, c := range streams[unit] {
			if !c.EffectiveFrom.After(card.EffectiveFrom) {
				current = &streams[unit][i]
			}
		}
		if current == nil || freeCard(*current) {
			continue
		}
		start := card.EffectiveFrom
		if _, problem := s.Host.CreateTenantRateCard(ctx, acct, tenantID, api.CreatePlatformTenantRateCardRequest{
			Currency: card.Currency, Unit: unit, EffectiveFrom: &start}); problem != nil {
			return problem
		}
	}
	return nil
}

// freeCard reports whether a card charges nothing.
func freeCard(c state.PlatformTenantRateCard) bool {
	if c.PriceMillicentsPerUnit != 0 || c.MonthlyFees() {
		return false
	}
	for _, tier := range c.Tiers {
		if tier.PriceMillicentsPerUnit != 0 {
			return false
		}
	}
	return true
}

// CheckSignupPlan refuses a plan strangers may not start on (ADR-20261227203000):
// a new customer has given no card, so it must not owe a monthly fee.
func (s *Service) CheckSignupPlan(ctx context.Context, acct state.Account, planID string) *api.Problem {
	_, _, problem := s.signupPlan(ctx, acct, planID)
	return problem
}

func (s *Service) signupPlan(ctx context.Context, acct state.Account, planID string) (state.PlatformTenantPlanStore, state.PlatformTenantPlan, *api.Problem) {
	store, ok := s.Host.Store().(state.PlatformTenantPlanStore)
	if !ok {
		return nil, state.PlatformTenantPlan{}, api.ErrInternal("platform tenant plans are unavailable")
	}
	plan, err := store.GetPlatformTenantPlan(ctx, acct.ID, planID)
	if err != nil {
		return store, plan, storeProblem(err)
	}
	if hasMonthlyFee(plan) {
		return store, plan, api.NewProblem(http.StatusConflict, api.CodeAgentSignupPlan, "Plan has a monthly fee",
			fmt.Sprintf("new customers have saved no card, so plan %q must have no monthly base fee or minimum; choose another plan for sign-ups", plan.Name))
	}
	return store, plan, nil
}

// AssignFirst puts a customer who signed up on its first plan, at once: its
// price card starts the next minute like every card, but the plan's agents
// must be there when the page opens. A tenant that has a plan keeps it.
func (s *Service) AssignFirst(ctx context.Context, acct state.Account, tenant state.PlatformTenant, planID string) *api.Problem {
	store, plan, problem := s.signupPlan(ctx, acct, planID)
	if problem != nil {
		return problem
	}
	had, err := store.ListPlatformTenantPlanAssignments(ctx, acct.ID, tenant.ID)
	if err != nil {
		return api.ErrInternal("could not list tenant plan assignments")
	}
	if len(had) > 0 {
		return nil
	}
	_, problem = s.assignFrom(ctx, acct, tenant, plan, store, state.PlatformTenantPlanSourceSelfServe, tenant.CreatedAt)
	return problem
}

func (s *Service) assign(ctx context.Context, acct state.Account, tenant state.PlatformTenant, plan state.PlatformTenantPlan,
	store state.PlatformTenantPlanStore, source string) (state.PlatformTenantPlanAssignment, *api.Problem) {
	return s.assignFrom(ctx, acct, tenant, plan, store, source, time.Time{})
}

// assignFrom assigns the plan from a time of its own; zero means with its card.
func (s *Service) assignFrom(ctx context.Context, acct state.Account, tenant state.PlatformTenant, plan state.PlatformTenantPlan,
	store state.PlatformTenantPlanStore, source string, from time.Time) (state.PlatformTenantPlanAssignment, *api.Problem) {
	cardReq := api.CreatePlatformTenantRateCardRequest{Currency: plan.Currency, PriceMillicentsPerUnit: plan.PriceMillicentsPerUnit,
		IncludedUnitsPerMonth: plan.IncludedUnitsPerMonth, RouteWeights: plan.RouteWeights, Unit: plan.Unit, TierMode: plan.TierMode,
		BaseFeeMillicentsPerMonth: plan.BaseFeeMillicentsPerMonth, MinimumMillicentsPerMonth: plan.MinimumMillicentsPerMonth,
		ProrateMonthlyFees: plan.ProrateMonthlyFees, AIMarkupBasisPoints: plan.AIMarkupBasisPoints}
	for _, tier := range plan.Tiers {
		cardReq.Tiers = append(cardReq.Tiers, api.APIConsumerRateCardTier{UpTo: tier.UpTo, PriceMillicentsPerUnit: tier.PriceMillicentsPerUnit})
	}
	start, problem := s.planStart(ctx, acct, tenant.ID, plan.Unit)
	if problem != nil {
		return state.PlatformTenantPlanAssignment{}, problem
	}
	cardReq.EffectiveFrom = &start
	card, problem := s.Host.CreateTenantRateCard(ctx, acct, tenant.ID, cardReq)
	if problem != nil {
		return state.PlatformTenantPlanAssignment{}, problem
	}
	if problem := s.stopOtherUnits(ctx, acct, tenant.ID, card); problem != nil {
		return state.PlatformTenantPlanAssignment{}, problem
	}
	if plan.MaxRequestsPerMinute != nil {
		if err := s.Host.SetTenantRequestBudget(ctx, acct, tenant.ID, *plan.MaxRequestsPerMinute, *plan.MaxRequestsPerDay); err != nil {
			return state.PlatformTenantPlanAssignment{}, api.ErrInternal("could not set the tenant's request budget; assign the plan again")
		}
	}
	if from.IsZero() {
		from = card.EffectiveFrom
	}
	assignment, err := store.RecordPlatformTenantPlanAssignment(ctx, state.PlatformTenantPlanAssignment{AccountID: acct.ID,
		TenantID: tenant.ID, PlanID: plan.ID, RateCardID: card.ID, EffectiveFrom: from, Source: source})
	if err != nil {
		return state.PlatformTenantPlanAssignment{}, storeProblem(err)
	}
	s.Host.Audit(ctx, "platform_tenant.plan_assigned", acct.ID, map[string]any{"tenant_id": tenant.ID, "plan_id": plan.ID,
		"rate_card_id": card.ID, "effective_from": from, "source": source})
	return assignment, nil
}

func assignmentResponse(a state.PlatformTenantPlanAssignment, planName string) api.PlatformTenantPlanAssignmentResponse {
	return api.PlatformTenantPlanAssignmentResponse{ID: a.ID, TenantID: a.TenantID, PlanID: a.PlanID, PlanName: planName,
		RateCardID: a.RateCardID, EffectiveFrom: a.EffectiveFrom, Source: a.Source, CreatedAt: a.CreatedAt}
}

// ListAssignments lists a tenant's plan assignments, newest first.
func (s *Service) ListAssignments(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.store(w, acct)
	if !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	assignments, err := store.ListPlatformTenantPlanAssignments(r.Context(), acct.ID, tenant.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list tenant plan assignments"))
		return
	}
	names := map[string]string{}
	if plans, err := store.ListPlatformTenantPlans(r.Context(), acct.ID); err == nil {
		for _, p := range plans {
			names[p.ID] = p.Name
		}
	}
	out := api.PlatformTenantPlanAssignmentListResponse{Assignments: make([]api.PlatformTenantPlanAssignmentResponse, 0, len(assignments))}
	for _, a := range assignments {
		out.Assignments = append(out.Assignments, assignmentResponse(a, names[a.PlanID]))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
