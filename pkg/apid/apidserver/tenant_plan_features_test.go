package apidserver_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	tenantFeatures    = "/v1/account/platform-tenant-features"
	tenantPlansPath   = "/v1/account/platform-tenant-plans"
	accountTenantPath = "/v1/account/platform-tenants"
)

func createFeatures(t *testing.T, e apidserver.TestEnv, keys ...string) {
	t.Helper()
	for _, key := range keys {
		tenantJSON[api.PlatformTenantFeatureResponse](t, e, http.MethodPost, tenantFeatures,
			api.CreatePlatformTenantFeatureRequest{Key: key, Name: "Feature " + key}, http.StatusCreated)
	}
}

// A plan PUT that leaves the features out keeps them: dropping them would
// open every feature to the plan's customers. An explicit null does that.
// adr: 20261221215854
func TestTenantPlanFeatures(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	createFeatures(t, e, "exports", "sso")
	for name, want := range map[string][]string{"some": {"exports", "sso"}, "none": {}, "open": nil} {
		p := tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPost, tenantPlansPath,
			api.PlatformTenantPlanRequest{Name: name, Currency: "USD", Features: want}, http.StatusCreated)
		kept := tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPut, tenantPlansPath+"/"+p.ID,
			map[string]any{"name": name, "currency": "USD", "price_millicents_per_unit": 20}, http.StatusOK)
		if kept.PriceMillicentsPerUnit != 20 || !slices.Equal(kept.Features, want) || (kept.Features == nil) != (want == nil) {
			t.Errorf("%s after a PUT without features = %#v, want %#v", name, kept.Features, want)
		}
		cleared := tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPut, tenantPlansPath+"/"+p.ID,
			map[string]any{"name": name, "currency": "USD", "price_millicents_per_unit": 20, "features": nil}, http.StatusOK)
		if cleared.Features != nil {
			t.Errorf("%s after null = %#v", name, cleared.Features)
		}
	}
	problem := tenantJSON[api.Problem](t, e, http.MethodPost, tenantPlansPath,
		api.PlatformTenantPlanRequest{Name: "bad", Currency: "USD", Features: []string{"sso", "nope"}}, http.StatusUnprocessableEntity)
	if problem.Code != api.CodeValidation || !strings.HasSuffix(problem.Detail, ": nope") {
		t.Errorf("unknown feature = %+v", problem)
	}
}

// adr: 20261221215854
func TestTenantFeatureCatalog(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	createFeatures(t, e, "sso", "exports")
	tenantJSON[api.Problem](t, e, http.MethodPost, tenantFeatures, api.CreatePlatformTenantFeatureRequest{Key: "sso", Name: "x"}, http.StatusConflict)
	if p := tenantJSON[api.Problem](t, e, http.MethodPost, tenantFeatures, api.CreatePlatformTenantFeatureRequest{Key: "Bad Key", Name: "x"},
		http.StatusUnprocessableEntity); strings.Contains(p.Detail, "state:") {
		t.Errorf("detail leaks the store: %q", p.Detail)
	}
	plan := tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPost, tenantPlansPath,
		api.PlatformTenantPlanRequest{Name: "pro", Currency: "USD", Features: []string{"exports"}}, http.StatusCreated)
	renamed := tenantJSON[api.PlatformTenantFeatureResponse](t, e, http.MethodPatch, tenantFeatures+"/exports",
		api.RenamePlatformTenantFeatureRequest{Name: "CSV exports"}, http.StatusOK)
	if renamed.Name != "CSV exports" || !slices.Equal(renamed.Plans, []string{"pro"}) {
		t.Errorf("renamed = %+v", renamed)
	}
	list := tenantJSON[api.PlatformTenantFeatureListResponse](t, e, http.MethodGet, tenantFeatures, nil, http.StatusOK)
	if len(list.Features) != 2 || list.Features[0].Key != "exports" || !slices.Equal(list.Features[0].Plans, []string{"pro"}) || len(list.Features[1].Plans) != 0 {
		t.Errorf("catalog = %+v", list)
	}
	if p := tenantJSON[api.Problem](t, e, http.MethodDelete, tenantFeatures+"/exports", nil, http.StatusConflict); p.Code != api.CodePlatformTenantFeatureInUse || !strings.Contains(p.Detail, "pro") {
		t.Errorf("in use = %+v", p)
	}
	tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPut, tenantPlansPath+"/"+plan.ID,
		api.PlatformTenantPlanRequest{Name: "pro", Currency: "USD", Features: []string{}}, http.StatusOK)
	for _, want := range []int{http.StatusNoContent, http.StatusNotFound} {
		if rec := e.Do(t, http.MethodDelete, tenantFeatures+"/exports", nil, nil); rec.Code != want {
			t.Errorf("delete = %d %s, want %d", rec.Code, rec.Body, want)
		}
	}
}

// adr: 20261221215854
func TestTenantFeatureRoutes(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	createFeatures(t, e, "exports")
	if _, err := (*e.Store()).CreateApp(t.Context(), state.App{AccountID: (*e.Acct()).ID, Slug: "shop", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1}); err != nil {
		t.Fatal(err)
	}
	for name, features := range map[string][]string{"free": nil, "pro": {"exports"}} {
		tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPost, tenantPlansPath, api.PlatformTenantPlanRequest{Name: name, Currency: "USD", Features: features}, http.StatusCreated)
	}
	const routes = "/v1/apps/shop/tenant-feature-routes"
	req := api.CreatePlatformTenantFeatureRouteRequest{Method: "post", Path: "/exports/**", Feature: "exports"}
	created := tenantJSON[api.CreatePlatformTenantFeatureRouteResponse](t, e, http.MethodPost, routes, req, http.StatusCreated)
	if created.Route.Method != "POST" || !slices.Equal(created.UnrestrictedPlans, []string{"free"}) || len(created.Warnings) != 2 {
		t.Errorf("created = %+v", created)
	}
	tenantJSON[api.Problem](t, e, http.MethodPost, routes, req, http.StatusConflict)
	for _, bad := range []api.CreatePlatformTenantFeatureRouteRequest{{Path: "exports", Feature: "exports"}, {Path: "/x", Feature: "nope"}, {Path: "/x", Feature: "exports", Method: "FETCH"}} {
		tenantJSON[api.Problem](t, e, http.MethodPost, routes, bad, http.StatusUnprocessableEntity)
	}
	list := tenantJSON[api.PlatformTenantFeatureRouteListResponse](t, e, http.MethodGet, routes, nil, http.StatusOK)
	if len(list.Routes) != 1 || list.Routes[0].ID != created.Route.ID {
		t.Errorf("routes = %+v", list)
	}
	tenantJSON[api.Problem](t, e, http.MethodGet, "/v1/apps/other/tenant-feature-routes", nil, http.StatusNotFound)
	for _, want := range []int{http.StatusNoContent, http.StatusNotFound} {
		if rec := e.Do(t, http.MethodDelete, routes+"/"+created.Route.ID, nil, nil); rec.Code != want {
			t.Errorf("delete = %d %s, want %d", rec.Code, rec.Body, want)
		}
	}
}

// adr: 20261221215854
func TestTenantFeatureGrants(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx, account := t.Context(), (*e.Acct()).ID
	createFeatures(t, e, "exports", "sso", "audit")
	tenant := tenantJSON[api.PlatformTenantResponse](t, e, http.MethodPost, accountTenantPath,
		api.CreatePlatformTenantRequest{ExternalRef: "acme", Name: "Acme"}, http.StatusCreated)
	base := accountTenantPath + "/" + tenant.ID
	read := func() api.PlatformTenantFeaturesResponse {
		t.Helper()
		return tenantJSON[api.PlatformTenantFeaturesResponse](t, e, http.MethodGet, base+"/features", nil, http.StatusOK)
	}
	if got := read(); got.Restricted || len(got.Features) != 3 || !got.Features[0].Allowed || got.Features[0].Source != api.PlatformTenantFeatureUnrestricted {
		t.Errorf("without a plan = %+v", got)
	}
	plan := tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPost, tenantPlansPath,
		api.PlatformTenantPlanRequest{Name: "pro", Currency: "USD", Features: []string{"exports"}}, http.StatusCreated)
	if _, err := (*e.Store()).RecordPlatformTenantPlanAssignment(ctx, state.PlatformTenantPlanAssignment{
		AccountID: account, TenantID: tenant.ID, PlanID: plan.ID, EffectiveFrom: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	grant := tenantJSON[api.PlatformTenantFeatureGrantResponse](t, e, http.MethodPut, base+"/feature-grants/sso",
		api.GrantPlatformTenantFeatureRequest{ExpiresAt: &end}, http.StatusOK)
	if !grant.Active || grant.ExpiresAt == nil || !grant.ExpiresAt.Equal(end) || !strings.HasPrefix(grant.GrantedBy, "api:") {
		t.Errorf("grant = %+v", grant)
	}
	got := read()
	sources := map[string]string{}
	for _, f := range got.Features {
		if f.Allowed != (f.Source != "") {
			t.Errorf("%+v", f)
		}
		sources[f.Key] = f.Source
	}
	if !got.Restricted || sources["exports"] != "plan" || sources["sso"] != "grant" || sources["audit"] != "" || len(got.Grants) != 1 ||
		got.NextChangeAt == nil || !got.NextChangeAt.Equal(end) {
		t.Errorf("on pro with a grant = %+v", got)
	}
	past := time.Now().Add(-time.Minute)
	tenantJSON[api.Problem](t, e, http.MethodPut, base+"/feature-grants/sso", api.GrantPlatformTenantFeatureRequest{ExpiresAt: &past}, http.StatusUnprocessableEntity)
	tenantJSON[api.Problem](t, e, http.MethodPut, base+"/feature-grants/nope", api.GrantPlatformTenantFeatureRequest{}, http.StatusUnprocessableEntity)
	for _, want := range []int{http.StatusNoContent, http.StatusNotFound} {
		if rec := e.Do(t, http.MethodDelete, base+"/feature-grants/sso", nil, nil); rec.Code != want {
			t.Errorf("revoke = %d %s, want %d", rec.Code, rec.Body, want)
		}
	}
	if got := read(); len(got.Grants) != 0 {
		t.Errorf("after revoking = %+v", got)
	}
}

// adr: 20261221215854 — a refusal links to the plan page only when a bigger
// plan the customer can pick includes every missing feature.
func TestTenantFeatureUpgradeLink(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	createFeatures(t, e, "exports", "sso", "audit")
	rank := func(n int) *int { return &n }
	plans := map[string]string{}
	for _, p := range []api.PlatformTenantPlanRequest{
		{Name: "small", SelfServeRank: rank(1), Features: []string{}},
		{Name: "big", SelfServeRank: rank(2), Features: []string{"exports", "sso"}},
		{Name: "all"},
	} {
		p.Currency = "USD"
		plans[p.Name] = tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPost, tenantPlansPath, p, http.StatusCreated).ID
	}
	tenant := tenantJSON[api.PlatformTenantResponse](t, e, http.MethodPost, accountTenantPath,
		api.CreatePlatformTenantRequest{ExternalRef: "acme", Name: "Acme"}, http.StatusCreated)
	srv := *e.S()
	tests := []struct {
		plan     string
		features []string
		want     bool
	}{
		{"small", nil, true},
		{"small", []string{"exports", "sso"}, true},
		{"small", []string{"exports", "audit"}, false},
		{"big", []string{"exports"}, false},
		{"all", []string{"exports"}, false},
	}
	for _, tt := range tests {
		tenantJSON[api.PlatformTenantPlanAssignmentResponse](t, e, http.MethodPost, accountTenantPath+"/"+tenant.ID+"/plan-assignments",
			api.AssignPlatformTenantPlanRequest{PlanID: plans[tt.plan]}, http.StatusCreated)
		link, _, err := srv.TenantPlans().UpgradeLink(t.Context(), (*e.Acct()).ID, tenant.ID, tt.features)
		if err != nil || (link != "") != tt.want {
			t.Errorf("on %s for %v: link %q, %v; want one: %t", tt.plan, tt.features, link, err, tt.want)
		}
	}
}

// adr: 20261221215854 — a customer reads its own features and what the plans
// it can pick include, never the rest of the owner's catalog.
func TestTenantSelfFeatures(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	createFeatures(t, e, "audit", "exports", "secret-beta", "sso")
	rank := func(n int) *int { return &n }
	plans := map[string]string{}
	for _, p := range []api.PlatformTenantPlanRequest{
		{Name: "small", SelfServeRank: rank(1), Features: []string{}},
		{Name: "big", SelfServeRank: rank(2), Features: []string{"exports"}},
		{Name: "custom", Features: []string{"audit"}},
		{Name: "open"},
	} {
		p.Currency = "USD"
		plans[p.Name] = tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPost, tenantPlansPath, p, http.StatusCreated).ID
	}
	tenant := tenantJSON[api.PlatformTenantResponse](t, e, http.MethodPost, accountTenantPath,
		api.CreatePlatformTenantRequest{ExternalRef: "acme", Name: "Acme"}, http.StatusCreated)
	base := accountTenantPath + "/" + tenant.ID
	token := func(scope string) string {
		return tenantJSON[api.CreatePlatformTenantAccessTokenResponse](t, e, http.MethodPost, base+"/access-tokens",
			api.CreatePlatformTenantAccessTokenRequest{Name: scope, Scopes: []string{scope}}, http.StatusCreated).Token
	}
	const path = "/v1/platform-tenant-self/features"
	reader := token(api.ScopePlatformTenantPlanRead)
	// at puts the customer on a plan since start and reads its features as
	// key:source, with "no" for one it does not have.
	at := func(plan string, start time.Time) (api.PlatformTenantSelfFeaturesResponse, string) {
		t.Helper()
		if _, err := (*e.Store()).RecordPlatformTenantPlanAssignment(t.Context(), state.PlatformTenantPlanAssignment{
			AccountID: (*e.Acct()).ID, TenantID: tenant.ID, PlanID: plans[plan], EffectiveFrom: start}); err != nil {
			t.Fatal(err)
		}
		rec := selfServeCall(t, e, http.MethodGet, path, reader, nil)
		if strings.Contains(rec.Body.String(), "granted_by") {
			t.Errorf("shows who made a grant: %s", rec.Body)
		}
		got := decodeInto[api.PlatformTenantSelfFeaturesResponse](t, rec, http.StatusOK)
		var list []string
		for _, f := range got.Features {
			if f.Name != "Feature "+f.Key || f.Allowed != (f.Source != "") {
				t.Errorf("feature = %+v", f)
			}
			source := f.Source
			if !f.Allowed {
				source = "no"
			}
			list = append(list, f.Key+":"+source)
		}
		return got, strings.Join(list, " ")
	}
	tenantJSON[api.PlatformTenantFeatureGrantResponse](t, e, http.MethodPut, base+"/feature-grants/sso", api.GrantPlatformTenantFeatureRequest{}, http.StatusOK)
	start := time.Now().Add(-time.Hour)
	for i, tt := range []struct {
		plan, want string
		restricted bool
	}{
		{"small", "exports:no sso:grant", true},
		{"big", "exports:plan sso:grant", true},
		// A plan the owner set cannot be changed, so nothing is on offer.
		{"custom", "audit:plan sso:grant", true},
		{"open", "audit:unrestricted exports:unrestricted secret-beta:unrestricted sso:unrestricted", false},
	} {
		if got, list := at(tt.plan, start.Add(time.Duration(i)*time.Minute)); list != tt.want || got.Restricted != tt.restricted || got.TenantID != tenant.ID {
			t.Errorf("on %s = %q %+v, want %q", tt.plan, list, got, tt.want)
		}
	}
	if rec := selfServeCall(t, e, http.MethodGet, path, token(api.ScopePlatformTenantUsageRead), nil); rec.Code != http.StatusForbidden {
		t.Errorf("without the plan scope: %d %s", rec.Code, rec.Body)
	}

	// The plan read names features; a plan without a list says null.
	at("small", start.Add(10*time.Minute))
	rec := selfServeCall(t, e, http.MethodGet, "/v1/platform-tenant-self/plan", reader, nil)
	view := decodeInto[api.PlatformTenantSelfPlanResponse](t, rec, http.StatusOK)
	if view.Current == nil || view.Current.Features == nil || len(view.Current.Features) != 0 || len(view.Offered) != 2 ||
		!slices.Equal(view.Offered[1].Features, []api.PlatformTenantSelfPlanFeature{{Key: "exports", Name: "Feature exports"}}) {
		t.Errorf("plan = %s", rec.Body)
	}
	at("open", start.Add(11*time.Minute))
	rec = selfServeCall(t, e, http.MethodGet, "/v1/platform-tenant-self/plan", reader, nil)
	if view = decodeInto[api.PlatformTenantSelfPlanResponse](t, rec, http.StatusOK); view.Current == nil || view.Current.Features != nil {
		t.Errorf("open plan = %s", rec.Body)
	}
}
