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
		{name: "automatic policy", app: "web", auto: true, want: 401},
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
				Audience: []string{LogWindowAudience}, SubjectPattern: "^" + regexp.QuoteMeta(testSub) + "$",
				Algorithms: []string{"RS256"}, AuditLogin: "owner@example.test",
			}
			if !tc.noPin {
				policy.RequiredClaims = map[string]string{"workflow_ref": "octocat/example/.github/workflows/accept.yml@" + ref}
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
			h := NewHandler(HandlerDeps{
				Verifier: &fakeVerifier{claims: &Claims{Subject: testSub, Issuer: logWindowGitHubIssuer, Ref: ref, EventName: event, Aud: aud, Exp: exp}},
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
