package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type cacheCheckSender interface {
	AppHost(slug string) string
	CheckCache(context.Context, string, string, string, *url.URL) (api.CacheCheckResult, error)
}

func (s *server) checkEdgeRuleCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, rule, ok := s.cacheCheckRule(w, r, acct)
	if !ok {
		return
	}
	var input api.CacheCheckRequest
	if err := decodeJSONSized(r, &input, 12<<10); err != nil {
		api.WriteProblem(w, cacheCheckValidation("send a hostname, a path, and an optional GET or HEAD method"))
		return
	}
	method := strings.ToUpper(strings.TrimSpace(input.Method))
	if method == "" {
		method = http.MethodGet
	}
	if !cacheCheckMethodAllowed(rule, method) {
		api.WriteProblem(w, cacheCheckValidation("choose GET or HEAD as allowed by this cache rule"))
		return
	}
	target, problem := cacheCheckRulePath(rule, input.Path, method)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.runLiveCacheCheck(w, r, app, rule, input.Host, method, target)
}

func (s *server) cacheCheckRule(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.EdgeRule, bool) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return state.App{}, state.EdgeRule{}, false
	}
	rule, problem := s.findCacheCheckRule(r.Context(), app, r.PathValue("id"))
	if problem != nil {
		api.WriteProblem(w, problem)
		return state.App{}, state.EdgeRule{}, false
	}
	return app, rule, true
}

func (s *server) findCacheCheckRule(ctx context.Context, app state.App, id string) (state.EdgeRule, *api.Problem) {
	rule, err := s.store.GetEdgeRuleByID(ctx, id)
	if errors.Is(err, state.ErrNotFound) || err == nil && (rule.AppID != app.ID || rule.AccountID != app.AccountID || rule.Kind != state.EdgeRuleKindCache) {
		return state.EdgeRule{}, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such cache rule")
	}
	if err != nil {
		return state.EdgeRule{}, api.ErrCapacity("cache rule")
	}
	if !rule.Enabled || rule.Mode == state.EdgeRuleModeLog || rule.EdgeRuleExpired(time.Now()) || rule.Action.Cache == nil {
		return state.EdgeRule{}, cacheCheckValidation("enable an active cache rule before testing it")
	}
	return rule, nil
}

func cacheCheckRulePath(rule state.EdgeRule, path, method string) (*url.URL, *api.Problem) {
	target, err := api.ParseCacheCheckPath(path, method)
	if err != nil {
		return nil, cacheCheckValidation("enter a concrete path and optional query string without a fragment or method override")
	}
	if matches, err := api.MatchEdgeRulePath(rule.MatchPath, api.NormalizeEdgeRequestPath(target.Path)); err != nil || !matches {
		return nil, cacheCheckValidation("the requested path must match this cache rule")
	}
	return target, nil
}

func (s *server) runLiveCacheCheck(w http.ResponseWriter, r *http.Request, app state.App, rule state.EdgeRule, requestedHost, method string, target *url.URL) {
	sender, ok := s.routeProbes.(cacheCheckSender)
	if !ok || !s.routeProbes.Configured() {
		api.WriteProblem(w, api.ErrCapacity("cache route checks"))
		return
	}
	host := strings.ToLower(strings.TrimSpace(requestedHost))
	if host == "" {
		host = sender.AppHost(app.Slug)
	}
	if rule.MatchHost != "@app" && !api.EdgeRuleHostMatches(rule.MatchHost, host) {
		api.WriteProblem(w, cacheCheckValidation("the hostname must match this cache rule"))
		return
	}
	if host != sender.AppHost(app.Slug) {
		domain, err := s.store.DomainByName(r.Context(), host)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrCapacity("hostname verification"))
			return
		}
		if err != nil || domain.AppID != app.ID || !domain.Verified() {
			api.WriteProblem(w, cacheCheckValidation("choose this app’s Gregale hostname or a verified custom domain attached to this app"))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.RouteHealthProbeRequestTimeout)
	defer cancel()
	result, err := sender.CheckCache(ctx, host, rule.ID, method, target)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeBadGateway, "Cache check unavailable", "Gregale could not complete the request to the app’s gateway. Try again."))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func cacheCheckValidation(detail string) *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Validation failed", detail)
}

func cacheCheckMethodAllowed(rule state.EdgeRule, method string) bool {
	return (method == http.MethodGet || method == http.MethodHead) &&
		(len(rule.MatchMethods) == 0 || slices.Contains(rule.MatchMethods, method)) &&
		(len(rule.Action.Cache.Methods) == 0 || slices.Contains(rule.Action.Cache.Methods, method))
}
