package main

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// tenantFeatureReader is the slice of the Postgres store feature routes need.
type tenantFeatureReader interface {
	ListPlatformTenantFeatureRoutes(ctx context.Context, appID string) ([]state.PlatformTenantFeatureRoute, error)
	PlatformTenantFeaturesAt(ctx context.Context, tenantID string, at time.Time) (state.PlatformTenantEffectiveFeatures, error)
}

// tenantFeatureStore adapts the store to the gateway's feature routes
// (ADR-20261221215854).
type tenantFeatureStore struct{ store tenantFeatureReader }

func (a tenantFeatureStore) TenantFeatureRoutes(ctx context.Context, appID string) ([]gateway.TenantFeatureRoute, error) {
	routes, err := a.store.ListPlatformTenantFeatureRoutes(ctx, appID)
	if err != nil {
		return nil, err
	}
	out := make([]gateway.TenantFeatureRoute, 0, len(routes))
	for _, r := range routes {
		out = append(out, gateway.TenantFeatureRoute{Method: r.Method, Path: r.Path, Feature: r.FeatureKey})
	}
	return out, nil
}

func (a tenantFeatureStore) TenantFeatures(ctx context.Context, tenantID string) (gateway.TenantFeatureSet, error) {
	got, err := a.store.PlatformTenantFeaturesAt(ctx, tenantID, time.Now())
	if errors.Is(err, state.ErrNotFound) {
		// Deleted since it was verified: it has nothing.
		return gateway.TenantFeatureSet{Restricted: true}, nil
	}
	if err != nil {
		return gateway.TenantFeatureSet{}, err
	}
	out := gateway.TenantFeatureSet{Restricted: got.Restricted, Features: append(append([]string{}, got.Plan...), got.Granted...)}
	if got.NextChange != nil {
		out.NextChange = *got.NextChange
	}
	return out, nil
}

// invocationTenantFeatures returns the features header of asynchronous
// runs: requests are checked when accepted, but the app may ask when it runs.
func (d *runDeps) invocationTenantFeatures(ctx context.Context, accountID, tenantID string) string {
	if d.tenantFeatures == nil || tenantID == "" {
		return ""
	}
	monetized := d.apiMonetization != nil && d.apiMonetization()
	if !monetized && !d.platformFlags.Enabled(platformflags.APIMonetization, platformflags.Subject{AccountID: accountID}) {
		return ""
	}
	return d.tenantFeatures.Header(ctx, tenantID)
}
