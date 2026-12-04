package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/state"
)

const cacheInspectionTimeout = 8 * time.Second
const cacheInspectionRosterChangedDetail = "The serving gateway roster changed during the check. Try again."
const cacheInspectionRosterSettlingDetail = "The public edge may still use the previous gateway roster. Try again after it has settled."
const cacheInspectionEdgeLeaseUnavailableDetail = "Public edge inventory leases could not be verified across the fleet. Try again after the edge rollout is complete."

func cacheInspectionDiscoveryDetail(err error) string {
	if errors.Is(err, errCacheInspectionRosterSettling) {
		return cacheInspectionRosterSettlingDetail
	}
	if errors.Is(err, errCacheInspectionEdgeLeaseUnavailable) {
		return cacheInspectionEdgeLeaseUnavailableDetail
	}
	return api.CacheRefreshGatewayDiscoveryDetail
}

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

func (s *server) inspectCacheAcrossGateways(ctx context.Context, app state.App, ruleID string, input api.CacheInspectRequest) ([]api.CacheSavedCheckGatewayResult, string) {
	// Bound discovery separately so the probe scheduler can apply its
	// roster-dependent budget within the caller's deadline.
	discoveryCtx, cancel := context.WithTimeout(ctx, cacheInspectionTimeout)
	roster, err := s.cacheInspectionTargets(discoveryCtx)
	cancel()
	if err != nil || len(roster.targets) == 0 {
		return nil, cacheInspectionDiscoveryDetail(err)
	}
	results, detail := s.inspectCacheFleet(ctx, roster, app.Slug, []api.CacheInspectControlRequest{{
		CacheInspectRequest: input, AppID: app.ID, RuleID: ruleID,
	}})
	if detail != "" {
		return nil, detail
	}
	return results[0], ""
}

func (s *server) inspectCacheFleet(ctx context.Context, roster cacheInspectionRoster, slug string, inputs []api.CacheInspectControlRequest) ([][]api.CacheSavedCheckGatewayResult, string) {
	var detail string
	results := responsecheck.InspectCacheGatewayBatch(ctx, roster.targets, slug, inputs, func(ctx context.Context) bool {
		if !s.gatewaydControlFromRegistry {
			return true
		}
		discoveryCtx, cancel := context.WithTimeout(ctx, cacheInspectionTimeout)
		defer cancel()
		latest, err := s.cacheInspectionTargets(discoveryCtx)
		if err != nil {
			detail = cacheInspectionDiscoveryDetail(err)
		} else if latest.generation != roster.generation || !sameCacheInspectionRoster(roster.targets, latest.targets) {
			detail = cacheInspectionRosterChangedDetail
		}
		return detail == ""
	})
	return results, detail
}

func sameCacheInspectionRoster(before, after []responsecheck.CacheInspectionTarget) bool {
	if len(before) != len(after) {
		return false
	}
	remaining := make(map[string]string, len(before))
	for _, target := range before {
		remaining[target.GatewayID] = target.URL
	}
	for _, target := range after {
		if endpoint, found := remaining[target.GatewayID]; !found || endpoint != target.URL {
			return false
		}
		delete(remaining, target.GatewayID)
	}
	return true
}
