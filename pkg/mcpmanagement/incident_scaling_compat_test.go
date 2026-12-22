package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func incidentScalingServer(t *testing.T, f *operationFixture, appID, serving string, post func(api.ApplyAppScalingRequest, http.ResponseWriter)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get(api.AgentPreviewHeader) == api.AgentPreviewBudget:
			f.serveHTTP(w, r)
		case r.URL.Path == "/v1/apps/alpha/health":
			_ = json.NewEncoder(w).Encode(api.AppHealthResponse{AppID: appID, Scope: api.DefaultEnvScope,
				EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano), ValidForSeconds: 60, ServingDeploymentIDs: []string{serving}})
		case r.URL.Path == "/v1/apps/alpha/scaling" && r.Method == http.MethodPost:
			var req api.ApplyAppScalingRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode: %v", err)
			}
			post(req, w)
		default:
			f.serveHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// An N-1 apid rejects expected_current_deployment_id with its generic decode
// refusal. Retry once without it; the client-side check already confirmed
// the incident deployment.
func TestIncidentScalingOlderAPIRetriesWithoutGuard(t *testing.T) {
	m, f := newOperationFixture(t)
	const serving = "2ca47640-622d-4d8a-9189-5878ef49f4f5"
	var mu sync.Mutex
	var guards []string
	server := incidentScalingServer(t, f, f.base.app.ID, serving, func(req api.ApplyAppScalingRequest, w http.ResponseWriter) {
		mu.Lock()
		guards = append(guards, req.ExpectedCurrentDeploymentID)
		n := len(guards)
		mu.Unlock()
		if n == 1 {
			api.WriteProblem(w, api.ErrValidation("invalid scaling request"))
			return
		}
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeTrafficServingChanged, "Serving deployment changed", "recapture"))
	})
	m.client = api.NewClient(server.URL, testToken)
	ram := 512
	value, err := m.planScale(t.Context(), scalePlanArgs{App: "alpha", Reason: "increase memory", RAMMB: &ram, ExpectedAppID: f.base.app.ID, ExpectedCurrentDeploymentID: serving})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: value.(releasePlan).ID}); !knownScalingRefusal(err) {
		t.Fatalf("unexpected result: %v", err)
	}
	if len(guards) != 2 || guards[0] != serving || guards[1] != "" {
		t.Fatalf("want one guarded attempt then one without the field, got %q", guards)
	}
}

// The client-side deployment check runs on the first apply, not only on a
// retry, so a changed serving release is refused before any write.
func TestIncidentScalingFirstApplyChecksDeployment(t *testing.T) {
	m, f := newOperationFixture(t)
	const reviewed = "2ca47640-622d-4d8a-9189-5878ef49f4f5"
	const now = "7b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8"
	serving := reviewed
	var mu sync.Mutex
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get(api.AgentPreviewHeader) == api.AgentPreviewBudget:
			f.serveHTTP(w, r)
		case r.URL.Path == "/v1/apps/alpha/health":
			mu.Lock()
			current := serving
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(api.AppHealthResponse{AppID: f.base.app.ID, Scope: api.DefaultEnvScope,
				EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano), ValidForSeconds: 60, ServingDeploymentIDs: []string{current}})
		case r.URL.Path == "/v1/apps/alpha/scaling" && r.Method == http.MethodPost:
			mu.Lock()
			writes++
			mu.Unlock()
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeTrafficServingChanged, "Serving deployment changed", "recapture"))
		default:
			f.serveHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	m.client = api.NewClient(server.URL, testToken)
	ram := 512
	value, err := m.planScale(t.Context(), scalePlanArgs{App: "alpha", Reason: "increase memory", RAMMB: &ram, ExpectedAppID: f.base.app.ID, ExpectedCurrentDeploymentID: reviewed})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	serving = now
	mu.Unlock()
	if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: value.(releasePlan).ID}); err == nil {
		t.Fatal("applied scaling after the incident deployment changed")
	}
	if writes != 0 {
		t.Fatalf("sent %d scaling writes after the deployment changed", writes)
	}
}
