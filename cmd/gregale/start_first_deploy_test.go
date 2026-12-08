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
	t.Setenv("GREGALE_TEST_FIRST_DEPLOY_OWNER_URL", "")
	f := newDeployResumeFixture()
	f.app.ID, f.app.RequireAuthn, f.dep.ID, f.dep.AppID = appID, true, deploymentID, appID
	f.dep.Status = "pending"
	var created, accepted, wrongResult bool
	blockSettings := true
	var runID string
	var attempts, checks, postgresWrites int
	var postgresConnected bool
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/account":
			accountID := "account-1"
			if r.Header.Get("Authorization") == "Bearer fp_live_other_account" {
				accountID = "account-2"
			}
			_ = json.NewEncoder(w).Encode(api.AccountResponse{ID: accountID, Plan: "hobby"})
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
		case r.URL.Path == "/v1/apps/demo" && r.Method == http.MethodPatch && blockSettings:
			api.WriteProblem(w, api.ErrValidation("settings write interrupted after submission"))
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
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/demo/postgres-changes":
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "postgres_changes_not_found", "No Postgres Changes", "the first release will configure the change feed"))
		case r.Method == http.MethodPut && r.URL.Path == "/v1/apps/demo/postgres-changes":
			postgresWrites++
			if r.URL.Query().Get("deployment_id") != deploymentID {
				t.Errorf("Postgres Changes targeted a different release: %s", r.URL)
			}
			result := api.PostgresChangesResponse{Connected: postgresConnected, CaptureID: wrongID}
			if !postgresConnected {
				result.PendingInstall = &api.PostgresChangesPendingInstall{CaptureID: wrongID, DeploymentID: deploymentID}
			}
			_ = json.NewEncoder(w).Encode(result)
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
		"gregale.yaml": "hosting:\n  health: /\n  start: uvicorn main:app --host 0.0.0.0 --port $PORT\n" + resumeManifest + `queue_bindings:
  - name: order-changes
    queue_name: order-changes
postgres_changes:
  connection_url_env: GREGALE_TEST_FIRST_DEPLOY_OWNER_URL
  queue_name: order-changes
  feeds: [{name: orders, table: orders, columns: [id]}]
`,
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
		if output := osStdout.(*bytes.Buffer); code == 0 || output.Len() != 0 {
			if err := json.Unmarshal(output.Bytes(), &out); err != nil {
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
	wantResume := "gregale --non-interactive --json start --resume " + reviewed.ID + " --yes --check-path " + recoveryArgument(path)
	code, recheck := invoke("--resume", reviewed.ID, "--check-path", path)
	if code != 0 || recheck.Status != "review_required" || recheck.NextCommand != wantResume || accepted || checks != 0 {
		t.Fatalf("review with a selected path: (%d) %+v %s", code, recheck, osStderr)
	}
	stderrFile, err := os.CreateTemp(t.TempDir(), "first-deploy-stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stderrFile.Close() }()
	code = func() int {
		previousStderr := os.Stderr
		os.Stderr = stderrFile
		defer func() { os.Stderr = previousStderr }()
		code, _ := invoke("--resume", reviewed.ID, "--yes", "--check-path", path)
		return code
	}()
	if code != 1 || !accepted || checks != 0 {
		t.Fatalf("settings failure after acceptance: (%d) %s", code, osStderr)
	}
	var interrupted struct {
		Recovery deployRecovery `json:"recovery"`
	}
	if _, err := stderrFile.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(stderrFile).Decode(&interrupted); err != nil {
		t.Fatalf("first deploy recovery: %v", err)
	}
	if interrupted.Recovery.NextCommand != wantResume || interrupted.Recovery.ResumeCommand != wantResume ||
		interrupted.Recovery.DeploymentID != deploymentID {
		t.Fatalf("incorrect first deploy recovery: %+v", interrupted.Recovery)
	}
	client, err := authedClient()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := deploySessionDir(client)
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("saved deploy files = %v (%v)", files, err)
	}
	session, err := loadSavedDeploySession(client, files[0])
	if err != nil {
		t.Fatal(err)
	}
	if session.record.Outcome != deploySubmissionAccepted || session.record.DeploymentID != deploymentID ||
		len(session.record.Settings) != 2 || session.record.Settings[0].Done || session.record.Settings[1].Done {
		t.Fatalf("accepted deployment did not retain both pending settings: %+v", session.record.Settings)
	}
	// Simulate an interruption before the local deploy journal retained the remote receipt.
	session.record.Outcome, session.record.DeploymentID = deploySubmissionUnknown, ""
	if err := session.save(); err != nil {
		t.Fatal(err)
	}
	blockSettings = false
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAAS_TOKEN", "fp_live_other_account")
	if code, _ := invoke("--resume", reviewed.ID, "--check-path", path); code == 0 || attempts != 0 || f.patches != 0 {
		t.Fatal("a different account recovered the accepted release")
	}
	t.Setenv("FAAS_TOKEN", "fp_live_fixture_rotated")
	code, pending := invoke("--resume", reviewed.ID, "--check-path", path)
	if code != 0 || pending.Status != "pending" || pending.DeploymentID != deploymentID || checks != 0 || f.patchAttempts != 0 {
		t.Fatalf("pending release: (%d) %+v %s", code, pending, osStderr)
	}
	f.dep.Status = "failed"
	code, deploymentFailed := invoke("--resume", reviewed.ID, "--check-path", path)
	if code != 1 || deploymentFailed.Status != "deployment_failed" || deploymentFailed.DeploymentID != deploymentID || checks != 0 || f.patchAttempts != 0 {
		t.Fatalf("failed release: (%d) %+v %s", code, deploymentFailed, osStderr)
	}
	f.dep.Status, f.dep.TrafficPercent = "live", 100
	cronPending := api.NewDeploymentConfigurationStatus("prepared", "awaiting_activation")
	f.dep.Configuration = &cronPending
	code, deferred := invoke("--resume", reviewed.ID, "--check-path", path)
	if code != 0 || deferred.Status != "configuration_pending" || deferred.ConfigurationPending != "crons" ||
		deferred.CronActivation == nil || *deferred.CronActivation != cronPending.Crons ||
		deferred.DeploymentID != deploymentID || !strings.Contains(deferred.NextCommand, path) ||
		checks != 0 || f.patches != 0 {
		t.Fatalf("cron activation after recovering acceptance: (%d) %+v", code, deferred)
	}
	for _, tc := range []struct {
		status, reason string
	}{
		{"conflict", "cron_changed"},
		{"discarded", "intent_superseded"},
	} {
		configuration := api.NewDeploymentConfigurationStatus(tc.status, tc.reason)
		f.dep.Configuration = &configuration
		code, failed := invoke("--resume", reviewed.ID, "--check-path", path)
		if code != 1 || failed.Status != "configuration_failed" || failed.CronActivation == nil ||
			*failed.CronActivation != configuration.Crons || failed.Verified || checks != 0 || postgresWrites != 0 ||
			!strings.Contains(failed.NextCommand, "release get "+deploymentID) {
			t.Fatalf("cron activation failure: (%d) %+v", code, failed)
		}
	}
	cronActivated := api.NewDeploymentConfigurationStatus("activated", "")
	f.dep.Configuration = &cronActivated
	code, configuration := invoke("--resume", reviewed.ID, "--check-path", path)
	if code != 0 || configuration.Status != "configuration_pending" || configuration.ConfigurationPending != "postgres_changes" ||
		configuration.Verified || configuration.DeploymentID != deploymentID || checks != 0 || postgresWrites != 1 ||
		!strings.Contains(configuration.NextCommand, reviewed.ID) || !strings.Contains(configuration.NextCommand, path) {
		t.Fatalf("Postgres Changes recovery: (%d) %+v (%d writes) %s", code, configuration, postgresWrites, osStderr)
	}
	postgresConnected = true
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
	if attempts != 2 || checks != 2 || postgresWrites != 2 || f.starts > 1 || f.submissions != 1 {
		t.Fatalf("receipt lookups=%d checks=%d Postgres writes=%d starts=%d submissions=%d", attempts, checks, postgresWrites, f.starts, f.submissions)
	}
	if f.patches != 2 || f.app.Manifest.RequestTimeoutS != 30 || f.app.ScalingPolicy == nil || f.app.ScalingPolicy.MaxInstances != 3 {
		t.Fatalf("accepted release skipped its saved manifest settings: %+v", f.app)
	}
}

func TestHostedFirstDeploySettingsResumeUsesExactAcceptedReceipt(t *testing.T) {
	f := newDeployResumeFixture()
	f.app.ID = "11111111-1111-4111-8111-111111111111"
	f.dep.ID, f.dep.AppID = "22222222-2222-4222-8222-222222222222", f.app.ID
	attempt := api.HostedFirstDeployAttemptID("fixture")
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/apps/demo/deployment-submissions/"+attempt {
			_ = json.NewEncoder(w).Encode(api.DeploymentSubmissionReceipt{
				AttemptID: attempt, AppID: f.app.ID, DeploymentID: f.dep.ID, AcceptedAt: time.Now(),
			})
			return
		}
		f.serve(w, r)
	})
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "gregale.yaml"), []byte(resumeManifest), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := authedClient()
	if err != nil {
		t.Fatal(err)
	}
	session, lock, err := newSavedDeploySession(t.Context(), client, f.app.Slug, f.app.ID, source, "fixture", nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	session.record.AttemptID = attempt
	if err := session.save(); err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	resume := func(id string) int {
		osStdout.(*bytes.Buffer).Reset()
		return cmdDeployResume(t.Context(), []string{id, "--app", f.app.Slug, "--first-deploy-attempt", attempt})
	}
	if code := resume("33333333-3333-4333-8333-333333333333"); code == 0 || f.patches != 0 {
		t.Fatalf("settings recovery used a different deployment: exit=%d patches=%d", code, f.patches)
	}
	if code := resume(f.dep.ID); code != 0 {
		t.Fatalf("settings recovery failed: exit=%d %v", code, osStderr)
	}
	var receipt api.DeploymentSubmissionReceipt
	if err := json.Unmarshal(osStdout.(*bytes.Buffer).Bytes(), &receipt); err != nil ||
		receipt.AttemptID != attempt || receipt.DeploymentID != f.dep.ID || receipt.AppID != f.app.ID {
		t.Fatalf("settings receipt = %+v, %v", receipt, err)
	}
	if code := resume(f.dep.ID); code != 0 || f.patches != 2 || f.submissions != 0 ||
		f.app.Manifest.RequestTimeoutS != 30 || f.app.ScalingPolicy == nil || f.app.ScalingPolicy.MaxInstances != 3 {
		t.Fatalf("settings were not recovered exactly once: exit=%d patches=%d submissions=%d", code, f.patches, f.submissions)
	}
}
