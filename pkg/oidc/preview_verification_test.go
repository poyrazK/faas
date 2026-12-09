package oidc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type previewVerificationLookup struct {
	AccountLookup
	pr int
}

func (l *previewVerificationLookup) OIDCDeployTargetForSubject(context.Context, string, string, string, string) (state.OIDCDeployTarget, error) {
	return state.OIDCDeployTarget{AppID: "parent-id"}, nil
}

func (l *previewVerificationLookup) OIDCPreviewVerificationTarget(_ context.Context, _, _, _, parentSlug, parentID string, pr int) (string, error) {
	if parentSlug != "shop-api" || parentID != "parent-id" {
		return "", state.ErrNotFound
	}
	l.pr = pr
	return "preview-id", nil
}

func TestPreviewVerificationOIDCBindsSignedPRRef(t *testing.T) {
	lookup := &previewVerificationLookup{}
	h := Handler{deps: HandlerDeps{Lookups: lookup}}
	target := func(event, ref string) (string, *api.Problem) {
		return h.previewVerificationTarget(t.Context(), "account", "https://token.actions.githubusercontent.com",
			"repo:octo/shop:pull_request", "shop-api", &Claims{EventName: event, Ref: ref})
	}
	for _, input := range []struct{ event, ref string }{
		{"pull_request_target", "refs/pull/42/merge"}, {"push", "refs/heads/main"}, {"pull_request", "refs/pull/0/merge"},
		{"pull_request", "refs/pull/042/merge"}, {"pull_request", "refs/pull/42/head"},
	} {
		id, problem := target(input.event, input.ref)
		if problem == nil || id != "" || lookup.pr != 0 {
			t.Fatalf("invalid workflow got a target: %+v %s %v", input, id, problem)
		}
	}
	id, problem := target("pull_request", "refs/pull/42/merge")
	if problem != nil || id != "preview-id" || lookup.pr != 42 {
		t.Fatalf("target = %s, PR = %d, problem = %v", id, lookup.pr, problem)
	}
	scopes, err := OIDCBearerScopesForCapability(CapabilityPreviewVerify)
	if err != nil || len(scopes) != 1 || scopes[0] != api.ScopePreviewsVerify {
		t.Fatalf("verification scopes = %v, %v", scopes, err)
	}
}

func TestPreviewBrowserCheckRequiresSignedDeploymentStatus(t *testing.T) {
	var called bool
	handler := Handler{deps: HandlerDeps{Lookups: &previewVerificationLookup{}, BrowserCheck: func(_ context.Context, _ state.Account, app string, claims Claims, _ api.PreviewBrowserCheckRequest) (api.PreviewBrowserCheckGrant, *api.Problem) {
		called = true
		if app != "parent-id" || claims.RunID != "42" || claims.RunAttempt != "1" || claims.Repository != "octo/shop" {
			t.Fatalf("wrong job identity: %s %+v", app, claims)
		}
		return api.PreviewBrowserCheckGrant{}, nil
	}}}
	const issuer = "https://token.actions.githubusercontent.com"
	req := ExchangeRequest{Provider: "github", Audience: DefaultAudience, App: "shop-api", BrowserCheck: &api.PreviewBrowserCheckRequest{}}
	claims := Claims{Subject: "repo:octo@2/shop@3:ref:refs/heads/main", Repository: "octo/shop",
		EventName: "pull_request", RunID: "42", RunAttempt: "1"}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/auth/oidc/exchange", nil)
	handler.exchangePreviewBrowserCheck(response, request, state.Account{}, req, issuer, claims)
	if response.Code != http.StatusForbidden || called {
		t.Fatalf("untrusted event received access: (%d, %v)", response.Code, called)
	}
	response = httptest.NewRecorder()
	claims.EventName = "deployment_status"
	handler.exchangePreviewBrowserCheck(response, request, state.Account{}, req, issuer, claims)
	if response.Code != http.StatusOK || !called || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("eligible event exchange: (%d, %v)", response.Code, called)
	}
}
