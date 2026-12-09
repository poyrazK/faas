package apidserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestManagedPostgresLiveDiagnosticsRequireAccountWideRead(t *testing.T) {
	s := &server{}
	account := state.Account{ID: "account"}
	for _, tc := range []struct {
		name   string
		key    *state.APIKey
		status int
	}{
		{"app-limited key", &state.APIKey{AppID: "app", Scopes: []string{api.ScopeManagedPostgresRead}}, http.StatusForbidden},
		{"project-limited key", &state.APIKey{ProjectLimited: true, Scopes: []string{api.ScopeManagedPostgresRead}}, http.StatusForbidden},
		{"account-wide key", &state.APIKey{Scopes: []string{api.ScopeManagedPostgresRead}}, http.StatusServiceUnavailable},
		{"session", nil, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/v1/postgres/databases/id/diagnostics", nil)
			r = r.WithContext(authmw.WithPrincipal(r.Context(), account, tc.key, nil))
			w := httptest.NewRecorder()
			s.getManagedPostgresDiagnostics(w, r, account)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body)
			}
		})
	}
}
