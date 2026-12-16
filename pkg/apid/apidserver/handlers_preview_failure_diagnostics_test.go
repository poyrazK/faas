package apidserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/imaged"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/previewregression"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/verifycontract"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestPreviewFailedContractDiagnosisSurvivesNewHead(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store := state.NewMemStore()
	owner, err := store.CreateAccount(ctx, "native-preview-diagnostics@example.com", api.PlanPro)
	must(err)
	parent, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "check-api", Type: state.AppTypeApp, Status: state.AppActive})
	must(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "pr-42-check-api", Type: state.AppTypeApp, Status: state.AppActive,
		PreviewOfSlug: parent.Slug, PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true, RootDir: "services/api"})
	must(err)
	head, next := strings.Repeat("a", 40), strings.Repeat("b", 40)
	if fixtureCommit := os.Getenv("GREGALE_TEST_PREVIEW_FIX_COMMIT"); fixtureCommit != "" {
		if !api.ValidSourceConfigurationCommit(fixtureCommit) || fixtureCommit == next {
			t.Fatal("the fix handoff fixture requires a distinct Git commit")
		}
		head = fixtureCommit
	}
	if fixtureCommit := os.Getenv("GREGALE_TEST_PREVIEW_FIX_NEXT_COMMIT"); fixtureCommit != "" {
		if !api.ValidSourceConfigurationCommit(fixtureCommit) || fixtureCommit == head {
			t.Fatal("the replacement fixture requires a distinct Git commit")
		}
		next = fixtureCommit
	}
	changedHead := strings.Repeat("d", 40)
	if fixtureCommit := os.Getenv("GREGALE_TEST_PREVIEW_COMPARE_CHANGED_COMMIT"); fixtureCommit != "" {
		if !api.ValidSourceConfigurationCommit(fixtureCommit) || fixtureCommit == head || fixtureCommit == next {
			t.Fatal("the changed check requires a third distinct Git commit")
		}
		changedHead = fixtureCommit
	}
	agentRunner := os.Getenv("GREGALE_TEST_PREVIEW_AGENT_RUNNER")
	var agentSource string
	if agentRunner != "" {
		agentSource, head = seedPreviewRepair(t, app.RootDir)
	}
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/shop", PRNumber: 42,
		CommitSHA: head, RootAppID: app.ID, MemberAppIDs: []string{app.ID}}
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: owner.ID, InstallationID: set.InstallationID, AuditGithubLogin: "fixture"}))
	must(store.RecordGitHubBinding(ctx, parent.ID, set.InstallationID, set.RepoFullName, "main"))
	must(store.PutPRPreviewSet(ctx, set))

	putContract := func(path string) json.RawMessage {
		t.Helper()
		contract, err := verifycontract.ParseYAML([]byte("version: 1\npreview_response_check: ready\nchecks:\n  - name: ready\n    http: {path: " + path + "}\n"))
		must(err)
		canonical, digest, err := contract.Canonical()
		must(err)
		_, err = store.PutAppVerificationContract(ctx, state.VerificationContract{
			AppID: app.ID, AccountID: owner.ID, Contract: canonical, SHA256: digest, CheckCount: 1,
		}, nil)
		must(err)
		stages, err := json.Marshal(state.StageState{PreviewResponseContractSHA: digest})
		must(err)
		return stages
	}
	stages := putContract("/ready")
	var candidatePort int
	newCandidate := func(commit string) state.Deployment {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{ID: uuid.NewString(), AppID: app.ID, Kind: state.DeploymentKindPreview, PRNumber: 42,
			CommitSHA: commit, Scope: api.DefaultEnvScope, StageState: stages, SourceRoot: app.RootDir,
			SourceURL:           "https://codeload.github.com/octo/shop/tar.gz/" + commit,
			OverrideHealthcheck: json.RawMessage(`{"path":"/healthz"}`), OverridePort: candidatePort})
		must(err)
		must(store.UpdateDeploymentStatus(ctx, dep.ID, state.DeploySnapshotting, ""))
		return dep
	}

	first := newCandidate(head)
	candidateBuild, err := store.CreateBuild(ctx, first.ID, first.Kind, 1, "")
	must(err)
	must(store.UpdateBuildStatus(ctx, candidateBuild.ID, state.BuildRunning, "", true, false))
	must(store.UpdateBuildStatus(ctx, candidateBuild.ID, state.BuildSucceeded, "", false, true))
	const marker = "native-fastapi-ready-failed"
	var failedRequests, fixedRequests, changedRequests, regressionRequests atomic.Int32
	var regressionStatuses, agentOrigins sync.Map
	if agentRunner != "" {
		agentOrigins.Store(first.ID, startPreviewRepairRuntime(ctx, t, filepath.Join(agentSource, app.RootDir)))
	}
	origin := os.Getenv("GREGALE_TEST_NATIVE_PREVIEW_FASTAPI_URL")
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get(apihostingreceipt.PlatformSmokeTokenHeader)
		deployment := r.Header.Get(apihostingreceipt.PlatformSmokeDeploymentHeader)
		if token == "" || deployment == "" || r.Method != http.MethodGet {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set(apihostingreceipt.ServedDeploymentHeader, deployment)
		w.Header().Set(apihostingreceipt.ServedResponseHeader, apihostingreceipt.CandidateResponseProof(deployment, token))
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		traceparent := r.Header.Get("Traceparent")
		fields := strings.Split(traceparent, "-")
		if (r.URL.Path != "/ready" && r.URL.Path != "/alternate-ready") || len(fields) != 4 || len(fields[1]) != 32 || r.Header.Get(api.RequestIDHeader) != "" {
			t.Errorf("check did not carry trusted correlation: %s %q", r.URL.Path, traceparent)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		id, traceID := wire.NewRequestID(), fields[1]
		status := http.StatusOK
		if expected, ok := regressionStatuses.Load(deployment); ok {
			status = expected.(int)
			regressionRequests.Add(1)
		} else if deployment == first.ID {
			status = http.StatusServiceUnavailable
			failedRequests.Add(1)
		} else if r.URL.Path == "/ready" {
			fixedRequests.Add(1)
		} else {
			changedRequests.Add(1)
		}
		if runtime, ok := agentOrigins.Load(deployment); ok {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, runtime.(string)+r.URL.Path, nil)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_ = resp.Body.Close()
			status = resp.StatusCode
		} else if origin != "" {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/native/%s%s/%d", origin, deployment, r.URL.Path, status), nil)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			req.Header.Set("X-Fixture-Authorization", "private-preview")
			req.Header.Set("Traceparent", traceparent)
			req.Header.Set(api.RequestIDHeader, id)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_ = resp.Body.Close()
			log, err := os.ReadFile(os.Getenv("GREGALE_TEST_NATIVE_PREVIEW_LOG"))
			if err != nil || resp.StatusCode != status || !strings.Contains(string(log), id+" "+traceID+" "+deployment) {
				t.Errorf("FastAPI failed to report the original candidate response: %v", err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
		}
		if status >= 500 {
			_, err := store.InsertLogEvent(ctx, state.LogEvent{AccountID: owner.ID, AppID: app.ID, DeploymentID: deployment,
				Source: state.LogEventSourceRuntime, SourceEventID: uuid.NewString(), TraceID: traceID, Message: marker + " <script>private</script>"})
			if err != nil {
				t.Error(err)
			}
		}
		w.Header().Set(api.RequestIDHeader, id)
		w.WriteHeader(status)
	}))
	t.Cleanup(gateway.Close)
	verification := imaged.ContractVerification{
		Verifier: apihostingreceipt.Verifier{BaseURL: gateway.URL, Authorize: func(context.Context, string, string, time.Time) error { return nil }},
		Store:    store, Released: func(platformflags.Subject) bool { return true },
	}
	run := func(dep state.Deployment, want string) []byte {
		t.Helper()
		smoke, err := imaged.ApplyVerificationContract(ctx, verification, app, dep, apihostingreceipt.SmokeResult{
			Status: apihostingreceipt.SmokeVerified, Authentication: apihostingreceipt.AuthenticationPlatformChallenge, DeploymentID: dep.ID,
		})
		must(err)
		if smoke.Status != want || smoke.PreviewResponseCheck == nil ||
			(smoke.PreviewResponseCheck.Failure != nil) != (want == apihostingreceipt.SmokeFailed) {
			t.Fatalf("unexpected native receipt: %+v", smoke)
		}
		raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
			SchemaVersion: apihostingreceipt.SchemaVersion, AppID: app.ID, DeploymentID: dep.ID,
			Profile: frameworkprofile.Profile{Version: "1"},
			Source:  apihostingreceipt.Source{Kind: string(dep.Kind), CommitSHA: dep.CommitSHA}, Smoke: smoke,
		})
		must(err)
		return raw
	}
	raw := run(first, apihostingreceipt.SmokeFailed)
	changed, err := store.FailDeploymentWithHostingReceipt(ctx, first.ID, raw, apihostingreceipt.SmokeErrorVerificationContractFailed, "check failed")
	must(err)
	if !changed {
		t.Fatal("automatic failure was not persisted")
	}

	sessions, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	handler := newServerWithDeps(store, slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelError})), "gregale.dev",
		noopNotifier{}, "", noopMailer{}, stubGithubdClient{}, sessions, nil, time.Minute, "").handler()
	customer := httptest.NewServer(handler)
	t.Cleanup(customer.Close)
	token, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, owner.ID, hash, "preview-check-read", []string{api.ScopeAgent, api.ScopeAppsRead})
	must(err)
	client := api.NewClient(customer.URL, token)
	current, err := client.GetPreviewEnvironmentStatus(ctx, app.Slug)
	must(err)
	proof := current.Diagnosis.Verification
	if proof == nil || proof.Diagnostics == nil || proof.Verified || proof.DeploymentID != first.ID {
		t.Fatalf("preview status has no original diagnostic lookup: %+v", current.Diagnosis)
	}
	lookup := proof.Diagnostics.Lookup
	if agentRunner != "" {
		runPreviewRepairAgent(t, previewRepairInputs{
			runner: agentRunner, cli: os.Getenv("GREGALE_TEST_PREVIEW_AGENT_CLI"), source: agentSource,
			apiBase: customer.URL, token: token, failedURL: proof.Diagnostics.URL, baseline: first.ID, head: head,
			publish: func(commit, checkout string) string {
				workload := filepath.Join(checkout, app.RootDir)
				raw, err := os.ReadFile(filepath.Join(workload, verifycontract.FileName))
				must(err)
				contract, err := verifycontract.ParseYAML(raw)
				must(err)
				_, digest, err := contract.Canonical()
				must(err)
				var original state.StageState
				must(json.Unmarshal(stages, &original))
				if digest != original.PreviewResponseContractSHA {
					t.Fatal("agent changed the verification contract")
				}
				set.CommitSHA = commit
				must(store.PutPRPreviewSet(ctx, set))
				fix := newCandidate(commit)
				agentOrigins.Store(fix.ID, startPreviewRepairRuntime(ctx, t, workload))
				verified := run(fix, apihostingreceipt.SmokeVerified)
				_, err = store.UpsertDeploymentHostingReceipt(ctx, fix.ID, verified)
				must(err)
				must(store.UpdateDeploymentStatus(ctx, fix.ID, state.DeployLive, ""))
				return fix.ID
			},
			advance: func(commit, fixedID string) {
				set.CommitSHA = commit
				must(store.PutPRPreviewSet(ctx, set))
				newCandidate(commit)
				must(store.UpdateDeploymentStatus(ctx, fixedID, state.DeploySuperseded, ""))
			},
		})
		return
	}
	if cli := os.Getenv("GREGALE_TEST_PREVIEW_REQUEST_CLI"); cli != "" {
		cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "wait", app.Slug, "--commit", head)
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
		out, err := cmd.Output()
		var view struct {
			Environment *api.PreviewEnvironmentStatusResponse `json:"environment"`
		}
		if err == nil || json.Unmarshal(out, &view) != nil || view.Environment == nil || view.Environment.Diagnosis == nil ||
			view.Environment.Diagnosis.Verification == nil || view.Environment.Diagnosis.Verification.Diagnostics == nil ||
			view.Environment.Diagnosis.Verification.Diagnostics.Lookup != lookup {
			t.Fatalf("failed preview wait did not carry its evidence: %s (%v)", out, err)
		}
		if strings.Count(string(out), lookup.RequestID) != 1 {
			t.Fatal("failed preview wait should expose the request ID only in the authorized lookup")
		}
	}

	connect := func(selected ...string) *mcp.ClientSession {
		t.Helper()
		bridge := httptest.NewUnstartedServer(nil)
		t.Cleanup(bridge.Close)
		endpoint := "https://" + bridge.Listener.Addr().String() + "/mcp"
		bridge.Config.Handler, err = mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
			APIBase: customer.URL, ResourceURL: endpoint, RedirectURIs: []string{"http://127.0.0.1/callback"},
			Hosted: true, AgentKeys: true, AgentKeyToolsetSelection: true, Toolsets: []string{mcpmanagement.ToolsetCore, mcpmanagement.ToolsetDiagnose},
		})
		must(err)
		bridge.StartTLS()
		httpClient := *bridge.Client()
		if len(selected) == 0 {
			selected = []string{"core", "diagnose"}
		}
		httpClient.Transport = previewInspectionBearer{base: httpClient.Transport, token: token, toolsets: strings.Join(selected, ",")}
		conn, err := mcp.NewClient(&mcp.Implementation{Name: "preview-check-diagnostics", Version: "1"}, nil).
			Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &httpClient, DisableStandaloneSSE: true},
				&mcp.ClientSessionOptions{ProtocolVersion: api.MCPProtocolVersion})
		must(err)
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	call := func(conn *mcp.ClientSession, name string, args, out any) {
		t.Helper()
		res, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		must(err)
		raw, err := json.Marshal(res.StructuredContent)
		must(err)
		if res.IsError || json.Unmarshal(raw, out) != nil {
			t.Fatalf("%s returned %s", name, raw)
		}
	}
	before := connect()
	var response struct {
		Diagnosis *api.PreviewEnvironmentDiagnosis `json:"diagnosis"`
		Review    struct {
			FailureLookup json.RawMessage `json:"failure_lookup"`
		} `json:"preview_review"`
	}
	call(before, "gregale_get_preview", map[string]any{"app": parent.Slug, "pr_number": 42}, &response)
	if response.Diagnosis == nil || response.Diagnosis.Verification == nil || response.Diagnosis.Verification.Diagnostics == nil ||
		response.Diagnosis.Verification.Diagnostics.Lookup != lookup || len(response.Review.FailureLookup) == 0 {
		t.Fatalf("MCP preview did not carry the native lookup: %+v", response.Diagnosis)
	}
	type fixContext struct {
		Repository          string                       `json:"repository"`
		CommitSHA           string                       `json:"commit_sha"`
		DeploymentID        string                       `json:"deployment_id"`
		SourceRoot          string                       `json:"source_root"`
		ReleaseStatus       string                       `json:"release_status"`
		CurrentCommitSHA    string                       `json:"current_commit_sha"`
		CurrentDeploymentID string                       `json:"current_deployment_id"`
		Reproduction        *api.PreviewReproductionPlan `json:"reproduction"`
		Evidence            struct {
			ResponseCheck api.PreviewRequestEvidence `json:"response_check"`
		} `json:"evidence"`
		Verification struct {
			Path           string `json:"path"`
			Method         string `json:"method"`
			ExpectedStatus string `json:"expected_status"`
		} `json:"verification"`
	}
	readFix := func(conn *mcp.ClientSession) (fixContext, json.RawMessage) {
		t.Helper()
		var out struct {
			Fix json.RawMessage `json:"preview_fix_handoff"`
		}
		call(conn, "gregale_get_preview", map[string]any{"app": parent.Slug, "preview": app.Slug, "fix_handoff": response.Review.FailureLookup}, &out)
		var handoff fixContext
		must(json.Unmarshal(out.Fix, &handoff))
		evidence := handoff.Evidence.ResponseCheck
		if handoff.Repository != set.RepoFullName || handoff.CommitSHA != head || handoff.DeploymentID != first.ID ||
			handoff.SourceRoot != app.RootDir || handoff.Verification.Path != "/ready" ||
			handoff.Verification.Method != http.MethodGet || handoff.Verification.ExpectedStatus != "2xx" ||
			evidence.HTTPStatus != http.StatusServiceUnavailable || evidence.RequestID != lookup.RequestID ||
			len(evidence.Logs) != 1 || !strings.Contains(evidence.Logs[0].Message, marker) {
			t.Fatalf("the fix handoff lost the original source or failure: %+v", handoff)
		}
		return handoff, out.Fix
	}
	initialFix, rawFix := readFix(before)
	if initialFix.ReleaseStatus != "current" || initialFix.Reproduction == nil ||
		initialFix.Reproduction.Command != "gregale dev --local --from-preview "+app.Slug+" --head "+head {
		t.Fatalf("the handoff missed the current release's reproduction plan: %+v", initialFix)
	}
	if output := os.Getenv("GREGALE_TEST_PREVIEW_FIX_OUTPUT"); output != "" {
		must(os.WriteFile(output, rawFix, 0600))
	}
	must(before.Close())

	var comparisonReviewURL, comparisonShareURL string
	readComparisonArgs := func(conn *mcp.ClientSession, args any) apihostingreceipt.PreviewFixComparison {
		t.Helper()
		var response struct {
			Comparison apihostingreceipt.PreviewFixComparison `json:"preview_fix_verification"`
			ReviewURL  string                                 `json:"preview_fix_review_url"`
			ShareURL   string                                 `json:"preview_fix_comparison_url"`
		}
		call(conn, "gregale_get_preview", args, &response)
		comparisonReviewURL, comparisonShareURL = response.ReviewURL, response.ShareURL
		return response.Comparison
	}
	readComparison := func(conn *mcp.ClientSession, req apihostingreceipt.PreviewFixRequest) apihostingreceipt.PreviewFixComparison {
		return readComparisonArgs(conn, map[string]any{"app": parent.Slug, "preview": app.Slug, "fix_verification": req})
	}
	readComparisonLink := func(conn *mcp.ClientSession, link, commit string) apihostingreceipt.PreviewFixComparison {
		selectors := map[string]any{"review_url": link}
		if commit != "" {
			selectors["fix_commit_sha"] = commit
		}
		return readComparisonArgs(conn, map[string]any{"fix_verification": selectors})
	}
	request := apihostingreceipt.PreviewFixRequest{FailedDeploymentID: first.ID, FixCommitSHA: next}
	failureLink := proof.Diagnostics.URL
	t.Logf("DEBUGLINK failure=%q api=%q", failureLink, customer.URL)
	_, err = client.PutAppsSlugPreviewFixTracksPreviewIDCommit(ctx, parent.Slug, app.Slug, first.ID, next)
	var denied *api.APIError
	if !errors.As(err, &denied) || denied.Problem.Status != http.StatusForbidden {
		t.Fatalf("app-read credential registered fix tracking: %v", err)
	}
	deployToken, deployHash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, owner.ID, deployHash, "preview-fix-track", []string{api.ScopeDeployWrite})
	must(err)
	trackClient := api.NewClient(customer.URL, deployToken)
	track, err := trackClient.PutAppsSlugPreviewFixTracksPreviewIDCommit(ctx, parent.Slug, app.Slug, first.ID, next)
	must(err)
	if track.Status != api.PreviewFixTrackWaiting || track.FixDeploymentID != "" {
		t.Fatalf("unexpected tracked HTTP fix before deployment: %+v", track)
	}
	trackingURL := previewrepro.FixTrackingURL(customer.URL, track)
	t.Logf("DEBUGLINK tracking=%q", trackingURL)
	followConn := connect()
	pending := readComparisonLink(followConn, failureLink, next)
	if !pending.AwaitingFix || pending.Recheck != request || pending.After.DeploymentID != "" || comparisonShareURL != "" {
		t.Fatalf("following an unrecorded fix commit selected another release: %+v", pending)
	}

	followCLI := os.Getenv("GREGALE_TEST_PREVIEW_FOLLOW_CLI")
	newFollowCLI := func(ctx context.Context, link, commit, timeout string) *exec.Cmd {
		args := []string{"--non-interactive", "--json", "preview", "verify-fix", link, "--wait-for-fix", "--timeout", timeout}
		if commit != "" {
			args = append(args, "--fix-commit", commit)
		}
		cmd := exec.CommandContext(ctx, followCLI, args...)
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
		return cmd
	}
	type waitReceipt struct {
		apihostingreceipt.PreviewFixComparison
		ComparisonURL string `json:"comparison_url"`
		WaitStatus    string `json:"wait_status"`
		ResumeCommand string `json:"resume_command"`
	}
	readWaitReceipt := func(raw []byte, err error, wantExit int, status string) waitReceipt {
		t.Helper()
		var exited *exec.ExitError
		if !errors.As(err, &exited) || exited.ExitCode() != wantExit {
			t.Fatalf("fix wait exit = %v, want %d, result = %s", err, wantExit, raw)
		}
		var receipt waitReceipt
		must(json.Unmarshal(raw, &receipt))
		if receipt.WaitStatus != status || !receipt.AwaitingFix || receipt.Before.DeploymentID != first.ID || receipt.After.CommitSHA != next {
			t.Fatalf("wrong %s receipt: %s", status, raw)
		}
		return receipt
	}
	var follower *exec.Cmd
	var followOut bytes.Buffer
	var followProgress *bufio.Scanner
	if followCLI != "" {
		raw, err := newFollowCLI(ctx, failureLink, next, "2s").Output()
		timeout := readWaitReceipt(raw, err, 3, "timed_out")
		if timeout.Recheck != request || timeout.ComparisonURL != "" || strings.Contains(timeout.ResumeCommand, "--failed-deployment") ||
			!strings.Contains(timeout.ResumeCommand, failureLink) || !strings.Contains(timeout.ResumeCommand, "--fix-commit "+next) {
			t.Fatalf("timeout did not keep the failure link and fix commit: %s", raw)
		}
		followCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		follower = newFollowCLI(followCtx, failureLink, next, "20s")
		follower.Stdout = &followOut
		stderr, err := follower.StderrPipe()
		must(err)
		must(follower.Start())
		defer func() {
			if follower.ProcessState == nil {
				_ = follower.Process.Kill()
				_ = follower.Wait()
			}
		}()
		followProgress = bufio.NewScanner(stderr)
	}
	set.CommitSHA = next
	must(store.PutPRPreviewSet(ctx, set))
	replacement := newCandidate(next)
	pinned := readComparisonLink(followConn, failureLink, next)
	pinnedLink := apihostingreceipt.PreviewFixReviewURL("gregale.dev", app.Slug, first.ID, replacement.ID)
	if !pinned.AwaitingFix || pinned.Outcome != "fix_pending" || pinned.After.DeploymentID != replacement.ID ||
		pinned.Recheck.FixDeploymentID != replacement.ID || pinned.After.Check != nil || comparisonShareURL != pinnedLink {
		t.Fatalf("MCP did not link the exact pair while the fix was pending: %+v, %s", pinned, comparisonShareURL)
	}
	must(followConn.Close())
	if follower != nil {
		seenPin := false
		for followProgress.Scan() {
			if seenPin || !strings.Contains(followProgress.Text(), "Following fix deployment "+replacement.ID) {
				continue
			}
			seenPin = true
			must(follower.Process.Signal(os.Interrupt))
		}
		must(followProgress.Err())
		waitErr := follower.Wait()
		receipt := readWaitReceipt(followOut.Bytes(), waitErr, 130, "interrupted")
		if !seenPin || receipt.Recheck != pinned.Recheck || receipt.ComparisonURL != pinnedLink ||
			!strings.Contains(receipt.ResumeCommand, pinnedLink) || strings.Contains(receipt.ResumeCommand, "--fix-deployment") {
			t.Fatalf("interrupt lost the pin: %s", followOut.Bytes())
		}
		pinned.Recheck = receipt.Recheck
		t.Logf("CLI and MCP returned the same comparison link while fix deployment %s was pending", receipt.Recheck.FixDeploymentID)
	}
	fixed := run(replacement, apihostingreceipt.SmokeVerified)
	_, err = store.UpsertDeploymentHostingReceipt(ctx, replacement.ID, fixed)
	must(err)
	must(store.UpdateDeploymentStatus(ctx, replacement.ID, state.DeployLive, ""))
	current, err = client.GetPreviewEnvironmentStatus(ctx, app.Slug)
	must(err)
	if current.Diagnosis.Verification == nil || !current.Diagnosis.Verification.Verified || current.Diagnosis.Verification.DeploymentID != replacement.ID ||
		current.Diagnosis.Verification.Diagnostics != nil {
		t.Fatalf("new head did not get its own verdict: %+v", current.Diagnosis)
	}

	link, err := url.Parse(proof.Diagnostics.URL)
	must(err)
	path := link.RequestURI()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusFound || strings.Contains(rec.Body.String(), marker) {
		t.Fatalf("anonymous diagnostics response = %d", rec.Code)
	}
	page := httptest.NewRequest(http.MethodGet, path, nil)
	sid := uuid.NewString()
	_, err = store.CreateSession(ctx, sid, owner.ID, "192.0.2.10", "preview-test")
	must(err)
	cookie, err := sessions.IssueWithSessionAndBindingHash(sid, owner.ID, "", false)
	must(err)
	page.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, page)
	if rec.Code != http.StatusOK {
		t.Fatalf("signed-in diagnostic page = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "preview-diagnostics") ||
		!strings.Contains(rec.Body.String(), first.ID) || !strings.Contains(rec.Body.String(), marker) ||
		strings.Contains(rec.Body.String(), "<script>private</script>") {
		t.Fatal("signed-in diagnostic page omitted the original release and escaped log")
	}
	repairLink := api.PreviewDeploymentReviewURL("gregale.dev", app.Slug, first.ID)
	startRepair := "gregale preview checkout '" + repairLink + "' --path ../" + app.Slug + "-repair --fetch --reproduce --json"
	if !strings.Contains(html.UnescapeString(rec.Body.String()), ">"+startRepair+"</textarea>") {
		t.Fatal("signed-in diagnostic page omitted the exact start repair command")
	}
	fresh := connect()
	previousFix, _ := readFix(fresh)
	if previousFix.ReleaseStatus != "head_changed" || previousFix.CurrentCommitSHA != next ||
		previousFix.CurrentDeploymentID != replacement.ID || previousFix.Reproduction != nil {
		t.Fatalf("the old handoff was not marked historical: %+v", previousFix)
	}
	type watchedFailure struct {
		Preview   *api.ReleasePreview `json:"preview"`
		Diagnosis *struct {
			Tool      string                   `json:"tool"`
			Arguments api.PreviewRequestLookup `json:"arguments"`
		} `json:"diagnose_failure"`
	}
	readWatch := func(conn *mcp.ClientSession, args map[string]any, diagnostic bool) watchedFailure {
		t.Helper()
		var watch watchedFailure
		call(conn, "gregale_open_release", args, &watch)
		if p := watch.Preview; p == nil || p.DeploymentID != first.ID || p.CommitSHA != head || p.Verification == nil ||
			p.Verification.HTTPStatus != http.StatusServiceUnavailable || p.BuildID != candidateBuild.ID || p.BuildStatus != string(state.BuildSucceeded) {
			t.Fatalf("release watch did not reopen the original failed check for %v: %+v", args, p)
		}
		if diagnostic && (watch.Diagnosis == nil || watch.Diagnosis.Tool != "gregale_get_preview_request_evidence" ||
			watch.Diagnosis.Arguments != lookup || watch.Preview.FailureRequest == nil || *watch.Preview.FailureRequest != lookup) {
			t.Fatalf("release watch did not return the exact diagnostic action: %+v", watch)
		}
		if !diagnostic && (watch.Diagnosis != nil || watch.Preview.FailureRequest != nil) {
			t.Fatalf("release watch disclosed a request lookup outside the selected diagnostic toolset: %+v", watch)
		}
		return watch
	}
	watch := readWatch(fresh, map[string]any{"url": repairLink}, true)
	readWatch(fresh, map[string]any{"repo": set.RepoFullName, "commit_sha": head, "app": parent.Slug, "deployment_id": first.ID}, true)
	readWatch(connect("core"), map[string]any{"url": repairLink}, false)
	var evidence api.PreviewRequestEvidence
	call(fresh, watch.Diagnosis.Tool, watch.Diagnosis.Arguments, &evidence)
	if cli := os.Getenv("GREGALE_TEST_PREVIEW_REQUEST_CLI"); cli != "" {
		t.Run("release watch CLI", func(t *testing.T) {
			runCLI := func(args ...string) []byte {
				t.Helper()
				cmd := exec.CommandContext(ctx, cli, append([]string{"--non-interactive"}, args...)...)
				cmd.Dir = t.TempDir()
				cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token, "XDG_STATE_HOME="+t.TempDir())
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("CLI %v: %v (%s)", args, err, out)
				}
				return out
			}
			follow := []string{"release", "follow", "--preview", "--repo", set.RepoFullName, "--commit", head, "--app", parent.Slug, "--deployment", first.ID, "--no-wait"}
			var result api.PreviewReleaseLookup
			if err := json.Unmarshal(runCLI(append([]string{"--json"}, follow...)...), &result); err != nil {
				t.Fatal(err)
			}
			if p := result.Preview; p == nil || p.FailureRequest == nil || *p.FailureRequest != lookup ||
				p.Verification == nil || p.Verification.HTTPStatus != http.StatusServiceUnavailable {
				t.Fatalf("CLI did not return the exact diagnostic reference: %+v", p)
			}
			var command []string
			for _, line := range strings.Split(string(runCLI(follow...)), "\n") {
				if strings.HasPrefix(line, "gregale preview trace ") {
					command = strings.Fields(line)[1:]
					break
				}
			}
			if command == nil {
				t.Fatal("follow did not print a preview trace command")
			}
			var replay api.PreviewRequestEvidence
			if err := json.Unmarshal(runCLI(append([]string{"--json"}, command...)...), &replay); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(replay, evidence) {
				t.Fatalf("the CLI and hosted MCP returned different evidence: CLI %+v, MCP %+v", replay, evidence)
			}
		})
	}
	if evidence.RequestID != lookup.RequestID || evidence.CommitSHA != head || evidence.DeploymentID != first.ID ||
		evidence.HTTPStatus != http.StatusServiceUnavailable || len(evidence.Logs) != 1 || !strings.Contains(evidence.Logs[0].Message, marker) ||
		failedRequests.Load() != 1 || fixedRequests.Load() != 1 {
		t.Fatalf("wrong original evidence or extra guest requests: %+v, failed=%d fixed=%d", evidence, failedRequests.Load(), fixedRequests.Load())
	}
	var inline struct {
		Failure struct {
			CommitSHA     string                     `json:"commit_sha"`
			DeploymentID  string                     `json:"deployment_id"`
			ResponseCheck api.PreviewRequestEvidence `json:"response_check"`
			BuildLog      []api.LogEvent             `json:"build_log"`
		} `json:"preview_failure_evidence"`
	}
	call(fresh, "gregale_get_preview", map[string]any{"app": parent.Slug, "preview": app.Slug, "failure_evidence": response.Review.FailureLookup}, &inline)
	if inline.Failure.CommitSHA != head || inline.Failure.DeploymentID != first.ID || inline.Failure.ResponseCheck.RequestID != lookup.RequestID ||
		inline.Failure.ResponseCheck.HTTPStatus != 503 || len(inline.Failure.ResponseCheck.Logs) != 1 ||
		!strings.Contains(inline.Failure.ResponseCheck.Logs[0].Message, marker) || failedRequests.Load() != 1 || fixedRequests.Load() != 1 {
		t.Fatalf("preview review returned the wrong failure: %+v", inline.Failure)
	}
	t.Logf("The release watch reopened native HTTP 503 request %s with its runtime log on deployment %s after %s passed, with no new app requests", lookup.RequestID, first.ID, replacement.ID)

	comparison := readComparison(fresh, request)
	if comparison.Outcome != "verified" || comparison.Before.CommitSHA != head || comparison.Before.DeploymentID != first.ID ||
		comparison.After.CommitSHA != next || comparison.After.DeploymentID != replacement.ID || comparison.Recheck.FixDeploymentID != replacement.ID ||
		comparison.Before.Check == nil || comparison.Before.Check.Path != "/ready" || comparison.Before.Check.HTTPStatus != 503 ||
		comparison.After.Check == nil || comparison.After.Check.Path != "/ready" || comparison.After.Check.HTTPStatus != 200 {
		t.Fatalf("the fix comparison did not pin the original check and its successful replacement: %+v", comparison)
	}
	expectedURL := apihostingreceipt.PreviewFixReviewURL("gregale.dev", app.Slug, first.ID, replacement.ID)
	if comparisonReviewURL != expectedURL {
		t.Fatalf("MCP review link = %q, want %q", comparisonReviewURL, expectedURL)
	}
	fixLink, err := url.Parse(comparisonReviewURL)
	must(err)
	fixPage := func(method, target string, csrf *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		form := url.Values{}
		if csrf != nil {
			form.Set("csrf_token", csrf.Value)
		}
		req := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		if csrf != nil {
			req.AddCookie(csrf)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	publicPage := httptest.NewRecorder()
	handler.ServeHTTP(publicPage, httptest.NewRequest(http.MethodGet, fixLink.RequestURI(), nil))
	if publicPage.Code != http.StatusFound || strings.Contains(publicPage.Body.String(), "HTTP 503") {
		t.Fatalf("unauthenticated comparison status = %d", publicPage.Code)
	}
	review := fixPage(http.MethodGet, fixLink.RequestURI(), nil)
	var publishCSRF *http.Cookie
	for _, c := range review.Result().Cookies() {
		if c.Name == dashboardPreviewFixCookie {
			publishCSRF = c
		}
	}
	if review.Code != http.StatusOK || publishCSRF == nil || !strings.Contains(review.Body.String(), "Publish comparison to PR") {
		t.Fatalf("current comparison review status = %d", review.Code)
	}
	if denied := fixPage(http.MethodPost, fixLink.RequestURI(), nil); denied.Code == http.StatusSeeOther {
		t.Fatal("publication succeeded without its CSRF token")
	}
	for range 2 {
		published := fixPage(http.MethodPost, fixLink.RequestURI(), publishCSRF)
		if published.Code != http.StatusSeeOther || published.Header().Get("Location") != fixLink.RequestURI() {
			t.Fatalf("publication status = %d: %s", published.Code, published.Body.String())
		}
	}
	queued := readComparison(fresh, comparison.Recheck).Publication
	queuedPage := fixPage(http.MethodGet, fixLink.RequestURI(), nil)
	if queued == nil || queued.Status != apihostingreceipt.PreviewFixPublicationQueued ||
		queuedPage.Code != http.StatusOK || !strings.Contains(queuedPage.Body.String(), ">Queued<") {
		t.Fatal("the dashboard and hosted MCP did not show the queued publication")
	}
	runPublicationCLI := func(timeout string, wantExit int, wantStatus string) {
		t.Helper()
		if cli := os.Getenv("GREGALE_TEST_PREVIEW_COMPARE_CLI"); cli != "" {
			cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "verify-fix", app.Slug,
				"--failed-deployment", first.ID, "--fix-commit", next, "--fix-deployment", replacement.ID,
				"--wait", "--timeout", timeout)
			cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
			out, err := cmd.Output()
			exit := 0
			var failed *exec.ExitError
			if errors.As(err, &failed) {
				exit = failed.ExitCode()
			} else {
				must(err)
			}
			var receipt apihostingreceipt.PreviewFixComparison
			must(json.Unmarshal(out, &receipt))
			if exit != wantExit || receipt.Publication == nil || receipt.Publication.Status != wantStatus {
				t.Fatalf("publication wait returned exit %d and %s", exit, out)
			}
		}
	}
	runPublicationCLI("1s", 1, apihostingreceipt.PreviewFixPublicationQueued)
	queuedDeploy, err := store.DeploymentByID(ctx, replacement.ID)
	must(err)
	must(store.FinishPRPreviewFixPublication(ctx, replacement.ID, first.ID, queuedDeploy.PreviewFixPublicationAttemptID(),
		apihostingreceipt.PreviewFixPublicationRetry, ""))
	retryPage := fixPage(http.MethodGet, fixLink.RequestURI(), nil)
	var retryCSRF *http.Cookie
	for _, c := range retryPage.Result().Cookies() {
		if c.Name == dashboardPreviewFixCookie {
			retryCSRF = c
		}
	}
	if retryPage.Code != http.StatusOK || retryCSRF == nil || !strings.Contains(retryPage.Body.String(), "Retry publication") ||
		!strings.Contains(retryPage.Body.String(), ">Retry available<") {
		t.Fatal("the exact comparison did not offer retry")
	}
	if retry := fixPage(http.MethodPost, fixLink.RequestURI(), retryCSRF); retry.Code != http.StatusSeeOther {
		t.Fatalf("retry publication status = %d: %s", retry.Code, retry.Body.String())
	}
	retriedDeploy, err := store.DeploymentByID(ctx, replacement.ID)
	must(err)
	if retriedDeploy.PreviewFixPublicationAttemptID() == queuedDeploy.PreviewFixPublicationAttemptID() {
		t.Fatal("retry must fence the previous attempt")
	}
	const githubCheckURL = "https://github.com/octo/shop/runs/701"
	must(store.FinishPRPreviewFixPublication(ctx, replacement.ID, first.ID, retriedDeploy.PreviewFixPublicationAttemptID(),
		apihostingreceipt.PreviewFixPublicationPublished, githubCheckURL))
	comparison = readComparison(fresh, comparison.Recheck)
	if receipt := comparison.Publication; receipt == nil || receipt.Status != apihostingreceipt.PreviewFixPublicationPublished ||
		receipt.GitHubCheckURL != githubCheckURL || receipt.PublishedAt == nil {
		t.Fatalf("MCP publication acknowledgment = %+v", receipt)
	}
	runPublicationCLI("2s", 0, apihostingreceipt.PreviewFixPublicationPublished)
	set.CommitSHA = changedHead
	must(store.PutPRPreviewSet(ctx, set))
	stages = putContract("/alternate-ready")
	changedCheck := newCandidate(changedHead)
	otherReceipt := run(changedCheck, apihostingreceipt.SmokeVerified)
	_, err = store.UpsertDeploymentHostingReceipt(ctx, changedCheck.ID, otherReceipt)
	must(err)
	must(store.UpdateDeploymentStatus(ctx, changedCheck.ID, state.DeployLive, ""))
	must(store.UpdateDeploymentStatus(ctx, replacement.ID, state.DeploySuperseded, ""))
	assertResumed := func(result apihostingreceipt.PreviewFixComparison) {
		t.Helper()
		if result.AwaitingFix || result.Outcome != apihostingreceipt.PreviewFixVerified || result.Recheck != pinned.Recheck ||
			result.Before.DeploymentID != first.ID || result.After.DeploymentID != replacement.ID ||
			result.Before.Check == nil || result.Before.Check.Path != "/ready" || result.Before.Check.HTTPStatus != 503 ||
			result.After.Check == nil || result.After.Check.Path != "/ready" || result.After.Check.HTTPStatus != 200 {
			t.Fatalf("resuming after the PR advanced lost its releases or checks: %+v", result)
		}
	}
	resumedConn := connect()
	assertResumed(readComparisonLink(resumedConn, trackingURL, ""))
	if comparisonShareURL != pinnedLink {
		t.Fatalf("MCP changed the saved comparison link: %s", comparisonShareURL)
	}
	must(resumedConn.Close())
	if followCLI != "" {
		raw, err := newFollowCLI(ctx, pinnedLink, "", "5s").Output()
		if err != nil {
			t.Fatalf("resume fix wait: %v: %s", err, raw)
		}
		var receipt waitReceipt
		must(json.Unmarshal(raw, &receipt))
		assertResumed(receipt.PreviewFixComparison)
		if receipt.ComparisonURL != pinnedLink {
			t.Fatalf("CLI changed the saved comparison link: %s", receipt.ComparisonURL)
		}
		t.Logf("CLI and a fresh MCP session reopened the exact comparison after the PR advanced. GET /ready returned HTTP 503 and 200.")
	}
	oldReview := fixPage(http.MethodGet, fixLink.RequestURI(), nil)
	oldBody := oldReview.Body.String()
	if oldReview.Code != http.StatusOK || !strings.Contains(oldBody, first.ID) || !strings.Contains(oldBody, replacement.ID) ||
		!strings.Contains(oldBody, "HTTP 503") || !strings.Contains(oldBody, "HTTP 200") ||
		!strings.Contains(oldBody, ">Published<") || !strings.Contains(oldBody, githubCheckURL) ||
		strings.Contains(oldBody, changedCheck.ID) || strings.Contains(oldBody, "Publish comparison to PR") {
		t.Fatalf("historical published comparison status = %d with wrong evidence", oldReview.Code)
	}
	if stale := fixPage(http.MethodPost, fixLink.RequestURI(), publishCSRF); stale.Code != http.StatusConflict {
		t.Fatalf("stale publication status = %d: %s", stale.Code, stale.Body.String())
	}
	changedURL, err := url.Parse(apihostingreceipt.PreviewFixReviewURL("gregale.dev", app.Slug, first.ID, changedCheck.ID))
	must(err)
	changedReview := fixPage(http.MethodGet, changedURL.RequestURI(), nil)
	if changedReview.Code != http.StatusOK || !strings.Contains(changedReview.Body.String(), "different HTTP check") ||
		strings.Contains(changedReview.Body.String(), "Publish comparison to PR") {
		t.Fatalf("changed check review status = %d", changedReview.Code)
	}
	if cli := os.Getenv("GREGALE_TEST_PREVIEW_REPRO_CLI"); cli != "" {
		failedCheckout := os.Getenv("GREGALE_TEST_PREVIEW_REPRO_FAILED_CHECKOUT")
		fixedCheckout := os.Getenv("GREGALE_TEST_PREVIEW_REPRO_FIXED_CHECKOUT")
		runLocal := func(deployment, checkout, value, checkFlag string) ([]byte, error) {
			t.Helper()
			selector := failureLink
			if deployment != "" {
				selector = app.Slug
			}
			args := []string{"--non-interactive", "--json", "dev", "--local", "--from-preview", selector, checkFlag, "--path", checkout}
			if deployment != "" {
				args = append(args, "--deployment", deployment)
			}
			cmd := exec.CommandContext(ctx, cli, args...)
			cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token, "LOCAL_REPRO_TOKEN="+value)
			return cmd.Output()
		}
		assertRejected := func(checkout, value, message string) {
			t.Helper()
			raw, err := runLocal("", checkout, value, "--check")
			var exited *exec.ExitError
			if !errors.As(err, &exited) {
				t.Fatalf("invalid local reproduction returned %s (%v)", raw, err)
			}
			var problem api.Problem
			if err := json.Unmarshal(exited.Stderr, &problem); err != nil || !strings.Contains(problem.Detail, message) ||
				!strings.Contains(problem.Detail, set.RepoFullName+" at "+first.CommitSHA) ||
				!strings.Contains(problem.Detail, app.RootDir) {
				t.Fatalf("invalid local reproduction lost its prerequisite or recorded checkout: %s", exited.Stderr)
			}
		}
		assertRejected(fixedCheckout, "local-test-value", "checkout has head")
		assertRejected(failedCheckout, "", "missing local configuration LOCAL_REPRO_TOKEN")
		candidate := filepath.Join(t.TempDir(), "candidate")
		blocked := filepath.Join(t.TempDir(), "blocked")
		envPath := filepath.Join(t.TempDir(), "test values.env")
		must(os.WriteFile(envPath, []byte("LOCAL_REPRO_TOKEN=local-test-value\n"), 0600))
		for _, dir := range []string{blocked, candidate} {
			args := []string{"--non-interactive", "--json", "preview", "checkout", failureLink,
				"--source", failedCheckout, "--path", dir, "--reproduce"}
			if dir == candidate {
				args = append(args, "--env-file", envPath)
			}
			checkout := exec.CommandContext(ctx, cli, args...)
			checkout.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token, "LOCAL_REPRO_TOKEN=")
			raw, err := checkout.Output()
			var repair struct {
				DeploymentID    string `json:"deployment_id"`
				CommitSHA       string `json:"commit_sha"`
				Workload        string `json:"workload_directory"`
				CheckCommand    string `json:"check_command"`
				CheckFixCommand string `json:"check_fix_command"`
				ResumeCommand   string `json:"resume_command"`
				Reproduction    struct {
					Status   string `json:"status"`
					Path     string `json:"path"`
					Reason   string `json:"reason"`
					Recorded int    `json:"recorded_http_status"`
					Local    int    `json:"local_http_status"`
					Matched  bool   `json:"matched"`
				} `json:"reproduction"`
			}
			var exited *exec.ExitError
			if dir == blocked {
				if !errors.As(err, &exited) || exited.ExitCode() != 1 {
					t.Fatalf("blocked checkout returned %s (%v)", raw, err)
				}
			} else if errors.As(err, &exited) {
				t.Fatalf("preview checkout returned %s: %s (%v)", raw, exited.Stderr, err)
			} else {
				must(err)
			}
			must(json.Unmarshal(raw, &repair))
			resolved, err := filepath.EvalSymlinks(dir)
			must(err)
			reproduction := repair.Reproduction
			if repair.DeploymentID != first.ID || repair.CommitSHA != first.CommitSHA ||
				repair.Workload != filepath.Join(resolved, app.RootDir) || !strings.Contains(repair.CheckCommand, resolved) ||
				reproduction.Path != "/ready" || reproduction.Recorded != http.StatusServiceUnavailable ||
				strings.Contains(string(raw), "local-test-value") {
				t.Fatalf("checkout did not identify the recorded source and check: %s", raw)
			}
			if dir == blocked {
				if reproduction.Status != "blocked" || reproduction.Local != 0 || reproduction.Matched ||
					!strings.Contains(reproduction.Reason, "missing local configuration LOCAL_REPRO_TOKEN") ||
					repair.ResumeCommand != repair.CheckCommand || !strings.HasSuffix(repair.ResumeCommand, " --json") {
					t.Fatalf("blocked checkout lost its prerequisite or resume command: %s", raw)
				}
				continue
			}
			if reproduction.Status != "matched" || !reproduction.Matched || reproduction.Local != http.StatusServiceUnavailable ||
				repair.ResumeCommand != "" || !strings.Contains(repair.CheckFixCommand, "'"+envPath+"'") {
				t.Fatalf("one-command checkout did not reproduce the failed HTTP status: %s", raw)
			}
		}
		for _, release := range []struct {
			deployment state.Deployment
			checkout   string
			wantStatus int
		}{
			{first, blocked, http.StatusServiceUnavailable},
			{replacement, fixedCheckout, http.StatusOK},
		} {
			deployment := release.deployment.ID
			if deployment == first.ID {
				deployment = ""
			}
			raw, err := runLocal(deployment, release.checkout, "local-test-value", "--check")
			var exited *exec.ExitError
			if errors.As(err, &exited) {
				t.Fatalf("local check returned %s: %s (%v)", raw, exited.Stderr, err)
			}
			must(err)
			var result struct {
				DeploymentID string `json:"deployment_id"`
				CommitSHA    string `json:"commit_sha"`
				Method       string `json:"method"`
				Path         string `json:"path"`
				Recorded     int    `json:"recorded_http_status"`
				Local        int    `json:"local_http_status"`
				Matched      bool   `json:"matched"`
			}
			must(json.Unmarshal(raw, &result))
			if result.DeploymentID != release.deployment.ID || result.CommitSHA != release.deployment.CommitSHA ||
				result.Method != http.MethodGet || result.Path != "/ready" || !result.Matched ||
				result.Recorded != release.wantStatus || result.Local != release.wantStatus {
				t.Fatalf("local check lost the selected deployment or status: %s", raw)
			}
			t.Logf("Local GET /ready matched HTTP %d for %s at %s after the PR advanced",
				result.Local, result.DeploymentID, result.CommitSHA)
		}
		assertLocalFix := func(status, reason string, observed, exit int, dirty bool) {
			t.Helper()
			raw, err := runLocal("", candidate, "local-test-value", "--check-fix")
			var exited *exec.ExitError
			if exit == 0 {
				must(err)
			} else if !errors.As(err, &exited) || exited.ExitCode() != exit {
				t.Fatalf("local fix check returned %s (%v), want exit %d", raw, err, exit)
			}
			var result struct {
				DeploymentID string `json:"baseline_deployment_id"`
				BaselineSHA  string `json:"baseline_commit_sha"`
				LocalSHA     string `json:"local_commit_sha"`
				Dirty        bool   `json:"local_dirty"`
				Method       string `json:"method"`
				Path         string `json:"path"`
				Recorded     int    `json:"recorded_http_status"`
				Observed     *int   `json:"local_http_status"`
				Status       string `json:"status"`
				Reason       string `json:"reason"`
			}
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatalf("local fix check returned invalid result %s (%v)", raw, err)
			}
			if result.DeploymentID != first.ID || result.BaselineSHA != first.CommitSHA || result.LocalSHA != first.CommitSHA ||
				result.Dirty != dirty || result.Method != http.MethodGet || result.Path != "/ready" ||
				result.Recorded != http.StatusServiceUnavailable || result.Status != status || result.Reason != reason ||
				(observed == 0 && result.Observed != nil) || (observed != 0 && (result.Observed == nil || *result.Observed != observed)) {
				t.Fatalf("local fix check lost its baseline or working tree result: %s", raw)
			}
			t.Logf("Local fix check at baseline %s (dirty=%t) returned %s, HTTP %d, exit %d", first.ID, dirty, status, observed, exit)
		}
		assertLocalFix("failed", "", http.StatusServiceUnavailable, 1, false)
		workload := filepath.Join(candidate, filepath.FromSlash(app.RootDir))
		fixedSource, err := os.ReadFile(filepath.Join(fixedCheckout, filepath.FromSlash(app.RootDir), "main.py"))
		must(err)
		must(os.WriteFile(filepath.Join(workload, "main.py"), fixedSource, 0o600))
		assertLocalFix("passed", "", http.StatusOK, 0, true)
		contractPath := filepath.Join(workload, verifycontract.FileName)
		localContract, err := os.ReadFile(contractPath)
		must(err)
		changedContract := strings.Replace(string(localContract), "/ready", "/alternate-ready", 1)
		if changedContract == string(localContract) {
			t.Fatal("the local fix checkout must declare the /ready check")
		}
		must(os.WriteFile(contractPath, []byte(changedContract), 0o600))
		assertLocalFix("contract_changed", "different_contract", 0, 1, true)
	}
	if output := os.Getenv("GREGALE_TEST_PREVIEW_PUBLICATION_RECEIPTS"); output != "" {
		var receipts []api.DeploymentResponse
		for _, id := range []string{first.ID, replacement.ID, changedCheck.ID} {
			dep, err := store.DeploymentByID(ctx, id)
			must(err)
			receipts = append(receipts, api.DeploymentResponse{ID: dep.ID, AppID: dep.AppID, CommitSHA: dep.CommitSHA,
				StageState: dep.StageState, APIHostingReceipt: dep.APIHostingReceipt})
		}
		raw, err := json.Marshal(receipts)
		must(err)
		must(os.WriteFile(output, raw, 0600))
	}
	historical := connect()
	recheck := readComparison(historical, comparison.Recheck)
	wantJSON, err := json.Marshal(comparison)
	must(err)
	gotJSON, err := json.Marshal(recheck)
	must(err)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("the fix comparison changed after the third commit: %s != %s", gotJSON, wantJSON)
	}
	unpinned := readComparison(historical, request)
	if unpinned.Outcome != "fix_head_unavailable" || unpinned.After.DeploymentID != "" {
		t.Fatalf("the newer head silently replaced the fix deployment: %+v", unpinned)
	}
	changedComparison := readComparison(historical, apihostingreceipt.PreviewFixRequest{FailedDeploymentID: first.ID, FixCommitSHA: changedHead})
	if changedComparison.Outcome != "check_changed" || changedComparison.After.DeploymentID != changedCheck.ID ||
		changedComparison.After.Check == nil || changedComparison.After.Check.Path != "/alternate-ready" || changedComparison.After.Check.HTTPStatus != 200 {
		t.Fatalf("a changed path was presented as a fix: %+v", changedComparison)
	}
	if cli := os.Getenv("GREGALE_TEST_PREVIEW_COMPARE_CLI"); cli != "" {
		for _, pair := range []apihostingreceipt.PreviewFixComparison{comparison, changedComparison} {
			args := []string{"--non-interactive", "--json", "preview", "verify-fix", app.Slug, "--failed-deployment", pair.Before.DeploymentID,
				"--fix-commit", pair.After.CommitSHA, "--fix-deployment", pair.After.DeploymentID}
			cmd := exec.CommandContext(ctx, cli, args...)
			cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
			out, err := cmd.Output()
			exit := 0
			var e *exec.ExitError
			if errors.As(err, &e) {
				exit = e.ExitCode()
			} else {
				must(err)
			}
			var observed apihostingreceipt.PreviewFixComparison
			must(json.Unmarshal(out, &observed))
			got, err := json.Marshal(observed)
			must(err)
			want, err := json.Marshal(pair)
			must(err)
			if string(got) != string(want) || (exit == 0) != (pair.Outcome == "verified") || exit > 1 {
				t.Fatalf("CLI and MCP disagreed on the exact fix comparison (exit %d): %s != %s", exit, got, want)
			}
		}
	}
	if failedRequests.Load() != 1 || fixedRequests.Load() != 1 || changedRequests.Load() != 1 {
		t.Fatalf("comparing receipts reran checks: failed=%d fixed=%d changed=%d", failedRequests.Load(), fixedRequests.Load(), changedRequests.Load())
	}
	t.Logf("Fix comparison pinned %s and %s, then reported check_changed for %s", first.ID, replacement.ID, changedCheck.ID)

	buildHead := strings.Repeat("c", 40)
	set.CommitSHA = buildHead
	must(store.PutPRPreviewSet(ctx, set))
	build, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindPreview,
		PRNumber: 42, CommitSHA: buildHead, Scope: api.DefaultEnvScope, SourceRoot: app.RootDir,
		SourceURL: "https://codeload.github.com/octo/shop/tar.gz/" + buildHead})
	must(err)
	must(store.UpdateDeploymentStatus(ctx, build.ID, state.DeployBuilding, ""))
	readStatus := func() json.RawMessage {
		t.Helper()
		var v struct {
			Review json.RawMessage `json:"preview_review"`
		}
		call(fresh, "gregale_get_preview", map[string]any{"app": parent.Slug, "pr_number": 42}, &v)
		return v.Review
	}
	var observed struct {
		Phase         string          `json:"phase"`
		CommitSHA     string          `json:"commit_sha"`
		DeploymentID  string          `json:"deployment_id"`
		FailureLookup json.RawMessage `json:"failure_lookup"`
	}
	must(json.Unmarshal(readStatus(), &observed))
	if observed.Phase != "building" || observed.CommitSHA != buildHead || observed.DeploymentID != build.ID || len(observed.FailureLookup) != 0 {
		t.Fatalf("preview review did not observe its building release: %+v", observed)
	}
	buildError := os.Getenv("GREGALE_TEST_PREVIEW_BUILD_ERROR")
	if buildError == "" {
		buildError = "SyntaxError: invalid syntax in private FastAPI fixture"
	}
	_, err = store.AppendDeploymentLog(ctx, build.ID, "stderr", buildError)
	must(err)
	must(store.UpdateDeploymentStatus(ctx, build.ID, state.DeployFailed, "FastAPI build failed"))
	must(json.Unmarshal(readStatus(), &observed))
	if observed.Phase != "failed" || observed.DeploymentID != build.ID || len(observed.FailureLookup) == 0 {
		t.Fatalf("preview review did not report the build failure: %+v", observed)
	}
	set.CommitSHA = next
	must(store.PutPRPreviewSet(ctx, set))
	inline.Failure.BuildLog = nil
	call(fresh, "gregale_get_preview", map[string]any{"app": parent.Slug, "preview": app.Slug, "failure_evidence": observed.FailureLookup}, &inline)
	if inline.Failure.CommitSHA != buildHead || inline.Failure.DeploymentID != build.ID || len(inline.Failure.BuildLog) != 1 ||
		inline.Failure.BuildLog[0].Line != buildError {
		t.Fatalf("preview review lost the earlier build log: %+v", inline.Failure)
	}
	var buildFix struct {
		Fix struct {
			CommitSHA     string `json:"commit_sha"`
			DeploymentID  string `json:"deployment_id"`
			ReleaseStatus string `json:"release_status"`
			Evidence      struct {
				BuildLog []api.LogEvent `json:"build_log"`
			} `json:"evidence"`
			Verification struct {
				Kind string `json:"kind"`
			} `json:"verification"`
		} `json:"preview_fix_handoff"`
	}
	call(fresh, "gregale_get_preview", map[string]any{"app": parent.Slug, "preview": app.Slug, "fix_handoff": observed.FailureLookup}, &buildFix)
	if fix := buildFix.Fix; fix.CommitSHA != buildHead || fix.DeploymentID != build.ID || fix.ReleaseStatus != "head_changed" ||
		fix.Verification.Kind != "build" || len(fix.Evidence.BuildLog) != 1 || fix.Evidence.BuildLog[0].Line != buildError {
		t.Fatalf("the handoff missed the earlier build failure: %+v", fix)
	}
	t.Logf("Preview build %s returned its exact build log after the head changed", build.ID)

	stages = putContract("/ready")
	commits := []string{strings.Repeat("4", 40), strings.Repeat("5", 40), strings.Repeat("6", 40), strings.Repeat("7", 40)}
	if exact := os.Getenv("GREGALE_TEST_PREVIEW_REGRESSION_COMMITS"); exact != "" {
		commits = strings.Fields(exact)
		if len(commits) != 4 {
			t.Fatal("the regression fixture requires four commits")
		}
	}
	recordMode := func(value string) {
		t.Helper()
		must(store.UpsertAppEnv(ctx, owner.ID, app.ID, "READINESS_MODE", value))
		_, err := store.FinishConfigChange(ctx, state.ConfigChangeFinish{AccountID: owner.ID, AppID: app.ID,
			Scope: api.DefaultEnvScope, Source: state.ConfigSourceEnvSet, Key: "READINESS_MODE", Now: time.Now()})
		must(err)
	}
	const passingValue, failingValue = "private-passing-config-value", "private-failing-config-value"
	createRegression := func(commit string, status, port int) state.Deployment {
		t.Helper()
		if !api.ValidSourceConfigurationCommit(commit) {
			t.Fatal("invalid regression fixture commit")
		}
		set.CommitSHA = commit
		must(store.PutPRPreviewSet(ctx, set))
		candidatePort = port
		dep := newCandidate(commit)
		regressionStatuses.Store(dep.ID, status)
		if status == 200 {
			_, err := store.UpsertDeploymentHostingReceipt(ctx, dep.ID, run(dep, apihostingreceipt.SmokeVerified))
			must(err)
			must(store.UpdateDeploymentStatus(ctx, dep.ID, state.DeployLive, ""))
		} else {
			failed, err := store.FailDeploymentWithHostingReceipt(ctx, dep.ID, run(dep, apihostingreceipt.SmokeFailed),
				apihostingreceipt.SmokeErrorVerificationContractFailed, "check failed")
			must(err)
			if !failed {
				t.Fatal("regression fixture did not record the failure")
			}
		}
		return dep
	}
	recordMode(passingValue)
	releases := []state.Deployment{createRegression(commits[0], 200, 8080), createRegression(commits[1], 200, 8080)}
	recordMode(failingValue)
	releases = append(releases, createRegression(commits[2], 503, 9001), createRegression(commits[3], 503, 9002))
	type firstFailingHandoff struct {
		DeploymentID string `json:"deployment_id"`
		CommitSHA    string `json:"commit_sha"`
		Evidence     struct {
			Check *apihostingreceipt.NativePreviewCheck `json:"recorded_check"`
		} `json:"evidence"`
		Verification struct {
			Path string `json:"path"`
		} `json:"verification"`
		Diff         *previewregression.ReleaseChanges `json:"release_diff"`
		Reproduction *previewrepro.DeploymentPlan      `json:"deployment_reproduction"`
	}
	anchor := releases[3]
	regressionPath := previewregression.ReviewURL("", app.Slug, anchor.ID)
	readRegression := func(outcome string) previewregression.Result {
		t.Helper()
		var result struct {
			Regression previewregression.Result `json:"preview_regression"`
			Handoff    *firstFailingHandoff     `json:"preview_fix_handoff"`
		}
		call(fresh, "gregale_get_preview", map[string]any{"app": parent.Slug, "preview": app.Slug,
			"regression": map[string]any{"failed_deployment_id": anchor.ID, "changes": true, "fix_handoff": true}}, &result)
		if result.Regression.Outcome != outcome || result.Regression.Failed.DeploymentID != anchor.ID ||
			result.Regression.LastPassing == nil || result.Regression.LastPassing.DeploymentID != releases[1].ID ||
			result.Regression.LastPassing.HTTPStatus != 200 {
			t.Fatalf("wrong regression boundary: %+v", result.Regression)
		}
		page := fixPage(http.MethodGet, regressionPath+"?changes=1", nil)
		body := page.Body.String()
		if page.Code != http.StatusOK || !strings.Contains(body, releases[1].ID) || !strings.Contains(body, anchor.ID) {
			t.Fatalf("dashboard regression returned %d: %s", page.Code, body)
		}
		if outcome == previewregression.Confirmed {
			if result.Regression.FirstFailing == nil || result.Regression.FirstFailing.DeploymentID != releases[2].ID ||
				result.Regression.FirstFailing.HTTPStatus != 503 || !strings.Contains(body, "First failing") || !strings.Contains(body, releases[2].ID) {
				t.Fatalf("the regression did not identify the first 503: %+v", result.Regression)
			}
			diff := result.Regression.ReleaseDiff
			expected := "https://github.com/octo/shop/compare/" + commits[1] + "..." + commits[2]
			if diff == nil || diff.Status != "available" || diff.FromDeploymentID != releases[1].ID ||
				diff.ToDeploymentID != releases[2].ID || diff.Code == nil || diff.Code.CompareURL != expected ||
				!strings.Contains(body, expected) || !strings.Contains(body, "Variable READINESS_MODE · changed") ||
				!strings.Contains(body, "Runtime setting changed · port") || !strings.Contains(body, "Package changes unknown") {
				t.Fatalf("dashboard and MCP did not expose the exact release changes: %+v", diff)
			}
			if h := result.Handoff; h == nil || h.DeploymentID != releases[2].ID || h.CommitSHA != commits[2] ||
				h.Evidence.Check == nil || h.Evidence.Check.HTTPStatus != 503 || h.Verification.Path != "/ready" ||
				h.Diff == nil || h.Diff.ToDeploymentID != releases[2].ID || h.Diff.FromDeploymentID != releases[1].ID {
				t.Fatalf("fix handoff missed the first failure and its exact diff: %+v", h)
			}
			repro := result.Handoff.Reproduction
			link := api.PreviewDeploymentReviewURL("gregale.dev", app.Slug, releases[2].ID)
			command := "gregale dev --local --from-preview '" + link + "' --check"
			checkout := "gregale preview checkout '" + link + "' --path ../" + app.Slug + "-repair"
			startRepair := checkout + " --fetch --reproduce --json"
			commandBody := html.UnescapeString(body)
			if repro == nil || repro.DeploymentID != releases[2].ID || repro.CommitSHA != commits[2] ||
				repro.SourceRoot != app.RootDir || repro.ReviewURL != link || repro.CheckCommand != command || repro.RecordedCheck == nil ||
				repro.RecordedCheck.Path != "/ready" || repro.RecordedCheck.HTTPStatus != 503 ||
				repro.CheckFixCommand != command+"-fix" || !strings.Contains(commandBody, ">"+command+"</textarea>") ||
				!strings.Contains(commandBody, ">"+repro.CheckFixCommand+"</textarea>") ||
				repro.CheckoutCommand != checkout || repro.StartRepairCommand != startRepair ||
				!strings.Contains(commandBody, ">"+startRepair+"</textarea>") ||
				!strings.Contains(body, "Copy local check command") || !strings.Contains(body, "Check fix locally") {
				t.Fatalf("the dashboard and MCP did not carry the repair checkout and local checks: %+v", repro)
			}
		} else if result.Regression.FirstFailing != nil || result.Regression.Gap == nil || result.Regression.Gap.Reason != "receipt_unavailable" ||
			result.Regression.Gap.Release == nil || result.Regression.Gap.Release.DeploymentID != releases[2].ID ||
			result.Regression.EarliestObservedFailure == nil || result.Regression.EarliestObservedFailure.DeploymentID != anchor.ID ||
			!strings.Contains(body, "Evidence gap") || strings.Contains(body, "First failing") ||
			result.Regression.ReleaseDiff != nil || result.Handoff != nil || strings.Contains(body, "What changed?") {
			t.Fatalf("the regression guessed across the missing receipt: %+v", result.Regression)
		}
		serialized, err := json.Marshal(result)
		must(err)
		for _, private := range []string{passingValue, failingValue} {
			if strings.Contains(body, private) || strings.Contains(string(serialized), private) {
				t.Fatal("the regression comparison disclosed a configuration value")
			}
		}
		if cli := os.Getenv("GREGALE_TEST_PREVIEW_REGRESSION_CLI"); cli != "" {
			cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "regression", app.Slug, "--failed-deployment", anchor.ID, "--changes")
			cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
			raw, err := cmd.Output()
			var exitErr *exec.ExitError
			wantExit := 0
			if outcome != previewregression.Confirmed {
				wantExit = 1
			}
			gotExit := 0
			if errors.As(err, &exitErr) {
				gotExit = exitErr.ExitCode()
			} else {
				must(err)
			}
			want, err := json.Marshal(result.Regression)
			must(err)
			var cliResult previewregression.Result
			must(json.Unmarshal(raw, &cliResult))
			got, err := json.Marshal(cliResult)
			must(err)
			if gotExit != wantExit || string(got) != string(want) {
				t.Fatalf("CLI and MCP regression results differ (exit %d): %s != %s", gotExit, raw, want)
			}
		}
		return result.Regression
	}
	detail := fixPage(http.MethodGet, strings.TrimSuffix(regressionPath, "/preview-regression"), nil)
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `href="`+regressionPath+`">Find regression`) {
		t.Fatal("the failed deployment page did not link to its exact regression")
	}
	publicRegression := httptest.NewRecorder()
	handler.ServeHTTP(publicRegression, httptest.NewRequest(http.MethodGet, regressionPath, nil))
	if publicRegression.Code != http.StatusFound {
		t.Fatalf("anonymous regression read returned %d", publicRegression.Code)
	}
	confirmed := readRegression(previewregression.Confirmed)
	sameCommit := os.Getenv("GREGALE_TEST_PREVIEW_REGRESSION_REBUILD_COMMIT")
	if sameCommit == "" {
		sameCommit = strings.Repeat("8", 40)
	}
	recordMode(passingValue)
	goodRebuild := createRegression(sameCommit, 200, 8080)
	recordMode(failingValue)
	badRebuild := createRegression(sameCommit, 503, 9003)
	var rebuild struct {
		Regression previewregression.Result `json:"preview_regression"`
	}
	call(fresh, "gregale_get_preview", map[string]any{"app": parent.Slug, "preview": app.Slug,
		"regression": map[string]any{"failed_deployment_id": badRebuild.ID, "changes": true}}, &rebuild)
	diff := rebuild.Regression.ReleaseDiff
	rebuildPage := fixPage(http.MethodGet, previewregression.ReviewURL("", app.Slug, badRebuild.ID)+"?changes=1", nil)
	if !rebuild.Regression.SameCommit || diff == nil || diff.Status != "available" || diff.FromDeploymentID != goodRebuild.ID ||
		diff.ToDeploymentID != badRebuild.ID || diff.Code == nil || diff.Code.CompareURL != "" ||
		rebuildPage.Code != http.StatusOK || !strings.Contains(rebuildPage.Body.String(), "Runtime setting changed · port") ||
		!strings.Contains(rebuildPage.Body.String(), "Variable READINESS_MODE · changed") {
		t.Fatalf("same-commit rebuild comparison = %+v", rebuild.Regression)
	}
	afterPush := readRegression(previewregression.Confirmed)
	if afterPush.ReleaseDiff.ToDeploymentID != confirmed.ReleaseDiff.ToDeploymentID {
		t.Fatal("a later push replaced the regression's release diff")
	}
	_, err = store.UpsertDeploymentHostingReceipt(ctx, releases[2].ID, nil)
	must(err)
	readRegression(previewregression.Inconclusive)
	if regressionRequests.Load() != 6 {
		t.Fatalf("regression lookup performed live checks: %d requests for six releases", regressionRequests.Load())
	}
	t.Logf("Regression found exact deployments %s (200) and %s (503); removing the 503 receipt left an evidence gap",
		confirmed.LastPassing.DeploymentID, confirmed.FirstFailing.DeploymentID)
}
