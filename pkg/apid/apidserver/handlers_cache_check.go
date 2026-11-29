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
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

type cacheCheckSender interface {
	AppHost(slug string) string
	CheckCache(context.Context, string, string, string, *url.URL) (routeprobe.CacheCheckResult, error)
}

type cacheCheckRequest struct {
	Host   string `json:"host"`
	Path   string `json:"path"`
	Method string `json:"method,omitempty"`
}

func (s *server) checkEdgeRuleCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	rule, err := s.store.GetEdgeRuleByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, state.ErrNotFound) || err == nil && (rule.AppID != app.ID || rule.AccountID != app.AccountID || rule.Kind != state.EdgeRuleKindCache) {
		s.notFound(w, "no such cache rule")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("cache rule"))
		return
	}
	if !rule.Enabled || rule.Mode == state.EdgeRuleModeLog || rule.EdgeRuleExpired(time.Now()) || rule.Action.Cache == nil {
		api.WriteProblem(w, cacheCheckValidation("enable an active cache rule before testing it"))
		return
	}
	var input cacheCheckRequest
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
	target, err := url.ParseRequestURI(input.Path)
	if err != nil || len(input.Path) > 4096 || !strings.HasPrefix(input.Path, "/") ||
		strings.HasPrefix(input.Path, "//") || strings.ContainsAny(input.Path, "#\\") ||
		target.IsAbs() || target.Host != "" || api.EdgeRuleMethodOverride(method, nil, target.RawQuery) != "" {
		api.WriteProblem(w, cacheCheckValidation("enter a concrete path and optional query string without a fragment or method override"))
		return
	}
	if matches, err := api.MatchEdgeRulePath(rule.MatchPath, api.NormalizeEdgeRequestPath(target.Path)); err != nil || !matches {
		api.WriteProblem(w, cacheCheckValidation("the requested path must match this cache rule"))
		return
	}
	sender, ok := s.routeProbes.(cacheCheckSender)
	if !ok || !s.routeProbes.Configured() {
		api.WriteProblem(w, api.ErrCapacity("cache route checks"))
		return
	}
	host := strings.ToLower(strings.TrimSpace(input.Host))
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
