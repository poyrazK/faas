package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFirstDeployCLIRecoversExactPrivateFastAPIRelease(t *testing.T) {
	const appID = "11111111-1111-4111-8111-111111111111"
	const deploymentID = "22222222-2222-4222-8222-222222222222"
	const wrongID = "33333333-3333-4333-8333-333333333333"
	const path = "/items/5?q=gregale"
	f := newDeployResumeFixture()
	f.app.ID, f.app.RequireAuthn, f.dep.ID, f.dep.AppID = appID, true, deploymentID, appID
	f.dep.Status = "pending"
	var created, accepted, wrongResult bool
	var runID string
	var attempts, checks int
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/account":
			_ = json.NewEncoder(w).Encode(api.AccountResponse{ID: "account-1", Plan: "hobby"})
		case r.URL.Path == "/v1/apps/demo" && !created:
			http.NotFound(w, r)
		case r.URL.Path == "/v1/apps" && r.Method == http.MethodPost:
			if created || !strings.HasPrefix(r.Header.Get("Idempotency-Key"), "first-deploy-") {
				t.Error("app creation did not use the reviewed idempotency key exactly once")
			}
			created = true
			_ = json.NewEncoder(w).Encode(f.app)
		case r.Method == http.MethodPost && (r.URL.Path == "/v1/uploads/upload-1/commit" || r.URL.Path == "/v1/apps/demo/deployments"):
			if r.Header.Get(api.DeploymentAttemptHeader) != runID {
				t.Error("submission did not carry its stable run identity")
			}
			accepted = true
			f.serve(w, r)
		case r.URL.Path == "/v1/deployments/response-check/capabilities":
			_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckCapabilities{Available: true, ProtocolVersion: api.DeploymentResponseCheckProtocolVersion})
		case strings.HasPrefix(r.URL.Path, "/v1/apps/demo/deployment-submissions/"):
			attempts++
			id := strings.TrimPrefix(r.URL.Path, "/v1/apps/demo/deployment-submissions/")
			if !accepted || !api.ValidDeploymentAttemptID(id) {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(api.DeploymentSubmissionReceipt{AttemptID: id, AppID: appID, DeploymentID: deploymentID, AcceptedAt: time.Now()})
		case r.URL.Path == "/v1/deployments/"+deploymentID:
			_ = json.NewEncoder(w).Encode(f.dep)
		case r.URL.Path == "/v1/deployments/"+deploymentID+"/url":
			_ = json.NewEncoder(w).Encode(api.DeploymentPreviewURL{DeploymentID: deploymentID, AppID: appID, Alive: true, URL: "https://private-release.test"})
		case r.URL.Path == "/v1/apps/demo/deployments/"+deploymentID+"/response-check":
			checks++
			var request api.DeploymentResponseCheckRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.AppID != appID || request.Scope != "default" || request.Path != path {
				t.Errorf("wrong target: %+v, %v", request, err)
			}
			body := `{"item_id":5,"q":"gregale"}`
			if origin := os.Getenv("GREGALE_TEST_FASTAPI_URL"); origin != "" {
				response, err := http.Get(origin + request.Path)
				if err != nil {
					t.Error(err)
					w.WriteHeader(502)
					return
				}
				data, err := io.ReadAll(response.Body)
				_ = response.Body.Close()
				if err != nil || response.StatusCode != 200 {
					t.Errorf("FastAPI returned HTTP %d: %s, %v", response.StatusCode, data, err)
				}
				body = string(data)
			}
			id := deploymentID
			if wrongResult {
				id = wrongID
			}
			_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: appID, DeploymentID: id, Scope: "default", InstanceID: wrongID, HTTPStatus: 200, Body: body})
		default:
			f.serve(w, r)
		}
	})
	source := t.TempDir()
	for name, content := range map[string]string{
		"requirements.txt": "fastapi==0.115.12\nuvicorn==0.34.3\n",
		"main.py":          "from fastapi import FastAPI\napp = FastAPI()\n@app.get('/')\ndef read_root(): return {'ok': True}\n",
		"gregale.yaml":     "hosting:\n  health: /\n  start: uvicorn main:app --host 0.0.0.0 --port $PORT\n",
	} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(args ...string) (int, firstDeployResult) {
		t.Helper()
		osStdout.(*bytes.Buffer).Reset()
		osStderr.(*bytes.Buffer).Reset()
		code := cmdStart(args)
		var out firstDeployResult
		if code == 0 {
			if err := json.Unmarshal(osStdout.(*bytes.Buffer).Bytes(), &out); err != nil {
				t.Fatalf("invalid receipt: %v (%s)", err, osStdout)
			}
		}
		return code, out
	}
	code, reviewed := invoke(source, "--name", "demo")
	if code != 0 || reviewed.Status != "review_required" || !validDeploySessionID(reviewed.ID) {
		t.Fatalf("review: (%d) %+v %s", code, reviewed, osStderr)
	}
	runID = reviewed.ID
	code, pending := invoke("--resume", reviewed.ID, "--yes", "--check-path", path)
	if code != 0 || pending.Status != "pending" || pending.DeploymentID != deploymentID || !accepted || checks != 0 {
		t.Fatalf("apply: (%d) %+v %s", code, pending, osStderr)
	}
	// Rewind just the acceptance write to model a process exit after the
	// server committed but before the CLI could save its receipt.
	pending.DeploymentID = ""
	statePath := filepath.Join(os.Getenv("XDG_STATE_HOME"), "gregale", "first-deploy", reviewed.ID+".json")
	if err := writePrivateDeployState(statePath, pending.firstDeployRun); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	f.dep.Status = "live"
	code, verified := invoke("--resume", reviewed.ID, "--check-path", path)
	if code != 0 || verified.Status != "verified" || !verified.Verified || verified.PublicAccessVerified ||
		verified.ID != reviewed.ID || verified.DeploymentID != deploymentID || verified.Verification == nil ||
		verified.Verification.DeploymentID != deploymentID || !strings.Contains(verified.Verification.Body, `"item_id":5`) {
		t.Fatalf("verify: (%d) %+v %s", code, verified, osStderr)
	}
	wrongResult = true
	if code, _ := invoke("--resume", reviewed.ID, "--check-path", path); code == 0 {
		t.Fatalf("wrong release should fail verification: %d %s", code, osStderr)
	}
	if attempts != 1 || checks != 2 || f.starts > 1 || f.submissions != 1 {
		t.Fatalf("receipt lookups=%d checks=%d starts=%d submissions=%d", attempts, checks, f.starts, f.submissions)
	}
}
