// adr: 20261121170000
package main

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Amendment 7: a route split's route app is no service. No caller reaches
// it by service name or service address, the source app included; before
// the split marks it, it resolves like any app.
func TestRouteAppIsNoService(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "route-app-svc@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	create := func(slug string, mutate func(*state.App)) state.App {
		t.Helper()
		app := state.App{AccountID: acct.ID, Slug: slug, Type: state.AppTypeApp, Runtime: "node22", RAMMB: 256, MaxConcurrency: 1}
		if mutate != nil {
			mutate(&app)
		}
		created, err := store.CreateApp(ctx, app)
		if err != nil {
			t.Fatalf("CreateApp(%s): %v", slug, err)
		}
		return created
	}
	source := create("shop", nil)
	caller := create("web", nil)
	route := create("shop-exports", func(app *state.App) {
		app.Manifest.Ports = []api.WorkloadPort{{Name: "tcp-5432", Port: 5432, Protocol: api.WorkloadPortTCP}}
	})
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: route.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:route", Status: state.DeployPending})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	index, err := store.AppServiceAddressIndex(ctx, route.ID)
	if err != nil {
		t.Fatal(err)
	}
	address, ok := api.ServiceAddressForIndex(index)
	if !ok {
		t.Fatalf("index %d has no address", index)
	}
	byName := newServiceProxyResolver(store)
	byAddress := newServiceTCPTargetResolver(store)

	// Before the mark the route's app is an ordinary service.
	if got, ok, err := byName(ctx, caller.ID, route.Slug); err != nil || !ok || got.AppID != route.ID {
		t.Fatalf("unmarked app by name = %+v, %t, %v", got, ok, err)
	}
	if got, ok, err := byAddress(ctx, caller.ID, address); err != nil || !ok || got.AppID != route.ID {
		t.Fatalf("unmarked app by address = %+v, %t, %v", got, ok, err)
	}

	if err := store.MarkRouteApp(ctx, route.ID, source.ID); err != nil {
		t.Fatal(err)
	}
	for _, from := range []state.App{caller, source} {
		if got, ok, err := byName(ctx, from.ID, route.Slug); err != nil || ok {
			t.Fatalf("%s called the route's app by name: %+v, %t, %v; want not found", from.Slug, got, ok, err)
		}
		if got, ok, err := byAddress(ctx, from.ID, address); err != nil || ok {
			t.Fatalf("%s reached the route's app by service address: %+v, %t, %v; want not found", from.Slug, got, ok, err)
		}
	}
	// Other services still resolve.
	if got, ok, err := byName(ctx, caller.ID, source.Slug); err != nil || !ok || got.AppID != source.ID {
		t.Fatalf("source app by name = %+v, %t, %v", got, ok, err)
	}
}
