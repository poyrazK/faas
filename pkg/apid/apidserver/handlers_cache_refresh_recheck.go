package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (s *server) loadConfirmedCacheRefreshReceipt(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.ResponseCachePublication, bool) {
	w.Header().Set("Cache-Control", "no-store")
	app, ruleID, ok := s.cacheRefreshReceiptTarget(w, r, acct)
	if !ok {
		return app, state.ResponseCachePublication{}, false
	}
	id, err := uuid.Parse(r.PathValue("receipt_id"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("receipt_id must be a UUID"))
		return app, state.ResponseCachePublication{}, false
	}
	ctx := r.Context()
	reader, ok := optional.As[interface {
		GetResponseCachePublication(context.Context, string, string, string) (state.ResponseCachePublication, error)
	}](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("cache refresh receipt"))
		return app, state.ResponseCachePublication{}, false
	}
	publish, err := reader.GetResponseCachePublication(ctx, app.ID, ruleID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no cache refresh receipt")
		return app, state.ResponseCachePublication{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("cache refresh receipt"))
		return app, state.ResponseCachePublication{}, false
	}
	if publish.State != "active" || publish.ConfirmedAt.IsZero() || !api.ValidCacheRefreshReleaseID(publish.ExpectedReleaseID) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Confirmed cache publish required", "Choose a confirmed publish with a verified content version."))
		return app, state.ResponseCachePublication{}, false
	}
	if app.Visibility == api.AppVisibilityInternal || publish.Host == "" {
		api.WriteProblem(w, cacheCheckValidation("choose a public production hostname"))
		return app, state.ResponseCachePublication{}, false
	}
	return app, publish, true
}

// Leave time for decoding and delivering the response within the SDK budget.
const cacheRefreshRecheckServerTimeout = api.CacheRefreshRecheckTimeout - 3*time.Second

func (s *server) recheckCacheRefresh(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), cacheRefreshRecheckServerTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	app, publish, ok := s.loadConfirmedCacheRefreshReceipt(w, r, acct)
	if !ok {
		return
	}
	var request api.CacheRefreshRecheckRequest
	if err := decodeJSONSized(r, &request, 8<<10); err != nil || request.Path == "" {
		api.WriteProblem(w, cacheCheckValidation("select one route from this receipt"))
		return
	}
	input, problem := s.validateCacheRefreshReceiptPath(ctx, app, publish, request.Path)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	checkedAt := time.Now().UTC()
	gateways, detail := s.inspectCacheAcrossGateways(ctx, app, input.RuleID, input.CacheInspectRequest)
	if detail != "" {
		api.WriteProblem(w, api.ErrCapacity(detail))
		return
	}
	writeJSON(w, http.StatusOK, api.CacheRefreshRecheckResult{
		ReceiptID: publish.ID, Host: input.Host, Path: input.Path,
		ExpectedContentVersion: publish.ExpectedReleaseID, CheckedAt: checkedAt, Gateways: gateways,
	})
}

func (s *server) recheckAllCacheRefreshRoutes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	ctx, cancel := context.WithTimeout(r.Context(), cacheRefreshRecheckServerTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	app, publish, ok := s.loadConfirmedCacheRefreshReceipt(w, r, acct)
	if !ok {
		return
	}
	routes := publish.Routes()
	if len(routes) < 2 || len(routes) > api.CacheRefreshMaxRoutes {
		api.WriteProblem(w, cacheCheckValidation("choose a confirmed grouped publish"))
		return
	}

	run := api.CacheRefreshGroupRecheckResult{
		ReceiptID: publish.ID, Host: publish.Host, ExpectedContentVersion: publish.ExpectedReleaseID,
		CheckedAt: time.Now().UTC(), Routes: make([]api.CacheRefreshRouteRecheckResult, len(routes)),
	}
	validationCtx, cancelValidation := context.WithTimeout(ctx, cacheInspectionTimeout)
	defer cancelValidation()
	var inputs []api.CacheInspectControlRequest
	var indexes []int
	for i, route := range routes {
		run.Routes[i].Path = route.Path
		input, problem := s.validateCacheRefreshReceiptRoute(validationCtx, app, publish.Host, route)
		if problem != nil {
			run.Routes[i].Retryable = problem.Code == api.CodeCapacity
			run.Routes[i].Detail = problem.Detail
			if run.Routes[i].Detail == "" {
				run.Routes[i].Detail = problem.Title
			}
			continue
		}
		inputs = append(inputs, input)
		indexes = append(indexes, i)
	}
	cancelValidation()
	if len(inputs) > 0 {
		roster, err := s.cacheInspectionTargets(ctx)
		detail := cacheInspectionDiscoveryDetail(err)
		var results [][]api.CacheSavedCheckGatewayResult
		if err == nil && len(roster.targets) > 0 {
			results, detail = s.inspectCacheFleet(ctx, roster, app.Slug, inputs)
		}
		for offset, i := range indexes {
			if detail != "" {
				run.Routes[i].Detail = detail
				run.Routes[i].Retryable = true
			} else {
				run.Routes[i].Gateways = results[offset]
			}
		}
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *server) validateCacheRefreshReceiptPath(ctx context.Context, app state.App, publish state.ResponseCachePublication, path string) (api.CacheInspectControlRequest, *api.Problem) {
	for _, route := range publish.Routes() {
		if route.Path == path {
			return s.validateCacheRefreshReceiptRoute(ctx, app, publish.Host, route)
		}
	}
	return api.CacheInspectControlRequest{}, cacheCheckValidation("select one route from this receipt")
}

func (s *server) validateCacheRefreshReceiptRoute(ctx context.Context, app state.App, host string, route state.ResponseCachePublicationRoute) (api.CacheInspectControlRequest, *api.Problem) {
	rule, problem := s.findCacheCheckRule(ctx, app, route.RuleID)
	input := api.CacheInspectRequest{Host: host, Path: route.Path}
	if problem == nil {
		problem = s.validateCacheInspection(ctx, app, rule, &input)
	}
	return api.CacheInspectControlRequest{CacheInspectRequest: input, AppID: app.ID, RuleID: rule.ID}, problem
}
