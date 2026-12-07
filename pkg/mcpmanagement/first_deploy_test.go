package mcpmanagement

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestFirstDeployMCPResumesPrivateFastAPIAfterRestart(t *testing.T) {
	backend := newLocalFixture(t, true, "")
	response := newApplicationResponseFixture(t)
	response.path = "/items/5?q=gregale"
	response.result.Body = `{"item_id":5,"q":"gregale"}`
	backend.app.ID, backend.app.RequireAuthn = response.app.ID, true

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/deployments/" + response.deployment.ID + "/url":
			_ = json.NewEncoder(w).Encode(api.DeploymentPreviewURL{DeploymentID: response.deployment.ID, AppID: response.app.ID, Alive: true, URL: "https://private-release.test"})
		case "/v1/deployments/" + response.deployment.ID, "/v1/deployments/response-check/capabilities":
			response.serveHTTP(w, req)
		case "/v1/apps/alpha/deployments/" + response.deployment.ID + "/response-check":
			if origin := os.Getenv("GREGALE_TEST_FASTAPI_URL"); origin != "" {
				result, err := http.Get(origin + response.path)
				if err != nil {
					t.Error(err)
					w.WriteHeader(502)
					return
				}
				body, err := io.ReadAll(result.Body)
				_ = result.Body.Close()
				if err != nil || result.StatusCode != 200 {
					t.Errorf("FastAPI returned HTTP %d: %s, %v", result.StatusCode, body, err)
				}
				response.result.Body = string(body)
			}
			response.serveHTTP(w, req)
		default:
			backend.serveHTTP(w, req)
		}
	}))
	defer server.Close()

	journal, _, _ := testStateStore(t)
	root := filepath.Join(t.TempDir(), "uploads")
	openUploads := func() *uploadStore {
		t.Helper()
		uploads, err := openUploadStore(root, "https://api.gregale.test/mcp", journal)
		if err != nil {
			t.Fatal(err)
		}
		uploads.freeBytes = nil
		return uploads
	}
	cli := func(_ context.Context, args []string, _ []byte) (LocalCLIResult, error) {
		if slices.Contains(args, "--plan") {
			return LocalCLIResult{Stdout: []byte(`{"slug":"alpha","health_path":"/"}`)}, nil
		}
		credential := args[slices.Index(args, "--idempotency-key")+1]
		if target := slices.Index(args, "--first-deploy-target"); target < 0 || args[target+1] != response.app.ID {
			t.Errorf("reviewed app not passed to CLI: %v", args)
		}
		backend.mu.Lock()
		defer backend.mu.Unlock()
		if previous, ok := backend.keys[credential]; ok {
			return LocalCLIResult{Stdout: []byte(`{"id":"` + previous + `"}`)}, nil
		}
		backend.keys[credential] = response.deployment.ID
		return LocalCLIResult{Stderr: []byte(`{"code":"transport_error","title":"Connection closed"}`), ExitCode: 3}, nil
	}
	client := api.NewClient(server.URL, testToken).SetCompletionCache(nil)
	connect := func() (*mcp.ClientSession, func()) {
		t.Helper()
		opts := Options{APIBase: server.URL, AllowWrites: true, LocalCLI: cli,
			uploads: openUploads(), accountID: "account-one", grantID: "grant-one",
			Environments: &EnvironmentConsent{DefaultWrite: true}, planStore: journal, planNamespace: "account-one/grant-one"}
		bridge, err := NewServer(client, opts)
		if err != nil {
			t.Fatal(err)
		}
		mcpHTTP := httptest.NewServer(newWatchHTTPHandler(func(*http.Request) *mcp.Server { return bridge }))
		session, err := mcp.NewClient(&mcp.Implementation{Name: "first-deploy-test", Version: "1"}, nil).Connect(t.Context(),
			&mcp.StreamableClientTransport{Endpoint: mcpHTTP.URL, DisableStandaloneSSE: true},
			&mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
		if err != nil {
			mcpHTTP.Close()
			t.Fatal(err)
		}
		return session, func() {
			_ = session.Close()
			mcpHTTP.Close()
		}
	}
	first, closeFirst := connect()
	plan := callTool(t, t.Context(), first, "gregale_plan_upload_deploy", map[string]any{
		"app": "alpha", "reason": "test the private FastAPI release", "first_deploy": true,
		"files": []inlineFile{{Path: "main.py", Content: "from fastapi import FastAPI\napp = FastAPI()"}, {Path: "requirements.txt", Content: "fastapi"}},
	}, false)
	id := planID(t, plan)
	observe := map[string]any{"plan_id": id, "path": response.path}
	apply := map[string]any{"plan_id": id, "path": response.path, "apply": true}
	if review := callTool(t, t.Context(), first, continueFirstDeployTool, observe, false); string(review["status"]) != `"review_required"` {
		t.Fatalf("review = %v", review)
	}
	callTool(t, t.Context(), first, continueFirstDeployTool, apply, true)
	closeFirst()

	// Reopen the hosted bridge's private staged directory after the CLI's
	// reply was lost. The accepted operation remains bound to the same key.
	second, closeSecond := connect()
	response.deployment.StageState = json.RawMessage(`{"history":[{"name":"readiness","status":"running"}]}`)
	if pending := callTool(t, t.Context(), second, continueFirstDeployTool, apply, false); string(pending["status"]) != `"pending"` {
		t.Fatalf("pending = %s", pending["status"])
	}
	closeSecond()
	response.deployment.StageState = json.RawMessage(`{"history":[{"name":"readiness","status":"completed"}]}`)

	// The completed acceptance receipt survives without source or reapply.
	third, closeThird := connect()
	defer closeThird()
	verified := callTool(t, t.Context(), third, continueFirstDeployTool, observe, false)
	if string(verified["status"]) != `"verified"` || string(verified["verified"]) != "true" ||
		string(verified["public_access_verified"]) != "false" || string(verified["run_id"]) != `"`+id+`"` ||
		!strings.Contains(string(verified["verification"]), response.deployment.ID) {
		t.Fatalf("verification = %v", verified)
	}
	var check applicationResponseResult
	if err := json.Unmarshal(verified["verification"], &check); err != nil || !strings.Contains(check.Body, `"item_id":5`) {
		t.Fatalf("FastAPI response = %+v (%v)", check, err)
	}
	response.result.DeploymentID = applicationResponseProjectID
	callTool(t, t.Context(), third, continueFirstDeployTool, observe, true)
	if len(backend.keys) != 1 || response.checks != 2 {
		t.Fatalf("native submissions=%d checks=%d", len(backend.keys), response.checks)
	}
}

func TestAcceptedFirstDeployReceiptSurvivesReviewExpiry(t *testing.T) {
	journal, _, _ := testStateStore(t)
	id := strings.Repeat("a", 64)
	options := Options{APIBase: "https://gregale.test", planStore: journal, planNamespace: "receipt-retention"}
	plan := &releasePlan{ID: id, Action: "local_deploy", APIBase: options.APIBase, App: "alpha", Scope: api.DefaultEnvScope,
		HostedFirstDeploy: true, ExpiresAt: time.Now().Add(-time.Minute)}
	m := &management{opts: options, plans: map[string]*releasePlan{id: plan}}
	if _, err := m.saveLocalDeployReceipt(plan, map[string]string{"plan_id": id}); err != nil {
		t.Fatal(err)
	}
	if time.Until(plan.ExpiresAt) < (api.DeploymentQueuedBuildTimeoutSeconds+api.DeploymentStallTimeoutSeconds)*time.Second {
		t.Fatalf("receipt may expire while the deployment is pending: %s", plan.ExpiresAt)
	}
	restarted := &management{opts: options, plans: make(map[string]*releasePlan)}
	if err := restarted.restorePlans(); err != nil {
		t.Fatal(err)
	}
	if _, _, receipt, err := restarted.firstDeployPlan(t.Context(), id); err != nil || receipt == nil {
		t.Fatalf("accepted receipt not recovered: %v, %v", receipt, err)
	}
}
