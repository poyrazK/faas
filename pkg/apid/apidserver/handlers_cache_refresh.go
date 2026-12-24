package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

type cachePublicationStore interface {
	CreateResponseCachePublication(context.Context, state.ResponseCachePublication) (state.ResponseCachePublication, error)
	GetResponseCachePublication(context.Context, string, string, string) (state.ResponseCachePublication, error)
	ResponseCachePublicationUndoInfo(context.Context, string) (*api.CacheRefreshUndo, error)
	UndoResponseCachePublication(context.Context, state.ResponseCachePublication) (state.ResponseCachePublication, error)
	CachePublicationCurrent(context.Context, int64) (bool, error)
	CachePublicationFleetReady(context.Context) (bool, error)
	CachePublicationGroupFleetReady(context.Context) (bool, error)
	CachePublicationGatewayProgress(context.Context, int64) (api.RuntimePolicyComponentStatus, error)
}

func (s *server) cacheRefreshApp(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return app, false
	}
	if acct.Plan == api.PlanFree {
		api.WriteProblem(w, api.ErrPlanFeatureGated("declarative-response-caching", acct.Plan))
		return app, false
	}
	return app, true
}

func (s *server) cacheRefreshRule(ctx context.Context, app state.App, id string) (state.EdgeRule, error) {
	rule, err := s.store.GetEdgeRuleByID(ctx, id)
	if err == nil && (rule.AppID != app.ID || rule.AccountID != app.AccountID || rule.Kind != state.EdgeRuleKindCache) {
		return state.EdgeRule{}, state.ErrNotFound
	}
	return rule, err
}

func (s *server) cacheRefreshTarget(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.EdgeRule, bool) {
	app, ok := s.cacheRefreshApp(w, r, acct)
	if !ok {
		return app, state.EdgeRule{}, false
	}
	rule, err := s.cacheRefreshRule(r.Context(), app, r.PathValue("id"))
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such cache rule")
		return app, rule, false
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("cache rule"))
		return app, rule, false
	default:
		return app, rule, true
	}
}

// Receipt membership remains valid after a cache rule is deleted.
func (s *server) cacheRefreshReceiptTarget(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, string, bool) {
	app, ok := s.cacheRefreshApp(w, r, acct)
	if !ok {
		return app, "", false
	}
	ruleID := r.PathValue("id")
	if _, err := uuid.Parse(ruleID); err != nil {
		s.notFound(w, "no such cache rule")
		return app, "", false
	}
	return app, ruleID, true
}

func validCacheRefreshRule(rule state.EdgeRule, now time.Time) bool {
	a := rule.Action.Cache
	p := rule.MatchPath
	u, err := url.ParseRequestURI(p)
	return rule.Enabled && rule.Mode != state.EdgeRuleModeLog && !rule.EdgeRuleExpired(now) &&
		a != nil && a.MaxAgeSeconds > 0 && len(a.VaryOn) == 0 && cacheCheckMethodAllowed(rule, http.MethodGet) &&
		rule.Match == nil && len(rule.MatchHeaders) == 0 && err == nil && len(p) <= api.CachePurgeGlobMaxBytes &&
		strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") &&
		!strings.ContainsAny(p, "*?[]\\#%") && u.EscapedPath() == p && api.NormalizeEdgeRequestPath(p) == p
}

func (s *server) createCacheRefresh(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, rule, ok := s.cacheRefreshTarget(w, r, acct)
	if !ok {
		return
	}
	if app.Visibility == api.AppVisibilityInternal || !validCacheRefreshRule(rule, time.Now()) {
		api.WriteProblem(w, cacheCheckValidation("refresh on publish requires an active, public cache rule for one exact GET path with a positive freshness window and no request variants"))
		return
	}
	var input api.CacheRefreshRequest
	if err := decodeJSONSized(r, &input, 4<<10); err != nil {
		api.WriteProblem(w, cacheCheckValidation("send cache publish options or an undo receipt ID"))
		return
	}
	if input.UndoReceiptID != nil {
		if input.Host != "" || input.AllowWake || len(input.AdditionalRuleIDs) != 0 || input.ExpectedReleaseID != "" || input.RetainPrevious {
			api.WriteProblem(w, cacheCheckValidation("send only undo_receipt_id when undoing a publish"))
			return
		}
		s.undoCacheRefresh(w, r, app, rule, *input.UndoReceiptID)
		return
	}
	if input.ExpectedReleaseID != "" && !api.ValidCacheRefreshReleaseID(input.ExpectedReleaseID) {
		api.WriteProblem(w, cacheCheckValidation("use up to 128 visible ASCII characters without spaces or commas for the expected release ID"))
		return
	}
	if input.RetainPrevious && input.ExpectedReleaseID == "" {
		api.WriteProblem(w, cacheCheckValidation("enter an expected release ID to enable undo"))
		return
	}
	defaultHost := appHostForDomain(app.Slug, s.domain)
	host := strings.ToLower(strings.TrimSpace(input.Host))
	if host == "" {
		host = defaultHost
	}
	if prob := s.cacheRefreshHost(r.Context(), app, rule, host, false); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	additional, prob := s.cacheRefreshAdditionalRoutes(r.Context(), app, rule, host, input.AdditionalRuleIDs)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	store, ok := optional.As[cachePublicationStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("cache refresh on publish"))
		return
	}
	ready, err := store.CachePublicationFleetReady(r.Context())
	if err == nil && ready && len(additional) > 0 {
		ready, err = store.CachePublicationGroupFleetReady(r.Context())
	}
	if err != nil || !ready {
		api.WriteProblem(w, api.ErrCapacity("serving gateways are not ready for cache refresh on publish"))
		return
	}
	p, err := store.CreateResponseCachePublication(r.Context(), state.ResponseCachePublication{
		AppID: app.ID, RuleID: rule.ID, RuleUpdatedAt: rule.UpdatedAt, Host: host, Path: rule.MatchPath, AllowWake: input.AllowWake, AdditionalRoutes: additional, ExpectedReleaseID: input.ExpectedReleaseID,
		RetainPrevious: input.RetainPrevious,
	})
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Cache refresh already requested", "Check the latest receipt before sending another refresh for an overlapping route."))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("cache refresh on publish"))
		return
	}
	writeJSON(w, http.StatusAccepted, p.Receipt())
}

func (s *server) cacheRefreshHost(ctx context.Context, app state.App, rule state.EdgeRule, host string, productionOnly bool) *api.Problem {
	if rule.MatchHost != "@app" && !api.EdgeRuleHostMatches(rule.MatchHost, host) {
		return cacheCheckValidation("the hostname must match this cache rule")
	}
	if host == appHostForDomain(app.Slug, s.domain) {
		return nil
	}
	domain, err := s.store.DomainByName(ctx, host)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return api.ErrCapacity("hostname verification")
	}
	if err != nil || domain.AppID != app.ID || !domain.Verified() || strings.Contains(host, "*") {
		return cacheCheckValidation("choose the app's Gregale hostname or an exact, verified custom domain attached to this app")
	}
	if productionOnly && domain.EnvironmentID != "" {
		lookup, ok := s.store.(interface {
			ProjectEnvironmentByID(context.Context, string) (state.ProjectEnvironment, error)
		})
		if !ok {
			return api.ErrCapacity("production domain verification")
		}
		env, err := lookup.ProjectEnvironmentByID(ctx, domain.EnvironmentID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return api.ErrCapacity("production domain verification")
		}
		if err != nil || env.Slug != "production" {
			return cacheCheckValidation("choose a hostname attached to production")
		}
	}
	return nil
}

func (s *server) undoCacheRefresh(w http.ResponseWriter, r *http.Request, app state.App, rule state.EdgeRule, receiptID string) {
	id, err := uuid.Parse(receiptID)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("undo_receipt_id must be a UUID"))
		return
	}
	store, ok := optional.As[cachePublicationStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("cache publish undo"))
		return
	}
	p, err := store.GetResponseCachePublication(r.Context(), app.ID, rule.ID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no cache refresh receipt")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("cache refresh receipt"))
		return
	}
	if prob := s.cacheRefreshHost(r.Context(), app, rule, p.Host, p.TargetDeploymentID != ""); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	restored, err := store.UndoResponseCachePublication(r.Context(), p)
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Cache publish cannot be undone", "The snapshot expired, the cache changed, or the serving gateways are unavailable. Check the latest receipt."))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("cache publish undo"))
		return
	}
	writeJSON(w, http.StatusAccepted, restored.Receipt())
}

func (s *server) cacheRefreshAdditionalRoutes(ctx context.Context, app state.App, primary state.EdgeRule, host string, ids []string) ([]state.ResponseCachePublicationRoute, *api.Problem) {
	if len(ids) >= api.CacheRefreshMaxRoutes {
		return nil, cacheCheckValidation("select up to five routes")
	}
	paths := map[string]bool{primary.MatchPath: true}
	now := time.Now()
	routes := make([]state.ResponseCachePublicationRoute, 0, len(ids))
	for _, id := range ids {
		if _, err := uuid.Parse(id); err != nil || len(id) != 32 && len(id) != 36 {
			return nil, cacheCheckValidation("each additional rule ID must be a valid UUID")
		}
		rule, err := s.store.GetEdgeRuleByID(ctx, id)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return nil, api.ErrCapacity("cache rule")
		}
		if err != nil || rule.AppID != app.ID || rule.AccountID != app.AccountID || rule.Kind != state.EdgeRuleKindCache {
			return nil, cacheCheckValidation("every selected cache rule must belong to this app")
		}
		if !validCacheRefreshRule(rule, now) || rule.MatchHost != "@app" && !api.EdgeRuleHostMatches(rule.MatchHost, host) {
			return nil, cacheCheckValidation("each selected rule must match one exact public GET path on the same hostname")
		}
		if paths[rule.MatchPath] {
			return nil, cacheCheckValidation("select each path once")
		}
		paths[rule.MatchPath] = true
		routes = append(routes, state.ResponseCachePublicationRoute{RuleID: rule.ID, RuleUpdatedAt: rule.UpdatedAt, Path: rule.MatchPath})
	}
	return routes, nil
}

func (s *server) getCacheRefresh(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var app state.App
	var rule state.EdgeRule
	var ruleID string
	var ok bool
	id := r.URL.Query().Get("receipt_id")
	if id == "" {
		app, rule, ok = s.cacheRefreshTarget(w, r, acct)
		if !ok {
			return
		}
		ruleID = rule.ID
	} else {
		app, ruleID, ok = s.cacheRefreshReceiptTarget(w, r, acct)
		if !ok {
			return
		}
		parsed, err := uuid.Parse(id)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("receipt_id must be a UUID"))
			return
		}
		id = parsed.String()
	}
	store, ok := optional.As[cachePublicationStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("cache refresh receipt"))
		return
	}
	p, err := store.GetResponseCachePublication(r.Context(), app.ID, ruleID, id)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no cache refresh receipt")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("cache refresh receipt"))
		return
	}
	if id != "" && p.State == "active" {
		// Undo eligibility depends on the live rule. The receipt and its
		// observations remain readable if the rule is unavailable.
		if liveRule, err := s.cacheRefreshRule(r.Context(), app, ruleID); err == nil {
			rule = liveRule
		}
	}
	s.writeCacheRefreshReceipt(w, r, store, app, rule, p)
}

func (s *server) writeCacheRefreshReceipt(w http.ResponseWriter, r *http.Request, store cachePublicationStore, app state.App, rule state.EdgeRule, p state.ResponseCachePublication) {
	now := time.Now()
	out := p.Receipt()
	out.FirstMinute = s.cacheCutoverActivity(r.Context(), p, now)
	switch p.State {
	case "queued", "waiting_for_app":
		if p.TargetDeploymentID == "" && p.CreatedAt.Add(15*time.Minute).Before(now) {
			out.State, out.Reason = "failed", "expired"
		}
	case "refreshing":
		if p.TargetDeploymentID == "" && p.LeaseUntil.Before(now) {
			out.State, out.Reason = "failed", "interrupted"
		}
	case "active":
		if (p.ExpectedReleaseID != "" || p.TargetDeploymentID != "") && p.RestoredFromReceiptID == "" &&
			app.Visibility != api.AppVisibilityInternal && rule.ID != "" &&
			s.cacheRefreshHost(r.Context(), app, rule, p.Host, p.TargetDeploymentID != "") == nil {
			undo, undoErr := store.ResponseCachePublicationUndoInfo(r.Context(), p.ID)
			// Undo is optional metadata. The receipt is still usable for
			// verification if the undo lookup cannot complete.
			if undoErr == nil {
				out.Undo = undo
			}
		}
	case "publishing":
		current, curErr := store.CachePublicationCurrent(r.Context(), p.Revision)
		if curErr != nil {
			api.WriteProblem(w, api.ErrCapacity("cache refresh receipt"))
			return
		}
		if !current || !now.Before(p.FreshUntil) {
			if p.TargetDeploymentID == "" {
				out.State, out.Reason = "failed", "replacement_unavailable"
			}
			break
		}
		ready, readyErr := store.CachePublicationFleetReady(r.Context())
		if readyErr == nil && ready && len(p.AdditionalRoutes) > 0 {
			ready, readyErr = store.CachePublicationGroupFleetReady(r.Context())
		}
		if readyErr == nil && ready {
			if progress, err := store.CachePublicationGatewayProgress(r.Context(), p.Revision); err == nil {
				out.GatewayProgress = &progress
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}
