package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
)

func TestStagedDeploymentLatestUsesConsentedApp(t *testing.T) {
	const predecessor = "22222222-2222-4222-8222-222222222222"
	id, appID := applicationResponseDeploymentID, applicationResponseAppID
	raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
		SchemaVersion: apihostingreceipt.SchemaVersion, DeploymentID: id, AppID: appID,
		Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
		Smoke: apihostingreceipt.SmokeResult{DeploymentID: id, Path: "/healthz", StatusCode: http.StatusServiceUnavailable,
			Status: apihostingreceipt.SmokeFailed, Verification: apihostingreceipt.VerificationHTTPHealth,
			Authentication: apihostingreceipt.AuthenticationPlatformChallenge},
	})
	if err != nil {
		t.Fatal(err)
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var result any
		switch r.URL.Path {
		case "/v1/apps/alpha":
			result = api.AppResponse{Slug: "alpha", ID: appID}
		case "/v1/apps/alpha/deployments/latest":
			result = api.DeploymentResponse{ID: id, AppID: appID, Status: "failed", Scope: api.DefaultEnvScope,
				StageState:        []byte(`{"staged_response_path":"/healthz","staged_predecessor_deployment_id":"` + predecessor + `"}`),
				APIHostingReceipt: raw}
		case "/v1/deployments/" + id + "/timeline":
			http.NotFound(w, r) // Older API with only deployment-scoped staging evidence.
			return
		default:
			t.Errorf("unexpected API request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer backend.Close()
	session, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, AllowedApps: map[string]string{"alpha": appID}}, "2026-07-28")
	out := callTool(t, ctx, session, "gregale_get_deployment", deploymentArgs{App: "alpha"}, false)
	var evidence apihostingreceipt.StagedResponse
	if err := json.Unmarshal(out["staged_response"], &evidence); err != nil || evidence.HTTPStatus != 503 ||
		evidence.PredecessorDeploymentID != predecessor || string(out["logs"]) != `"/v1/deployments/`+id+`/logs"` {
		t.Fatalf("staged response = %+v, output = %s, error = %v", evidence, out, err)
	}
	denied, denyCtx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, AllowedApps: map[string]string{"alpha": "replacement"}}, "2026-07-28")
	callTool(t, denyCtx, denied, "gregale_get_deployment", deploymentArgs{App: "alpha"}, true)
}
