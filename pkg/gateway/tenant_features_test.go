package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/usageoutbox"
)

type fakeTenantFeatures struct {
	mu sync.Mutex
	// routesApp, when set, is the only app with routes.
	routesApp   string
	routes      []TenantFeatureRoute
	set         TenantFeatureSet
	err         error
	routeReads  int
	tenantReads int
}

func (f *fakeTenantFeatures) TenantFeatureRoutes(_ context.Context, appID string) ([]TenantFeatureRoute, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routeReads++
	if f.routesApp != "" && appID != f.routesApp {
		return nil, f.err
	}
	return f.routes, f.err
}

func (f *fakeTenantFeatures) TenantFeatures(context.Context, string) (TenantFeatureSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tenantReads++
	return f.set, f.err
}

func (f *fakeTenantFeatures) change(edit func(*fakeTenantFeatures)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	edit(f)
}

// featureGateway serves one app on a tenant's surface, with a movable clock.
type featureGateway struct {
	h      *Handler
	src    *fakeTenantFeatures
	linker *testTenantLinker
	budget *testTenantBudgetStore
	outbox *usageoutbox.Outbox
	now    time.Time
	// served are the headers of requests that reached the app.
	served []http.Header
}

const featureHost = "customer.example"

func newFeatureGateway(t *testing.T, tenantID string, src *fakeTenantFeatures) *featureGateway {
	t.Helper()
	g := &featureGateway{src: src, linker: &testTenantLinker{}, budget: &testTenantBudgetStore{}, now: time.Now()}
	var mu sync.Mutex
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		g.served = append(g.served, r.Header.Clone())
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	app := App{ID: uuid.NewString(), AccountID: uuid.NewString(), Plan: api.PlanPro, ConsumerAuthMode: api.ConsumerAuthModeOptional}
	if tenantID != "" {
		app.RoutedSurfaceID, app.PlatformTenantID = uuid.NewString(), tenantID
	}
	backend := &fakeBackend{app: app, host: featureHost, upstream: upstream.Listener.Addr().String()}
	backend.AddTarget(Target{NodeID: upstream.Listener.Addr().String(), InstanceID: uuid.NewString()})
	outbox, err := usageoutbox.Open(t.TempDir(), 4096)
	if err != nil {
		t.Fatal(err)
	}
	features := NewTenantFeatures(src, nil)
	features.routes.now = func() time.Time { return g.now }
	features.tenants.now = func() time.Time { return g.now }
	g.outbox = outbox
	g.h = NewHandlerWith(backend, NewMetrics(), nil).WithAPIMonetization(monetizationOn).
		WithTenantUpgradeLinks(g.linker).WithTenantFeatures(features)
	g.h.usageOutbox = outbox
	g.h.requestTelemetry = makeTestRecorder()
	return g
}

func (g *featureGateway) do(method, path string, header http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+featureHost+path, nil)
	for name, values := range header {
		r.Header[name] = values
	}
	w := httptest.NewRecorder()
	g.h.ServeHTTP(w, r)
	return w
}

func featureProblem(t *testing.T, w *httptest.ResponseRecorder, status int, code string) api.Problem {
	t.Helper()
	var p api.Problem
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Code != code {
		t.Fatalf("answer = %d %s, want %d %s", w.Code, w.Body, status, code)
	}
	return p
}

func exportsRoute() []TenantFeatureRoute {
	return []TenantFeatureRoute{{Path: "/exports/**", Feature: "exports"}}
}

// adr: 20261221215854 — a route the customer's plan does not include is
// refused with the plan page, before the app, the budget and the bill.
func TestTenantFeatureRefusal(t *testing.T) {
	src := &fakeTenantFeatures{routes: exportsRoute(), set: TenantFeatureSet{Restricted: true, Features: []string{"sso"}}}
	g := newFeatureGateway(t, uuid.NewString(), src)
	g.h.WithTenantRequestBudgetStore(g.budget)

	w := g.do(http.MethodGet, "/exports/1.csv", nil)
	p := featureProblem(t, w, http.StatusForbidden, api.CodeTenantFeatureNotIncluded)
	if p.Feature != "exports" || p.UpgradeURL == "" || !slices.Equal(g.linker.features, []string{"exports"}) || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("refusal = %+v, link asked for %v", p, g.linker.features)
	}
	if len(g.served) != 0 || g.budget.calls.Load() != 0 || g.outbox.Stats().PendingRecords != 0 {
		t.Errorf("refusal reached the app %d times, counted %d, billed %d", len(g.served), g.budget.calls.Load(), g.outbox.Stats().PendingRecords)
	}

	client := http.Header{"X-Faas-Platform-Tenant-Features": {"exports"}}
	if w := g.do(http.MethodGet, "/other", client); w.Code != http.StatusOK {
		t.Fatalf("other route = %d %s", w.Code, w.Body)
	}
	if got := g.served[0].Values(api.PlatformTenantFeaturesHeader); !slices.Equal(got, []string{"sso"}) {
		t.Errorf("header the app read = %q, want the customer's features and not the client's", got)
	}
}

// adr: 20261221215854
func TestTenantFeaturesHeader(t *testing.T) {
	tests := []struct {
		name   string
		tenant string
		off    bool
		set    TenantFeatureSet
		want   []string
	}{
		{name: "unrestricted", tenant: uuid.NewString(), want: []string{"*"}},
		{name: "list", tenant: uuid.NewString(), set: TenantFeatureSet{Restricted: true, Features: []string{"sso", "exports", "sso"}}, want: []string{"exports,sso"}},
		{name: "none", tenant: uuid.NewString(), set: TenantFeatureSet{Restricted: true}, want: []string{"-"}},
		{name: "no customer"},
		{name: "monetization off", tenant: uuid.NewString(), off: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newFeatureGateway(t, tt.tenant, &fakeTenantFeatures{set: tt.set})
			if tt.off {
				g.h.WithAPIMonetization(nil)
			}
			client := http.Header{"X-Faas-Platform-Tenant-Features": {"client"}}
			if w := g.do(http.MethodGet, "/", client); w.Code != http.StatusOK {
				t.Fatalf("status = %d %s", w.Code, w.Body)
			}
			if got := g.served[0].Values(api.PlatformTenantFeaturesHeader); !slices.Equal(got, tt.want) {
				t.Errorf("header = %q, want %q", got, tt.want)
			}
		})
	}
}

// adr: 20261221215854 — a gate is not authentication, and belongs to API
// monetization.
func TestTenantFeatureRoutesNotEnforced(t *testing.T) {
	locked := TenantFeatureSet{Restricted: true}
	g := newFeatureGateway(t, "", &fakeTenantFeatures{routes: exportsRoute(), set: locked})
	if w := g.do(http.MethodGet, "/exports/1", nil); w.Code != http.StatusOK {
		t.Errorf("without a customer = %d", w.Code)
	}
	g = newFeatureGateway(t, uuid.NewString(), &fakeTenantFeatures{routes: exportsRoute(), set: locked})
	g.h.WithAPIMonetization(nil)
	if w := g.do(http.MethodGet, "/exports/1", nil); w.Code != http.StatusOK || g.src.routeReads != 0 {
		t.Errorf("monetization off = %d after %d reads", w.Code, g.src.routeReads)
	}
}

// adr: 20261221215854 — an answer older than PlatformTenantFeatureRecheckAge
// never refuses, so an upgrade works within seconds.
func TestTenantFeatureUpgradeUnlocks(t *testing.T) {
	src := &fakeTenantFeatures{routes: exportsRoute(), set: TenantFeatureSet{Restricted: true}}
	g := newFeatureGateway(t, uuid.NewString(), src)
	status := func() int { return g.do(http.MethodGet, "/exports/1", nil).Code }
	if status() != http.StatusForbidden || status() != http.StatusForbidden || src.tenantReads != 1 {
		t.Fatalf("refusals read the features %d times, want 1", src.tenantReads)
	}
	src.change(func(f *fakeTenantFeatures) { f.set.Features = []string{"exports"} })
	g.now = g.now.Add(api.PlatformTenantFeatureRecheckAge)
	if got := status(); got != http.StatusOK {
		t.Fatalf("after the upgrade = %d", got)
	}
	// The other way a kept answer lasts its whole TTL, unless it was due to
	// change earlier.
	src.change(func(f *fakeTenantFeatures) { f.set.Features = nil })
	g.now = g.now.Add(api.PlatformTenantFeatureCacheTTL - time.Second)
	if got := status(); got != http.StatusOK {
		t.Fatalf("within the cache TTL = %d", got)
	}
	g.now = g.now.Add(time.Second)
	if got := status(); got != http.StatusForbidden {
		t.Fatalf("after the cache TTL = %d", got)
	}
	ends := g.now.Add(api.PlatformTenantFeatureRecheckAge + 10*time.Second)
	src.change(func(f *fakeTenantFeatures) {
		f.set = TenantFeatureSet{Restricted: true, Features: []string{"exports"}, NextChange: ends}
	})
	g.now = g.now.Add(api.PlatformTenantFeatureRecheckAge)
	if got := status(); got != http.StatusOK {
		t.Fatalf("with a grant = %d", got)
	}
	src.change(func(f *fakeTenantFeatures) { f.set = TenantFeatureSet{Restricted: true} })
	g.now = ends
	if got := status(); got != http.StatusForbidden {
		t.Fatalf("after the grant ended = %d", got)
	}
}

// adr: 20261221215854 — an outage keeps the last answer for
// PlatformTenantFeatureStaleMax; without one only locked routes answer 503.
func TestTenantFeaturesUnreadable(t *testing.T) {
	down := errors.New("database down")
	src := &fakeTenantFeatures{routes: exportsRoute(), set: TenantFeatureSet{Restricted: true, Features: []string{"exports"}}}
	g := newFeatureGateway(t, uuid.NewString(), src)
	if w := g.do(http.MethodGet, "/exports/1", nil); w.Code != http.StatusOK {
		t.Fatalf("readable = %d", w.Code)
	}
	src.change(func(f *fakeTenantFeatures) { f.err = down })
	g.now = g.now.Add(api.PlatformTenantFeatureStaleMax)
	for range 3 {
		if w := g.do(http.MethodGet, "/exports/1", nil); w.Code != http.StatusOK {
			t.Fatalf("with a kept answer = %d %s", w.Code, w.Body)
		}
	}
	if src.tenantReads != 2 {
		t.Errorf("three requests in an outage read %d times, want 1 more", src.tenantReads-1)
	}
	g.now = g.now.Add(time.Second)
	w := g.do(http.MethodGet, "/exports/1", nil)
	featureProblem(t, w, http.StatusServiceUnavailable, api.CodeTenantFeaturesUnavailable)
	if w.Header().Get("Retry-After") == "" || g.outbox.Stats().PendingRecords != 4 {
		t.Errorf("unavailable headers = %v, billed %d", w.Header(), g.outbox.Stats().PendingRecords)
	}

	// Routes are known but this customer's features are not.
	fresh := &fakeTenantFeatures{routes: exportsRoute()}
	g = newFeatureGateway(t, uuid.NewString(), fresh)
	if _, err := g.h.tenantFeatures.routes.get(t.Context(), g.h.backend.(*fakeBackend).app.ID, time.Minute); err != nil {
		t.Fatal(err)
	}
	fresh.change(func(f *fakeTenantFeatures) { f.err = down })
	featureProblem(t, g.do(http.MethodGet, "/exports/1", nil), http.StatusServiceUnavailable, api.CodeTenantFeaturesUnavailable)
	if w := g.do(http.MethodGet, "/open", nil); w.Code != http.StatusOK || g.served[0].Get(api.PlatformTenantFeaturesHeader) != "" {
		t.Errorf("open route = %d, header %v", w.Code, g.served)
	}
}

// adr: 20261221215854
func TestNeededTenantFeatures(t *testing.T) {
	routes := []TenantFeatureRoute{
		{Path: "/exports/**", Feature: "exports"},
		{Method: http.MethodGet, Path: "/reports", Feature: "reports"},
		{Method: http.MethodDelete, Path: "/items/*", Feature: "delete"},
		{Path: "/exports/audit", Feature: "audit"},
	}
	tests := []struct {
		name, method, path string
		header             http.Header
		rewritten          string
		want               string
	}{
		{name: "other path", method: "GET", path: "/"},
		{name: "every match", method: "POST", path: "/exports/audit", want: "audit,exports"},
		{name: "normalized", method: "GET", path: "/x/..//EXPORTS/a", want: "exports"},
		{name: "head is get", method: "HEAD", path: "/reports", want: "reports"},
		{name: "other method", method: "POST", path: "/reports"},
		{name: "method override", method: "POST", path: "/items/1", header: http.Header{"X-Http-Method-Override": {"DELETE"}}, want: "delete"},
		{name: "rewritten into", method: "GET", path: "/pretty", rewritten: "/exports/a", want: "exports"},
		{name: "rewritten away", method: "GET", path: "/exports/a", rewritten: "/internal", want: "exports"},
		{name: "shaped like a preflight", method: "OPTIONS", path: "/exports/a", header: http.Header{"Origin": {"https://x.example"}, "Access-Control-Request-Method": {"GET"}}, want: "exports"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, "http://app.example"+tt.path, nil)
			for name, values := range tt.header {
				r.Header[name] = values
			}
			ctx := WithEdgeRuleMethodOverride(r.Context(), r)
			ctx = context.WithValue(ctx, lifecycleRequestRouteKey{}, lifecycleRequestRoute{path: tt.path})
			r = r.WithContext(ctx)
			if tt.rewritten != "" {
				r.URL.Path = tt.rewritten
			}
			if got := strings.Join(neededTenantFeatures(r, routes), ","); got != tt.want {
				t.Errorf("needed = %q, want %q", got, tt.want)
			}
		})
	}
}

// adr: 20261221215854 — a PR preview accepts its production app's customers,
// so that app's feature routes apply to it too.
func TestTenantFeatureRoutesApplyToPreviews(t *testing.T) {
	production := uuid.NewString()
	src := &fakeTenantFeatures{routesApp: production, routes: exportsRoute(), set: TenantFeatureSet{Restricted: true}}
	g := newFeatureGateway(t, uuid.NewString(), src)
	app := &g.h.backend.(*fakeBackend).app
	app.IsPreview, app.ProductionAppID = true, production
	featureProblem(t, g.do(http.MethodGet, "/exports/1", nil), http.StatusForbidden, api.CodeTenantFeatureNotIncluded)
	if w := g.do(http.MethodGet, "/other", nil); w.Code != http.StatusOK {
		t.Errorf("other route = %d", w.Code)
	}
}

// adr: 20261221215854 — one failed first read of an app's routes refuses only
// for a moment.
func TestTenantFeatureRoutesFirstReadRetriesSoon(t *testing.T) {
	src := &fakeTenantFeatures{err: errors.New("slow read")}
	g := newFeatureGateway(t, uuid.NewString(), src)
	featureProblem(t, g.do(http.MethodGet, "/", nil), http.StatusServiceUnavailable, api.CodeTenantFeaturesUnavailable)
	src.change(func(f *fakeTenantFeatures) { f.err = nil })
	g.now = g.now.Add(api.PlatformTenantFeatureFirstRetryAfter)
	if w := g.do(http.MethodGet, "/", nil); w.Code != http.StatusOK {
		t.Errorf("after the retry wait = %d %s", w.Code, w.Body)
	}
}
