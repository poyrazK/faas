package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/featurehints"
)

func TestProjectDeploySessionRetainsConfigurationOnlyWithoutRawHint(t *testing.T) {
	t.Chdir(t.TempDir())
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("local session recovery made unexpected request: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	})
	c, err := authedClient()
	if err != nil {
		t.Fatal(err)
	}
	apply := api.ApplyResponse{
		ProjectID: "project", Apps: []api.ApplyResponseApp{{Slug: "web", ID: "web-id"}}, Unchanged: []string{"web"},
		PlanResponse: api.PlanResponse{FeatureHints: []api.FeatureHint{{
			ID: featurehints.IDProjectConfigurationOnly, Workloads: []string{"web"}, Applied: "fixture-raw-hint-must-not-be-written",
		}}},
	}
	saved, lock, err := newSavedProjectDeploy(c, "demo", "", api.ApplyResponse{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := saved.rememberProjectApply(apply); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(saved.path)
	if err != nil || bytes.Contains(data, []byte("fixture-raw-hint")) {
		t.Fatalf("raw hint reached session journal, err=%v", err)
	}
	var record deploySessionRecord
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	loaded := &savedDeploySession{record: record}
	receipt := loaded.projectApplyReceipt()
	if len(receipt.Unchanged) != 1 || receipt.Unchanged[0] != "web" ||
		len(receipt.FeatureHints) != 1 || receipt.FeatureHints[0].Applied != "web: configuration reconciled without a new deployment." {
		t.Fatalf("lost config-only result: %+v", receipt)
	}
	var out bytes.Buffer
	if code := renderProjectApplyResult(&out, api.PlanResponse{}, receipt); code != 0 || strings.Contains(out.String(), "web: unchanged") {
		t.Fatalf("resume should show configuration without a missing build, exit=%d: %s", code, out.String())
	}
}

func TestProjectDeploySessionResumeReadsOnlyAndRetainsPartialFailure(t *testing.T) {
	t.Chdir(t.TempDir())
	var reads int
	activated := api.NewDeploymentConfigurationStatus("activated", "")
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.Method != http.MethodGet || r.URL.Path != "/v1/deployments/accepted" {
			t.Errorf("resume made unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "accepted", AppID: "app", Status: statusLive, Configuration: &activated})
	})
	c, err := authedClient()
	if err != nil {
		t.Fatal(err)
	}
	pending := api.NewDeploymentConfigurationStatus("prepared", "awaiting_activation")
	apply := api.ApplyResponse{ProjectID: "project", Builds: []api.AppliedBuild{
		{Slug: "healthy", AppID: "app", DeploymentID: "accepted", Configuration: &pending},
		{Slug: "failed", AppID: "other", Error: "secret-sentinel-build-output"},
	}}
	s, lock, err := newSavedProjectDeploy(c, "demo", "production", apply)
	if err != nil {
		t.Fatal(err)
	}
	_ = lock.Close()
	data, err := os.ReadFile(s.path)
	if err != nil || bytes.Contains(data, []byte("secret-sentinel")) || bytes.Contains(data, []byte("fp_live_fixture")) {
		t.Fatalf("unsafe journal=%s err=%v", data, err)
	}
	info, err := os.Stat(s.path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("session permissions=%v err=%v", info, err)
	}
	// Load a fresh session through the command; no source or original apply is used.
	for i := 0; i < 2; i++ {
		osStdout.(*bytes.Buffer).Reset()
		if code := cmdDeployResume(t.Context(), []string{s.record.ID, "--timeout", "1"}); code != 1 {
			t.Fatalf("partial resume exit=%d", code)
		}
		var receipt projectDeployReceipt
		if err := json.Unmarshal(osStdout.(*bytes.Buffer).Bytes(), &receipt); err != nil {
			t.Fatal(err)
		}
		if receipt.SessionID != s.record.ID || !receipt.RecoverySaved || receipt.Builds[0].Configuration.Crons.Status != "activated" || receipt.Builds[1].Error == "" {
			t.Fatalf("receipt=%+v", receipt)
		}
	}
	if reads != 2 {
		t.Fatalf("unexpected reads=%d", reads)
	}
}

func TestProjectDeploySessionLockAndConnectionIsolation(t *testing.T) {
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s", r.URL.Path)
		http.NotFound(w, r)
	})
	c, err := authedClient()
	if err != nil {
		t.Fatal(err)
	}
	s, lock, err := newSavedProjectDeploy(c, "demo", "", api.ApplyResponse{})
	if err != nil {
		t.Fatal(err)
	}
	if code := cmdDeployResume(t.Context(), []string{s.record.ID}); code == 0 {
		t.Fatal("resume ignored session lock")
	}
	_ = lock.Close()
	other := NewClient(c.BaseURL(), "different-credential")
	if _, err := loadSavedDeploySession(other, s.path); err == nil {
		t.Fatal("accepted a different connection")
	}
	if _, err := selectDeploySession(c, nil, "demo"); err == nil {
		t.Fatal("--app selected a project session")
	}
	s.record.Project.Workloads = []savedProjectWorkload{{Slug: "demo", DeploymentID: "../../unsafe"}}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSavedDeploySession(c, s.path); err == nil {
		t.Fatal("accepted unsafe deployment identity")
	}
}

func TestProjectDeploySessionSavedBeforeWaitAndNoWaitRecovery(t *testing.T) {
	t.Chdir(t.TempDir())
	var sessionID string
	var reads, submits int
	pending := api.NewDeploymentConfigurationStatus("prepared", "awaiting_activation")
	activated := api.NewDeploymentConfigurationStatus("activated", "")
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/projects/scan":
			_ = json.NewEncoder(w).Encode(api.PlanResponse{CanApply: true, PlanToken: "plan", Workloads: []api.PlanWorkload{{Name: "demo"}}})
		case "/v1/projects":
			submits++
			_ = json.NewEncoder(w).Encode(api.ApplyResponse{ProjectID: "project", Builds: []api.AppliedBuild{{Slug: "demo", AppID: "app", DeploymentID: "dep", Configuration: &pending}}})
		case "/v1/deployments/dep":
			reads++
			c, _ := authedClient()
			dir, _ := deploySessionDir(c)
			entries, _ := os.ReadDir(dir)
			for _, entry := range entries {
				if strings.HasSuffix(entry.Name(), ".json") {
					sessionID = strings.TrimSuffix(entry.Name(), ".json")
				}
			}
			if sessionID == "" {
				t.Error("wait started before receipt was saved")
			}
			_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "dep", AppID: "app", Status: statusLive, Configuration: &activated})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	archive := writeDeploySourceArchive(t, map[string]string{"package.json": "{}"})
	if code := cmdDeployTarball([]string{"--name", "demo", "--project", "--tarball", archive, "--yes", "--no-wait", "--json"}); code != 0 {
		t.Fatalf("deploy exit=%d", code)
	}
	var receipt projectDeployReceipt
	if err := json.Unmarshal(osStdout.(*bytes.Buffer).Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if reads != 0 || !receipt.RecoverySaved || receipt.SessionID == "" || receipt.ResumeCommand == "" {
		t.Fatalf("receipt=%+v reads=%d", receipt, reads)
	}
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	osStdout.(*bytes.Buffer).Reset()
	if code := cmdDeployResume(t.Context(), []string{receipt.SessionID, "--timeout", "1"}); code != 0 {
		t.Fatalf("resume exit=%d", code)
	}
	if submits != 1 || reads != 1 || sessionID != receipt.SessionID {
		t.Fatalf("submits=%d reads=%d session=%s", submits, reads, sessionID)
	}
}

func TestProjectDeployReceiptSaveFailurePreservesAcceptedIDs(t *testing.T) {
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) { t.Error("save failure made a request") })
	code := renderProjectDeployReceipt(api.PlanResponse{}, api.ApplyResponse{Builds: []api.AppliedBuild{{Slug: "demo", DeploymentID: "accepted"}}}, nil, false, os.ErrPermission)
	var receipt projectDeployReceipt
	if err := json.Unmarshal(osStdout.(*bytes.Buffer).Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if code == 0 || receipt.RecoverySaved || receipt.Builds[0].DeploymentID != "accepted" {
		t.Fatalf("exit=%d receipt=%+v", code, receipt)
	}
}

func TestProjectDeployResumeTimeoutKeepsAcceptedSession(t *testing.T) {
	t.Chdir(t.TempDir())
	appID, deploymentID, instanceID := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	var submissions atomic.Int32
	var live atomic.Bool
	pending := api.NewDeploymentConfigurationStatus("prepared", "awaiting_activation")
	activated := api.NewDeploymentConfigurationStatus("activated", "")
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/projects/scan":
			_ = json.NewEncoder(w).Encode(api.PlanResponse{CanApply: true, PlanToken: "plan", Workloads: []api.PlanWorkload{{Name: "demo"}}})
		case "POST /v1/projects":
			submissions.Add(1)
			_ = json.NewEncoder(w).Encode(api.ApplyResponse{ProjectID: "project", Builds: []api.AppliedBuild{
				{Slug: "demo", AppID: appID, DeploymentID: deploymentID, Configuration: &pending},
			}})
		case "GET /v1/deployments/" + deploymentID:
			config := &pending
			if live.Load() {
				config = &activated
			}
			_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: deploymentID, AppID: appID, Scope: "default", Status: statusLive, Configuration: config})
		case "GET /v1/apps/demo":
			_ = json.NewEncoder(w).Encode(api.AppResponse{ID: appID, Slug: "demo", Visibility: "internal"})
		case "GET /v1/deployments/response-check/capabilities":
			_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckCapabilities{ProtocolVersion: api.DeploymentResponseCheckProtocolVersion, Available: true})
		case "POST /v1/apps/demo/deployments/" + deploymentID + "/response-check":
			_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: appID, DeploymentID: deploymentID, InstanceID: instanceID, Scope: "default", HTTPStatus: 200, Body: "ready"})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	t.Setenv("FAAS_JSON", "0")
	stdout, stderr := osStdout.(*bytes.Buffer), osStderr.(*bytes.Buffer)
	archive := writeDeploySourceArchive(t, map[string]string{
		"compose.yaml": "services:\n  demo:\n    build: .\n    ports: ['127.0.0.1:3000:3000']\n",
		"Dockerfile":   "FROM alpine\n",
	})
	if code := run([]string{"--non-interactive", "--json", "deploy", "--project", "--name", "demo", "--tarball", archive, "--yes", "--timeout", "1"}); code != 3 {
		t.Fatalf("deploy exit=%d, want timeout exit 3, stderr=%s", code, stderr)
	}
	var receipt projectDeployReceipt
	if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil || !receipt.TimedOut || !receipt.RecoverySaved || len(receipt.Builds) != 1 || receipt.Builds[0].DeploymentID != deploymentID {
		t.Fatalf("timeout stdout=%s err=%v", stdout, err)
	}
	if want := "gregale --non-interactive --json release resume " + receipt.SessionID + " --timeout 1"; receipt.ResumeCommand != want {
		t.Fatalf("resume_command=%q, want %q", receipt.ResumeCommand, want)
	}
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	live.Store(true)
	stdout.Reset()
	stderr.Reset()
	runEmittedDeployCommand(t, receipt.ResumeCommand, 0)
	var resumed projectDeployReceipt
	if err := json.Unmarshal(stdout.Bytes(), &resumed); err != nil || resumed.TimedOut || resumed.SessionID != receipt.SessionID || len(resumed.Builds) != 1 || resumed.Builds[0].DeploymentID != deploymentID {
		t.Fatalf("resume stdout=%s err=%v", stdout, err)
	}
	if config := resumed.Builds[0].Configuration; config == nil || config.Crons.Status != "activated" {
		t.Fatalf("configuration remained pending: %+v", config)
	}
	verifyResumedDeployment(t, "demo", resumed.Builds[0].DeploymentID)
	if submissions.Load() != 1 {
		t.Fatalf("submitted %d builds, want 1", submissions.Load())
	}
}

func TestProjectDeploySessionSavedBeforeInitialWait(t *testing.T) {
	t.Chdir(t.TempDir())
	var saved bool
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/projects/scan":
			_ = json.NewEncoder(w).Encode(api.PlanResponse{CanApply: true, PlanToken: "plan", Workloads: []api.PlanWorkload{{Name: "demo"}}})
		case "/v1/projects":
			_ = json.NewEncoder(w).Encode(api.ApplyResponse{Builds: []api.AppliedBuild{{Slug: "demo", AppID: "app", DeploymentID: "dep"}}})
		case "/v1/deployments/dep":
			c, _ := authedClient()
			dir, _ := deploySessionDir(c)
			entries, _ := os.ReadDir(dir)
			for _, entry := range entries {
				if strings.HasSuffix(entry.Name(), ".json") {
					saved = true
				}
			}
			_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "dep", AppID: "app", Status: statusLive})
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	archive := writeDeploySourceArchive(t, map[string]string{"package.json": "{}"})
	if code := cmdDeployTarball([]string{"--name", "demo", "--project", "--tarball", archive, "--yes", "--json"}); code != 0 || !saved {
		t.Fatalf("exit=%d journal-before-wait=%v", code, saved)
	}
}

func TestProjectDeploySessionUsesProjectSlugContract(t *testing.T) {
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) { t.Error("session load made a request") })
	c, err := authedClient()
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"x", strings.Repeat("p", 63), "tag-project"} {
		s, lock, err := newSavedProjectDeploy(c, slug, "", api.ApplyResponse{})
		if err != nil {
			t.Fatalf("save %s: %v", slug, err)
		}
		_ = lock.Close()
		if _, err := loadSavedDeploySession(c, s.path); err != nil {
			t.Fatalf("load %s: %v", slug, err)
		}
	}
}

func TestProjectDeployLostApplyReplyRecoveredByReceipt(t *testing.T) {
	t.Chdir(t.TempDir())
	var attempt string
	var applies, receiptReads int
	activated := api.NewDeploymentConfigurationStatus("activated", "")
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/projects/scan":
			_ = json.NewEncoder(w).Encode(api.PlanResponse{CanApply: true, PlanToken: "plan", Workloads: []api.PlanWorkload{{Name: "demo"}}})
		case r.URL.Path == "/v1/projects":
			applies++
			attempt = r.Header.Get(api.DeploymentAttemptHeader)
			c, _ := authedClient()
			dir, _ := deploySessionDir(c)
			entries, _ := os.ReadDir(dir)
			if len(entries) == 0 {
				t.Error("submission began before attempt was saved")
			}
			// Simulate accepted server work with an unusable response body.
			_, _ = w.Write([]byte("lost reply"))
		case strings.HasPrefix(r.URL.Path, "/v1/project-submissions/"):
			receiptReads++
			if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, attempt) {
				t.Error("wrong receipt request")
			}
			_ = json.NewEncoder(w).Encode(api.ProjectSubmissionReceipt{AttemptID: attempt, ProjectSlug: "demo", Status: "complete", Apply: api.ApplyResponse{ProjectID: "project", SubmissionAttemptID: attempt, Builds: []api.AppliedBuild{{Slug: "demo", AppID: "app", DeploymentID: "dep"}}}})
		case r.URL.Path == "/v1/deployments/dep":
			_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "dep", AppID: "app", Status: statusLive, Configuration: &activated})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	archive := writeDeploySourceArchive(t, map[string]string{"package.json": "{}"})
	if code := cmdDeployTarball([]string{"--name", "demo", "--project", "--tarball", archive, "--yes", "--json"}); code == 0 {
		t.Fatal("lost reply claimed success")
	}
	var initial projectDeployReceipt
	if err := json.Unmarshal(osStdout.(*bytes.Buffer).Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if initial.SessionID == "" || !initial.RecoverySaved || !api.ValidDeploymentAttemptID(attempt) {
		t.Fatalf("initial=%+v attempt=%q", initial, attempt)
	}
	_ = os.Remove(archive)
	osStdout.(*bytes.Buffer).Reset()
	if code := cmdDeployResume(t.Context(), []string{initial.SessionID, "--timeout", "2"}); code != 0 {
		t.Fatalf("resume exit=%d", code)
	}
	var recovered projectDeployReceipt
	if err := json.Unmarshal(osStdout.(*bytes.Buffer).Bytes(), &recovered); err != nil {
		t.Fatal(err)
	}
	if applies != 1 || receiptReads != 1 || recovered.Builds[0].DeploymentID != "dep" {
		t.Fatalf("applies=%d receiptReads=%d recovered=%+v", applies, receiptReads, recovered)
	}
}

func TestProjectDeployResumeReportsPendingOwnerInstall(t *testing.T) {
	t.Setenv("GREGALE_TEST_OWNER_URL", "")
	var reconciliations int
	installed := false
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/deployments/accepted":
			_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "accepted", AppID: "app", Status: statusLive, TrafficPercent: 100})
		case r.Method == http.MethodPut && r.URL.Path == "/v1/apps/worker/postgres-changes" && r.URL.Query().Get("deployment_id") == "accepted":
			reconciliations++
			response := api.PostgresChangesResponse{Connected: installed}
			if installed {
				response.CaptureID = "activated"
			} else {
				response.PendingInstall = &api.PostgresChangesPendingInstall{DeploymentID: "accepted", CaptureID: "pending"}
			}
			_ = json.NewEncoder(w).Encode(response)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
	c, err := authedClient()
	if err != nil {
		t.Fatal(err)
	}
	apply := api.ApplyResponse{ProjectID: "project", Builds: []api.AppliedBuild{
		{Slug: "worker", AppID: "app", DeploymentID: "accepted", PostgresChanges: &api.ProjectPostgresChangesInstall{
			OwnerEnv: "GREGALE_TEST_OWNER_URL",
			Request: api.PutPostgresChangesRequest{QueueName: "orders",
				Feeds: []api.PostgresChangeFeed{{Name: "orders", Table: "public.orders", Columns: []string{"id"}}}},
		}},
	}}
	s, lock, err := newSavedProjectDeploy(c, "demo", "production", apply)
	if err != nil {
		t.Fatal(err)
	}
	_ = lock.Close()
	resume := func() projectDeployReceipt {
		t.Helper()
		osStdout.(*bytes.Buffer).Reset()
		if code := cmdDeployResume(t.Context(), []string{s.record.ID, "--timeout", "1"}); code != 0 {
			t.Fatalf("resume exit=%d, stderr=%s", code, osStderr)
		}
		var receipt projectDeployReceipt
		if err := json.Unmarshal(osStdout.(*bytes.Buffer).Bytes(), &receipt); err != nil {
			t.Fatal(err)
		}
		return receipt
	}
	pending := resume().PostgresChangesPending
	if len(pending) != 1 || pending[0].Slug != "worker" ||
		!strings.Contains(pending[0].InstallCommand, "postgres-changes install --app worker --connection-url-env GREGALE_TEST_OWNER_URL") {
		t.Fatalf("pending installation = %+v", pending)
	}
	installed = true
	if pending := resume().PostgresChangesPending; len(pending) != 0 {
		t.Fatalf("activated capture still pending: %+v", pending)
	}
	if pending := resume().PostgresChangesPending; len(pending) != 0 || reconciliations != 2 {
		t.Fatalf("resume did not checkpoint completed capture: pending=%+v calls=%d", pending, reconciliations)
	}
}
