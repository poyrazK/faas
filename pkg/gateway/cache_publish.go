package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type cachePublicationRequestKey struct{}

type cachePublicationRequest struct {
	job    state.ResponseCachePublication
	result CachePublicationCandidate
	refill *cacheWakeRefillRoute
}

type CachePublicationCandidate struct {
	Payload                 []byte
	FreshUntil, RetainUntil time.Time
	WokeApp                 bool
	Waiting                 bool
	Reason, FailedPath      string
	ObservedReleaseID       string
}

// PrepareCachePublication runs the normal anonymous public admission path.
// Only a worker can supply the in-process request marker. The guest receives
// no management credential, and no candidate can be served during preparation.
func (h *Handler) PrepareCachePublication(ctx context.Context, p state.ResponseCachePublication) CachePublicationCandidate {
	if len(p.AdditionalRoutes) == 0 {
		return h.prepareCachePublicationResponse(ctx, p)
	}
	routes := p.Routes()
	if len(routes) > api.CacheRefreshMaxRoutes {
		return CachePublicationCandidate{Reason: "route_unavailable"}
	}

	batch := state.CachePublicationBatch{Members: make([]state.CachePublicationBatchMember, 0, len(routes))}
	var group CachePublicationCandidate
	for index, route := range routes {
		// Only the first route can wake the app. If a later route loses its
		// ready target, fail the group rather than retrying its origin work.
		member := state.ResponseCachePublication{
			AppID: p.AppID, Host: p.Host, RuleID: route.RuleID, Path: route.Path,
			AllowWake: index == 0 && p.AllowWake, ExpectedReleaseID: p.ExpectedReleaseID,
			TargetDeploymentID: p.TargetDeploymentID,
		}
		result := h.prepareCachePublicationResponse(ctx, member)
		group.WokeApp = group.WokeApp || result.WokeApp
		if result.Waiting && index == 0 {
			return result
		}
		if result.Reason != "" || result.Waiting || len(result.Payload) == 0 {
			group.Reason, group.FailedPath = result.Reason, route.Path
			group.ObservedReleaseID = result.ObservedReleaseID
			if group.Reason == "" {
				group.Reason = "route_unavailable"
			}
			return group
		}
		if group.FreshUntil.IsZero() || result.FreshUntil.Before(group.FreshUntil) {
			group.FreshUntil = result.FreshUntil
		}
		if result.RetainUntil.After(group.RetainUntil) {
			group.RetainUntil = result.RetainUntil
		}
		batch.Members = append(batch.Members, state.CachePublicationBatchMember{Path: route.Path, Response: result.Payload})
	}
	payload, err := json.Marshal(batch)
	if err != nil || len(payload) > state.CachePublicationBatchMaxPayloadBytes {
		group.Reason = "response_ineligible"
		return group
	}
	group.Payload = payload
	return group
}

func cachePublicationGET(ctx context.Context, host, path string) *http.Request {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+path, http.NoBody)
	if err != nil || req.URL.Host != host || req.URL.Path != path || req.URL.RawQuery != "" ||
		req.URL.RawPath != "" || req.URL.ForceQuery || req.URL.Fragment != "" || req.URL.User != nil {
		return nil
	}
	req.RequestURI = path
	req.Header.Set("X-Forwarded-Proto", "https")
	return req
}

func (h *Handler) prepareCachePublicationResponse(ctx context.Context, p state.ResponseCachePublication) CachePublicationCandidate {
	req := cachePublicationGET(ctx, p.Host, p.Path)
	if req == nil {
		return CachePublicationCandidate{Reason: "route_unavailable"}
	}
	work := &cachePublicationRequest{job: p, result: CachePublicationCandidate{Reason: "route_unavailable"}}
	h.ServeHTTP(&cacheRefreshSink{header: make(http.Header)}, req.WithContext(context.WithValue(ctx, cachePublicationRequestKey{}, work)))
	return work.result
}

func (h *Handler) cachePublicationRule(ctx context.Context, host, path, id string) *EdgeRuleCacheResolved {
	if h.edgeRules == nil {
		return nil
	}
	rule := h.edgeRules.MatchCache(ctx, host, path, http.MethodGet)
	if rule == nil || rule.ID != id || rule.PathGlob != path || rule.DataAPIPublicRead || rule.Match != nil || len(rule.MatchHeaders) != 0 ||
		rule.MaxAgeSeconds < 1 || len(rule.VaryOn) != 0 || rule.Methods != nil && !rule.Methods[http.MethodGet] {
		return nil
	}
	return rule
}

func (h *Handler) prepareCachePublication(r *http.Request, app App, work *cachePublicationRequest) {
	p := work.job
	if app.ID != p.AppID || h.responseCache == nil || h.backend == nil || h.edgeRules == nil ||
		app.PinnedDeploymentID != "" || hasCacheCredentials(r) || r.URL.Path != p.Path || hostname(r.Host) != p.Host {
		return
	}
	rule := h.cachePublicationRule(r.Context(), p.Host, p.Path, p.RuleID)
	if rule == nil {
		return
	}
	if work.refill != nil {
		h.refillCacheRoute(r, app, rule, work.refill)
		return
	}
	ctx := r.Context()
	routing, pinned := publicRoutingSnapshot(ctx)
	if p.TargetDeploymentID != "" && pinned &&
		(!state.IsProductionRoutingScope(routing.Scope) || routing.SelectedDeploymentID != p.TargetDeploymentID) {
		work.result.Waiting, work.result.Reason = true, ""
		return
	}
	key := responseCacheKeyForRequest(r, app.ID, versionAffinityDeploymentForRequest(h.backend, app.ID, r), rule)
	pick := h.cacheRefreshTarget(ctx, r, app, key)
	if !pick.OK {
		if !p.AllowWake || p.TargetDeploymentID != "" && !pinned {
			work.result.Waiting, work.result.Reason = true, ""
			return
		}
		wakeID, err := h.wakeForCacheRefresh(ctx, app)
		if wakeID != "" {
			work.result.WokeApp = true
			h.observeCacheRefresh(app.ID, "wake")
			h.metrics.observeCacheRuleRefresh(ctx, app.ID, rule.ID, cacheActivityPublicationWake)
		}
		if err != nil {
			work.result.Reason = "wake_failed"
			return
		}
		pick = h.cacheRefreshTarget(ctx, r, app, key)
		if !pick.OK {
			work.result.Reason = "wake_failed"
			return
		}
	}
	if p.TargetDeploymentID != "" && pick.Target.DeploymentID != p.TargetDeploymentID {
		// Routing may still be converging on this gateway. Wait without
		// contacting an instance from any other deployment.
		work.result.Waiting, work.result.Reason = true, ""
		return
	}
	cw := h.captureCacheRefresh(ctx, r, app, rule, pick.Target, state.ResponseCachePublicationMaxBytes)
	if cw == nil || cw.status != http.StatusOK || !cw.shouldStore() {
		work.result.Reason = "response_ineligible"
		return
	}
	if p.ExpectedReleaseID != "" {
		reason, observed := checkCachePublicationRelease(cw.header.Values(api.CacheRefreshReleaseHeader), p.ExpectedReleaseID)
		if reason != "" {
			work.result.Reason, work.result.FailedPath, work.result.ObservedReleaseID = reason, p.Path, observed
			return
		}
	}
	now := time.Now()
	// The candidate cannot outrun a policy invalidation that happened while
	// its response was in flight. The store also checks the durable revision.
	fill := responseCacheFillFrom(ctx, h.responseCache)
	h.responseCache.fillMu.RLock()
	current := fill.generation == h.responseCache.generation
	h.responseCache.fillMu.RUnlock()
	if !current {
		work.result.Reason = "policy_changed"
		return
	}
	record := cachePublicationRecord(cw, key, rule, now)
	payload, err := json.Marshal(record)
	if err != nil || len(payload) > state.ResponseCachePublicationMaxPayloadBytes {
		work.result.Reason = "response_ineligible"
		return
	}
	work.result.Payload, work.result.Reason = payload, ""
	work.result.FreshUntil = record.FreshUntil
	work.result.RetainUntil = record.ErrorUntil
	if record.RevalidateUntil.After(work.result.RetainUntil) {
		work.result.RetainUntil = record.RevalidateUntil
	}
}

func cachePublicationRecord(cw *cacheWriter, key CacheKey, rule *EdgeRuleCacheResolved, now time.Time) redisResponseCacheRecord {
	fresh := now.Add(time.Duration(rule.MaxAgeSeconds) * time.Second)
	return redisResponseCacheRecord{
		Version: redisResponseCacheVersion, Key: key, StatusCode: cw.status, Header: cw.header, Body: cw.buf.Bytes(),
		Tags: cw.tags, RuleAction: cw.ruleAction, ServedDeploymentID: cw.servedDeploymentID, FreshUntil: fresh,
		RevalidateUntil: fresh.Add(time.Duration(rule.StaleWhileRevalidateSeconds) * time.Second),
		ErrorUntil:      fresh.Add(time.Duration(rule.StaleIfErrorSeconds) * time.Second),
	}
}

func checkCachePublicationRelease(values []string, expected string) (reason, observed string) {
	if len(values) == 0 {
		return "release_version_missing", ""
	}
	version := cacheContentVersion(values)
	if version == "" {
		return "release_version_invalid", ""
	}
	if version != expected {
		return "release_version_mismatch", version
	}
	return "", ""
}

// cacheContentVersion accepts one valid version header value. A repeated
// field or a folded list is ambiguous even when the values agree.
func cacheContentVersion(values []string) string {
	if len(values) != 1 {
		return ""
	}
	version := strings.Trim(values[0], " \t")
	if !api.ValidCacheRefreshReleaseID(version) {
		return ""
	}
	return version
}

type cacheRefreshSink struct {
	header         http.Header
	limit, written int64
	tooLarge       bool
}

func (s *cacheRefreshSink) Header() http.Header { return s.header }
func (s *cacheRefreshSink) Write(p []byte) (int, error) {
	s.written += int64(len(p))
	if s.limit > 0 && s.written > s.limit {
		s.tooLarge = true
		return 0, errResponseCapExceeded
	}
	return len(p), nil
}
func (s *cacheRefreshSink) WriteHeader(int) {}

func (h *Handler) captureCacheRefresh(ctx context.Context, r *http.Request, app App, rule *EdgeRuleCacheResolved, target Target, limit int64) *cacheWriter {
	return h.captureCacheResponse(ctx, r, app, rule, target, limit, false)
}

func (h *Handler) captureCacheResponse(ctx context.Context, r *http.Request, app App, rule *EdgeRuleCacheResolved, target Target, limit int64, preflight bool) (capture *cacheWriter) {
	if h.proxyByNode == nil && h.proxyFor == nil {
		return nil
	}
	sink := &cacheRefreshSink{header: make(http.Header)}
	if preflight {
		sink.limit = limit
	}
	rec := &statusRecorder{ResponseWriter: sink, status: http.StatusOK}
	var fill *responseCacheFill
	if !preflight {
		fill = responseCacheFillFrom(ctx, h.responseCache)
	}
	cw := newCacheWriter(rec, rec, rule, limit, fill)
	cw.servedDeploymentID = target.DeploymentID
	capped := h.setupBufferedCapWriter(cw, r.Method, app, app.Plan.MaxResponseBodyBytes())
	request := r.Clone(ctx)
	request.Body = http.NoBody
	identity := target.PlatformIdentity(app.AccountID, requestIDFrom(request))
	if identity.AppID == "" {
		identity.AppID = app.ID
	}
	identity.ApplyGuestHeaders(request.Header)
	request.Header.Set("X-Faas-Protocol", decideProtocol(app))
	defer func() {
		if failure := recover(); failure != nil {
			if err, ok := failure.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				if sink.tooLarge {
					capture = cw
				}
				return
			}
			panic(failure)
		}
	}()
	if !preflight {
		h.observeCacheRefresh(app.ID, "origin_request")
		h.metrics.observeCacheRuleRefresh(ctx, app.ID, rule.ID, cacheActivityOriginRequest)
	}
	if h.proxyByNode != nil {
		h.proxyByNode(target).ServeHTTP(capped, request)
	} else {
		h.proxyFor(target.NodeID, app.Plan.MaxResponseBodyBytes()).ServeHTTP(capped, request)
	}
	if ctx.Err() != nil {
		return nil
	}
	return cw
}
