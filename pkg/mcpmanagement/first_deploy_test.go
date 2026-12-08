package mcpmanagement

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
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
	var nativeAttempt string
	var acceptedAt time.Time
	var submissions int
	var settingsRestores atomic.Int32
	var badSettingsReceipt atomic.Bool
	var publishReceipt bool
	var pendingCapture api.PostgresChangesPendingInstall

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasPrefix(req.URL.Path, "/v1/apps/alpha/deployment-submissions/"):
			backend.mu.Lock()
			defer backend.mu.Unlock()
			if !publishReceipt || req.URL.Path != "/v1/apps/alpha/deployment-submissions/"+nativeAttempt {
				http.NotFound(w, req)
				return
			}
			_ = json.NewEncoder(w).Encode(api.DeploymentSubmissionReceipt{
				AttemptID: nativeAttempt, AppID: response.app.ID, DeploymentID: response.deployment.ID, AcceptedAt: acceptedAt,
			})
		case req.URL.Path == "/v1/apps/alpha/postgres-changes":
			backend.mu.Lock()
			defer backend.mu.Unlock()
			_ = json.NewEncoder(w).Encode(api.PostgresChangesResponse{PendingInstall: &pendingCapture})
		case req.URL.Path == "/v1/deployments/"+response.deployment.ID+"/url":
			_ = json.NewEncoder(w).Encode(api.DeploymentPreviewURL{DeploymentID: response.deployment.ID, AppID: response.app.ID, Alive: true, URL: "https://private-release.test"})
		case req.URL.Path == "/v1/deployments/"+response.deployment.ID || req.URL.Path == "/v1/deployments/response-check/capabilities":
			response.serveHTTP(w, req)
		case req.URL.Path == "/v1/apps/alpha/deployments/"+response.deployment.ID+"/response-check":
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
	cli := func(ctx context.Context, args []string, _ []byte) (LocalCLIResult, error) {
		if slices.Contains(args, "--plan") {
			return LocalCLIResult{Stdout: []byte(`{"slug":"alpha","health_path":"/"}`)}, nil
		}
		checkpoint, _ := ctx.Value(hostedCLIStateKey{}).(string)
		if checkpoint == "" {
			t.Fatal("first deploy did not use a durable CLI checkpoint")
		}
		settings := filepath.Join(checkpoint, "settings-fixture")
		if args[0] == "release" {
			backend.mu.Lock()
			defer backend.mu.Unlock()
			want := []string{"release", "resume", response.deployment.ID, "--app", "alpha", "--first-deploy-attempt", nativeAttempt}
			if !slices.Equal(args, want) {
				t.Fatalf("settings recovery lost deployment identity: got %v, want %v", args, want)
			}
			if got, err := os.ReadFile(settings); err != nil || string(got) != nativeAttempt {
				t.Fatalf("the checkpoint was lost with the staged upload: %q (%v)", got, err)
			}
			settingsRestores.Add(1)
			deploymentID := response.deployment.ID
			if badSettingsReceipt.Load() {
				deploymentID = applicationResponseProjectID
			}
			data, _ := json.Marshal(api.DeploymentSubmissionReceipt{
				AttemptID: nativeAttempt, AppID: response.app.ID, DeploymentID: deploymentID, AcceptedAt: acceptedAt,
			})
			return LocalCLIResult{Stdout: data}, nil
		}
		credential := args[slices.Index(args, "--idempotency-key")+1]
		if target := slices.Index(args, "--first-deploy-target"); target < 0 || args[target+1] != response.app.ID {
			t.Errorf("reviewed app not passed to CLI: %v", args)
		}
		backend.mu.Lock()
		defer backend.mu.Unlock()
		submissions++
		nativeAttempt = api.HostedFirstDeployAttemptID(credential)
		acceptedAt = time.Now().UTC()
		backend.keys[credential] = response.deployment.ID
		if err := os.WriteFile(settings, []byte(nativeAttempt), 0600); err != nil {
			t.Fatal(err)
		}
		return LocalCLIResult{Stderr: []byte(`{"code":"invalid_request","title":"Saved deploy settings remain pending"}`), ExitCode: 1}, nil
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
	review := callTool(t, t.Context(), first, continueFirstDeployTool, observe, false)
	var recovery Recovery
	if string(review["status"]) != `"review_required"` || json.Unmarshal(review["recovery"], &recovery) != nil ||
		recovery.Tool != continueFirstDeployTool || !recovery.ReuseInputs || recovery.Arguments["plan_id"] != id || recovery.Arguments["apply"] != true {
		t.Fatalf("review must keep the selected path when applying: %v", review)
	}
	apply := maps.Clone(observe)
	maps.Copy(apply, recovery.Arguments)
	callTool(t, t.Context(), first, continueFirstDeployTool, apply, true)
	closeFirst()

	// Expire both the review and its staged source while the native receipt
	// remains retained. The settings checkpoint lives longer than its staged source.
	const plansKey = "plans/account-one/grant-one"
	var records map[string]storedPlan
	if err := journal.read(plansKey, &records); err != nil {
		t.Fatal(err)
	}
	record := records[id]
	if record.FirstDeployRecoveryUntil.IsZero() || !record.FirstDeploySettingsPending || len(record.LocalReceipt) != 0 {
		t.Fatalf("the native attempt was not retained before submission: %+v", record)
	}
	record.Plan.ExpiresAt = time.Now().Add(-time.Minute)
	record.FirstDeployRecoveryUntil = record.Plan.ExpiresAt.Add(firstDeployReceiptTTL)
	records[id] = record
	if err := journal.update(plansKey, records); err != nil {
		t.Fatal(err)
	}
	uploads, err := journal.uploadApprovalRecords()
	if err != nil {
		t.Fatal(err)
	}
	for key, data := range uploads {
		var upload storedUploadApproval
		if err := json.Unmarshal(data, &upload); err != nil {
			t.Fatal(err)
		}
		if upload.Plan.ID == id {
			upload.Plan.ExpiresAt = record.Plan.ExpiresAt
			if err := journal.update(key, upload); err != nil {
				t.Fatal(err)
			}
		}
	}

	second, closeSecond := connect()
	callTool(t, t.Context(), second, continueFirstDeployTool, apply, true)
	backend.mu.Lock()
	publishReceipt = true
	backend.mu.Unlock()
	response.deployment.StageState = json.RawMessage(`{"history":[{"name":"readiness","status":"running"}]}`)
	if pending := callTool(t, t.Context(), second, continueFirstDeployTool, observe, false); string(pending["status"]) != `"pending"` {
		t.Fatalf("pending = %s", pending["status"])
	}
	closeSecond()
	response.deployment.StageState = json.RawMessage(`{"history":[{"name":"readiness","status":"completed"}]}`)

	// The completed acceptance receipt survives without source or reapply.
	third, closeThird := connect()
	defer closeThird()
	manifestPending := callTool(t, t.Context(), third, continueFirstDeployTool, observe, false)
	if string(manifestPending["status"]) != `"configuration_pending"` || string(manifestPending["configuration_pending"]) != `"manifest_settings"` ||
		json.Unmarshal(manifestPending["recovery"], &recovery) != nil || !recovery.ReuseInputs || recovery.Arguments["apply"] != true ||
		settingsRestores.Load() != 0 || response.checks != 0 {
		t.Fatalf("read-only recovery must expose pending settings without verifying or applying: %v", manifestPending)
	}
	applySettings := maps.Clone(observe)
	maps.Copy(applySettings, recovery.Arguments)
	badSettingsReceipt.Store(true)
	callTool(t, t.Context(), third, continueFirstDeployTool, applySettings, true)
	badSettingsReceipt.Store(false)
	if response.checks != 0 || settingsRestores.Load() != 1 {
		t.Fatal("the incorrect settings acknowledgement was accepted")
	}

	for _, tc := range []struct {
		activation, reason, status, recoveryTool string
	}{
		{"prepared", "awaiting_activation", "configuration_pending", continueFirstDeployTool},
		{"conflict", "cron_changed", "configuration_failed", "gregale_get_deployment"},
		{"discarded", "intent_superseded", "configuration_failed", "gregale_get_deployment"},
	} {
		configuration := api.NewDeploymentConfigurationStatus(tc.activation, tc.reason)
		response.deployment.Configuration = &configuration
		result := callTool(t, t.Context(), third, continueFirstDeployTool, applySettings, false)
		var cron api.DeploymentCronActivationStatus
		if string(result["status"]) != `"`+tc.status+`"` || string(result["verified"]) != "false" ||
			json.Unmarshal(result["cron_activation"], &cron) != nil || cron != configuration.Crons ||
			json.Unmarshal(result["recovery"], &recovery) != nil || recovery.Tool != tc.recoveryTool ||
			settingsRestores.Load() != 1 || response.checks != 0 {
			t.Fatalf("cron activation %s did not gate verification: %v", tc.activation, result)
		}
		if tc.activation == "prepared" && (string(result["configuration_pending"]) != `"crons"` ||
			!recovery.ReuseInputs || recovery.Arguments["apply"] != false) {
			t.Fatalf("cron activation poll did not preserve the selected path: %v", result)
		}
	}
	configuration := api.NewDeploymentConfigurationStatus("activated", "")
	response.deployment.Configuration = &configuration
	configuration.PostgresChanges = api.DeploymentPostgresChangesPending
	configured := callTool(t, t.Context(), third, continueFirstDeployTool, applySettings, false)
	if string(configured["configuration_pending"]) != `"postgres_changes"` || settingsRestores.Load() != 2 || response.checks != 0 {
		t.Fatalf("manifest recovery did not advance to the Postgres gate: %v", configured)
	}
	const capture = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	for _, tc := range []struct {
		phase, deployment, command string
	}{
		{api.DeploymentPostgresChangesPending, response.deployment.ID, ""},
		{api.DeploymentPostgresChangesPendingInstall, applicationResponseProjectID, ""},
		{api.DeploymentPostgresChangesPendingInstall, response.deployment.ID,
			"gregale postgres-changes install --app 'alpha' --deployment-id '" + response.deployment.ID + "' --capture-id '" + capture + "'"},
	} {
		configuration.PostgresChanges = tc.phase
		backend.mu.Lock()
		pendingCapture = api.PostgresChangesPendingInstall{DeploymentID: tc.deployment, CaptureID: capture}
		backend.mu.Unlock()
		pending := callTool(t, t.Context(), third, continueFirstDeployTool, observe, false)
		if string(pending["status"]) != `"configuration_pending"` || string(pending["configuration_pending"]) != `"postgres_changes"` ||
			string(pending["verified"]) != "false" || response.checks != 0 {
			t.Fatalf("configuration %s: %v", tc.phase, pending)
		}
		var command string
		if install := pending["install_command"]; len(install) != 0 {
			if err := json.Unmarshal(install, &command); err != nil {
				t.Fatal(err)
			}
		}
		if command != tc.command {
			t.Fatalf("installation guidance for %s on %s = %q, want %q", tc.phase, tc.deployment, command, tc.command)
		}
	}
	configuration.PostgresChanges = ""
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
	if submissions != 1 || len(backend.keys) != 1 || response.checks != 2 || settingsRestores.Load() != 2 {
		t.Fatalf("CLI submissions=%d native submissions=%d checks=%d", submissions, len(backend.keys), response.checks)
	}
}

func TestAcceptedFirstDeployReceiptSurvivesReviewExpiry(t *testing.T) {
	journal, _, _ := testStateStore(t)
	id := strings.Repeat("a", 64)
	options := Options{APIBase: "https://gregale.test", planStore: journal, planNamespace: "receipt-retention"}
	plan := &releasePlan{ID: id, Action: "local_deploy", APIBase: options.APIBase, App: "alpha", Scope: api.DefaultEnvScope,
		HostedFirstDeploy: true, ExpiresAt: time.Now().Add(-time.Minute)}
	m := &management{opts: options, plans: map[string]*releasePlan{id: plan}}
	if _, err := m.saveLocalDeployReceipt(plan, map[string]string{"plan_id": id}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if time.Until(plan.ExpiresAt) < (api.DeploymentQueuedBuildTimeoutSeconds+api.DeploymentStallTimeoutSeconds)*time.Second {
		t.Fatalf("receipt may expire while the deployment is pending: %s", plan.ExpiresAt)
	}
	restarted := &management{
		opts: options, plans: make(map[string]*releasePlan), toolNames: map[string]bool{continueFirstDeployTool: true},
	}
	if err := restarted.restorePlans(); err != nil {
		t.Fatal(err)
	}
	if _, _, receipt, err := restarted.firstDeployPlan(t.Context(), firstDeployArgs{PlanID: id}); err != nil || receipt == nil {
		t.Fatalf("accepted receipt not recovered: %v, %v", receipt, err)
	}
	restarted.plans[id].localInFlight = true
	args := firstDeployArgs{PlanID: id, Apply: true, Path: "/items/5?q=gregale"}
	applying, _, _, err := restarted.firstDeployPlan(t.Context(), args)
	if err != nil || applying.Status != "applying" || applying.Recovery == nil {
		t.Fatalf("in-flight plan did not offer recovery: %+v (%v)", applying, err)
	}
	recovery := applying.Recovery
	if recovery.Action != "retry_read" || recovery.Tool != continueFirstDeployTool ||
		!recovery.ReuseInputs || recovery.Arguments["plan_id"] != id || recovery.Arguments["apply"] != false {
		t.Fatalf("in-flight recovery must retain the path and only observe: %+v", recovery)
	}
}
