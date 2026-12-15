package oidc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const testConnection = "11111111-2222-3333-4444-555555555555"

type fakeAgentTrusts map[string]state.AgentGitHubActionsTrust

func (f fakeAgentTrusts) AgentGitHubActionsTrust(_ context.Context, keyID string) (state.AgentGitHubActionsTrust, error) {
	t, ok := f[keyID]
	if !ok {
		return state.AgentGitHubActionsTrust{}, state.ErrNotFound
	}
	return t, nil
}

var testAgentTrust = state.AgentGitHubActionsTrust{
	KeyID: testConnection, AccountID: testAcctID, Repository: "acme/api", RepositoryID: 101, RepositoryOwnerID: 202,
	WorkflowPath: ".github/workflows/gregale-agent.yml", Ref: "refs/heads/main",
	KeyScopes: []string{api.ScopeAgent, api.ScopeDeployWrite, api.ScopeSandboxesWrite, api.ScopeAppsRead},
}

// agentRunClaims are the claims of a dispatch run of the trusted workflow.
func agentRunClaims() Claims {
	return Claims{
		Subject: "repo:acme/api:ref:refs/heads/main", Issuer: githubActionsIssuer, Aud: []string{DefaultAudience},
		Exp: time.Now().Add(5 * time.Minute), Ref: "refs/heads/main", EventName: "workflow_dispatch",
		Repository: "acme/api", RepositoryID: "101", RunID: "77", RunAttempt: "1", SHA: "abc",
		WorkflowRef: "acme/api/.github/workflows/gregale-agent.yml@refs/heads/main",
	}
}

func newAgentHarness(t *testing.T, trusts AgentTrustLookup, claims Claims, now time.Time) (*Handler, *memTokenStore, *memAuditor, *fakeVerifier) {
	t.Helper()
	tokens := newMemTokenStore()
	audit := &memAuditor{}
	v := &fakeVerifier{claims: &claims}
	h := NewHandler(HandlerDeps{
		Verifier: v, Policies: newMemTrustPolicyStore(), Tokens: tokens, Lookups: &stubAccountLookup{},
		AgentTrusts: trusts, Audit: audit, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock: func() time.Time { return now },
	})
	return h, tokens, audit, v
}

func agentExchange(t *testing.T, h *Handler, req ExchangeRequest) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/auth/oidc/exchange", bytes.NewReader(body)))
	return rr
}

func agentRequest(t *testing.T) ExchangeRequest {
	return ExchangeRequest{Provider: "github", Audience: DefaultAudience, Capability: CapabilityAgent, Connection: testConnection,
		Token: makeEnvelopeWithSubject(t, githubActionsIssuer, "repo:acme/api:ref:refs/heads/main", time.Now().Add(5*time.Minute))}
}

// ADR-20261211105719: a run of the trusted workflow gets an hour's fp_run_
// token naming the connection's key, whatever its GitHub token's exp.
func TestAgentExchangeMintsRunToken(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Second)
	h, tokens, audit, v := newAgentHarness(t, fakeAgentTrusts{testConnection: testAgentTrust}, agentRunClaims(), now)
	rr := agentExchange(t, h, agentRequest(t))
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rr.Code, rr.Body)
	}
	var resp ExchangeResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !api.ValidAgentRunTokenFormat(resp.Bearer) || resp.ExpiresIn != 3600 || !slices.Equal(resp.Scopes, testAgentTrust.KeyScopes) {
		t.Fatalf("response = %+v", resp)
	}
	row, err := tokens.GetByHash(context.Background(), api.HashAPIKey(resp.Bearer))
	if err != nil {
		t.Fatal(err)
	}
	if row.AgentKeyID != testConnection || row.AccountID != testAcctID || !row.ExpiresAt.Equal(now.Add(time.Hour)) || row.AppID != "" ||
		row.AgentScopes != nil {
		t.Fatalf("row = %+v", row)
	}
	// Amendment 2: the row keeps the run the activity log names.
	if r := row.AgentRun; r == nil || r.Repository != "acme/api" || r.RunID != 77 || r.RunAttempt != 1 || r.SHA != "abc" ||
		r.Ref != "refs/heads/main" || r.WorkflowRef != "acme/api/.github/workflows/gregale-agent.yml@refs/heads/main" {
		t.Fatalf("row run = %+v", row.AgentRun)
	}
	want := map[string]string{"repository_id": "101", "repository_owner_id": "202",
		"workflow_ref": "acme/api/.github/workflows/gregale-agent.yml@refs/heads/main", "ref": "refs/heads/main"}
	p := v.lastPolicy
	if p == nil || p.IssuerURL != githubActionsIssuer || strings.Join(p.Audience, ",") != DefaultAudience || len(p.RequiredClaims) != len(want) {
		t.Fatalf("policy = %+v", p)
	}
	for k, val := range want {
		if p.RequiredClaims[k] != val {
			t.Fatalf("required claim %s = %q, want %q", k, p.RequiredClaims[k], val)
		}
	}
	if len(audit.events) != 1 || audit.events[0].kind != KindAgentRunTokenExchanged || audit.events[0].data["key_id"] != testConnection || audit.events[0].data["run_id"] != "77" {
		t.Fatalf("audit = %+v", audit.events)
	}
}

// adr: 20261211105719 amendment 2 — claims without a numeric run ID store no
// run; a missing attempt counts as the first.
func TestAgentRunIdentity(t *testing.T) {
	c := agentRunClaims()
	c.RunAttempt = ""
	if r := agentRunIdentity(&c); r == nil || r.RunID != 77 || r.RunAttempt != 1 {
		t.Fatalf("no attempt = %+v", r)
	}
	for _, id := range []string{"", "0", "-3", "x"} {
		c.RunID = id
		if r := agentRunIdentity(&c); r != nil {
			t.Fatalf("run id %q = %+v, want nil", id, r)
		}
	}
}

// Amendment 1: a run that asks for some of the connection's scopes gets those,
// plus the agent and apps:read scopes that make it an agent connection.
func TestAgentExchangeNarrowsScopes(t *testing.T) {
	t.Parallel()
	h, tokens, audit, _ := newAgentHarness(t, fakeAgentTrusts{testConnection: testAgentTrust}, agentRunClaims(), time.Now())
	req := agentRequest(t)
	req.Scopes = []string{api.ScopeSandboxesWrite}
	rr := agentExchange(t, h, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rr.Code, rr.Body)
	}
	var resp ExchangeResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	want := []string{api.ScopeAgent, api.ScopeSandboxesWrite, api.ScopeAppsRead}
	if !slices.Equal(resp.Scopes, want) {
		t.Fatalf("response scopes = %v, want %v", resp.Scopes, want)
	}
	row, err := tokens.GetByHash(context.Background(), api.HashAPIKey(resp.Bearer))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(row.AgentScopes, []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeSandboxesWrite}) {
		t.Fatalf("row scopes = %v", row.AgentScopes)
	}
	if got, _ := audit.events[0].data["scopes"].([]string); !slices.Equal(got, want) {
		t.Fatalf("audit scopes = %v", audit.events[0].data["scopes"])
	}
}

func TestAgentExchangeRefusals(t *testing.T) {
	t.Parallel()
	trusts := fakeAgentTrusts{testConnection: testAgentTrust}
	cases := []struct {
		name   string
		trusts AgentTrustLookup
		claims func(*Claims)
		req    func(*ExchangeRequest)
		status int
	}{
		{name: "pull request run", claims: func(c *Claims) { c.EventName = "pull_request" }, status: http.StatusUnauthorized},
		{name: "pull request target run", claims: func(c *Claims) { c.EventName = "pull_request_target" }, status: http.StatusUnauthorized},
		{name: "another branch", claims: func(c *Claims) {
			c.Ref = "refs/heads/feature"
			c.WorkflowRef = "acme/api/.github/workflows/gregale-agent.yml@refs/heads/feature"
		}, status: http.StatusUnauthorized},
		{name: "another workflow", claims: func(c *Claims) { c.WorkflowRef = "acme/api/.github/workflows/other.yml@refs/heads/main" }, status: http.StatusUnauthorized},
		{name: "no trust", req: func(r *ExchangeRequest) { r.Connection = "99999999-2222-3333-4444-555555555555" }, status: http.StatusUnauthorized},
		{name: "another issuer", req: func(r *ExchangeRequest) {
			r.Token = makeEnvelopeWithSubject(t, testIssuer, "repo:acme/api:ref:refs/heads/main", time.Now().Add(time.Minute))
		}, status: http.StatusUnauthorized},
		{name: "another audience", req: func(r *ExchangeRequest) { r.Audience = "faas.example.com" }, status: http.StatusUnauthorized},
		{name: "connection not an id", req: func(r *ExchangeRequest) { r.Connection = "ci-acme-api" }, status: http.StatusBadRequest},
		{name: "not github", req: func(r *ExchangeRequest) { r.Provider = "gitlab" }, status: http.StatusBadRequest},
		{name: "app", req: func(r *ExchangeRequest) { r.App = "web" }, status: http.StatusBadRequest},
		{name: "connection without the capability", req: func(r *ExchangeRequest) { r.Capability = "" }, status: http.StatusBadRequest},
		{name: "scopes without the capability", req: func(r *ExchangeRequest) {
			r.Capability, r.Connection, r.Scopes = "", "", []string{api.ScopeDeployWrite}
		}, status: http.StatusBadRequest},
		{name: "scope the connection lacks", req: func(r *ExchangeRequest) { r.Scopes = []string{api.ScopeEnvWrite} }, status: http.StatusBadRequest},
		{name: "admin scope", req: func(r *ExchangeRequest) { r.Scopes = []string{api.ScopeAdmin} }, status: http.StatusBadRequest},
		{name: "store without trusts", trusts: nilTrusts{}, status: http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			claims := agentRunClaims()
			if tc.claims != nil {
				tc.claims(&claims)
			}
			var lookup AgentTrustLookup = trusts
			if tc.trusts != nil {
				lookup = nil
			}
			h, tokens, _, _ := newAgentHarness(t, lookup, claims, time.Now())
			req := agentRequest(t)
			if tc.req != nil {
				tc.req(&req)
			}
			rr := agentExchange(t, h, req)
			if rr.Code != tc.status || len(tokens.tokens) != 0 {
				t.Fatalf("status %d (want %d), %d tokens: %s", rr.Code, tc.status, len(tokens.tokens), rr.Body)
			}
		})
	}
}

// nilTrusts marks a case whose handler has no trust store.
type nilTrusts struct{}

func (nilTrusts) AgentGitHubActionsTrust(context.Context, string) (state.AgentGitHubActionsTrust, error) {
	return state.AgentGitHubActionsTrust{}, state.ErrNotFound
}
