package sandboxes_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSandboxCLIAppRequiresPersonalReadAccess(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  *state.APIKey
		want int
	}{
		{"account session", nil, http.StatusCreated},
		{"deploy-only key", &state.APIKey{Scopes: []string{api.ScopeDeployWrite}}, http.StatusForbidden},
		{"account key with read access", &state.APIKey{Scopes: []string{api.ScopeAppsRead, api.ScopeDeployWrite}}, http.StatusCreated},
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
		})
	}
}
