package oidc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestStagedDeploymentCheckExchangeRequiresAnAttestedGitHubJob(t *testing.T) {
	target := api.StagedDeploymentCheckRequest{DeploymentID: "candidate", GitHubDeploymentID: 52}
	access := api.StagedDeploymentCheckAccess{DeploymentID: target.DeploymentID, AccessURL: "https://candidate.example.test/preview", Path: "/catalog"}
	calls := 0
	h := Handler{deps: HandlerDeps{Lookups: &previewVerificationLookup{}, DeploymentCheck: func(_ context.Context, _ state.Account, appID string, claims Claims, check api.StagedDeploymentCheckRequest) (api.StagedDeploymentCheckAccess, *api.Problem) {
		calls++
		if appID != "parent-id" || check != target || claims.RunID != "42" || claims.RunAttempt != "2" || claims.CheckRunID != "51" {
			t.Fatalf("lost the app, deployment or workflow claims: %s %+v %+v", appID, check, claims)
		}
		return access, nil
	}}}
	req := ExchangeRequest{Provider: "github", Audience: DefaultAudience, App: "shop-api", Capability: CapabilityStagedDeploymentCheck, DeploymentCheck: &target}
	claims := Claims{Subject: "repo:octo@2/shop@3:ref:refs/heads/main", Repository: "octo/shop", RunID: "42", RunAttempt: "2", CheckRunID: "51", EventName: "push"}
	r := httptest.NewRequest(http.MethodPost, "/v1/auth/oidc/exchange", nil)
	out := httptest.NewRecorder()
	h.exchangeStagedDeploymentCheck(out, r, state.Account{}, req, "https://token.actions.githubusercontent.com", claims)
	if out.Code != http.StatusForbidden || calls != 0 {
		t.Fatalf("push workflow could request access: %d %s", out.Code, out.Body)
	}
	claims.EventName = "deployment_status"
	out = httptest.NewRecorder()
	h.exchangeStagedDeploymentCheck(out, r, state.Account{}, req, "https://token.actions.githubusercontent.com", claims)
	var got api.StagedDeploymentCheckAccess
	if json.Unmarshal(out.Body.Bytes(), &got) != nil || got != access || out.Code != http.StatusOK || calls != 1 ||
		out.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected temporary candidate access: %d %s", out.Code, out.Body)
	}
}
