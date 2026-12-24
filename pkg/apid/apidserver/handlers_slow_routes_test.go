package apidserver

// adr: 127

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type slowRoutesTestStore struct {
	MemStore    *state.MemStore
	param       sqlc.RequestTelemetrySlowRoutesParams
	calls       int
	impactParam sqlc.RequestAnalyticsRegressionImpactParams
	impactCalls int
}

func (s *slowRoutesTestStore) RequestTelemetrySlowRoutes(_ context.Context, arg sqlc.RequestTelemetrySlowRoutesParams) ([]sqlc.RequestTelemetrySlowRoutesRow, error) {
	s.param = arg
	s.calls++
	if len(arg.AppIds) == 0 {
		return nil, nil
	}
	return []sqlc.RequestTelemetrySlowRoutesRow{{
		AppID: arg.AppIds[0].String(), Route: "POST /checkout", Method: "POST", Requests: 300,
		OverBudget: 180, OverBudgetAfterWake: 132, OverBudgetUnknown: 8, ObservedWakes: 4,
		RepresentedRequests: 300,
	}}, nil
}

func TestSlowRoutesPersonalProjectAndBudget(t *testing.T) {
	e := setup(t, api.PlanPro)
	standalone := seedApp(t, e, "standalone")
	store := &slowRoutesTestStore{MemStore: e.store}
	e.s.store = statetest.NewMem(store)
	e.h = e.s.handler()

	resp := e.do(t, http.MethodGet, "/v1/analytics/slow-routes?project=_standalone&budget_ms=750", nil, nil)
	var out api.SlowRoutesResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil || resp.Code != http.StatusOK {
		t.Fatalf("slow routes = %d %s", resp.Code, resp.Body)
	}
	if store.calls != 1 || len(store.param.AppIds) != 1 || store.param.AppIds[0] != stringToPgUUID(standalone.ID) ||
		store.param.AccountIds[0] != stringToPgUUID(e.acct.ID) || store.param.BudgetMs != 750 ||
		store.param.ReceivedUntil.Time.Sub(store.param.ReceivedFrom.Time) != 6*time.Hour {
		t.Fatalf("query was not scoped to the app, budget and window: %+v", store.param)
	}
	if len(out.Routes) != 1 || out.Routes[0].App != standalone.Slug || out.Routes[0].BreachRatePct != 60 ||
		out.Routes[0].ObservedWakes != 4 || out.BudgetMS != 750 {
		t.Fatalf("unexpected ranking: %+v", out)
	}
	for _, path := range []string{
		"/v1/analytics/slow-routes?budget_ms=0",
		"/v1/analytics/slow-routes?since=invalid",
		"/v1/analytics/slow-routes?project=missing",
	} {
		resp = e.do(t, http.MethodGet, path, nil, nil)
		if resp.Code != http.StatusBadRequest && resp.Code != http.StatusNotFound {
			t.Fatalf("%s returned %d %s", path, resp.Code, resp.Body)
		}
	}
	if store.calls != 1 {
		t.Fatalf("an invalid request reached telemetry: %d calls", store.calls)
	}
}

func TestSlowRoutesPlanGate(t *testing.T) {
	e := setup(t, api.PlanFree)
	resp := e.do(t, http.MethodGet, "/v1/analytics/slow-routes", nil, nil)
	if resp.Code != http.StatusPaymentRequired {
		t.Fatalf("free workspace returned %d %s", resp.Code, resp.Body)
	}
}

func TestSlowRoutesWorkspaceUsesMemberScopeAndAppOwner(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "personal-only")
	org := seedSharedOrgWithOwner(t, e, "shop-workspace", "Shop", api.PlanPro)
	ctx := t.Context()
	app, err := e.store.CreateApp(ctx, state.App{
		AccountID: e.acct.ID, OrgID: org.ID, Slug: "shop-api",
		Type: state.AppTypeFunction, Runtime: "node22", RAMMB: 256, MaxConcurrency: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	store := &slowRoutesTestStore{MemStore: e.store}
	e.s.store = statetest.NewMem(store)
	e.h = e.s.handler()

	for _, tc := range []struct {
		name string
		role state.OrgRole
		code int
	}{
		{"viewer", state.OrgRoleViewer, http.StatusOK},
		{"billing", state.OrgRoleBilling, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			member, err := e.store.CreateAccount(ctx, tc.name+"@example.com", api.PlanFree)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.store.AddOrgMember(ctx, org.ID, member.ID, tc.role, nil); err != nil {
				t.Fatal(err)
			}
			key, hash, err := api.GenerateAPIKey()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.store.CreateAPIKey(ctx, member.ID, hash, tc.name, api.ScopesAdminOnly); err != nil {
				t.Fatal(err)
			}
			headers := map[string]string{
				"Authorization": "Bearer " + key,
				"X-Active-Org":  org.Slug,
			}
			calls := store.calls
			resp := e.do(t, http.MethodGet, "/v1/analytics/slow-routes?since=1h", nil, headers)
			if resp.Code != tc.code {
				t.Fatalf("workspace route returned %d %s, want %d", resp.Code, resp.Body, tc.code)
			}
			if tc.role == state.OrgRoleViewer {
				if store.calls != calls+1 || len(store.param.AppIds) != 1 || store.param.AppIds[0] != stringToPgUUID(app.ID) ||
					store.param.AccountIds[0] != stringToPgUUID(e.acct.ID) {
					t.Fatalf("did not use the authorized workspace app and its storage owner: %+v", store.param)
				}
			} else if store.calls != calls {
				t.Fatalf("billing member accessed route telemetry: %d calls", store.calls-calls)
			}

			impactCalls := store.impactCalls
			resp = e.do(t, http.MethodGet, "/v1/analytics/slow-routes?view=regression_impact", nil, headers)
			if resp.Code != tc.code {
				t.Fatalf("workspace impact returned %d %s, want %d", resp.Code, resp.Body, tc.code)
			}
			if tc.role == state.OrgRoleViewer {
				p := store.impactParam
				if store.impactCalls != impactCalls+1 || len(p.AppIds) != 1 ||
					p.AppIds[0] != stringToPgUUID(app.ID) || p.AccountIds[0] != stringToPgUUID(e.acct.ID) {
					t.Fatalf("regression query must only access the authorized workspace app: %+v", p)
				}
			} else if store.impactCalls != impactCalls {
				t.Fatalf("billing member reached regression impact query: %d calls", store.impactCalls-impactCalls)
			}
		})
	}
}

func (s *slowRoutesTestStore) RequestAnalyticsRegressionImpact(_ context.Context, arg sqlc.RequestAnalyticsRegressionImpactParams) ([]sqlc.RequestAnalyticsRegressionImpactRow, error) {
	s.impactParam = arg
	s.impactCalls++
	return []sqlc.RequestAnalyticsRegressionImpactRow{{
		AppID: arg.AppIds[0].String(), Route: "/orders", Method: "POST",
		Status: "regression", PreviousRequests: 10_000, PreviousMin: 200, PreviousMax: 200,
		CurrentRequests: 10_000, CurrentMin: 500, CurrentMax: 550, ComparedRoutes: 1,
	}}, nil
}

func TestSlowRoutesRegressionImpactScopesAndPinsWindows(t *testing.T) {
	e := setup(t, api.PlanPro)
	standalone := seedApp(t, e, "impact-api")
	store := &slowRoutesTestStore{MemStore: e.store}
	e.s.store = statetest.NewMem(store)
	e.h = e.s.handler()
	response := e.do(t, http.MethodGet, "/v1/analytics/slow-routes?project=_standalone&view=regression_impact&budget_ms=550", nil, nil)
	var out api.SlowRoutesResponse
	if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil || response.Code != http.StatusOK || out.RegressionImpact == nil {
		t.Fatalf("regression impact = %d %s (decode %v)", response.Code, response.Body, err)
	}
	p := store.impactParam
	ranking := out.RegressionImpact
	if store.impactCalls != 1 || store.calls != 0 || len(p.AppIds) != 1 || p.AppIds[0] != stringToPgUUID(standalone.ID) ||
		p.AccountIds[0] != stringToPgUUID(e.acct.ID) || p.BudgetMs != 550 || p.AmbiguousBucket == 0 ||
		!p.WindowFrom.Time.Equal(ranking.PreviousFrom) || !p.CurrentFrom.Time.Equal(ranking.CurrentFrom) ||
		!p.WindowUntil.Time.Equal(ranking.Until) || ranking.Until.Sub(ranking.CurrentFrom) != 24*time.Hour ||
		ranking.CurrentFrom.Sub(ranking.PreviousFrom) != 24*time.Hour || !ranking.Until.Equal(ranking.Until.Truncate(time.Hour)) {
		t.Fatalf("bad batch scope or timing: %+v, ranking=%+v", p, ranking)
	}
	if len(ranking.Routes) != 1 || ranking.Routes[0].App != standalone.Slug || ranking.Routes[0].Current.OverBudgetMax != 550 {
		t.Fatalf("unexpected ranking: %+v", ranking)
	}
	for _, path := range []string{
		"/v1/analytics/slow-routes?view=unknown",
		"/v1/analytics/slow-routes?view=regression_impact&since=6h",
		"/v1/analytics/slow-routes?view=regression_impact&budget_ms=0",
	} {
		if resp := e.do(t, http.MethodGet, path, nil, nil); resp.Code != http.StatusBadRequest {
			t.Fatalf("%s returned %d %s", path, resp.Code, resp.Body)
		}
	}
	if store.impactCalls != 1 {
		t.Fatalf("an invalid request reached the batch reader: %d calls", store.impactCalls)
	}
}
