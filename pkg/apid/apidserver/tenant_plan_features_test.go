package apidserver_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A plan PUT that leaves the features out keeps them: dropping them would
// open every feature to the plan's customers.
// adr: 20261221215854
func TestTenantPlanUpdateKeepsFeatures(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx, account := context.Background(), (*e.Acct()).ID
	features := (*e.Store()).(state.PlatformTenantFeatureStore)
	plans := (*e.Store()).(state.PlatformTenantPlanStore)
	if _, err := features.CreatePlatformTenantFeature(ctx, state.PlatformTenantFeature{AccountID: account, Key: "sso", Name: "SSO"}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{"some": {"sso"}, "none": {}, "open": nil} {
		p, err := plans.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account, Name: name, Currency: "USD", Features: want})
		if err != nil {
			t.Fatal(err)
		}
		tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPut, "/v1/account/platform-tenant-plans/"+p.ID,
			map[string]any{"name": name, "currency": "USD", "price_millicents_per_unit": 20}, http.StatusOK)
		got, err := plans.GetPlatformTenantPlan(ctx, account, p.ID)
		if err != nil || got.PriceMillicentsPerUnit != 20 || !slices.Equal(got.Features, want) || (got.Features == nil) != (want == nil) {
			t.Errorf("%s after the PUT = %#v, %v, want %#v", name, got.Features, err, want)
		}
	}
}
