package apidserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestManagedPostgresSessionLookupValidatesScopeAndSelector(t *testing.T) {
	s := &server{}
	account := state.Account{ID: "account"}
	for _, tc := range []struct {
		name   string
		query  string
		key    *state.APIKey
		status int
	}{
		{"app limited", "?pid=789", &state.APIKey{AppID: "app", Scopes: []string{api.ScopeManagedPostgresRead}}, http.StatusForbidden},
		{"project limited", "?pid=789", &state.APIKey{ProjectLimited: true, Scopes: []string{api.ScopeManagedPostgresRead}}, http.StatusForbidden},
		{"missing PID", "?backend_start=2026-12-05T19:00:00Z", nil, http.StatusBadRequest},
		{"duplicate PID", "?pid=789&pid=790", nil, http.StatusBadRequest},
		{"invalid start", "?pid=789&backend_start=invalid", nil, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/v1/postgres/databases/id/sessions"+tc.query, nil)
			r = r.WithContext(authmw.WithPrincipal(r.Context(), account, tc.key, nil))
			w := httptest.NewRecorder()
			s.lookupManagedPostgresSession(w, r, account)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body)
			}
		})
	}
}
