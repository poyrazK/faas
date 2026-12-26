package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestGatewayCompanionRoutesRequireIngressConsensus(t *testing.T) {
	const roster = `[{"name":"proxy","type":"sidecar","port":8081,"primary_ingress":true},{"name":"metrics","type":"sidecar","port":9090}]`
	routes, ingress, err := gatewayCompanionRoutes([]state.Deployment{
		{ID: "a", TrafficPercent: 50, Sidecars: json.RawMessage(roster)},
		{ID: "b", TrafficPercent: 50, Sidecars: json.RawMessage(roster)},
	})
	if err != nil || ingress != 8081 || len(routes) != 2 {
		t.Fatalf("routes=%+v ingress=%d err=%v", routes, ingress, err)
	}
	_, _, err = gatewayCompanionRoutes([]state.Deployment{
		{ID: "a", TrafficPercent: 50, Sidecars: json.RawMessage(roster)},
		{ID: "b", TrafficPercent: 50, Sidecars: json.RawMessage(`[{"name":"proxy","type":"sidecar","port":8082,"primary_ingress":true}]`)},
	})
	if err == nil {
		t.Fatal("mixed primary ingress rollout was accepted")
	}
}

func TestGatewayCompanionRoutesIgnoreZeroTrafficRevision(t *testing.T) {
	routes, ingress, err := gatewayCompanionRoutes([]state.Deployment{
		{ID: "live", TrafficPercent: 100, Sidecars: json.RawMessage(`[{"name":"proxy","type":"sidecar","port":8081,"primary_ingress":true}]`)},
		{ID: "parked", TrafficPercent: 0, Sidecars: json.RawMessage(`[]`)},
	})
	if err != nil || ingress != 8081 || len(routes) != 1 || routes[0].Name != "proxy" {
		t.Fatalf("routes=%+v ingress=%d err=%v", routes, ingress, err)
	}
}

// seedApp creates an account + app in the store and returns the app.
func seedApp(t *testing.T, store state.Store, slug string, plan api.Plan) state.App {
	t.Helper()
	ctx := context.Background()
	acct, err := store.CreateAccount(ctx, slug+"@local", plan)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: acct.ID,
		Slug:      slug,
		Type:      state.AppTypeApp,
		RAMMB:     128,
		Status:    state.AppActive,
	})
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	return app
}

func TestPgRouter_ResolveSlugHost(t *testing.T) {
	store := state.NewMemStore()
	app := seedApp(t, store, "blog", api.PlanPro)
	r := pgRouter{store: store, appsSuffix: ".apps.gregale.dev"}

	got, ok, err := r.ResolveHost(context.Background(), "blog.apps.gregale.dev")
	if err != nil || !ok {
		t.Fatalf("ResolveHost ok=%v err=%v", ok, err)
	}
	if got.ID != app.ID || got.Plan != api.PlanPro {
		t.Errorf("resolved = %+v, want id=%s plan=pro", got, app.ID)
	}
}

func TestPgRouter_ResolveDeploymentPreviewPinsRevision(t *testing.T) {
	store := state.NewMemStore()
	app := seedApp(t, store, "orders", api.PlanPro)
	deployment, err := store.CreateDeployment(context.Background(), state.Deployment{
		AppID: app.ID, Status: state.DeployLive, Scope: "staging",
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	host := gateway.BuildDeploymentPreviewURL(".gregale.dev", deployment.Revision, app.Slug)
	router := pgRouter{
		store: store, appsSuffix: ".gregale.dev", deploySuffix: ".gregale.dev",
	}

	resolved, ok, err := router.ResolveHost(context.Background(), host)
	if err != nil || !ok {
		t.Fatalf("ResolveHost(%q) ok=%v err=%v", host, ok, err)
	}
	if resolved.ID != app.ID || resolved.PinnedDeploymentID != deployment.ID || resolved.PinnedDeploymentScope != "staging" {
		t.Fatalf("resolved = %+v, want app=%q deployment=%q scope=staging", resolved, app.ID, deployment.ID)
	}
	if err := store.MarkDeploymentSuperseded(context.Background(), deployment.ID); err != nil {
		t.Fatalf("MarkDeploymentSuperseded: %v", err)
	}
	if _, ok, err := router.ResolveHost(context.Background(), host); err != nil || ok {
		t.Fatalf("superseded deployment preview ok=%v err=%v, want false/nil", ok, err)
	}
}

func TestPgRouter_EnvironmentHostFollowsLiveScopeAndChecksOwnership(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "environment-host@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "shop", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "shop-api", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	environment, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	router := pgRouter{store: store, appsSuffix: ".gregale.dev", deploySuffix: ".gregale.dev"}
	host := gateway.BuildEnvironmentHost(".gregale.dev", environment.ID, app.ID)
	if !router.IsDynamicRouteHost(host) {
		t.Fatal("environment URL was not marked dynamic")
	}
	if _, ok, err := router.ResolveHost(ctx, host); err != nil || ok {
		t.Fatalf("undeployed environment route = ok %v err %v, want 404", ok, err)
	}
	// The named URL must not inherit a different environment's sidecar
	// ingress contract when both scopes have live releases.
	if _, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, Scope: "production", Status: state.DeployLive,
		Sidecars: json.RawMessage(`[{"name":"proxy","type":"sidecar","port":8081,"primary_ingress":true}]`),
	}); err != nil {
		t.Fatal(err)
	}
	first, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "staging", Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	resolved, ok, err := router.ResolveHost(ctx, host)
	if err != nil || !ok || resolved.PinnedDeploymentID != first.ID || resolved.PinnedDeploymentScope != "staging" {
		t.Fatalf("first environment route = %+v ok=%v err=%v", resolved, ok, err)
	}
	if _, err := store.PutProjectEnvironmentRoutePolicy(ctx, state.ProjectEnvironmentRoutePolicy{
		AccountID: account.ID, ProjectID: project.ID, AppID: app.ID, EnvironmentSlug: "staging",
		OnlyAllowDeclaredRoutes: true, DeclaredRoutes: []state.DeclaredRoute{{Path: "/staging", Methods: []string{"GET"}}},
	}); err != nil {
		t.Fatal(err)
	}
	scoped, err := newDeclaredRoutesMatcher(store).ResolveScopedRoutePolicy(ctx, resolved)
	if err != nil || !scoped.OnlyAllowDeclaredRoutes || len(scoped.DeclaredRoutes) != 1 || scoped.DeclaredRoutes[0].Path != "/staging" {
		t.Fatalf("environment URL did not select scoped routes: %+v err=%v", scoped, err)
	}
	if err := store.MarkDeploymentSuperseded(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "staging", Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	resolved, ok, err = router.ResolveHost(ctx, host)
	if err != nil || !ok || resolved.PinnedDeploymentID != second.ID {
		t.Fatalf("promoted environment route = %+v ok=%v err=%v", resolved, ok, err)
	}
	otherProject, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "other", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	otherApp, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: otherProject.ID, Slug: "other-api", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := router.ResolveHost(ctx, gateway.BuildEnvironmentHost(".gregale.dev", environment.ID, otherApp.ID)); err != nil || ok {
		t.Fatalf("cross-project environment route = ok %v err %v, want 404", ok, err)
	}
	if err := store.MarkDeploymentSuperseded(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteProjectEnvironment(ctx, account.ID, project.ID, "staging"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := router.ResolveHost(ctx, host); err != nil || ok {
		t.Fatalf("deleted environment route = ok %v err %v, want 404", ok, err)
	}
}

func TestPgRouter_DeploymentPreviewRejectsInactiveRevision(t *testing.T) {
	store := state.NewMemStore()
	app := seedApp(t, store, "orders-failed", api.PlanPro)
	deployment, err := store.CreateDeployment(context.Background(), state.Deployment{
		AppID: app.ID, Status: state.DeployFailed,
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	host := gateway.BuildDeploymentPreviewURL(".gregale.dev", deployment.Revision, app.Slug)
	router := pgRouter{store: store, deploySuffix: ".gregale.dev"}

	if _, ok, err := router.ResolveHost(context.Background(), host); err != nil || ok {
		t.Fatalf("inactive deployment route ok=%v err=%v, want false/nil", ok, err)
	}
}

func TestPgRouter_ResolveDeploymentAliasPinsRevision(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	app := seedApp(t, store, "orders-api", api.PlanPro)
	first, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDeploymentAlias(ctx, app.ID, "canary", first.ID); err != nil {
		t.Fatalf("SetDeploymentAlias: %v", err)
	}
	label, ok := api.DeploymentAliasHostLabel(app.ID, "canary")
	if !ok {
		t.Fatal("DeploymentAliasHostLabel rejected valid alias")
	}
	router := pgRouter{store: store, appsSuffix: ".apps.gregale.dev"}
	got, ok, err := router.ResolveHost(ctx, label+".apps.gregale.dev")
	if err != nil || !ok {
		t.Fatalf("ResolveHost ok=%v err=%v", ok, err)
	}
	if got.ID != app.ID || got.PinnedDeploymentID != first.ID {
		t.Fatalf("alias route = app %q deployment %q, want app %q deployment %q", got.ID, got.PinnedDeploymentID, app.ID, first.ID)
	}
	if _, err := store.RenameApp(ctx, app.AccountID, app.Slug, "orders-renamed"); err != nil {
		t.Fatalf("RenameApp: %v", err)
	}
	got, ok, err = router.ResolveHost(ctx, label+".apps.gregale.dev")
	if err != nil || !ok || got.PinnedDeploymentID != first.ID {
		t.Fatalf("renamed app alias route = %+v, ok=%v err=%v; want stable host and pinned target", got, ok, err)
	}

	if err := store.UpdateDeploymentStatus(ctx, first.ID, state.DeploySuperseded, ""); err != nil {
		t.Fatalf("supersede target: %v", err)
	}
	got, ok, err = router.ResolveHost(ctx, label+".apps.gregale.dev")
	if err != nil || !ok || got.PinnedDeploymentID != first.ID {
		t.Fatalf("superseded alias route = %+v, ok=%v err=%v; want pinned superseded target", got, ok, err)
	}

	if err := store.ClearDeployment(ctx, first.ID, "test"); err != nil {
		t.Fatalf("clear target: %v", err)
	}
	if _, ok, err := router.ResolveHost(ctx, label+".apps.gregale.dev"); err != nil || ok {
		t.Fatalf("deleted alias target resolved: ok=%v err=%v", ok, err)
	}
}

func TestPgRouter_InternalAppIsNotPubliclyRouted(t *testing.T) {
	store := state.NewMemStore()
	app := seedApp(t, store, "private", api.PlanPro)
	internal := api.AppVisibilityInternal
	if _, err := store.UpdateApp(context.Background(), app.ID, state.UpdateAppParams{
		Visibility: &internal, SetVisibility: true,
	}); err != nil {
		t.Fatal(err)
	}
	r := pgRouter{store: store, appsSuffix: ".apps.gregale.dev"}
	if _, ok, err := r.ResolveHost(context.Background(), "private.apps.gregale.dev"); err != nil || ok {
		t.Fatalf("internal public route ok=%v err=%v, want false/nil", ok, err)
	}
}

// A kind=route rule's target resolved through toApp, so a same-account rule
// served an internal app on a public host although private apps are off the
// public edge entirely. Targets now take the public-visibility check.
func TestRouteTargetResolverRefusesInternalApps(t *testing.T) {
	store := state.NewMemStore()
	seedApp(t, store, "public-api", api.PlanPro)
	private := seedApp(t, store, "private-api", api.PlanPro)
	internal := api.AppVisibilityInternal
	if _, err := store.UpdateApp(context.Background(), private.ID, state.UpdateAppParams{
		Visibility: &internal, SetVisibility: true,
	}); err != nil {
		t.Fatal(err)
	}
	resolve := routeTargetResolver(store, nil, nil)
	if got, ok := resolve(context.Background(), "public-api"); !ok || got.Slug != "public-api" {
		t.Fatalf("public target = %+v, ok=%v; want it resolved", got, ok)
	}
	if got, ok := resolve(context.Background(), "private-api"); ok {
		t.Fatalf("internal target resolved for a public route: %+v", got)
	}
	if _, ok := resolve(context.Background(), "ghost"); ok {
		t.Fatal("unknown target resolved")
	}
}

// The production route-target path (the policy loader) keeps internal apps
// off public route targets too.
func TestResolvePublicAppSlugRefusesInternalApps(t *testing.T) {
	store := state.NewMemStore()
	seedApp(t, store, "public-api", api.PlanPro)
	private := seedApp(t, store, "private-api", api.PlanPro)
	internal := api.AppVisibilityInternal
	if _, err := store.UpdateApp(context.Background(), private.ID, state.UpdateAppParams{
		Visibility: &internal, SetVisibility: true,
	}); err != nil {
		t.Fatal(err)
	}
	r := pgRouter{store: store}
	if got, ok, err := r.resolvePublicAppSlug(context.Background(), "public-api"); err != nil || !ok || got.Slug != "public-api" {
		t.Fatalf("public target = %+v, ok=%v, err=%v; want it resolved", got, ok, err)
	}
	if got, ok, err := r.resolvePublicAppSlug(context.Background(), "private-api"); err != nil || ok {
		t.Fatalf("internal target resolved for a public route: %+v, err=%v", got, err)
	}
}

func TestPgRouter_UnknownSlugIsNotFound(t *testing.T) {
	r := pgRouter{store: state.NewMemStore(), appsSuffix: ".apps.gregale.dev"}
	if _, ok, err := r.ResolveHost(context.Background(), "ghost.apps.gregale.dev"); ok || err != nil {
		t.Fatalf("ghost host ok=%v err=%v, want false/nil", ok, err)
	}
}

func TestPgRouter_MultiLabelPrefixRejected(t *testing.T) {
	store := state.NewMemStore()
	seedApp(t, store, "blog", api.PlanFree)
	r := pgRouter{store: store, appsSuffix: ".apps.gregale.dev"}
	// "x.blog.apps.gregale.dev" must NOT route to slug "blog" — only a single
	// label under the suffix is a platform subdomain.
	if _, ok, _ := r.ResolveHost(context.Background(), "x.blog.apps.gregale.dev"); ok {
		t.Fatal("multi-label prefix routed to an app")
	}
}

func TestPgRouter_CustomDomainVerifiedOnly(t *testing.T) {
	store := state.NewMemStore()
	app := seedApp(t, store, "shop", api.PlanScale)
	ctx := context.Background()
	if _, err := store.CreateCustomDomain(ctx, "shop.io", app.ID, "tok"); err != nil {
		t.Fatalf("CreateCustomDomain: %v", err)
	}
	r := pgRouter{store: store, appsSuffix: ".apps.gregale.dev"}

	// Unverified → not routable.
	if _, ok, _ := r.ResolveHost(ctx, "shop.io"); ok {
		t.Fatal("unverified custom domain routed")
	}
	// Verified → routes to the app with the account plan.
	if err := store.MarkDomainVerified(ctx, "shop.io"); err != nil {
		t.Fatalf("MarkDomainVerified: %v", err)
	}
	if active, err := r.CachedCustomDomainRouteActive(ctx, "shop.io", app.ID); err != nil || !active {
		t.Fatalf("verified application-wide custom domain cache active=%v err=%v", active, err)
	}
	got, ok, err := r.ResolveHost(ctx, "shop.io")
	if err != nil || !ok {
		t.Fatalf("verified custom domain ok=%v err=%v", ok, err)
	}
	if got.ID != app.ID || got.Plan != api.PlanScale {
		t.Errorf("resolved = %+v", got)
	}
}

func TestPgRouter_EnvironmentCustomDomainFollowsOnlyThatEnvironment(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "environment-domain@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "environment-domain"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: account.ID, ProjectID: project.ID, Slug: "environment-domain-api", Status: state.AppActive,
		Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600},
	})
	if err != nil {
		t.Fatal(err)
	}
	environment, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateCustomDomainInEnvironmentIfUnderQuota(ctx, "staging.example.test", app.ID, environment.ID, "token", 100, 500); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDomainVerified(ctx, "staging.example.test"); err != nil {
		t.Fatal(err)
	}
	router := pgRouter{store: store, appsSuffix: ".apps.gregale.dev", deploySuffix: ".gregale.dev"}
	if active, err := router.CachedCustomDomainRouteActive(ctx, "staging.example.test", app.ID); err != nil || active {
		t.Fatalf("environment-scoped domain cache active=%v err=%v, want false/nil", active, err)
	}
	production, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	firstStaging, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "staging", Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, "staging", 1800, []state.ProjectReleaseMember{{
		AppID: app.ID, DeploymentID: firstStaging.ID,
	}}); err != nil {
		t.Fatal(err)
	}
	resolved, ok, err := router.ResolveHost(ctx, "staging.example.test")
	if err != nil || !ok || resolved.PinnedDeploymentID != firstStaging.ID || resolved.PinnedDeploymentScope != "staging" || !resolved.DynamicRoute {
		t.Fatalf("environment custom domain = %+v ok=%v err=%v", resolved, ok, err)
	}
	if resolved.PinnedDeploymentID == production.ID {
		t.Fatal("environment custom domain routed to production")
	}
	secondStaging, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "staging", Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	resolved, ok, err = router.ResolveHost(ctx, "staging.example.test")
	if err != nil || !ok || resolved.PinnedDeploymentID != firstStaging.ID {
		t.Fatalf("unpublished staging deployment changed route = %+v ok=%v err=%v", resolved, ok, err)
	}
	if _, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, "staging", 1800, []state.ProjectReleaseMember{{
		AppID: app.ID, DeploymentID: secondStaging.ID,
	}}); err != nil {
		t.Fatal(err)
	}
	resolved, ok, err = router.ResolveHost(ctx, "staging.example.test")
	if err != nil || !ok || resolved.PinnedDeploymentID != secondStaging.ID {
		t.Fatalf("promoted environment custom domain = %+v ok=%v err=%v", resolved, ok, err)
	}
	if err := store.MarkDeploymentSuperseded(ctx, firstStaging.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentSuperseded(ctx, secondStaging.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteProjectEnvironment(ctx, account.ID, project.ID, "staging"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := router.ResolveHost(ctx, "staging.example.test"); err != nil || ok {
		t.Fatalf("deleted environment domain = ok=%v err=%v, want false/nil", ok, err)
	}
}

func TestPgRouter_WildcardCustomDomainRoutesSubdomains(t *testing.T) {
	store := state.NewMemStore()
	app := seedApp(t, store, "wildcard", api.PlanPro)
	ctx := context.Background()
	if _, err := store.CreateCustomDomain(ctx, "*.example.com", app.ID, "tok"); err != nil {
		t.Fatalf("CreateCustomDomain: %v", err)
	}
	if err := store.MarkDomainVerified(ctx, "*.example.com"); err != nil {
		t.Fatalf("MarkDomainVerified: %v", err)
	}
	r := pgRouter{store: store, appsSuffix: ".apps.gregale.dev"}
	got, ok, err := r.ResolveHost(ctx, "api.example.com")
	if err != nil || !ok || got.ID != app.ID {
		t.Fatalf("wildcard resolve = %+v, ok=%v, err=%v", got, ok, err)
	}
	if _, ok, err := r.ResolveHost(ctx, "example.com"); err != nil || ok {
		t.Fatalf("wildcard apex resolve ok=%v err=%v, want false/nil", ok, err)
	}
}

func TestPgRouter_DeletedAppNotRouted(t *testing.T) {
	store := state.NewMemStore()
	app := seedApp(t, store, "gone", api.PlanFree)
	if err := store.DeleteApp(context.Background(), app.ID); err != nil {
		t.Fatalf("DeleteApp: %v", err)
	}
	r := pgRouter{store: store, appsSuffix: ".apps.gregale.dev"}
	if _, ok, _ := r.ResolveHost(context.Background(), "gone.apps.gregale.dev"); ok {
		t.Fatal("deleted app still routed")
	}
}

func TestAppsSuffix(t *testing.T) {
	cases := map[string]string{
		"":                   "",
		"apps.gregale.dev":   ".apps.gregale.dev",
		".apps.gregale.dev":  ".apps.gregale.dev",
		" apps.Example.COM ": ".apps.example.com",
	}
	for in, want := range cases {
		if got := appsSuffix(in); got != want {
			t.Errorf("appsSuffix(%q) = %q, want %q", in, got, want)
		}
	}
}

// fakeInvalidator records EvictInstance / FlushRoutes /
// InvalidatePublicAuth calls (issue #477 / ADR-079) and
// RefreshDeploymentWeights calls (issue #556 / PR-B).
// ResetEdgeRules (ADR-089 PR 3) is a no-op here — the test
// is about the switch-arm dispatch, not the matcher itself.
// ResetApp (ADR-091 amendment) is a no-op here for the same
// reason — the test asserts the dispatch arm is taken, not
// the per-app cache delete semantics (those live in
// pkg/gateway's pgbackend_test.go).
type fakeInvalidator struct {
	mu                 sync.Mutex
	evicted            map[string]string // instance_id -> app_id
	flushCnt           int
	publicAuthCnt      int
	refreshed          []string // app_ids that received RefreshDeploymentWeights
	refreshOrder       []string // route refresh ordering: targets must precede weights
	resetCnt           int      // ResetEdgeRules call count (ADR-089 PR 3)
	resetApps          []string // app_ids that received ResetApp (ADR-091 amendment)
	routeInvalidations []string
	// responseCacheByApp (ADR-122 §Decision) records app_ids
	// that received InvalidateResponseCacheByApp — paired
	// 1:1 with resetApps in the NotifyAppChanged handler arm
	// so tests can assert both fire on the same notification.
	responseCacheByApp  []string
	responseCacheByPath []struct {
		appID    string
		pathGlob string
	}
	responseCacheByTag []struct{ appID, tag string }
	// responseCacheAll counts InvalidateResponseCacheAll calls
	// (the NotifyEdgeRuleChanged handler arm fires wholesale).
	responseCacheAll int
	// remintSurfaces records the surface_ids that received
	// RequestCertForSurface (ADR-100 / issue #879). remintErr
	// makes the call return that error so the test can assert
	// the log-and-swallow path.
	remintSurfaces []string
	remintErr      error
	// resetCorsPresetsAccounts records the account_ids that
	// received ResetCorsPresets (issue #975 #4 PR-B /
	// ADR-129 D4). One entry per NotifyCorsPresetChanged
	// notification — the trigger at migrations/00428 fires
	// pg_notify('cors_preset_changed', account_id) on every
	// cors_presets INSERT / UPDATE / DELETE.
	resetCorsPresetsAccounts []string
	// mirrorRefreshed (issue #72 / ADR-125 PR-A3) records
	// app_ids that received RefreshMirrorRules via a
	// kind="mirror" deployment_changed notify. Paired with
	// `refreshed` for the kind=traffic / kind="" discriminator.
	mirrorRefreshed []string
	// liveRefreshed records running-instance refreshes. Service
	// replicas are admitted out-of-band by schedd and must be merged
	// into an already-warm picker.
	liveRefreshed  []string
	liveRefreshErr error
}

func (f *fakeInvalidator) EvictInstance(appID, instanceID string) {
	f.mu.Lock()
	if f.evicted == nil {
		f.evicted = map[string]string{}
	}
	f.evicted[instanceID] = appID
	f.mu.Unlock()
}
func (f *fakeInvalidator) FlushRoutes() {
	f.mu.Lock()
	f.flushCnt++
	f.mu.Unlock()
}
func (f *fakeInvalidator) InvalidatePublicAuth() {
	f.mu.Lock()
	f.publicAuthCnt++
	f.mu.Unlock()
}
func (f *fakeInvalidator) ResetEdgeRules() {
	f.mu.Lock()
	f.resetCnt++
	f.mu.Unlock()
}
func (f *fakeInvalidator) InvalidateRoutesForApp(appID string) {
	f.mu.Lock()
	f.routeInvalidations = append(f.routeInvalidations, appID)
	f.mu.Unlock()
}
func (f *fakeInvalidator) ResetApp(appID string) {
	f.mu.Lock()
	f.resetApps = append(f.resetApps, appID)
	f.mu.Unlock()
}
func (f *fakeInvalidator) InvalidateResponseCacheByApp(appID string) {
	f.mu.Lock()
	f.responseCacheByApp = append(f.responseCacheByApp, appID)
	f.mu.Unlock()
}
func (f *fakeInvalidator) InvalidateResponseCacheByPath(appID, pathGlob string) error {
	f.mu.Lock()
	f.responseCacheByPath = append(f.responseCacheByPath, struct {
		appID    string
		pathGlob string
	}{appID: appID, pathGlob: pathGlob})
	f.mu.Unlock()
	return nil
}
func (f *fakeInvalidator) InvalidateResponseCacheByTag(appID, tag string) error {
	f.mu.Lock()
	f.responseCacheByTag = append(f.responseCacheByTag, struct{ appID, tag string }{appID, tag})
	f.mu.Unlock()
	return nil
}
func (f *fakeInvalidator) InvalidateResponseCacheAll() {
	f.mu.Lock()
	f.responseCacheAll++
	f.mu.Unlock()
}
func (f *fakeInvalidator) RefreshDeploymentWeights(_ context.Context, appID string) error {
	f.mu.Lock()
	f.refreshed = append(f.refreshed, appID)
	f.refreshOrder = append(f.refreshOrder, "weights")
	f.mu.Unlock()
	return nil
}
func (f *fakeInvalidator) RefreshMirrorRules(_ context.Context, appID string) error {
	f.mu.Lock()
	f.mirrorRefreshed = append(f.mirrorRefreshed, appID)
	f.mu.Unlock()
	return nil
}
func (f *fakeInvalidator) RefreshLiveTargets(_ context.Context, appID string) error {
	f.mu.Lock()
	f.liveRefreshed = append(f.liveRefreshed, appID)
	f.refreshOrder = append(f.refreshOrder, "targets")
	err := f.liveRefreshErr
	f.mu.Unlock()
	return err
}
func (f *fakeInvalidator) RequestCertForSurface(_ context.Context, surfaceID string) error {
	f.mu.Lock()
	f.remintSurfaces = append(f.remintSurfaces, surfaceID)
	err := f.remintErr
	f.mu.Unlock()
	return err
}
func (f *fakeInvalidator) ResetCorsPresets(accountID string) {
	f.mu.Lock()
	f.resetCorsPresetsAccounts = append(f.resetCorsPresetsAccounts, accountID)
	f.mu.Unlock()
}

func TestHandleInvalidation(t *testing.T) {
	f := &fakeInvalidator{}
	log := testLogger()
	const appID = "51f496b9-1c33-4756-8f7d-4153149cbba5"

	handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyInstanceChanged, Payload: `{"instance_id":"i-1","app_id":"app-7","state":"parked"}`}, log)
	// Mixed-version compatibility accepts the legacy bare app UUID while new
	// producers emit the canonical JSON envelope. The handler drops only that
	// app from the cache rather than flushing unrelated routes.
	handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyAppChanged, Payload: appID}, log)
	handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyDomainChanged, Payload: `{"domain":"x.io"}`}, log)
	// Malformed instance payload → no evict, no panic.
	handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyInstanceChanged, Payload: `not json`}, log)
	// instance payload missing instance_id → no evict.
	handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyInstanceChanged, Payload: `{"app_id":"app-7"}`}, log)
	// Unknown channel → ignored.
	handleInvalidation(context.Background(), f, db.Notification{Channel: "other", Payload: `{}`}, log)

	f.mu.Lock()
	defer f.mu.Unlock()
	if got, want := f.evicted["i-1"], "app-7"; got != want {
		t.Errorf("evicted[i-1] = %q, want %q", got, want)
	}
	if len(f.evicted) != 1 {
		t.Errorf("evicted map = %v, want 1 entry", f.evicted)
	}
	// FlushRoutes fires only for NotifyDomainChanged (1x). NotifyAppChanged
	// invalidates only that app's hostname routes, preserving other apps.
	if f.flushCnt != 1 {
		t.Errorf("flush count = %d, want 1 (domain only; NotifyAppChanged uses ResetApp)", f.flushCnt)
	}
	if len(f.resetApps) != 1 || f.resetApps[0] != appID {
		t.Errorf("resetApps = %v, want [%s]", f.resetApps, appID)
	}
	if len(f.routeInvalidations) != 1 || f.routeInvalidations[0] != appID {
		t.Errorf("route invalidations = %v, want [%s]", f.routeInvalidations, appID)
	}
}

func TestHandleInvalidation_InstanceReadiness(t *testing.T) {
	backend := gateway.NewPGBackend(nil, nil, testLogger())
	backend.RecordTarget("app-7", gateway.Target{
		AppID: "app-7", NodeID: "node-1", InstanceID: "instance-1", RequiresReadiness: true,
		ReadinessGates: &gateway.ReadinessGates{RequiredSources: []string{"primary_app"}},
	})
	readyAt := time.Date(2026, 9, 23, 12, 0, 0, 0, time.UTC)

	handleInvalidation(context.Background(), backend, db.Notification{
		Channel: db.NotifyInstanceReadinessChanged,
		Payload: `{"app_id":"app-7","instance_id":"instance-1","source":"primary_app","status":"ready","at":"2026-09-23T12:00:00Z","event_id":8}`,
	}, testLogger())
	if got := backend.HealthyCount("app-7"); got != 1 {
		t.Fatalf("HealthyCount after ready notification = %d, want 1", got)
	}

	unreadyAt := readyAt.Add(time.Second).Format(time.RFC3339Nano)
	handleInvalidation(context.Background(), backend, db.Notification{
		Channel: db.NotifyInstanceReadinessChanged,
		Payload: `{"app_id":"app-7","instance_id":"instance-1","source":"primary_app","status":"unready","at":"` + unreadyAt + `","event_id":9}`,
	}, testLogger())
	if got := backend.HealthyCount("app-7"); got != 0 || backend.CapacityCount("app-7") != 1 {
		t.Fatalf("counts after unready notification = healthy %d, capacity %d; want 0,1", got, backend.CapacityCount("app-7"))
	}
}

// adr: 122
// TestHandleInvalidation_DeploymentChangedRefreshesWeights (issue #556 /
// PR-B) — a db.NotifyDeploymentChanged event must trigger
// RefreshDeploymentWeights on the picker so a `faas traffic set`
// takes effect within ~1s. Malformed / empty payloads are
// logged-and-dropped rather than crashing the edge loop.
func TestHandleInvalidation_DeploymentChangedRefreshesWeights(t *testing.T) {
	f := &fakeInvalidator{}
	log := testLogger()

	// Happy path: valid payload → refresh.
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyDeploymentChanged,
		Payload: `{"app_id":"app-7","deployment_id":"dep-3"}`,
	}, log)
	// Malformed payload → no refresh, no panic.
	handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyDeploymentChanged, Payload: `not json`}, log)
	// Empty app_id → no refresh.
	handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyDeploymentChanged, Payload: `{"app_id":"","deployment_id":"d-1"}`}, log)

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.refreshed) != 1 {
		t.Fatalf("refreshed = %v, want 1 entry (app-7)", f.refreshed)
	}
	if f.refreshed[0] != "app-7" {
		t.Errorf("refreshed[0] = %q, want app-7", f.refreshed[0])
	}
	if len(f.liveRefreshed) != 1 || f.liveRefreshed[0] != "app-7" {
		t.Errorf("target refreshes = %v, want [app-7]", f.liveRefreshed)
	}
	if got := strings.Join(f.refreshOrder, ","); got != "targets,weights" {
		t.Errorf("refresh order = %q, want targets,weights", got)
	}
	if len(f.responseCacheByApp) != 1 || f.responseCacheByApp[0] != "app-7" {
		t.Errorf("responseCacheByApp = %v, want [app-7]", f.responseCacheByApp)
	}
	if len(f.resetApps) != 1 || f.resetApps[0] != "app-7" {
		t.Errorf("resetApps = %v, want [app-7] for deployment companion-route refresh", f.resetApps)
	}
	if len(f.routeInvalidations) != 1 || f.routeInvalidations[0] != "app-7" {
		t.Errorf("routeInvalidations = %v, want [app-7]", f.routeInvalidations)
	}
}

func TestHandleInvalidation_DeploymentChangedDoesNotPublishWeightsWhenTargetRefreshFails(t *testing.T) {
	f := &fakeInvalidator{liveRefreshErr: errors.New("target refresh failed")}
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyDeploymentChanged,
		Payload: `{"kind":"traffic","app_id":"app-7","deployment_id":"dep-3"}`,
	}, testLogger())

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.liveRefreshed) != 1 || f.liveRefreshed[0] != "app-7" {
		t.Fatalf("target refreshes = %v, want [app-7]", f.liveRefreshed)
	}
	if len(f.refreshed) != 0 {
		t.Fatalf("weight refreshes = %v, want none after target refresh failure", f.refreshed)
	}
	if got := strings.Join(f.refreshOrder, ","); got != "targets" {
		t.Fatalf("refresh order = %q, want targets", got)
	}
}

func TestHandleDeploymentRouteInvalidationRefreshesWeightsAndTargets(t *testing.T) {
	f := &fakeInvalidator{}
	payload, applied := handleDeploymentRouteInvalidation(context.Background(), f,
		`{"app_id":"app-7","deployment_id":"dep-3","generation":44}`, testLogger())
	if !applied || payload.Generation != 44 {
		t.Fatalf("route invalidation = (%+v, %v), want generation 44 applied", payload, applied)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.refreshed) != 1 || f.refreshed[0] != "app-7" {
		t.Fatalf("weight refreshes = %v, want [app-7]", f.refreshed)
	}
	if len(f.liveRefreshed) != 1 || f.liveRefreshed[0] != "app-7" {
		t.Fatalf("target refreshes = %v, want [app-7]", f.liveRefreshed)
	}
	if len(f.responseCacheByApp) != 1 || f.responseCacheByApp[0] != "app-7" {
		t.Fatalf("response cache invalidations = %v, want [app-7]", f.responseCacheByApp)
	}
	if got := strings.Join(f.refreshOrder, ","); got != "targets,weights" {
		t.Fatalf("route refresh order = %q, want targets,weights", got)
	}
}

func TestHandleDeploymentRouteInvalidationRejectsMalformedPayload(t *testing.T) {
	f := &fakeInvalidator{}
	if _, applied := handleDeploymentRouteInvalidation(context.Background(), f,
		`{"app_id":"app-7","deployment_id":"dep-3"}`, testLogger()); applied {
		t.Fatal("route invalidation without a generation was applied")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.refreshed) != 0 || len(f.liveRefreshed) != 0 || len(f.responseCacheByApp) != 0 {
		t.Fatalf("malformed invalidation mutated caches: %+v", f)
	}
}

func TestHandleDeploymentRouteInvalidationDoesNotApplyPartialRefresh(t *testing.T) {
	f := &fakeInvalidator{liveRefreshErr: errors.New("target refresh failed")}
	if _, applied := handleDeploymentRouteInvalidation(context.Background(), f,
		`{"app_id":"app-7","deployment_id":"dep-3","generation":44}`, testLogger()); applied {
		t.Fatal("route invalidation was applied after target refresh failed")
	}
}

func TestHandleInvalidation_DeploymentSmokeChallenge(t *testing.T) {
	backend := gateway.NewPGBackend(nil, nil, testLogger())
	expires := time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	handleInvalidation(context.Background(), backend, db.Notification{
		Channel: db.NotifyDeploymentSmokeChallenge,
		Payload: `{"app_id":"app-7","deployment_id":"dep-3","token":"opaque","expires_at":"` + expires + `"}`,
	}, testLogger())
	if !backend.ValidateDeploymentSmoke("app-7", "dep-3", "opaque") {
		t.Fatal("gateway did not install deployment smoke challenge")
	}
}

func TestHandleInvalidation_CachePurge(t *testing.T) {
	f := &fakeInvalidator{}
	log := testLogger()
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyCachePurge,
		Payload: `{"app_id":"app-7","path_glob":"/products/*"}`,
	}, log)
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyCachePurge,
		Payload: `not json`,
	}, log)
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyCachePurge,
		Payload: `{"app_id":"app-7","tag":"product:42"}`,
	}, log)
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyCachePurge,
		Payload: `{"app_id":"app-7","path_glob":"*","tag":"product:42"}`,
	}, log)

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.responseCacheByPath) != 1 {
		t.Fatalf("responseCacheByPath = %v, want one entry", f.responseCacheByPath)
	}
	if got := f.responseCacheByPath[0]; got.appID != "app-7" || got.pathGlob != "/products/*" {
		t.Errorf("cache purge = %+v, want app-7 /products/*", got)
	}
	if len(f.responseCacheByTag) != 1 || f.responseCacheByTag[0].appID != "app-7" || f.responseCacheByTag[0].tag != "product:42" {
		t.Errorf("tag purge = %+v, want app-7 product:42", f.responseCacheByTag)
	}
}

// TestHandleInvalidation_CorsPresetChanged (issue #975 #4 PR-B /
// ADR-129 D4) — a db.NotifyCorsPresetChanged event must trigger
// ResetCorsPresets on the invalidator so the per-host edge-rule
// LRU drops the account's compiled CORS slices and the next
// request recompiles against the up-to-date preset row. The
// trigger at migrations/00428 fires on every cors_presets
// INSERT / UPDATE / DELETE; the payload is the bare account_id
// verbatim (NEW.account_id::text on INSERT/UPDATE, OLD on
// DELETE). Empty payload is logged-and-dropped: a future trigger
// without a payload falls back to no-op rather than crash.
func TestHandleInvalidation_CorsPresetChanged(t *testing.T) {
	f := &fakeInvalidator{}
	log := testLogger()

	// Happy path: valid account_id payload → reset recorded.
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyCorsPresetChanged,
		Payload: "acc-42",
	}, log)
	// Empty payload → no reset, no panic. (The trigger always
	// emits NEW/OLD.account_id; this is the defensive path for
	// any future trigger that forgets the payload.)
	handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyCorsPresetChanged, Payload: ""}, log)

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.resetCorsPresetsAccounts) != 1 {
		t.Fatalf("resetCorsPresetsAccounts = %v, want 1 entry (acc-42)", f.resetCorsPresetsAccounts)
	}
	if f.resetCorsPresetsAccounts[0] != "acc-42" {
		t.Errorf("resetCorsPresetsAccounts[0] = %q, want acc-42", f.resetCorsPresetsAccounts[0])
	}
}

// TestHandleInvalidation_EdgeRuleChanged (ADR-089 / issue #561 PR 3)
// pins the new arm: any db.NotifyEdgeRuleChanged event must trigger
// ResetEdgeRules on the invalidator so the per-host edge-rule LRU
// is dropped wholesale. Payload contents are intentionally dropped —
// the cache is per-host and the matcher can't surgical-evict without
// the rule's match_host. Malformed / unknown channels are no-ops.
func TestHandleInvalidation_EdgeRuleChanged(t *testing.T) {
	f := &fakeInvalidator{}
	log := testLogger()

	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyEdgeRuleChanged,
		Payload: `{"app_id":"app-7","rule_id":"r-1"}`,
	}, log)
	// Malformed payload → still reset (wholesale, payload-agnostic).
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyEdgeRuleChanged,
		Payload: `not json`,
	}, log)

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.resetCnt != 2 {
		t.Errorf("resetCnt = %d, want 2", f.resetCnt)
	}
}

// TestHandleInvalidation_LifecycleStatesDoNotEvict (issue #168) pins the
// cache-self-destruct guard: lifecycle states (waking/cold_booting/running)
// must NOT evict. The wake flow emits two notifications per successful
// wake — WAKING right after CreateInstance, RUNNING after vmmd boot —
// and the gateway adds the Target to its cache on the Admit RPC return
// between those two emissions. Evicting on either notification drops
// the Target we just added, defeating the cache.
func TestHandleInvalidation_LifecycleStatesDoNotEvict(t *testing.T) {
	for _, state := range []string{"waking", "cold_booting", "running"} {
		f := &fakeInvalidator{}
		log := testLogger()
		payload := `{"instance_id":"i-lifecycle","app_id":"app-9","state":"` + state + `"}`
		handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyInstanceChanged, Payload: payload}, log)

		f.mu.Lock()
		evicted := len(f.evicted)
		f.mu.Unlock()
		if evicted != 0 {
			t.Errorf("state=%q: evicted %d entries, want 0 (cache-self-destruct guard)", state, evicted)
		}
	}
}

func TestHandleInvalidation_RunningRefreshesLiveTargets(t *testing.T) {
	f := &fakeInvalidator{}
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyInstanceChanged,
		Payload: `{"instance_id":"service-2","app_id":"app-9","state":"running"}`,
	}, testLogger())

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.liveRefreshed) != 1 || f.liveRefreshed[0] != "app-9" {
		t.Fatalf("liveRefreshed = %v, want [app-9]", f.liveRefreshed)
	}
	if len(f.evicted) != 0 {
		t.Fatalf("running refresh evicted targets: %v", f.evicted)
	}
}

// TestHandleInvalidation_JobLifecycleIsNotAnAppInvalidation (issue #2763)
// pins the cross-daemon contract for job-task instance_changed payloads.
// Job instances have no app_id by design; the explicit kind discriminator
// keeps their normal running/stopped lifecycle out of the malformed-app
// warning path and out of the app target cache.
func TestHandleInvalidation_JobLifecycleIsNotAnAppInvalidation(t *testing.T) {
	for _, state := range []string{"running", "stopped"} {
		f := &fakeInvalidator{}
		payload := `{"kind":"job","instance_id":"job-instance-1","app_id":"","state":"` + state + `"}`
		handleInvalidation(context.Background(), f, db.Notification{
			Channel: db.NotifyInstanceChanged,
			Payload: payload,
		}, testLogger())

		f.mu.Lock()
		got := len(f.evicted)
		f.mu.Unlock()
		if got != 0 {
			t.Errorf("state=%q: evicted %d job entries, want 0", state, got)
		}
	}
}

func TestHandleInvalidation_JobPayloadStillRequiresInstanceID(t *testing.T) {
	f := &fakeInvalidator{}
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyInstanceChanged,
		Payload: `{"kind":"job","instance_id":"","app_id":"","state":"running"}`,
	}, testLogger())

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.evicted) != 0 {
		t.Fatalf("evicted malformed job payload: %v", f.evicted)
	}
}

// TestHandleInvalidation_TenantSurfaceChanged (ADR-100 / issue
// #879) pins the cert-remint dispatch: a db.NotifyTenantSurfaceChanged
// event must trigger RequestCertForSurface with the bare surface
// uuid as the argument. Errors are logged-and-swallowed so a
// transient CA failure can't block the notify loop. The test
// exercises both the success path and a remintErr return.
func TestHandleInvalidation_TenantSurfaceChanged(t *testing.T) {
	log := testLogger()

	// Success: the bare surface uuid is forwarded verbatim.
	f := &fakeInvalidator{}
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyTenantSurfaceChanged,
		Payload: "srf-abc-123",
	}, log)
	f.mu.Lock()
	if len(f.remintSurfaces) != 1 || f.remintSurfaces[0] != "srf-abc-123" {
		t.Errorf("remintSurfaces = %v, want [srf-abc-123]", f.remintSurfaces)
	}
	f.mu.Unlock()

	// remintErr is non-nil → handler logs and swallows; the next
	// event in the queue still dispatches.
	f = &fakeInvalidator{remintErr: errors.New("ca outage")}
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyTenantSurfaceChanged,
		Payload: "srf-second",
	}, log)
	f.mu.Lock()
	if len(f.remintSurfaces) != 1 || f.remintSurfaces[0] != "srf-second" {
		t.Errorf("remintSurfaces (err path) = %v, want [srf-second]", f.remintSurfaces)
	}
	f.mu.Unlock()
}

// TestHandleInvalidation_TerminalStatesEvict (issue #168 + Tier A5 /
// ADR-066) verifies the companion to the lifecycle test: terminal-ish
// states (stopped, failed, parked, snapshotting, migrating) DO evict so
// the next request re-admits on a different node / wakes fresh.
//
// Tier A5: state='migrating' is the cross-node live-instance handoff
// state (Phase 2 of the four-phase commit at pkg/sched/migration_handoff.go).
// Evicting on this state prevents the picker from routing traffic to a
// node whose VM is mid-Park-then-destroy — the next request must
// re-admit which lands on the destination's wake path.
func TestHandleInvalidation_TerminalStatesEvict(t *testing.T) {
	for _, state := range []string{"stopped", "failed", "parked", "snapshotting", "migrating", "draining"} {
		f := &fakeInvalidator{}
		log := testLogger()
		payload := `{"instance_id":"i-term","app_id":"app-9","state":"` + state + `"}`
		handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyInstanceChanged, Payload: payload}, log)

		f.mu.Lock()
		got := f.evicted["i-term"]
		f.mu.Unlock()
		if got != "app-9" {
			t.Errorf("state=%q: evicted[i-term] = %q, want app-9", state, got)
		}
	}
}

// TestAccountRateLimit_ThreeOhOneReturns429 — ADR-040 / issue #1680:
// burst+1 requests from the same Free account without refill, the last
// returns 429. Wires the production gateway handler against a real
// pgRouter + MemStore + PGBackend so the AccountID plumbing is exercised
// end-to-end (issue #292 threat model: botnet rotating across one
// customer's apps). The per-app limiter is bypassed so the test isolates
// the per-account scope; the per-account limiter uses a frozen clock so
// sequential requests don't refill mid-loop (Free plan: the burst is
// RateLimitPerAccountRPM tokens).
func TestAccountRateLimit_ThreeOhOneReturns429(t *testing.T) {
	store := state.NewMemStore()
	app := seedApp(t, store, "ratelimited", api.PlanFree) // Free: per-account burst 300
	ctx := context.Background()

	router := pgRouter{store: store, appsSuffix: ".apps.gregale.dev"}
	// Pre-resolve so the apps cache is warm — the test focuses on the
	// rate-limit path, not on cold-start latency.
	if _, ok, err := router.ResolveHost(ctx, "ratelimited.apps.gregale.dev"); !ok || err != nil {
		t.Fatalf("pre-resolve: ok=%v err=%v", ok, err)
	}

	// Real upstream the legacy proxy can talk to (no real Firecracker
	// here — the test only needs the proxy path to return 200 so the
	// 300 burst requests succeed and the final 429 fires on the per-account
	// scope).
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("hello"))
	}))
	t.Cleanup(upstream.Close)

	// FakeScheduler's nodeID is what the legacy proxy dials. Point it
	// at the upstream listener's address so the 300 successful requests
	// actually proxy and return 200.
	sched := gateway.NewFakeScheduler(upstream.Listener.Addr().String()).
		WithInstanceID("i-rl").
		WithWakeID("w-rl")
	backend := gateway.NewPGBackend(router, sched, testLogger())

	// Frozen clock so the per-account bucket doesn't refill during 301
	// sequential requests. Without this the Free plan refills 5 tokens/sec
	// and the test can race.
	frozen := time.Now()
	acctLim := gateway.NewLimiterWithClock(func() time.Time { return frozen })

	h := gateway.NewHandlerWith(backend, gateway.NewMetrics(), testLogger())
	h.SetWakeGateHook()
	h.WithLimiter(unlimitedLimiterForTest()) // bypass per-app scope
	h.WithAccountLimiter(acctLim)            // frozen-clock per-account

	// Drive burst+1 requests sequentially. The first burst succeed, and
	// the last is a 429 with x-faas-rate-limit-scope: account. (The test
	// name dates from the 300 RPM Free burst.)
	burst := api.PlanFree.RateLimitPerAccountRPM()
	var (
		ok200   int
		ok429   int
		last429 *httptest.ResponseRecorder
	)
	for i := 0; i <= burst; i++ {
		req := httptest.NewRequest("GET", "http://ratelimited.apps.gregale.dev/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		switch rec.Code {
		case http.StatusOK:
			ok200++
		case http.StatusTooManyRequests:
			ok429++
			last429 = rec
		default:
			t.Fatalf("request %d: status = %d, want 200 or 429", i, rec.Code)
		}
	}
	// burst successful, then one 429.
	if ok200 != burst {
		t.Errorf("ok200 = %d, want %d (Free per-account burst)", ok200, burst)
	}
	if ok429 != 1 {
		t.Errorf("ok429 = %d, want 1", ok429)
	}
	if last429 == nil {
		t.Fatal("last429 not captured")
	}
	if last429.Header().Get("x-faas-rate-limit-scope") != "account" {
		t.Errorf("301st request should carry x-faas-rate-limit-scope: account; got %q",
			last429.Header().Get("x-faas-rate-limit-scope"))
	}
	if last429.Header().Get("Retry-After") == "" {
		t.Error("429 should carry Retry-After")
	}

	// Scrape the metrics registry and confirm the per-account counter
	// incremented for this account (at least one — could be more if a
	// follow-up scrape happens).
	mrec := httptest.NewRecorder()
	mreq := httptest.NewRequest("GET", "/metrics", nil)
	h.Metrics().Handler().ServeHTTP(mrec, mreq)
	body := mrec.Body.String()
	want := `gateway_per_account_rate_limited_total{account_id="` + app.AccountID + `",plan="free"} `
	if !strings.Contains(body, want) {
		t.Errorf("missing exposition line %q in body:\n%s", want, body)
	}
}

// unlimitedLimiterForTest is the per-app noop limiter used by the 301-request
// acceptance test so the per-app bucket can't 429 the test before the
// per-account scope is exercised. Mirrors pkg/gateway/limiters_test.go's
// unlimitedLimiter but lives here because cmd/gatewayd-internal tests are
// `package main` and can't import test-only helpers from pkg/gateway's
// _test.go files.
func unlimitedLimiterForTest() *gateway.Limiter {
	return gateway.NewLimiter().WithNoop()
}

func TestPgRouterPreservesAppInstanceCeiling(t *testing.T) {
	store := state.NewMemStore()
	app := seedApp(t, store, "limited", api.PlanScale)
	app.MaxConcurrency = 1
	app.IdleTimeoutS = 17
	app.NodeID = "node-ssd"
	requestRPS, requestBurst := 7, 31
	app.RequestRateLimitRPS = &requestRPS
	app.RequestRateLimitBurst = &requestBurst
	app.Manifest.PreAuthRateLimit = &api.PreAuthRateLimitConfig{
		Mode: api.PreAuthRateLimitObserve, RequestsPerSecond: 3, Burst: 6,
		Routes: []api.PreAuthRouteLimit{{Method: "POST", Path: "/login", RequestsPerSecond: 1, Burst: 2,
			FailedResponses: &api.PreAuthFailedResponseLimit{FailuresPerMinute: 5, Burst: 1}}},
	}
	r := pgRouter{store: store}
	got, ok, err := r.toApp(context.Background(), app)
	if err != nil || !ok {
		t.Fatalf("toApp ok=%v err=%v", ok, err)
	}
	if got.MaxConcurrency != 1 {
		t.Fatalf("app ceiling = %d, want 1", got.MaxConcurrency)
	}
	if got.IdleTimeoutS != 17 || got.NodeID != "node-ssd" {
		t.Fatalf("routing fields = idle:%d node:%q, want 17/node-ssd", got.IdleTimeoutS, got.NodeID)
	}
	if got.RequestRateLimitRPS != requestRPS || got.RequestRateLimitBurst != requestBurst {
		t.Fatalf("request rate policy = %d/%d, want %d/%d", got.RequestRateLimitRPS, got.RequestRateLimitBurst, requestRPS, requestBurst)
	}
	if !reflect.DeepEqual(got.PreAuthRateLimit, app.Manifest.PreAuthRateLimit) {
		t.Fatalf("pre-auth rate policy = %+v, want %+v", got.PreAuthRateLimit, app.Manifest.PreAuthRateLimit)
	}
	if got.Type != gateway.AppTypeApp {
		t.Fatalf("app type = %q, want %q", got.Type, gateway.AppTypeApp)
	}
}

// TestHandleInvalidation_AppDeleteAndAccountDeleted — an app delete and an
// account purge were published only on app_delete / account_deleted,
// which gatewayd did not subscribe to. The route and app caches have no
// TTL, so a deleted app's host kept resolving to it, and once the purge
// freed the slug a new owner's app at that host stayed unreachable.
func TestHandleInvalidation_AppDeleteAndAccountDeleted(t *testing.T) {
	f := &fakeInvalidator{}
	log := testLogger()

	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyAppDelete,
		Payload: `{"slug":"shop","app_id":"app-9"}`,
	}, log)
	f.mu.Lock()
	if len(f.resetApps) != 1 || f.resetApps[0] != "app-9" ||
		len(f.routeInvalidations) != 1 || f.routeInvalidations[0] != "app-9" ||
		len(f.responseCacheByApp) != 1 || f.responseCacheByApp[0] != "app-9" || f.flushCnt != 0 {
		t.Fatalf("app_delete: resetApps=%v routes=%v responseCache=%v flush=%d; want app-9 dropped everywhere, no full flush",
			f.resetApps, f.routeInvalidations, f.responseCacheByApp, f.flushCnt)
	}
	f.mu.Unlock()

	handleInvalidation(context.Background(), f, db.Notification{Channel: db.NotifyAppDelete, Payload: "not json"}, log)
	handleInvalidation(context.Background(), f, db.Notification{
		Channel: db.NotifyAccountDeleted,
		Payload: `{"account_id":"acct-1"}`,
	}, log)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.flushCnt != 2 || f.responseCacheAll != 2 {
		t.Fatalf("malformed app_delete + account_deleted: flush=%d responseCacheAll=%d, want 2 and 2", f.flushCnt, f.responseCacheAll)
	}
}

type withdrawingInvalidator struct {
	*fakeInvalidator
	withdrawn map[string]string // instance_id -> app_id
}

func (w *withdrawingInvalidator) WithdrawInstance(appID, instanceID string) {
	if w.withdrawn == nil {
		w.withdrawn = map[string]string{}
	}
	w.withdrawn[instanceID] = appID
}

// ADR-1151: a frozen instance's route is withdrawn, not evicted, so the thaw
// that returns the same instance ID is routable at once.
func TestHandleInvalidationWithdrawsFrozenInstance(t *testing.T) {
	inv := &withdrawingInvalidator{fakeInvalidator: &fakeInvalidator{}}
	handleInvalidation(context.Background(), inv, db.Notification{Channel: db.NotifyInstanceChanged,
		Payload: `{"instance_id":"i-1","app_id":"app-7","state":"frozen"}`}, testLogger())
	if got := inv.withdrawn["i-1"]; got != "app-7" {
		t.Fatalf("withdrawn[i-1] = %q, want app-7", got)
	}
	inv.mu.Lock()
	defer inv.mu.Unlock()
	if len(inv.evicted) != 0 {
		t.Fatalf("frozen instance was evicted (quarantined): %v", inv.evicted)
	}
}

// ADR-20261031193635 stable branch URLs: a branch's slot host routes to the
// environment of the branch holding the slot, so the URL survives a reset.
func TestPgRouter_EnvironmentBranchSlotHostSurvivesReset(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "branch-slot-host@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "shop", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "shop-api", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	branchOf := func(t *testing.T) state.ProjectEnvironmentBranch {
		t.Helper()
		_, branch, _, err := store.CreateProjectEnvironmentBranch(ctx, state.ProjectEnvironmentBranchCreate{
			AccountID: account.ID, ProjectID: project.ID, ParentSlug: "production", Slug: "pr-1",
			ExpiresAt: time.Now().Add(time.Hour), EgressMode: state.EnvironmentBranchEgressLive, MaxDepth: api.EnvironmentBranchMaxDepth,
		}, api.MustLimitsFor(account.Plan))
		if err != nil {
			t.Fatal(err)
		}
		return branch
	}
	router := pgRouter{store: store, appsSuffix: ".gregale.dev", deploySuffix: ".gregale.dev"}
	branch := branchOf(t)
	host := gateway.BuildEnvironmentHost(".gregale.dev", branch.SlotID, app.ID)
	if !router.IsDynamicRouteHost(host) {
		t.Fatal("slot URL was not marked dynamic")
	}
	first, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "pr-1", Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	resolved, ok, err := router.ResolveHost(ctx, host)
	if err != nil || !ok || resolved.PinnedDeploymentID != first.ID || resolved.PinnedDeploymentScope != "pr-1" {
		t.Fatalf("slot route = %+v ok=%v err=%v; want %s", resolved, ok, err, first.ID)
	}
	if err := store.MarkDeploymentSuperseded(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteProjectEnvironmentBranch(ctx, account.ID, project.ID, "pr-1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := router.ResolveHost(ctx, host); err != nil || ok {
		t.Fatalf("slot route of a deleted branch = ok %v err %v; want 404", ok, err)
	}
	again := branchOf(t)
	if again.SlotID != branch.SlotID {
		t.Fatalf("slot after reset = %s; want %s", again.SlotID, branch.SlotID)
	}
	second, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "pr-1", Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	resolved, ok, err = router.ResolveHost(ctx, host)
	if err != nil || !ok || resolved.PinnedDeploymentID != second.ID {
		t.Fatalf("slot route after reset = %+v ok=%v err=%v; want %s", resolved, ok, err, second.ID)
	}
}

// adr: 20261224150000 — a customer stage serves its customers at 0%, so its
// primary ingress counts like a serving release's.
func TestGatewayCompanionRoutesCountCustomerStage(t *testing.T) {
	serving := state.Deployment{ID: "live", Status: state.DeployLive, TrafficPercent: 100}
	candidate := state.Deployment{ID: "candidate", Status: state.DeployLive, RolloutState: "rolling_out", CanaryPreset: "custom", CanaryTotalSteps: 3,
		CanaryStages: json.RawMessage(`[{"percent":0,"duration":"1h","audience":{"customers":["acme"]}},{"percent":10,"duration":"5m"},{"percent":100,"duration":"0s"}]`),
		Sidecars:     json.RawMessage(`[{"name":"proxy","type":"sidecar","port":8081,"primary_ingress":true}]`)}
	if _, _, err := gatewayCompanionRoutes([]state.Deployment{serving, candidate}); err == nil {
		t.Fatal("the customer stage's auth proxy would be bypassed")
	}
	candidate.RolloutState = "aborted"
	if _, ingress, err := gatewayCompanionRoutes([]state.Deployment{serving, candidate}); err != nil || ingress != 0 {
		t.Fatalf("aborted stage: ingress %d, err %v", ingress, err)
	}
}
