package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/edgerules"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

type cacheDeployPlanStore interface {
	cachePublicationStore
	GetCacheDeployPlan(context.Context, string) (api.CacheDeployPlan, error)
	SaveCacheDeployPlan(context.Context, string, api.CacheDeployPlan, []state.ResponseCachePublicationRoute) error
	GetCacheDeploymentPublicationReceipt(context.Context, string, string, string) (state.ResponseCachePublication, error)
	RetryCacheDeploymentPublication(context.Context, string, string, string) (state.ResponseCachePublication, error)
}

type cacheWakeRefillControlStore interface {
	SetCacheWakeRefillPause(context.Context, string, string, bool) (api.CacheDeployPlan, error)
	ListCacheWakeRefillEvidence(context.Context, string) (map[string]api.CacheWakeRefillEvidence, error)
}

func (s *server) cacheDeployApp(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, cacheDeployPlanStore, bool) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return app, nil, false
	}
	if acct.Plan == api.PlanFree {
		api.WriteProblem(w, api.ErrPlanFeatureGated("declarative-response-caching", acct.Plan))
		return app, nil, false
	}
	store, ok := optional.As[cacheDeployPlanStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("automatic cache refresh"))
	}
	return app, store, ok
}

func (s *server) getCacheDeployPlan(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.cacheDeployApp(w, r, acct)
	if !ok {
		return
	}
	plan, err := store.GetCacheDeployPlan(r.Context(), app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("automatic cache refresh"))
		return
	}
	if refill, ok := store.(cacheWakeRefillControlStore); ok && plan.RefillAfterWake {
		ctx, cancel := context.WithTimeout(r.Context(), 750*time.Millisecond)
		plan.WakeRefillEvidence, _ = refill.ListCacheWakeRefillEvidence(ctx, app.ID)
		cancel()
	}
	if value := r.URL.Query().Get("refill_impact_rule_id"); value != "" {
		parsed, err := uuid.Parse(value)
		if err != nil {
			api.WriteProblem(w, cacheCheckValidation("use a cache rule ID for the pause comparison"))
			return
		}
		ruleID := parsed.String()
		if !plan.RefillAfterWake || !plan.WakeRefillControls[ruleID].Paused {
			s.notFound(w, "no active after-wake pause for this rule")
			return
		}
		rule, err := s.store.GetEdgeRuleByID(r.Context(), ruleID)
		if err != nil || rule.AppID != app.ID || rule.AccountID != app.AccountID {
			s.notFound(w, "no active after-wake pause for this rule")
			return
		}
		plan.WakeRefillImpact = edgerules.CacheWakeRefillPauseImpact(r.Context(), s.promqlClient, app.ID, ruleID, plan, rule.UpdatedAt, time.Now())
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *server) setCacheDeployPlan(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.cacheDeployApp(w, r, acct)
	if !ok {
		return
	}
	var input struct {
		api.CacheDeployPlan
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSONSized(r, &input, 4<<10); err != nil || input.Enabled == nil {
		api.WriteProblem(w, api.ErrValidation("supply an enabled flag and, when enabled, a group of cache rule IDs"))
		return
	}
	plan := input.CacheDeployPlan
	var routes []state.ResponseCachePublicationRoute
	if *input.Enabled {
		plan.Enabled = true
		switch plan.CanaryPreparationPolicy {
		case "", api.CanaryCachePolicyHold, api.CanaryCachePolicyRegularRefresh:
		default:
			api.WriteProblem(w, api.ErrValidation("choose hold or regular_refresh for canary cache preparation"))
			return
		}
		var problem *api.Problem
		routes, problem = s.cacheDeploymentPlanRoutes(r.Context(), app, &plan)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if problem := s.validateCacheDeployChannels(r.Context(), app.AccountID, &plan); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	} else {
		plan = api.CacheDeployPlan{}
	}
	if err := store.SaveCacheDeployPlan(r.Context(), app.ID, plan, routes); err != nil {
		api.WriteProblem(w, api.ErrCapacity("automatic cache refresh"))
		return
	}
	saved, err := store.GetCacheDeployPlan(r.Context(), app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("automatic cache refresh"))
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *server) setCacheWakeRefillPause(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.cacheDeployApp(w, r, acct)
	if !ok {
		return
	}
	refill, ok := store.(cacheWakeRefillControlStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("after-wake refill controls"))
		return
	}
	var input struct {
		RuleID string `json:"rule_id"`
		Paused *bool  `json:"paused"`
	}
	if err := decodeJSONSized(r, &input, 1<<10); err != nil || input.Paused == nil {
		api.WriteProblem(w, cacheCheckValidation("supply a cache rule ID and a paused flag"))
		return
	}
	id, err := uuid.Parse(input.RuleID)
	if err != nil {
		api.WriteProblem(w, cacheCheckValidation("use a valid cache rule ID"))
		return
	}
	plan, err := refill.SetCacheWakeRefillPause(r.Context(), app.ID, id.String(), *input.Paused)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "this rule is outside the active after-wake refill plan")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("after-wake refill controls"))
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *server) cacheDeploymentPlanRoutes(ctx context.Context, app state.App, plan *api.CacheDeployPlan) ([]state.ResponseCachePublicationRoute, *api.Problem) {
	if app.Visibility == api.AppVisibilityInternal || len(plan.RuleIDs) < 1 || len(plan.RuleIDs) > api.CacheRefreshMaxRoutes {
		return nil, cacheCheckValidation("select up to five active public cache rules for this app")
	}
	if _, err := uuid.Parse(plan.RuleIDs[0]); err != nil || len(plan.RuleIDs[0]) != 32 && len(plan.RuleIDs[0]) != 36 {
		return nil, cacheCheckValidation("use a valid UUID for each cache rule")
	}
	rule, err := s.store.GetEdgeRuleByID(ctx, plan.RuleIDs[0])
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return nil, api.ErrCapacity("cache rule")
	}
	if err != nil || rule.AppID != app.ID || rule.AccountID != app.AccountID || rule.Kind != state.EdgeRuleKindCache ||
		!validCacheRefreshRule(rule, time.Now()) {
		return nil, cacheCheckValidation("select a public cache rule for one exact GET path")
	}
	plan.Host = strings.ToLower(strings.TrimSpace(plan.Host))
	if plan.Host == "" {
		plan.Host = appHostForDomain(app.Slug, s.domain)
	}
	if len(plan.Host) > 253 {
		return nil, cacheCheckValidation("use an exact verified production hostname")
	}
	if problem := s.cacheRefreshHost(ctx, app, rule, plan.Host, true); problem != nil {
		return nil, problem
	}
	additional, problem := s.cacheRefreshAdditionalRoutes(ctx, app, rule, plan.Host, plan.RuleIDs[1:])
	if problem != nil {
		return nil, problem
	}
	routes := append([]state.ResponseCachePublicationRoute{{
		RuleID: rule.ID, Path: rule.MatchPath, RuleUpdatedAt: rule.UpdatedAt,
	}}, additional...)
	plan.RuleIDs = make([]string, len(routes))
	for i, route := range routes {
		plan.RuleIDs[i] = route.RuleID
	}
	return routes, nil
}

func (s *server) validateCacheDeployChannels(ctx context.Context, accountID string, plan *api.CacheDeployPlan) *api.Problem {
	channels := plan.NotificationChannelIDs
	if len(channels) == 0 {
		return nil
	}
	if len(channels) > api.ReleaseApprovalNotifyChannelsMax {
		return cacheCheckValidation("select up to five Slack or email channels")
	}
	store, ok := s.store.(state.NotificationChannelStore)
	if !ok {
		return api.ErrCapacity("notification channels")
	}
	seen := make(map[uuid.UUID]bool, len(channels))
	for i, value := range channels {
		id, err := uuid.Parse(value)
		if err != nil || seen[id] {
			return cacheCheckValidation("select distinct Slack or email channels belonging to this account")
		}
		seen[id] = true
		channel, err := store.GetNotificationChannel(ctx, accountID, id.String())
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return api.ErrCapacity("notification channels")
		}
		if err != nil || (channel.Kind != "slack" && channel.Kind != "email") {
			return cacheCheckValidation("select Slack or email channels belonging to this account")
		}
		channels[i] = channel.ID
	}
	return nil
}

func (s *server) getDeploymentCacheRefresh(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.cacheDeployApp(w, r, acct)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("deployment"))
	if err != nil {
		s.notFound(w, "no cache refresh for this deployment")
		return
	}
	receipt := r.URL.Query().Get("receipt_id")
	if receipt != "" {
		if _, err := uuid.Parse(receipt); err != nil {
			s.notFound(w, "no cache refresh for this deployment")
			return
		}
	}
	p, err := store.GetCacheDeploymentPublicationReceipt(r.Context(), app.ID, id.String(), receipt)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no cache refresh for this deployment")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("automatic cache refresh"))
		return
	}
	var rule state.EdgeRule
	if p.State == "active" && p.TargetDeploymentID != "" {
		rule, err = s.store.GetEdgeRuleByID(r.Context(), p.RuleID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrCapacity("cache rule"))
			return
		}
	}
	s.writeCacheRefreshReceipt(w, r, store, app, rule, p)
}

func (s *server) retryDeploymentCacheRefresh(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.cacheDeployApp(w, r, acct)
	if !ok {
		return
	}
	deployment, err := uuid.Parse(r.PathValue("deployment"))
	if err != nil {
		s.notFound(w, "no cache refresh for this deployment")
		return
	}
	var input api.RetryDeploymentCacheRefreshRequest
	if err := decodeJSONSized(r, &input, 1<<10); err != nil {
		api.WriteProblem(w, api.ErrValidation("supply the failed refresh receipt ID"))
		return
	}
	receipt, err := uuid.Parse(input.ReceiptID)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("supply the failed refresh receipt ID"))
		return
	}
	p, err := store.RetryCacheDeploymentPublication(r.Context(), app.ID, deployment.String(), receipt.String())
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no cache refresh for this deployment")
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Cache refresh cannot be retried", "Check that this deployment still serves all production traffic, its refresh plan is current, and no overlapping refresh is running."))
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("automatic cache refresh"))
	default:
		writeJSON(w, http.StatusAccepted, p.Receipt())
	}
}
