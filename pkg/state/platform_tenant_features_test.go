package state_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// featureFixture is an account with one app, one customer and the features
// "exports" and "sso".
type featureFixture struct {
	ctx      context.Context
	st       state.Store
	features state.PlatformTenantFeatureStore
	plans    state.PlatformTenantPlanStore
	account  string
	app      string
	tenant   string
}

func newFeatureFixture(t *testing.T, ctx context.Context, st state.Store) featureFixture {
	t.Helper()
	account, app := seedConsumerKeyAccountApp(t, ctx, st)
	f := featureFixture{ctx: ctx, st: st, features: st.(state.PlatformTenantFeatureStore),
		plans: st.(state.PlatformTenantPlanStore), account: account, app: app}
	for _, key := range []string{"sso", "exports"} {
		if _, err := f.features.CreatePlatformTenantFeature(ctx, state.PlatformTenantFeature{AccountID: account, Key: key, Name: "Feature " + key}); err != nil {
			t.Fatal(err)
		}
	}
	tenant, _, err := st.(state.PlatformTenantStore).CreatePlatformTenant(ctx, account, "acme", "Acme", 100)
	if err != nil {
		t.Fatal(err)
	}
	f.tenant = tenant.ID
	return f
}

func (f featureFixture) plan(t *testing.T, name string, features []string) state.PlatformTenantPlan {
	t.Helper()
	p, err := f.plans.CreatePlatformTenantPlan(f.ctx, state.PlatformTenantPlan{AccountID: f.account, Name: name, Currency: "USD", Features: features})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f featureFixture) assign(t *testing.T, planID string, from time.Time) {
	t.Helper()
	card, err := f.st.(state.PlatformTenantRateCardStore).CreatePlatformTenantRateCardVersion(f.ctx, state.PlatformTenantRateCardInput{
		AccountID: f.account, TenantID: f.tenant, Currency: "USD", EffectiveFrom: from})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.plans.RecordPlatformTenantPlanAssignment(f.ctx, state.PlatformTenantPlanAssignment{AccountID: f.account,
		TenantID: f.tenant, PlanID: planID, RateCardID: card.ID, EffectiveFrom: from}); err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func checkFeatureCatalog(t *testing.T, f featureFixture) {
	list, err := f.features.ListPlatformTenantFeatures(f.ctx, f.account)
	if err != nil || len(list) != 2 || list[0].Key != "exports" || list[1].Key != "sso" || list[1].Name != "Feature sso" {
		t.Fatalf("catalog = %+v, %v", list, err)
	}
	_, err = f.features.CreatePlatformTenantFeature(f.ctx, state.PlatformTenantFeature{AccountID: f.account, Key: "sso", Name: "Again"})
	wantErr(t, "duplicate key", err, state.ErrConflict)
	for _, bad := range []state.PlatformTenantFeature{{Key: "SSO", Name: "x"}, {Key: "", Name: "x"}, {Key: "-a", Name: "x"},
		{Key: "a b", Name: "x"}, {Key: "ok", Name: ""}, {Key: "ok", Name: "a\x00b"}, {Key: "ok", Name: " padded"}} {
		bad.AccountID = f.account
		_, err = f.features.CreatePlatformTenantFeature(f.ctx, bad)
		wantErr(t, fmt.Sprintf("create %q/%q", bad.Key, bad.Name), err, state.ErrInvalidArgument)
	}
	if got, err := f.features.RenamePlatformTenantFeature(f.ctx, f.account, "sso", "Single sign-on"); err != nil || got.Name != "Single sign-on" || got.Key != "sso" {
		t.Errorf("rename = %+v, %v", got, err)
	}
	_, err = f.features.RenamePlatformTenantFeature(f.ctx, f.account, "nope", "x")
	wantErr(t, "rename unknown", err, state.ErrNotFound)
	wantErr(t, "delete unknown", f.features.DeletePlatformTenantFeature(f.ctx, f.account, "nope"), state.ErrNotFound)
	for i := 2; i < api.PlatformTenantFeaturesMax; i++ {
		if _, err := f.features.CreatePlatformTenantFeature(f.ctx, state.PlatformTenantFeature{AccountID: f.account, Key: fmt.Sprintf("f%d", i), Name: "F"}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = f.features.CreatePlatformTenantFeature(f.ctx, state.PlatformTenantFeature{AccountID: f.account, Key: "extra", Name: "F"})
	wantErr(t, "past the limit", err, state.ErrPlatformTenantFeatureLimit)
	if list, err = f.features.ListPlatformTenantFeatures(f.ctx, f.account); err != nil || len(list) != api.PlatformTenantFeaturesMax {
		t.Errorf("catalog after the limit = %d, %v", len(list), err)
	}
}

func checkFeaturePlans(t *testing.T, f featureFixture) {
	open, none := f.plan(t, "open", nil), f.plan(t, "none", []string{})
	pro := f.plan(t, "pro", []string{"sso", "exports", "sso"})
	list, err := f.plans.ListPlatformTenantPlans(f.ctx, f.account)
	if err != nil || len(list) != 3 {
		t.Fatalf("plans = %+v, %v", list, err)
	}
	for _, want := range []struct {
		id   string
		keys []string
	}{{open.ID, nil}, {none.ID, []string{}}, {pro.ID, []string{"exports", "sso"}}} {
		got, err := f.plans.GetPlatformTenantPlan(f.ctx, f.account, want.id)
		if err != nil || !slices.Equal(got.Features, want.keys) || (got.Features == nil) != (want.keys == nil) {
			t.Errorf("plan features = %#v, %v, want %#v", got.Features, err, want.keys)
		}
	}
	_, err = f.plans.CreatePlatformTenantPlan(f.ctx, state.PlatformTenantPlan{AccountID: f.account, Name: "bad", Currency: "USD", Features: []string{"sso", "nope"}})
	wantErr(t, "create with an unknown feature", err, state.ErrPlatformTenantFeatureUnknown)
	pro.Features = []string{"nope"}
	_, err = f.plans.UpdatePlatformTenantPlan(f.ctx, pro)
	wantErr(t, "update with an unknown feature", err, state.ErrPlatformTenantFeatureUnknown)
	wantErr(t, "delete a planned feature", f.features.DeletePlatformTenantFeature(f.ctx, f.account, "sso"), state.ErrPlatformTenantFeatureInUse)
	pro.Features = []string{"exports"}
	if got, err := f.plans.UpdatePlatformTenantPlan(f.ctx, pro); err != nil || !slices.Equal(got.Features, []string{"exports"}) {
		t.Fatalf("update = %+v, %v", got, err)
	}
	if err := f.features.DeletePlatformTenantFeature(f.ctx, f.account, "sso"); err != nil {
		t.Errorf("delete an unused feature = %v", err)
	}
	pro.Features = nil
	if got, err := f.plans.UpdatePlatformTenantPlan(f.ctx, pro); err != nil || got.Features != nil {
		t.Errorf("lifting the restriction = %#v, %v", got.Features, err)
	}
}

func checkFeatureRoutes(t *testing.T, f featureFixture) {
	route := state.PlatformTenantFeatureRoute{AccountID: f.account, AppID: f.app, Path: "/exports/*", FeatureKey: "exports"}
	created, err := f.features.CreatePlatformTenantFeatureRoute(f.ctx, route)
	if err != nil || created.ID == "" || created.Method != "" {
		t.Fatalf("route = %+v, %v", created, err)
	}
	_, err = f.features.CreatePlatformTenantFeatureRoute(f.ctx, route)
	wantErr(t, "duplicate route", err, state.ErrConflict)
	second := route
	second.Method, second.FeatureKey = "POST", "sso"
	if _, err := f.features.CreatePlatformTenantFeatureRoute(f.ctx, second); err != nil {
		t.Fatal(err)
	}
	for what, change := range map[string]struct {
		edit func(*state.PlatformTenantFeatureRoute)
		want error
	}{
		"unknown feature": {func(r *state.PlatformTenantFeatureRoute) { r.FeatureKey = "nope" }, state.ErrPlatformTenantFeatureUnknown},
		"other account":   {func(r *state.PlatformTenantFeatureRoute) { r.AccountID = f.tenant }, state.ErrNotFound},
		"unknown app":     {func(r *state.PlatformTenantFeatureRoute) { r.AppID = f.tenant }, state.ErrNotFound},
		"lowercase":       {func(r *state.PlatformTenantFeatureRoute) { r.Method = "get" }, state.ErrInvalidArgument},
		"relative path":   {func(r *state.PlatformTenantFeatureRoute) { r.Path = "exports" }, state.ErrInvalidArgument},
		"bad glob":        {func(r *state.PlatformTenantFeatureRoute) { r.Path = "/a[" }, state.ErrInvalidArgument},
	} {
		r := route
		r.Path = "/other"
		change.edit(&r)
		_, err := f.features.CreatePlatformTenantFeatureRoute(f.ctx, r)
		wantErr(t, what, err, change.want)
	}
	list, err := f.features.ListPlatformTenantFeatureRoutes(f.ctx, f.app)
	if err != nil || len(list) != 2 || list[0].ID != created.ID || list[1].Method != "POST" {
		t.Fatalf("routes = %+v, %v", list, err)
	}
	wantErr(t, "delete a routed feature", f.features.DeletePlatformTenantFeature(f.ctx, f.account, "exports"), state.ErrPlatformTenantFeatureInUse)
	wantErr(t, "delete as another account", f.features.DeletePlatformTenantFeatureRoute(f.ctx, f.tenant, f.app, created.ID), state.ErrNotFound)
	if err := f.features.DeletePlatformTenantFeatureRoute(f.ctx, f.account, f.app, created.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "delete a route again", f.features.DeletePlatformTenantFeatureRoute(f.ctx, f.account, f.app, created.ID), state.ErrNotFound)
	if err := f.features.DeletePlatformTenantFeature(f.ctx, f.account, "exports"); err != nil {
		t.Errorf("delete a feature after its route = %v", err)
	}
	for i := 1; i < api.PlatformTenantFeatureRoutesPerAppMax; i++ {
		r := second
		r.Path = fmt.Sprintf("/r/%d", i)
		if _, err := f.features.CreatePlatformTenantFeatureRoute(f.ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	second.Path = "/r/extra"
	_, err = f.features.CreatePlatformTenantFeatureRoute(f.ctx, second)
	wantErr(t, "past the route limit", err, state.ErrPlatformTenantFeatureRouteLimit)
}

func checkEffectiveFeatures(t *testing.T, f featureFixture) {
	now := time.Now().UTC().Truncate(time.Minute)
	at := func(when time.Time) state.PlatformTenantEffectiveFeatures {
		t.Helper()
		got, err := f.features.PlatformTenantFeaturesAt(f.ctx, f.tenant, when)
		if err != nil || got.AccountID != f.account {
			t.Fatalf("features = %+v, %v", got, err)
		}
		return got
	}
	if got := at(now); got.Restricted || !got.Has("exports") || got.NextChange != nil {
		t.Errorf("without a plan = %+v", got)
	}
	open, pro, basic := f.plan(t, "open", nil), f.plan(t, "pro", []string{"exports"}), f.plan(t, "basic", []string{})
	start := now.Add(time.Minute)
	f.assign(t, open.ID, start)
	f.assign(t, pro.ID, start.Add(time.Hour))
	f.assign(t, basic.ID, start.Add(2*time.Hour))
	if got := at(now); got.Restricted || got.NextChange == nil || !got.NextChange.Equal(start) {
		t.Errorf("before the first plan = %+v", got)
	}
	if got := at(start); got.Restricted || !got.Has("sso") || !got.NextChange.Equal(start.Add(time.Hour)) {
		t.Errorf("on an unrestricted plan = %+v", got)
	}
	if got := at(start.Add(time.Hour)); !got.Restricted || !got.Has("exports") || got.Has("sso") {
		t.Errorf("on pro = %+v", got)
	}
	if got := at(start.Add(2 * time.Hour)); !got.Restricted || got.Has("exports") || got.NextChange != nil {
		t.Errorf("after the downgrade = %+v", got)
	}

	end := start.Add(3 * time.Hour)
	grant := state.PlatformTenantFeatureGrant{AccountID: f.account, TenantID: f.tenant, FeatureKey: "sso", GrantedBy: "key:ops", ExpiresAt: &end}
	if got, err := f.features.GrantPlatformTenantFeature(f.ctx, grant); err != nil || !got.ExpiresAt.Equal(end) || got.GrantedBy != "key:ops" {
		t.Fatalf("grant = %+v, %v", got, err)
	}
	if got := at(start.Add(2 * time.Hour)); !got.Has("sso") || !slices.Equal(got.Granted, []string{"sso"}) || got.NextChange == nil || !got.NextChange.Equal(end) {
		t.Errorf("with a grant = %+v", got)
	}
	if got := at(end); got.Has("sso") {
		t.Errorf("at the grant's end = %+v", got)
	}
	grant.ExpiresAt, grant.GrantedBy = nil, "key:other"
	if _, err := f.features.GrantPlatformTenantFeature(f.ctx, grant); err != nil {
		t.Fatal(err)
	}
	list, err := f.features.ListPlatformTenantFeatureGrants(f.ctx, f.account, f.tenant)
	if err != nil || len(list) != 1 || list[0].ExpiresAt != nil || list[0].GrantedBy != "key:other" {
		t.Fatalf("grants = %+v, %v", list, err)
	}
	if got := at(end); !got.Has("sso") {
		t.Errorf("with an open-ended grant = %+v", got)
	}
	checkFeatureGrantErrors(t, f, grant)
	if err := f.features.RevokePlatformTenantFeature(f.ctx, f.account, f.tenant, "sso"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "revoke again", f.features.RevokePlatformTenantFeature(f.ctx, f.account, f.tenant, "sso"), state.ErrNotFound)
	if got := at(end); got.Has("sso") {
		t.Errorf("after revoking = %+v", got)
	}
	if _, err := f.features.GrantPlatformTenantFeature(f.ctx, grant); err != nil {
		t.Fatal(err)
	}
	if err := f.features.DeletePlatformTenantFeature(f.ctx, f.account, "sso"); err != nil {
		t.Fatalf("a grant must not block deleting the feature: %v", err)
	}
	if got := at(end); len(got.Granted) != 0 {
		t.Errorf("a deleted feature is still granted: %+v", got)
	}
}

func checkFeatureGrantErrors(t *testing.T, f featureFixture, grant state.PlatformTenantFeatureGrant) {
	t.Helper()
	for what, change := range map[string]struct {
		edit func(*state.PlatformTenantFeatureGrant)
		want error
	}{
		"unknown feature": {func(g *state.PlatformTenantFeatureGrant) { g.FeatureKey = "nope" }, state.ErrPlatformTenantFeatureUnknown},
		"unknown tenant":  {func(g *state.PlatformTenantFeatureGrant) { g.TenantID = f.app }, state.ErrNotFound},
		"nobody":          {func(g *state.PlatformTenantFeatureGrant) { g.GrantedBy = "" }, state.ErrInvalidArgument},
	} {
		g := grant
		change.edit(&g)
		_, err := f.features.GrantPlatformTenantFeature(f.ctx, g)
		wantErr(t, "grant with "+what, err, change.want)
	}
	other, err := f.st.CreateAccount(f.ctx, "features-other@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.features.CreatePlatformTenantFeature(f.ctx, state.PlatformTenantFeature{AccountID: other.ID, Key: "sso", Name: "SSO"}); err != nil {
		t.Fatal(err)
	}
	grant.AccountID = other.ID
	_, err = f.features.GrantPlatformTenantFeature(f.ctx, grant)
	wantErr(t, "grant to another account's customer", err, state.ErrNotFound)
	wantErr(t, "revoke another account's grant", f.features.RevokePlatformTenantFeature(f.ctx, other.ID, f.tenant, "sso"), state.ErrNotFound)
	_, err = f.features.PlatformTenantFeaturesAt(f.ctx, f.app, time.Now())
	wantErr(t, "features of an unknown customer", err, state.ErrNotFound)
}

var featureChecks = []struct {
	name  string
	check func(*testing.T, featureFixture)
}{
	{"catalog", checkFeatureCatalog}, {"plans", checkFeaturePlans}, {"routes", checkFeatureRoutes}, {"effective", checkEffectiveFeatures},
}

// adr: 20261221215854
func TestMemStorePlatformTenantFeatures(t *testing.T) {
	for _, c := range featureChecks {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			c.check(t, newFeatureFixture(t, ctx, state.NewMemStore()))
		})
	}
}

// adr: 20261221215854
func TestPgStorePlatformTenantFeatures(t *testing.T) {
	for _, c := range featureChecks {
		t.Run(c.name, func(t *testing.T) {
			st, ctx := pgStore(t)
			c.check(t, newFeatureFixture(t, ctx, st))
		})
	}
}

// Concurrent creates cannot pass the catalog limit, and a feature cannot be
// deleted while a plan starts to name it.
// adr: 20261221215854
func TestPgStorePlatformTenantFeatureRaces(t *testing.T) {
	st, ctx := pgStore(t)
	f := newFeatureFixture(t, ctx, st)
	for round := range 10 {
		key := fmt.Sprintf("race%d", round)
		if _, err := f.features.CreatePlatformTenantFeature(ctx, state.PlatformTenantFeature{AccountID: f.account, Key: key, Name: "R"}); err != nil {
			t.Fatal(err)
		}
		var planErr, deleteErr error
		var wg sync.WaitGroup
		wg.Go(func() {
			_, planErr = f.plans.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: f.account, Name: key, Currency: "USD", Features: []string{key}})
		})
		wg.Go(func() { deleteErr = f.features.DeletePlatformTenantFeature(ctx, f.account, key) })
		wg.Wait()
		planned := planErr == nil && errors.Is(deleteErr, state.ErrPlatformTenantFeatureInUse)
		deleted := deleteErr == nil && errors.Is(planErr, state.ErrPlatformTenantFeatureUnknown)
		if planned == deleted {
			t.Fatalf("round %d: plan = %v, delete = %v", round, planErr, deleteErr)
		}
	}
	list, err := f.features.ListPlatformTenantFeatures(ctx, f.account)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range api.PlatformTenantFeaturesMax - len(list) + 5 {
		wg.Go(func() {
			_, _ = f.features.CreatePlatformTenantFeature(ctx, state.PlatformTenantFeature{AccountID: f.account, Key: fmt.Sprintf("many%d", i), Name: "M"})
		})
	}
	wg.Wait()
	if list, err = f.features.ListPlatformTenantFeatures(ctx, f.account); err != nil || len(list) != api.PlatformTenantFeaturesMax {
		t.Fatalf("catalog = %d, %v, want %d", len(list), err, api.PlatformTenantFeaturesMax)
	}
}

// Deleting the account takes the features with it: a route's
// reference to its feature must not block the cascade.
// adr: 20261221215854
func TestPgStorePlatformTenantFeaturesCascade(t *testing.T) {
	st, pool, ctx := pgStoreWithPool(t)
	f := newFeatureFixture(t, ctx, st)
	f.plan(t, "pro", []string{"exports"})
	if _, err := f.features.CreatePlatformTenantFeatureRoute(ctx, state.PlatformTenantFeatureRoute{AccountID: f.account, AppID: f.app, Path: "/x", FeatureKey: "sso"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.features.GrantPlatformTenantFeature(ctx, state.PlatformTenantFeatureGrant{AccountID: f.account, TenantID: f.tenant, FeatureKey: "sso", GrantedBy: "ops"}); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkAccountDeletionPending(ctx, f.account); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteAccount(ctx, f.account); err != nil {
		t.Fatalf("delete account: %v", err)
	}
	var left int
	if err := pool.QueryRow(ctx, `select (select count(*) from platform_tenant_features) + (select count(*) from platform_tenant_feature_routes)
		+ (select count(*) from platform_tenant_feature_grants)`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("rows left = %d, %v", left, err)
	}
}
