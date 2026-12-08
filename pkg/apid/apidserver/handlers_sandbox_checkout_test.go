package apidserver_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSandboxCheckoutScopePrecedesHandler(t *testing.T) {
	const checkoutPath = "/v1/sandboxes/11111111-1111-1111-1111-111111111111/checkout"
	acct := state.Account{ID: "account-1"}
	handler := apidserver.RequireSandboxCheckoutGrantForTest(func(w http.ResponseWriter, _ *http.Request, _ state.Account) {
		w.WriteHeader(http.StatusNoContent)
	})
	for _, tt := range []struct {
		name string
		key  *state.APIKey
		want int
	}{
		{"cookie session", nil, http.StatusNoContent},
		{"account API key", &state.APIKey{AccountID: acct.ID}, http.StatusNoContent},
		{"project restriction", &state.APIKey{ProjectLimited: true}, http.StatusForbidden},
		{"app token", &state.APIKey{AppID: "app"}, http.StatusForbidden},
		{"organization key", &state.APIKey{OrgRole: "owner"}, http.StatusForbidden},
		{"tenant token", &state.APIKey{PlatformTenantID: "tenant"}, http.StatusForbidden},
		{"workload identity", &state.APIKey{HostingSiteID: "site"}, http.StatusForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, checkoutPath, nil)
			req = req.WithContext(authmw.WithPrincipal(req.Context(), acct, tt.key, nil))
			resp := httptest.NewRecorder()
			handler(resp, req, acct)
			if resp.Code != tt.want {
				t.Fatalf("response = %d %s, want %d", resp.Code, resp.Body, tt.want)
			}
		})
	}
}

func TestSandboxCheckoutUsesTheConnectedInstallation(t *testing.T) {
	const install = 481
	env := apidserver.NewSourceRefTestServer(t, api.PlanPro, "sandbox-checkout", install)
	srv, gh := *env.Srv(), *env.Gh()
	acct := state.Account{ID: *env.AcctID(), Plan: api.PlanPro}
	for _, tt := range []struct {
		name    string
		repo    string
		ref     string
		install int64
		wantRef string
		problem string
	}{
		{name: "default branch", repo: "Onebox-FaaS/Hello", wantRef: "refs/heads/main"},
		{name: "explicit ref and installation", repo: "onebox-faas/hello", ref: "refs/tags/v1", install: install, wantRef: "refs/tags/v1"},
		{name: "other installation", repo: "onebox-faas/hello", install: install + 1, problem: api.CodeGitHubInstallNotFound},
		{name: "missing repository access", repo: "onebox-faas/private", install: install, problem: api.CodeGitHubRepoNotAccessible},
	} {
		t.Run(tt.name, func(t *testing.T) {
			*gh.StreamBody() = io.NopCloser(strings.NewReader("fixture source"))
			previous := *gh.StreamCalls()
			src, prob := srv.OpenSandboxCheckoutForTest(t.Context(), acct, api.SandboxCheckoutRequest{
				Repository: tt.repo, Ref: tt.ref, InstallationID: tt.install,
			}, 4096)
			if tt.problem != "" {
				if prob == nil || prob.Code != tt.problem || *gh.StreamCalls() != previous {
					t.Fatalf("source error = %+v, stream opened %d times", prob, *gh.StreamCalls()-previous)
				}
				return
			}
			if prob != nil || src.Body == nil {
				t.Fatalf("source unavailable: %+v", prob)
			}
			defer src.Body.Close()
			if src.Repository != "onebox-faas/hello" || src.Ref != tt.wantRef || *gh.StreamInstID() != install ||
				*gh.StreamRepo() != src.Repository || *gh.StreamRef() != tt.wantRef || *gh.StreamCalls() != previous+1 {
				t.Fatalf("returned source = %s@%s, streamed %s@%s from install %d", src.Repository, src.Ref, *gh.StreamRepo(), *gh.StreamRef(), *gh.StreamInstID())
			}
		})
	}
}
