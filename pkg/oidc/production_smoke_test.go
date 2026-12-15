package oidc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductionSmokeExchangeRequiresDeploymentStatus(t *testing.T) {
	calls := 0
	h := Handler{deps: HandlerDeps{Lookups: &previewVerificationLookup{}, ProductionSmoke: func(_ context.Context, _ state.Account, appID string, claims Claims, report api.GitHubProductionSmokeReport) *api.Problem {
		calls++
		if appID != "parent-id" || claims.RunID != "42" || claims.RunAttempt != "2" || claims.CheckRunID != "51" || report.Status != api.GitHubProductionSmokeRunning {
			t.Fatalf("missing bound app, run, job or report: %s %+v %+v", appID, claims, report)
		}
		return nil
	}}}
	req := ExchangeRequest{Provider: "github", Audience: DefaultAudience, App: "shop-api", Capability: CapabilityProductionSmoke,
		ProductionSmoke: &api.GitHubProductionSmokeReport{Status: api.GitHubProductionSmokeRunning}}
	claims := Claims{Subject: "repo:octo@2/shop@3:ref:refs/heads/main", Repository: "octo/shop", RunID: "42", RunAttempt: "2", CheckRunID: "51"}
	r := httptest.NewRequest(http.MethodPost, "/v1/auth/oidc/exchange", nil)
	for event, want := range map[string]int{"push": http.StatusForbidden, "deployment_status": http.StatusNoContent} {
		claims.EventName = event
		out := httptest.NewRecorder()
		h.exchangeProductionSmoke(out, r, state.Account{}, req, "https://token.actions.githubusercontent.com", claims)
		if out.Code != want || want == http.StatusNoContent && out.Body.Len() != 0 {
			t.Fatalf("%s exchange: %d %s", event, out.Code, out.Body)
		}
	}
	if calls != 1 {
		t.Fatalf("reported %d smoke attempts", calls)
	}
}
