// A sandbox session runs the account's code on a platform VM, as a deploy
// does: starting one needs a verified email address, on every route that
// starts one. A code run does too (ADR-20261224120000).
package apidserver_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSandboxStartNeedsVerifiedEmail(t *testing.T) {
	const session = "/v1/sandboxes/00000000-0000-4000-8000-0000000000aa"
	routes := []string{"/v1/sandboxes", "/v1/sandboxes:batch_create", session + "/fork", "/v1/sandbox-jobs", "/v1/executions", "/v2/executions"}
	for _, tc := range []struct {
		name     string
		unproven bool
		refused  bool
	}{
		{"an unverified account is refused", true, true},
		{"a verified account passes the gate", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := state.NewMemStore()
			res, err := store.CreateAccountWithPersonalOrg(t.Context(), state.CreateAccountWithPersonalOrgParams{
				Email: "sandbox-start@example.com", Plan: api.PlanHobby, RequireEmailVerification: tc.unproven,
			})
			if err != nil {
				t.Fatal(err)
			}
			plaintext, hash, err := api.GenerateAPIKey()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.CreateAPIKey(t.Context(), res.Account.ID, hash, "sandbox-start", api.ScopesAdminOnly); err != nil {
				t.Fatal(err)
			}
			srv := apidserver.NewServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", apidserver.NoopNotifier{})
			installAgentGate(t, srv, "run-extensions")
			releaseAgentsTo(t, srv, res.Account.ID)
			h := srv.Handler()
			for _, path := range routes {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
				req.Header.Set("Authorization", "Bearer "+plaintext)
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				var problem api.Problem
				_ = json.Unmarshal(rec.Body.Bytes(), &problem)
				refused := rec.Code == http.StatusForbidden && problem.Code == api.CodeEmailVerificationRequired
				if refused != tc.refused {
					t.Errorf("POST %s = %d %q, refused for verification %v, want %v", path, rec.Code, problem.Code, refused, tc.refused)
				}
				if rec.Code == http.StatusNotFound {
					t.Errorf("POST %s = 404: the route is not registered for a released account", path)
				}
			}
		})
	}
}
