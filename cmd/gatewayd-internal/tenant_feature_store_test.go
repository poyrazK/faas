package main

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeFeatureReader struct {
	routes []state.PlatformTenantFeatureRoute
	have   state.PlatformTenantEffectiveFeatures
	err    error
}

func (f fakeFeatureReader) ListPlatformTenantFeatureRoutes(context.Context, string) ([]state.PlatformTenantFeatureRoute, error) {
	return f.routes, f.err
}

func (f fakeFeatureReader) PlatformTenantFeaturesAt(context.Context, string, time.Time) (state.PlatformTenantEffectiveFeatures, error) {
	return f.have, f.err
}

// adr: 20261221215854
func TestTenantFeatureStore(t *testing.T) {
	next := time.Now().Add(time.Hour)
	store := tenantFeatureStore{store: fakeFeatureReader{
		routes: []state.PlatformTenantFeatureRoute{{ID: "r", Method: "GET", Path: "/exports/**", FeatureKey: "exports"}},
		have:   state.PlatformTenantEffectiveFeatures{Restricted: true, Plan: []string{"sso"}, Granted: []string{"exports"}, NextChange: &next},
	}}
	routes, err := store.TenantFeatureRoutes(t.Context(), "app")
	if err != nil || !slices.Equal(routes, []gateway.TenantFeatureRoute{{Method: "GET", Path: "/exports/**", Feature: "exports"}}) {
		t.Errorf("routes = %+v, %v", routes, err)
	}
	set, err := store.TenantFeatures(t.Context(), "tenant")
	if err != nil || !set.Restricted || !slices.Equal(set.Features, []string{"sso", "exports"}) || !set.NextChange.Equal(next) {
		t.Errorf("features = %+v, %v", set, err)
	}
	store.store = fakeFeatureReader{err: state.ErrNotFound}
	if set, err := store.TenantFeatures(t.Context(), "gone"); err != nil || !set.Restricted || len(set.Features) != 0 {
		t.Errorf("deleted customer = %+v, %v", set, err)
	}
	store.store = fakeFeatureReader{err: errors.New("database down")}
	if _, err := store.TenantFeatures(t.Context(), "tenant"); err == nil {
		t.Error("an unreadable store gave an answer")
	}
}

// adr: 20261221215854 — an asynchronous run tells the app the customer's
// features, whatever its stored headers say.
func TestInvocationCarriesTenantFeatures(t *testing.T) {
	deps := &runDeps{apiMonetization: func() bool { return true }}
	deps.tenantFeatures = gateway.NewTenantFeatures(tenantFeatureStore{store: fakeFeatureReader{
		have: state.PlatformTenantEffectiveFeatures{Restricted: true, Plan: []string{"exports"}}}}, nil)
	var got []string
	a := &synthAdapter{tenantFeatures: deps.invocationTenantFeatures, forward: func(gateway.Target) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.Header.Values(api.PlatformTenantFeaturesHeader)
			w.WriteHeader(http.StatusOK)
		})
	}}
	run := func(tenantID string) []string {
		t.Helper()
		got = nil
		inv := state.Invocation{AppID: "app", ID: "inv", AccountID: "account", PlatformTenantID: tenantID, Method: http.MethodPost, Path: "/",
			Headers: []byte(`{"X-Faas-Platform-Tenant-Features":"sso"}`)}
		if _, _, _, err := a.forwardInvocationWithStatusAndBody(t.Context(), gateway.Target{InstanceID: "i", NodeID: "n"}, inv, state.InvocationVersion{}, false); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := run("tenant"); !slices.Equal(got, []string{"exports"}) {
		t.Errorf("header = %q", got)
	}
	if got := run(""); len(got) != 0 {
		t.Errorf("header without a customer = %q", got)
	}
	deps.apiMonetization = nil
	if got := run("tenant"); len(got) != 0 {
		t.Errorf("header with monetization off = %q", got)
	}
}
