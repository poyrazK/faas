// adr: 20261215080439 — one run of a session linked to an app is as protected
// as the session's list of runs.
package sandboxes_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestRunOfLinkedSession(t *testing.T) {
	f, store := runsFixture(t)
	f.h.BrowserRecipes = true
	store.stored = &agentstore.SandboxDesktopRun{ID: "run-1", SessionID: "sbx-web", AccountID: account, State: api.SandboxDesktopRunSucceeded, Goal: "the goal"}
	key := func(scopes ...string) *state.APIKey { return &state.APIKey{ID: "key-1", Scopes: scopes} }
	routes := map[string]func(http.ResponseWriter, *http.Request, state.Account){
		"get": f.h.GetRun, "cancel": f.h.CancelRun, "file": f.h.GetRunFile}
	// The run keeps no file, so an allowed file read is still a 404.
	for name, handler := range routes {
		for _, tc := range []struct {
			linked  bool
			key     *state.APIKey
			refused bool
		}{
			{false, key(api.ScopeSandboxesRead, api.ScopeSandboxesWrite), false},
			{true, key(api.ScopeSandboxesRead, api.ScopeSandboxesWrite), true},
			{true, key(api.ScopeSandboxesRead, api.ScopeSandboxesWrite, api.ScopeAppsRead), false},
		} {
			f.store.sessions[0].RequiresAppRead = tc.linked
			r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx-web/runs/run-1", nil)
			r.SetPathValue("id", "sbx-web")
			r.SetPathValue("run_id", "run-1")
			r.SetPathValue("name", "a.txt")
			w := httptest.NewRecorder()
			handler(w, r.WithContext(middleware.WithPrincipal(r.Context(), pro(), tc.key, nil)), pro())
			if (w.Code == http.StatusForbidden) != tc.refused || !tc.refused && name != "file" && w.Code != http.StatusOK || tc.refused && strings.Contains(w.Body.String(), "the goal") {
				t.Errorf("%s, linked %v, scopes %v = %d %s", name, tc.linked, tc.key.Scopes, w.Code, w.Body)
			}
		}
	}
}

func TestSaveRecipeOfLinkedSession(t *testing.T) {
	f, store := recipesFixture(t)
	for i := range f.store.sessions {
		f.store.sessions[i].RequiresAppRead = true
	}
	if w := f.recipe((*sandboxes.Handler).SaveBrowserRecipe, http.MethodPost, "", saveMug+`}`); w.Code != http.StatusForbidden || len(store.recipes) != 0 {
		t.Errorf("save = %d %s, %d saved", w.Code, w.Body, len(store.recipes))
	}
}
