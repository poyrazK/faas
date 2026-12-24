package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Tenant plan features (ADR-20261221215854 §5–§6). An owner says which
// routes of an app need a named feature; the gateway refuses a platform
// tenant whose plan and grants lack it, before the request is counted,
// billed or wakes the app, and tells the app every feature the tenant has.

// TenantFeatureRoute says that requests matching Method ("" is any) and
// Path need Feature.
type TenantFeatureRoute struct{ Method, Path, Feature string }

// TenantFeatureSet is what one tenant has now.
type TenantFeatureSet struct {
	// Restricted is false for a tenant that has every feature.
	Restricted bool
	// Features are the keys a restricted tenant has.
	Features []string
	// NextChange is when the set changes by itself (a plan starts, a grant
	// ends); zero when nothing is ahead.
	NextChange time.Time
}

func (s TenantFeatureSet) has(key string) bool {
	return !s.Restricted || slices.Contains(s.Features, key)
}

// header is the X-Faas-Platform-Tenant-Features value.
func (s TenantFeatureSet) header() string {
	if !s.Restricted {
		return api.PlatformTenantFeaturesAll
	}
	if len(s.Features) == 0 {
		return api.PlatformTenantFeaturesNone
	}
	keys := slices.Clone(s.Features)
	slices.Sort(keys)
	return strings.Join(slices.Compact(keys), ",")
}

// TenantFeatureSource reads feature routes and tenants' features.
type TenantFeatureSource interface {
	TenantFeatureRoutes(ctx context.Context, appID string) ([]TenantFeatureRoute, error)
	TenantFeatures(ctx context.Context, tenantID string) (TenantFeatureSet, error)
}

// tenantFeatureCacheMax bounds each cache; past it, it starts over.
const tenantFeatureCacheMax = 100_000

// TenantFeatures caches a TenantFeatureSource. It is safe for concurrent use.
type TenantFeatures struct {
	routes  staleCache[[]TenantFeatureRoute]
	tenants staleCache[TenantFeatureSet]
}

// NewTenantFeatures returns a cache over src. log may be nil.
func NewTenantFeatures(src TenantFeatureSource, log *slog.Logger) *TenantFeatures {
	return &TenantFeatures{
		routes:  staleCache[[]TenantFeatureRoute]{load: src.TenantFeatureRoutes, now: time.Now, log: log, what: "tenant feature routes"},
		tenants: staleCache[TenantFeatureSet]{load: src.TenantFeatures, now: time.Now, log: log, what: "tenant features", changes: func(s TenantFeatureSet) time.Time { return s.NextChange }},
	}
}

// routesFor returns the feature routes that apply to app: its own and, for a
// PR preview, its production app's, whose customers the preview accepts.
func (f *TenantFeatures) routesFor(ctx context.Context, app App) ([]TenantFeatureRoute, error) {
	routes, err := f.routes.get(ctx, app.ID, api.PlatformTenantFeatureCacheTTL)
	if err != nil || app.ProductionAppID == "" || app.ProductionAppID == app.ID {
		return routes, err
	}
	production, err := f.routes.get(ctx, app.ProductionAppID, api.PlatformTenantFeatureCacheTTL)
	if err != nil {
		return nil, err
	}
	return slices.Concat(routes, production), nil
}

// Header returns the tenant's X-Faas-Platform-Tenant-Features value, or ""
// when its features cannot be read.
func (f *TenantFeatures) Header(ctx context.Context, tenantID string) string {
	if f == nil || tenantID == "" {
		return ""
	}
	set, err := f.tenants.get(ctx, tenantID, api.PlatformTenantFeatureCacheTTL)
	if err != nil {
		return ""
	}
	return set.header()
}

// staleCache keeps one value per key for PlatformTenantFeatureCacheTTL.
// While the source fails it answers a kept value for up to
// PlatformTenantFeatureStaleMax, and asks again after
// PlatformTenantFeatureRetryAfter, so an outage costs a key one read
// timeout now and then instead of one per request. Without a kept value,
// which can mean refusing, it asks again after
// PlatformTenantFeatureFirstRetryAfter.
type staleCache[T any] struct {
	load func(context.Context, string) (T, error)
	now  func() time.Time
	log  *slog.Logger
	what string
	// changes returns when a value stops being true by itself, if known.
	changes func(T) time.Time

	group   singleflight.Group
	mu      sync.Mutex
	entries map[string]staleEntry[T]
}

type staleEntry[T any] struct {
	value T
	// readAt is zero when no read succeeded yet.
	readAt  time.Time
	expires time.Time
	// retryAt and err are set after a failed read.
	retryAt time.Time
	err     error
}

// usable reports whether the value may still be answered at now while the
// source fails.
func (e staleEntry[T]) usable(now time.Time) bool {
	return !e.readAt.IsZero() && now.Sub(e.readAt) <= api.PlatformTenantFeatureStaleMax
}

// get returns the key's value, read at most maxAge ago unless the source
// cannot be read.
func (c *staleCache[T]) get(ctx context.Context, key string, maxAge time.Duration) (T, error) {
	now := c.now()
	c.mu.Lock()
	e, ok := c.entries[key]
	c.mu.Unlock()
	if ok && !e.readAt.IsZero() && now.Before(e.expires) && now.Sub(e.readAt) < maxAge {
		return e.value, nil
	}
	if !ok || !now.Before(e.retryAt) {
		read, _, _ := c.group.Do(key, func() (any, error) { return c.read(ctx, key), nil })
		e = read.(staleEntry[T])
	}
	if e.err == nil || e.usable(now) {
		return e.value, nil
	}
	var zero T
	return zero, e.err
}

// read asks the source once and keeps the outcome.
func (c *staleCache[T]) read(ctx context.Context, key string) staleEntry[T] {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.PlatformTenantFeatureReadTimeout)
	defer cancel()
	// Stamped before the read, so a change during it is not dated as seen.
	started := c.now()
	value, err := c.load(readCtx, key)
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if err != nil {
		now := c.now()
		e.err, e.retryAt = err, now.Add(api.PlatformTenantFeatureRetryAfter)
		if !e.usable(now) {
			e.retryAt = now.Add(api.PlatformTenantFeatureFirstRetryAfter)
		}
		if c.log != nil {
			c.log.Error(c.what+" unavailable", "err", err, "key", key)
		}
	} else {
		e = staleEntry[T]{value: value, readAt: started, expires: started.Add(api.PlatformTenantFeatureCacheTTL)}
		if c.changes != nil {
			if at := c.changes(value); !at.IsZero() && at.Before(e.expires) {
				e.expires = at
			}
		}
	}
	if c.entries == nil || len(c.entries) >= tenantFeatureCacheMax {
		c.entries = map[string]staleEntry[T]{}
	}
	c.entries[key] = e
	return e
}

type tenantFeaturesHeaderKey struct{}

// tenantFeaturesHeader is the header value enforceTenantFeatures resolved
// for the request, or "".
func tenantFeaturesHeader(ctx context.Context) string {
	value, _ := ctx.Value(tenantFeaturesHeaderKey{}).(string)
	return value
}

// WithTenantFeatures arms feature routes and the features header.
func (h *Handler) WithTenantFeatures(f *TenantFeatures) *Handler {
	h.tenantFeatures = f
	return h
}

// enforceTenantFeatures refuses a verified tenant on a route that needs a
// feature it lacks, and records the header value for the app. It is not
// authentication: a request without a verified tenant passes. On false it
// has written the refusal.
func (h *Handler) enforceTenantFeatures(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) bool {
	tenantID := authenticatedFrom(r.Context()).PlatformTenantID
	if h.tenantFeatures == nil || tenantID == "" || !h.APIMonetizationEnabledFor(app.AccountID) {
		return true
	}
	routes, err := h.tenantFeatures.routesFor(r.Context(), app)
	if err != nil {
		// No route list was ever read here, so any path may need a feature.
		// Serving would unlock paid routes for whoever can slow the store.
		h.denyTenantFeaturesUnavailable(w, r, rec, app)
		return false
	}
	needed := neededTenantFeatures(r, routes)
	set, err := h.tenantFeatures.tenants.get(r.Context(), tenantID, api.PlatformTenantFeatureCacheTTL)
	if err == nil && len(missingTenantFeatures(set, needed)) > 0 {
		// It may have upgraded since: look again before refusing.
		set, err = h.tenantFeatures.tenants.get(r.Context(), tenantID, api.PlatformTenantFeatureRecheckAge)
	}
	if err != nil {
		if len(needed) == 0 {
			return true
		}
		h.denyTenantFeaturesUnavailable(w, r, rec, app)
		return false
	}
	if missing := missingTenantFeatures(set, needed); len(missing) > 0 {
		h.denyTenantFeature(w, r, rec, app, tenantID, missing)
		return false
	}
	*r = *r.WithContext(context.WithValue(r.Context(), tenantFeaturesHeaderKey{}, set.header()))
	return true
}

// neededTenantFeatures returns the features of every route covering the
// request, sorted. Like the access gates it matches the path the client
// sent and the rewritten one, and the method the app runs after an
// override. A CORS preflight is no exception: browsers send it without a
// key, so it has a customer only on a customer's own hostname, and anyone
// can shape a request like one.
func neededTenantFeatures(r *http.Request, routes []TenantFeatureRoute) []string {
	if len(routes) == 0 {
		return nil
	}
	methods := []string{r.Method}
	if override := EdgeRuleMethodOverride(r.Context()); override != "" {
		methods = append(methods, override)
	}
	paths := []string{publicRequestPath(r)}
	if r.URL.Path != paths[0] {
		paths = append(paths, r.URL.Path)
	}
	var needed []string
	for _, route := range routes {
		if tenantFeatureMethodMatches(route.Method, methods) && tenantFeaturePathMatches(route.Path, paths) {
			needed = append(needed, route.Feature)
		}
	}
	slices.Sort(needed)
	return slices.Compact(needed)
}

func tenantFeatureMethodMatches(method string, methods []string) bool {
	return method == "" || slices.Contains(methods, method) ||
		method == http.MethodGet && slices.Contains(methods, http.MethodHead)
}

func tenantFeaturePathMatches(glob string, paths []string) bool {
	return slices.ContainsFunc(paths, func(path string) bool {
		// A stored glob that no longer compiles covers every path: a paid
		// route must not open because its pattern broke.
		ok, err := api.MatchProtectiveEdgeRulePath(glob, path)
		return ok || err != nil
	})
}

func missingTenantFeatures(set TenantFeatureSet, needed []string) []string {
	var missing []string
	for _, key := range needed {
		if !set.has(key) {
			missing = append(missing, key)
		}
	}
	return missing
}

// denyTenantFeature answers 403 with the first missing feature and, when a
// bigger plan the tenant can pick includes all of them, its plan page.
func (h *Handler) denyTenantFeature(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App, tenantID string, missing []string) {
	recordTrafficRefusal(r.Context(), "authorization")
	h.tenantRefusals.record(app.AccountID, tenantID, state.PlatformTenantRefusalFeature, 0, missing...)
	suppressFinancialUsage(r)
	detail := fmt.Sprintf("the customer's plan does not include %q", missing[0])
	if len(missing) > 1 {
		detail = "the customer's plan does not include these features: " + strings.Join(missing, ", ")
	}
	problem := api.NewProblem(http.StatusForbidden, api.CodeTenantFeatureNotIncluded, "Feature not included", detail)
	problem.Feature = missing[0]
	problem.UpgradeURL = h.tenantFeatureUpgradeURL(r.Context(), app.AccountID, tenantID, missing)
	w.Header().Set("Cache-Control", "no-store")
	api.WriteProblem(w, problem)
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
}

func (h *Handler) denyTenantFeaturesUnavailable(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) {
	recordTrafficRefusal(r.Context(), "security_unavailable")
	suppressFinancialUsage(r)
	w.Header().Set("Retry-After", "1")
	w.Header().Set("Cache-Control", "no-store")
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeTenantFeaturesUnavailable,
		"Customer features unavailable", "the customer's features could not be checked"))
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
}
