package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

// EdgeAnswerKind is the bounded label vocabulary for gateway answers that do
// not reach an app instance.
type EdgeAnswerKind string

const (
	EdgeAnswerFavicon EdgeAnswerKind = "favicon"
	EdgeAnswerRobots  EdgeAnswerKind = "robots"
	EdgeAnswerHead    EdgeAnswerKind = "head"

	// EdgeFaviconMaxBytes keeps an uploaded icon from becoming an unbounded
	// response or gateway-memory allocation.
	EdgeFaviconMaxBytes = 32 * 1024

	edgeHeadHeaderCacheCap = 10000
	edgeHeadHeaderMaxBytes = 64 * 1024

	defaultRobotsTxt = "User-agent: *\nAllow: /\n"

	// A preview answers every crawler with these, whatever robots.txt its
	// production app serves.
	previewRobotsTxt = "User-agent: *\nDisallow: /\n"
	previewRobotsTag = "noindex, nofollow"
)

const defaultHealthPath = "/healthz"

type healthSnapshot struct {
	ready  bool
	reason string
}

func normalizeHealthPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return defaultHealthPath
	}
	if path[0] != '/' {
		return "/" + path
	}
	return path
}

func (h *Handler) markHealthReady(appID string) {
	if h == nil || appID == "" {
		return
	}
	h.healthState.Store(appID, healthSnapshot{ready: true, reason: "live"})
}

func (h *Handler) markHealthFailure(appID string, err error) {
	if h == nil || appID == "" {
		return
	}
	reason := "wake_failed"
	if prob := api.AsProblem(err); prob != nil && prob.Code != "" {
		reason = prob.Code
	} else if errors.Is(err, ErrAppNotPlaced) {
		reason = api.CodeNoLiveDeployment
	} else if errors.Is(err, context.DeadlineExceeded) {
		reason = "wake_timeout"
	} else if errors.Is(err, context.Canceled) {
		reason = "wake_canceled"
	}
	h.healthState.Store(appID, healthSnapshot{reason: reason})
}

func (h *Handler) healthSnapshotFor(ctx context.Context, app App) healthSnapshot {
	if h != nil && h.backend != nil && h.backend.HealthyCount(app.ID) > 0 {
		return healthSnapshot{ready: true, reason: "live"}
	}
	// Every gateway sees the app's last instance; this process's wake
	// observation is only a fallback (ADR-641).
	if h != nil {
		if snapshot, ok := h.healthOutcomes.snapshotFor(ctx, app.ID); ok {
			return snapshot
		}
	}
	if h != nil {
		if value, ok := h.healthState.Load(app.ID); ok {
			if snapshot, ok := value.(healthSnapshot); ok {
				return snapshot
			}
		}
	}
	return healthSnapshot{reason: "unknown"}
}

type deploymentSmokeValidator interface {
	ValidateDeploymentSmoke(appID, deploymentID, token string) bool
}

func (h *Handler) authorizedDeploymentSmokeTarget(r *http.Request, app App) (string, bool) {
	if h == nil || h.backend == nil || r.Header.Get(apihostingreceipt.PlatformSmokeHeader) != "1" {
		return "", false
	}
	deploymentID := strings.TrimSpace(r.Header.Get(apihostingreceipt.PlatformSmokeDeploymentHeader))
	token := strings.TrimSpace(r.Header.Get(apihostingreceipt.PlatformSmokeTokenHeader))
	validator, ok := h.backend.(deploymentSmokeValidator)
	if !ok || deploymentID == "" || token == "" || !validator.ValidateDeploymentSmoke(app.ID, deploymentID, token) {
		return "", false
	}
	return deploymentID, true
}

func (h *Handler) authorizedDeploymentSmoke(r *http.Request, app App) bool {
	_, ok := h.authorizedDeploymentSmokeTarget(r, app)
	return ok
}

// edgeHeadHeaderCache is intentionally small and process-local. Header values
// are copied before the origin writer is reused, and only response headers
// that are safe to replay on a synthetic HEAD are retained.
type edgeHeadHeaderCache struct {
	mu      sync.RWMutex
	entries map[string]http.Header
}

func newEdgeHeadHeaderCache() *edgeHeadHeaderCache {
	return &edgeHeadHeaderCache{entries: make(map[string]http.Header)}
}

func (c *edgeHeadHeaderCache) put(appID string, header http.Header) {
	if c == nil || appID == "" || len(header) == 0 {
		return
	}
	// Every successful live response lands here, and an app's responses
	// almost always carry the same shareable headers: skip the copy (a new
	// map and a slice per header) when the cached entry already holds
	// exactly what this response would store.
	if c.holds(appID, header) {
		return
	}
	copyHeader := make(http.Header)
	totalBytes := 0
	for key, values := range header {
		canonical := http.CanonicalHeaderKey(key)
		if !edgeHeadHeaderAllowed(canonical) || len(values) == 0 {
			continue
		}
		for _, value := range values {
			// Header values are copied as-is, but cap the aggregate replay
			// size so a guest cannot turn the cache into a memory sink.
			if len(value) > 8*1024 || totalBytes+len(value) > edgeHeadHeaderMaxBytes {
				continue
			}
			copyHeader[canonical] = append(copyHeader[canonical], value)
			totalBytes += len(value)
		}
	}
	if len(copyHeader) == 0 {
		return
	}
	c.mu.Lock()
	if len(c.entries) >= edgeHeadHeaderCacheCap {
		for evictID := range c.entries {
			delete(c.entries, evictID)
			break
		}
	}
	c.entries[appID] = copyHeader
	c.mu.Unlock()
}

// holds reports whether the entry for appID equals what put would store for
// header. It answers false whenever a value would be dropped by put's size
// caps (which depend on map order), so put then builds the entry as before.
func (c *edgeHeadHeaderCache) holds(appID string, header http.Header) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	existing, ok := c.entries[appID]
	if !ok {
		return false
	}
	keys, totalBytes := 0, 0
	for key, values := range header {
		canonical := http.CanonicalHeaderKey(key)
		if !edgeHeadHeaderAllowed(canonical) || len(values) == 0 {
			continue
		}
		cached := existing[canonical]
		if len(cached) != len(values) {
			return false
		}
		for i, value := range values {
			if len(value) > 8*1024 || totalBytes+len(value) > edgeHeadHeaderMaxBytes || cached[i] != value {
				return false
			}
			totalBytes += len(value)
		}
		keys++
	}
	return keys == len(existing)
}

func (c *edgeHeadHeaderCache) get(appID string) (http.Header, bool) {
	if c == nil || appID == "" {
		return nil, false
	}
	c.mu.RLock()
	header, ok := c.entries[appID]
	if ok {
		header = header.Clone()
	}
	c.mu.RUnlock()
	return header, ok
}

func edgeHeadHeaderAllowed(key string) bool {
	if isPerRequestPlatformHeader(key) {
		return false
	}
	switch strings.ToLower(key) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"te", "trailer", "transfer-encoding", "upgrade", "set-cookie",
		"authorization", "www-authenticate",
		"strict-transport-security", "x-frame-options", "x-content-type-options",
		"referrer-policy", "permissions-policy":
		return false
	default:
		return true
	}
}

// isPerRequestPlatformHeader identifies response metadata that belongs to the
// current request. Replaying one of these values from a previous origin request
// makes correlation and wake diagnostics ambiguous. The handler regenerates
// the relevant values for every request, including synthetic HEAD and response
// cache hits.
func isPerRequestPlatformHeader(key string) bool {
	return api.HasLowerPrefix(strings.TrimSpace(key), "x-faas-")
}

// serveEdgeAnswer answers /favicon.ico and /robots.txt after host resolution
// and before any auth, limiter, or wake work. It returns true when the request
// is fully answered at the gateway. Static answers intentionally use the normal
// request observation funnel so they remain visible as requests while never
// creating an instance transition or usage row.
func (h *Handler) serveEdgeAnswer(w http.ResponseWriter, r *http.Request, app App) bool {
	if h == nil || r == nil || hasDevBridgeScope(r.Context()) {
		return false
	}
	// The generic handler starts with "hot" so early auth and policy exits
	// expose a bounded wake value. Edge answers do not consult a VM at all.
	w.Header().Del(canonicalWakeHeader)

	switch r.URL.Path {
	case "/favicon.ico":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return false
		}
		favicon := app.Favicon
		if len(favicon) == 0 || len(favicon) > EdgeFaviconMaxBytes {
			w.WriteHeader(http.StatusNoContent)
		} else {
			w.Header().Set("Content-Type", "image/x-icon")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.Header().Set("Content-Length", itoa(uint64(len(favicon))))
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(favicon)
			}
		}
		h.observeEdgeAnswer(w, r, app, EdgeAnswerFavicon)
		return true

	case "/robots.txt":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return false
		}
		body := app.RobotsTxt
		if body == "" {
			body = defaultRobotsTxt
		}
		if app.IsPreview {
			body = previewRobotsTxt
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("Content-Length", itoa(uint64(len(body))))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(body))
		}
		h.observeEdgeAnswer(w, r, app, EdgeAnswerRobots)
		return true

	}
	return false
}

// isSyntheticProbe reports a Gregale synthetic check probe. The gateway never
// answers one on the app's behalf: a check that is not served by the app
// reported a broken app healthy (ADR-748 amendment 2026-12-24). The cookie is
// not a credential: it only sends the request to the app, like any other path
// already does, and every access gate still runs.
func isSyntheticProbe(r *http.Request) bool {
	c, err := r.Cookie(api.SyntheticProbeCookieName)
	return err == nil && c.Value == "1"
}

// edgeHealthPath reports whether path is the app's health path and the
// gateway, not the app, answers it.
func (h *Handler) edgeHealthPath(r *http.Request, app App, path string) bool {
	probeApp, _ := r.Context().Value(servingProbeAppKey{}).(string)
	return path == normalizeHealthPath(app.HealthPath) && !app.HealthPathWakes && !isSyntheticProbe(r) &&
		(probeApp == "" || probeApp != app.ID) && !h.authorizedDeploymentSmoke(r, app)
}

// answersHealthAtEdge reports whether serveGatedEdgeAnswer will answer this
// request from the gateway without a VM.
func (h *Handler) answersHealthAtEdge(r *http.Request, app App, path string) bool {
	if h == nil || r == nil || hasDevBridgeScope(r.Context()) {
		return false
	}
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && h.edgeHealthPath(r, app, path)
}

// serveGatedEdgeAnswer answers the app's health path and a parked app's
// HEAD / without a VM. It runs after the edge access gates (ip, geo, jwt,
// maintenance, challenge, penalty box) and before rate limits and wake
// (ADR-091 amendment 2026-11-04, round 12): it ran before them, so a client
// those rules refuse got a 200 or 204 and the last wake failure reason. path
// is the path the client asked for, before any rewrite.
func (h *Handler) serveGatedEdgeAnswer(w http.ResponseWriter, r *http.Request, app App, path string) bool {
	if h == nil || r == nil || hasDevBridgeScope(r.Context()) {
		return false
	}
	if h.edgeHealthPath(r, app, path) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return false
		}
		snapshot := h.healthSnapshotFor(r.Context(), app)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Faas-Health-Source", "edge")
		if snapshot.ready {
			w.Header().Set("Content-Type", "application/json")
			body := `{"status":"ok","source":"edge"}`
			w.Header().Set("Content-Length", itoa(uint64(len(body))))
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(body))
			}
			if h.metrics != nil {
				h.metrics.ObserveHealthEdgeAnswered(app.ID, "healthy")
			}
			return true
		}
		reason := snapshot.reason
		if reason == "" {
			reason = "unknown"
		}
		w.Header().Set("X-Faas-Health-Reason", reason)
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable,
				api.CodeAppHealthUnavailable, "App health is unavailable", "last wake status: "+reason))
		}
		if h.metrics != nil {
			h.metrics.ObserveHealthEdgeAnswered(app.ID, "unhealthy")
		}
		return true
	}

	if path != "/" {
		return false
	}
	if r.Method != http.MethodHead || app.HeadWakes || h.headWakes || isSyntheticProbe(r) {
		return false
	}
	// An authorized smoke asks for the deployment's own answer. This one says
	// nothing about it and wakes nothing, so a parked app never gave another.
	if h.authorizedDeploymentSmoke(r, app) {
		return false
	}
	// The cached headers come from a live response to a client the
	// app's public access gate admitted, and this answer runs before
	// that gate: an IP-allowlisted or credential-gated app replayed them,
	// with a 200, to clients the gate refuses. Its HEAD takes the gate.
	if mode := app.PublicAuth.Mode; mode != "" && mode != publicAuthModeOpen {
		return false
	}
	if h.backend.HealthyCount(app.ID) != 0 {
		return false
	}
	if headers, ok := h.headHeaders.get(app.ID); ok {
		for key, values := range headers {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
	h.observeEdgeAnswer(w, r, app, EdgeAnswerHead)
	return true
}

func (h *Handler) observeEdgeAnswer(w http.ResponseWriter, r *http.Request, app App, kind EdgeAnswerKind) {
	if h.metrics != nil {
		h.metrics.ObserveEdgeAnswered(string(kind))
	}
	status := http.StatusOK
	if rec, ok := w.(*statusRecorder); ok && rec != nil {
		status = rec.status
	}
	h.observe(r, status, app.ID, string(app.Plan), false, Target{})
}

// cacheHeadResponse stores anonymous, shareable headers from a successful
// live response. Parked HEAD answers run before authentication, so private
// metadata must never enter this app-wide cache, even with cookies stripped.
func (h *Handler) cacheHeadResponse(appID string, rec *statusRecorder) {
	if h == nil || h.headHeaders == nil || rec == nil || rec.deploymentSmoke || rec.status < 200 || rec.status >= 400 {
		return
	}
	if hasCacheCredentials(rec.request) || rec.headCachePrivate || responseForbidsSharedCaching(rec.Header()) {
		return
	}
	h.headHeaders.put(appID, rec.Header())
}

// WithHeadWakes enables the legacy process-wide HEAD wake behaviour. Per-app
// App.HeadWakes remains the preferred setting; this method is useful for a
// compatibility rollout and tests.
func (h *Handler) WithHeadWakes(enabled bool) *Handler {
	if h != nil {
		h.headWakes = enabled
	}
	return h
}
