package apidserver

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/state"
)

const cacheInspectionTimeout = 8 * time.Second

func (s *server) inspectEdgeRuleCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, rule, ok := s.cacheCheckRule(w, r, acct)
	if !ok {
		return
	}
	var input api.CacheInspectRequest
	if err := decodeJSONSized(r, &input, api.CacheInspectRequestMaxBytes); err != nil {
		api.WriteProblem(w, cacheCheckValidation("send a hostname and a concrete public GET path"))
		return
	}
	if problem := s.validateCacheInspection(r.Context(), app, rule, &input); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, s.inspectCacheMetadata(r.Context(), app, rule.ID, input))
}

func (s *server) validateCacheInspection(ctx context.Context, app state.App, rule state.EdgeRule, input *api.CacheInspectRequest) *api.Problem {
	if !cacheCheckMethodAllowed(rule, http.MethodGet) {
		return cacheCheckValidation("choose an active cache rule that serves GET requests")
	}
	if _, problem := cacheCheckRulePath(rule, input.Path, http.MethodGet); problem != nil {
		return problem
	}
	input.Host = strings.ToLower(strings.TrimSpace(input.Host))
	if input.Host == "" {
		input.Host = appHostForDomain(app.Slug, s.domain)
	}
	return s.cacheRefreshHost(ctx, app, rule, input.Host, true)
}

func (s *server) inspectCacheMetadata(ctx context.Context, app state.App, ruleID string, input api.CacheInspectRequest) api.CacheInspectResult {
	return responsecheck.InspectCache(ctx, s.gatewayControlURL(ctx), app.Slug, api.CacheInspectControlRequest{
		CacheInspectRequest: input, AppID: app.ID, RuleID: ruleID,
	})
}

func (s *server) inspectCacheAcrossGateways(ctx context.Context, app state.App, ruleID string, input api.CacheInspectRequest) []api.CacheSavedCheckGatewayResult {
	// Bound discovery separately so the probe scheduler can apply its
	// roster-dependent budget within the caller's deadline.
	discoveryCtx, cancel := context.WithTimeout(ctx, cacheInspectionTimeout)
	targets, err := s.cacheInspectionTargets(discoveryCtx)
	cancel()
	if err != nil || len(targets) == 0 {
		return nil
	}
	return responsecheck.InspectCacheGateways(ctx, targets, app.Slug, api.CacheInspectControlRequest{
		CacheInspectRequest: input, AppID: app.ID, RuleID: ruleID,
	})
}
