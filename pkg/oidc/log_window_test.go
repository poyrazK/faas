package oidc

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestServeHTTP_LogWindowProfile(t *testing.T) {
	for _, tc := range []struct {
		name, app, event, ref              string
		want                               int
		auto, noPin, deploy, extraAudience bool
	}{
		{name: "bound and opted in", app: "web", want: 200},
		{name: "automatic policy without opt in", app: "web", auto: true, noPin: true, want: 403},
		{name: "automatic deploy policy explicitly opted in", app: "web", auto: true, want: 200},
		{name: "workflow not pinned", app: "web", noPin: true, want: 403},
		{name: "PR target refuses even on main", app: "web", event: "pull_request_target", want: 403},
		{name: "wrong repository app", app: "other", want: 403},
		{name: "not a deploy branch", app: "web", ref: "refs/heads/other", want: 403},
		{name: "no app", want: 403},
		{name: "log assertion cannot mint deploy scopes", app: "web", deploy: true, want: 403},
		{name: "multi-audience refused", app: "web", extraAudience: true, want: 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref, event := tc.ref, tc.event
			if ref == "" {
				ref = "refs/heads/main"
			}
			if event == "" {
				event = "push"
			}
			policy := &OIDCTrustPolicy{
				AccountID: testAcctID, IssuerURL: logWindowGitHubIssuer, JWKSURL: logWindowGitHubIssuer + "/.well-known/jwks",
				Audience: []string{DefaultAudience}, SubjectPattern: "^" + regexp.QuoteMeta(testSub) + "$",
				Algorithms: []string{"RS256"}, AuditLogin: "owner@example.test",
			}
			if !tc.noPin {
				policy.RequiredClaims = map[string]string{logWindowWorkflowSetting: "octocat/example/.github/workflows/accept.yml@" + ref}
			}
			if tc.auto {
				policy.AuditLogin = autoPolicyLogin
			}
			policies := newMemTrustPolicyStore()
			if _, err := policies.Upsert(t.Context(), policy); err != nil {
				t.Fatal(err)
			}
			lookup := &deployTargetsLookup{
				stubAccountLookup: stubAccountLookup{bySubject: map[string]state.Account{testSub: {ID: testAcctID, Plan: "pro", Status: "active"}}},
				targets:           map[string]state.OIDCDeployTarget{"web": {AppID: "app-web", Branches: []string{"main"}}},
			}
			tokens := newMemTokenStore()
			aud := []string{LogWindowAudience}
			if tc.extraAudience {
				aud = append(aud, DefaultAudience)
			}
			exp := time.Now().Add(45 * time.Second)
			verifier := &fakeVerifier{claims: &Claims{Subject: testSub, Issuer: logWindowGitHubIssuer, Ref: ref, EventName: event, Aud: aud, Exp: exp}}
			h := NewHandler(HandlerDeps{
				Verifier: verifier,
				Policies: policies, Lookups: lookup, Tokens: tokens,
			})
			cap := CapabilityLogWindowRead
			if tc.deploy {
				cap = ""
			}
			body := mustJSON(t, ExchangeRequest{Provider: "github", Token: makeEnvelope(t, logWindowGitHubIssuer, exp),
				Audience: LogWindowAudience, App: tc.app, Capability: cap})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/auth/oidc/exchange", bytes.NewReader(body)))
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.want, w.Body)
			}
			if tc.want != http.StatusOK {
				if len(tokens.tokens) != 0 {
					t.Fatal("denied exchange wrote a token")
				}
				return
			}
			if len(tokens.tokens) != 1 {
				t.Fatalf("got %d tokens", len(tokens.tokens))
			}
			for _, tok := range tokens.tokens {
				if tok.AppID != "app-web" || len(tok.Scopes) != 1 || tok.Scopes[0] != api.ScopeLogsWindowRead ||
					!tok.ExpiresAt.Equal(exp) {
					t.Fatalf("unexpected grant: app=%q scopes=%v expiry=%v", tok.AppID, tok.Scopes, tok.ExpiresAt)
				}
			}
		})
	}
}

func TestLogWindowPinLeavesDeployVerificationPolicyUnchanged(t *testing.T) {
	const legacyWorkflow = "octocat/example/.github/workflows/deploy.yml@refs/heads/main"
	const logsWorkflow = "octocat/example/.github/workflows/logs.yml@refs/heads/main"
	base := &OIDCTrustPolicy{
		Audience: []string{DefaultAudience}, AuditLogin: autoPolicyLogin,
		RequiredClaims: map[string]string{logWindowWorkflowSetting: logsWorkflow, "environment": "ci"},
	}
	deploy, problem := logWindowVerificationPolicy(base, ExchangeRequest{}, logWindowGitHubIssuer, false)
	if problem != nil || len(deploy.Audience) != 1 || deploy.Audience[0] != DefaultAudience ||
		len(deploy.RequiredClaims) != 1 || deploy.RequiredClaims["environment"] != "ci" || deploy.AuditLogin != autoPolicyLogin {
		t.Fatalf("deploy policy changed: %+v, problem=%v", deploy, problem)
	}
	req := ExchangeRequest{Provider: "github", Capability: CapabilityLogWindowRead, Audience: LogWindowAudience}
	logs, problem := logWindowVerificationPolicy(base, req, logWindowGitHubIssuer, false)
	if problem != nil || len(logs.Audience) != 1 || logs.Audience[0] != LogWindowAudience ||
		logs.RequiredClaims["workflow_ref"] != logsWorkflow || logs.RequiredClaims["environment"] != "ci" ||
		base.RequiredClaims[logWindowWorkflowSetting] != logsWorkflow || base.Audience[0] != DefaultAudience {
		t.Fatalf("incorrect log verification policy: %+v, problem=%v", logs, problem)
	}
	base.RequiredClaims["workflow_ref"] = legacyWorkflow
	deploy, problem = logWindowVerificationPolicy(base, ExchangeRequest{}, logWindowGitHubIssuer, false)
	if problem != nil || deploy.RequiredClaims["workflow_ref"] != legacyWorkflow {
		t.Fatalf("deploy policy dropped an existing workflow pin: %+v, problem=%v", deploy, problem)
	}
	if _, problem := logWindowVerificationPolicy(base, req, logWindowGitHubIssuer, false); problem == nil {
		t.Fatal("log profile bypassed the existing workflow restriction")
	}
}
