package agentconnections_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
)

func TestHostedConnectionReductionHandler(t *testing.T) {
	f := newFixture(t)
	key := f.key(api.MCPLoginKeyLabel, []string{api.ScopeAppsRead, api.ScopeDeployWrite}, time.Hour)
	a, b := uuid.NewString(), uuid.NewString()
	if err := f.store.SetAPIKeyProjectLimit(t.Context(), key.ID, []string{a, b}); err != nil {
		t.Fatal(err)
	}
	handler := agentconnections.ReduceAccess(f.deps)
	call := func(body string, agent bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPatch, "/v1/agent-connections/"+key.ID+"/access", strings.NewReader(body))
		r.SetPathValue("id", key.ID)
		if agent {
			r = r.WithContext(authmw.WithPrincipal(r.Context(), f.acct, &key, nil))
		}
		w := httptest.NewRecorder()
		handler(w, r, f.acct)
		return w
	}
	want := `{"inspect_only":true,"keep_projects":["` + a + `"]}`
	if w := call(want, true); w.Code != http.StatusForbidden {
		t.Fatalf("agent attempt: %d", w.Code)
	}
	if w := call(want, false); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"changed":true`) {
		t.Fatalf("reduction: %d %s", w.Code, w.Body.String())
	}
	if w := call(want, false); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"changed":false`) {
		t.Fatalf("safe retry: %d %s", w.Code, w.Body.String())
	}
	if w := call(`{"keep_projects":["`+b+`"]}`, false); w.Code != http.StatusConflict {
		t.Fatalf("widening: %d %s", w.Code, w.Body.String())
	}
	if !slices.Equal(f.audits, []string{"agent.access_reduced"}) {
		t.Fatalf("audit: %v", f.audits)
	}
}
