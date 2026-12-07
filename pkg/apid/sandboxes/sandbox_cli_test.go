package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const sandboxCLIAccountKeyID = "12345678-1111-1111-1111-111111111111"

func TestSandboxCLIAppRequiresPersonalReadAccess(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  *state.APIKey
		want int
	}{
		{"account session", nil, http.StatusCreated},
		{"deploy-only key", &state.APIKey{Scopes: []string{api.ScopeDeployWrite}}, http.StatusForbidden},
		{"account key with read access", &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: []string{api.ScopeAppsRead, api.ScopeDeployWrite}}, http.StatusCreated},
		{"tenant key", &state.APIKey{PlatformTenantID: "tenant", Scopes: []string{api.ScopeAdmin}}, http.StatusForbidden},
		{"project key", &state.APIKey{ProjectLimited: true, Scopes: []string{api.ScopeAdmin}}, http.StatusForbidden},
		{"organization key", &state.APIKey{OrgRole: state.OrgRoleOwner, Scopes: []string{api.ScopeAdmin}}, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(`{"preset":"codex","cli_app":"my-app"}`))
			r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), tc.key, nil))
			w := httptest.NewRecorder()
			f.h.Create(w, r, pro())
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d: %s", w.Code, tc.want, w.Body)
			}
			if tc.want == http.StatusCreated && f.store.admitted.CLIApp != "my-app" {
				t.Fatalf("app selection was not admitted: %+v", f.store.admitted)
			}
			if tc.want == http.StatusCreated && tc.key != nil && f.store.admitted.CLIAppIssuerKeyID != tc.key.ID {
				t.Fatalf("issuer key was not recorded: %+v", f.store.admitted)
			}
		})
	}
}

func TestSandboxCLIAppExecutionAccess(t *testing.T) {
	for _, tc := range []struct {
		name   string
		linked bool
		scopes []string
		want   int
	}{
		{"unlinked deploy key", false, []string{api.ScopeDeployWrite}, http.StatusOK},
		{"linked deploy key", true, []string{api.ScopeDeployWrite}, http.StatusForbidden},
		{"linked app read key", true, []string{api.ScopeDeployWrite, api.ScopeAppsRead}, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			sb, code := f.create(t, pro(), `{"preset":"codex"}`)
			if code != http.StatusCreated {
				t.Fatalf("create sandbox: %d", code)
			}
			f.store.sessions[0].State = agentstore.SandboxReady
			f.store.sessions[0].RequiresAppRead = tc.linked
			r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/"+sb.ID, nil)
			r.SetPathValue("id", sb.ID)
			r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: tc.scopes}, nil))
			w := httptest.NewRecorder()
			f.h.Get(w, r, pro())
			if w.Code != tc.want || strings.Contains(w.Body.String(), `"token"`) != (tc.want == http.StatusOK) {
				t.Fatalf("execution response = %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestSandboxCLIAppAdmissionWaitsForActivation(t *testing.T) {
	f := newFixture(t)
	f.store.cliAppGrants = false
	r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(`{"preset":"codex","cli_app":"my-app"}`))
	r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), nil, nil))
	w := httptest.NewRecorder()
	f.h.Create(w, r, pro())
	var problem api.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || w.Code != http.StatusUnprocessableEntity ||
		problem.Code != api.CodeSandboxCLIAppGrantsDisabled || len(f.store.sessions) != 0 {
		t.Fatalf("unactivated create = %d %s, parse error %v", w.Code, w.Body.String(), err)
	}
}

func TestSandboxCLIReportsUnavailableBootImage(t *testing.T) {
	f := newFixture(t)
	f.store.err = agentstore.ErrSandboxBootImageUnavailable
	f.h.EnsureImage = func(_ context.Context, _ state.Account, source api.SandboxImageSource) (string, string, *api.Problem) {
		return sandboxCLIAccountKeyID, source.Image, nil
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(`{"image":"registry.example/box:latest","cli_app":"my-app"}`))
	r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), nil, nil))
	w := httptest.NewRecorder()
	f.h.Create(w, r, pro())
	var problem api.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || w.Code != http.StatusConflict ||
		problem.Code != api.CodeSandboxBootImageUnavailable || len(f.store.sessions) != 0 {
		t.Fatalf("boot image unavailable = %d %s, parse error %v", w.Code, w.Body.String(), err)
	}
}

func TestProtectedRegistryCreateRefusesPullAlwaysBeforeCaching(t *testing.T) {
	for _, tc := range []struct {
		name              string
		extra             string
		protectedSnapshot bool
		want              int
	}{
		{"linked app", `,"cli_app":"my-app"`, false, http.StatusUnprocessableEntity},
		{"protected workspace", `,"snapshot_id":"` + readySnapshot + `"`, true, http.StatusUnprocessableEntity},
		{"ordinary workspace", `,"snapshot_id":"` + readySnapshot + `"`, false, http.StatusCreated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.store.snapshots = []agentstore.SandboxSnapshot{{ID: readySnapshot, AccountID: pro().ID, State: agentstore.SandboxSnapshotReady,
				ExpiresAt: f.now.Add(time.Hour), RequiresAppRead: tc.protectedSnapshot}}
			pulls := 0
			f.h.EnsureImage = func(_ context.Context, _ state.Account, source api.SandboxImageSource) (string, string, *api.Problem) {
				pulls++
				return sandboxCLIAccountKeyID, source.Image, nil
			}
			body := `{"image":"registry.example/box:latest","pull":"always"` + tc.extra + "}"
			r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(body))
			r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), nil, nil))
			w := httptest.NewRecorder()
			f.h.Create(w, r, pro())
			if w.Code != tc.want || (pulls != 0) != (tc.want == http.StatusCreated) {
				t.Fatalf("create = %d with %d cache calls: %s", w.Code, pulls, w.Body)
			}
		})
	}
}
