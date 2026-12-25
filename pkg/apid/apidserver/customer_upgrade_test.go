package apidserver_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223121500 — the owner sees what a customer was refused and the
// smallest plan that would have allowed all of it, ranks customers by it and
// gets one event; the signal goes away once the customer has what it wanted.
func TestCustomerUpgradeSignal(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct := *e.Store(), *e.Acct()
	ctx, now := context.Background(), time.Now().UTC()
	createFeatures(t, e, "exports", "sso")
	if _, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "shop", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1}); err != nil {
		t.Fatal(err)
	}
	tenantJSON[api.CreatePlatformTenantFeatureRouteResponse](t, e, http.MethodPost, "/v1/apps/shop/tenant-feature-routes",
		api.CreatePlatformTenantFeatureRouteRequest{Path: "/exports/**", Feature: "exports"}, http.StatusCreated)
	budget := func(perDay int64) *api.PlatformTenantPlanBudget {
		return &api.PlatformTenantPlanBudget{MaxRequestsPerMinute: 10, MaxRequestsPerDay: perDay}
	}
	rank := func(n int) *int { return &n }
	plan := func(req api.PlatformTenantPlanRequest) string {
		req.Currency = "USD"
		return tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPost, tenantPlansPath, req, http.StatusCreated).ID
	}
	small := plan(api.PlatformTenantPlanRequest{Name: "small", Features: []string{}, RequestBudget: budget(100), SelfServeRank: rank(1)})
	// medium has the feature and no bigger budget; large has both.
	medium := plan(api.PlatformTenantPlanRequest{Name: "medium", Features: []string{"exports"}, RequestBudget: budget(100), SelfServeRank: rank(2)})
	large := plan(api.PlatformTenantPlanRequest{Name: "large", Features: []string{"exports"}, RequestBudget: budget(1000), SelfServeRank: rank(3)})
	create := func(ref string) string {
		return tenantJSON[api.PlatformTenantResponse](t, e, http.MethodPost, accountTenantPath,
			api.CreatePlatformTenantRequest{ExternalRef: ref, Name: ref}, http.StatusCreated).ID
	}
	quiet, keen := create("quiet"), create("keen")
	tenantJSON[api.PlatformTenantPlanAssignmentResponse](t, e, http.MethodPost, accountTenantPath+"/"+keen+"/plan-assignments",
		api.AssignPlatformTenantPlanRequest{PlanID: small}, http.StatusCreated)
	if _, err := store.PutPlatformTenantSpendCap(ctx, state.PlatformTenantSpendCap{TenantID: keen, AccountID: acct.ID, Currency: "USD", MonthlyCapMillicents: 100}); err != nil {
		t.Fatal(err)
	}
	// The plan starts at the next minute; refusals after that count.
	at := now.Add(3 * time.Minute)
	(*e.S()).SetCustomersNowForTest(func() time.Time { return at })
	refuse := func(kind, feature string, n int64) {
		t.Helper()
		if err := store.AddPlatformTenantRefusals(ctx, []state.PlatformTenantRefusal{{AccountID: acct.ID, TenantID: keen, Day: at,
			Kind: kind, Features: strings.Fields(feature), Refusals: n, Limit: 100, LastRefusedAt: at}}); err != nil {
			t.Fatal(err)
		}
	}
	overview := func(id string) *api.CustomerUpgradeSignal {
		t.Helper()
		return tenantJSON[api.Customer360Response](t, e, http.MethodGet, "/v1/account/customers/"+id, nil, http.StatusOK).UpgradeSignal
	}
	if u := overview(quiet); u == nil || u.Signal || u.Reasons == nil || u.SuggestedPlan != nil {
		t.Fatalf("a customer refused nothing = %+v", u)
	}

	refuse(state.PlatformTenantRefusalFeature, "exports", 15)
	if u := overview(keen); u == nil || u.Signal || u.Refusals != 15 || u.SuggestedPlan == nil || u.SuggestedPlan.PlanID != medium {
		t.Fatalf("one limit, 15 refusals = %+v", u)
	}
	// The rule counts all kinds together; a spend cap asks for no plan.
	refuse(state.PlatformTenantRefusalRequestsDay, "", 4)
	refuse(state.PlatformTenantRefusalSpendCap, "", 1)
	u := overview(keen)
	if u == nil || !u.Signal || u.Refusals != 20 || len(u.Reasons) != 3 || u.Reasons[0].Feature != "exports" ||
		u.SuggestedPlan == nil || u.SuggestedPlan.PlanID != large || u.SuggestedPlan.Name != "large" {
		t.Fatalf("signal = %+v, plan %+v", u, u.SuggestedPlan)
	}

	list := tenantJSON[api.Customer360ListResponse](t, e, http.MethodGet, "/v1/account/customers?sort=upgrade", nil, http.StatusOK)
	if list.Sort != api.Customer360SortUpgrade || len(list.Customers) != 2 || list.Customers[0].Customer.ID != keen ||
		list.Customers[0].UpgradeSignal == nil || !list.Customers[0].UpgradeSignal.Signal || list.Customers[1].UpgradeSignal != nil {
		t.Fatalf("ranking = %+v", list.Customers)
	}

	signals := func() map[string]state.PlatformTenantUpgradeMark {
		t.Helper()
		(*e.S()).CheckCustomerHealthForTest(ctx, at)
		out, err := store.PlatformTenantUpgradeSignals(ctx, acct.ID)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := signals(); len(got) != 1 || !got[keen].PublishedAt.Equal(at) || !got[keen].RefusedThrough.Equal(at) {
		t.Fatalf("published = %v", got)
	}
	first := at
	at = at.Add(time.Hour)
	if got := signals(); !got[keen].PublishedAt.Equal(first) {
		t.Fatalf("published again without a new refusal: %v", got)
	}

	// An owner whose plan has no API products can sell none; the hourly pass
	// still reaches such an account.
	for owner, want := range map[api.Plan]bool{api.PlanPro: true, api.PlanFree: false} {
		seller := acct
		seller.Plan = owner
		got, err := (*e.S()).SuggestUpgradePlanForTest(ctx, seller, keen, u.Reasons)
		if err != nil || (got != nil) != want {
			t.Fatalf("suggested on %s = %+v, %v", owner, got, err)
		}
	}

	// Granted the feature: only the budget and the cap are left.
	tenantJSON[api.PlatformTenantFeatureGrantResponse](t, e, http.MethodPut, accountTenantPath+"/"+keen+"/feature-grants/exports",
		api.GrantPlatformTenantFeatureRequest{}, http.StatusOK)
	if u := overview(keen); u == nil || u.Signal || u.Refusals != 5 {
		t.Fatalf("after the grant = %+v", u)
	}
}
